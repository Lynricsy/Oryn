package providerrt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// orbDiskDefaultInterval 是 Runner 后台采样 orb 磁盘的默认周期（避免每次 15s 心跳都扫磁盘）。
const orbDiskDefaultInterval = 60 * time.Second

// orbDiskSampleTimeout 限制单次后台 orb 磁盘采样的最长耗时，防止慢盘或超大目录长期占住采样器。
const orbDiskSampleTimeout = 30 * time.Second

// orbDiskMaxEntries 限制随心跳上报的 orbDiskByOrb 明细上限（总计 orbDiskBytes 始终完整）。
const orbDiskMaxEntries = 500

// orbDiskRewalkFactor 约束运行中容器的重扫频率：一次遍历耗时 t，则 orbDiskRewalkFactor*t 内复用该结果，
// 单个容器的遍历占空比不超过 1/orbDiskRewalkFactor；遍历越慢重扫越少，不会自我加剧。
const orbDiskRewalkFactor = 10

// defaultSysboxDataRoot 是 sysbox-mgr 的默认数据目录。sysbox 容器运行期间，内层 /var/lib/docker、
// /var/lib/containerd 等目录绑定挂载自 <root>/<kind>/<容器 id>，写入不落在 Docker 可写层；停机时 sysbox
// 把内容同步回可写层，但这份目录一直保留到删除容器（本机 sysbox 0.7.1 实测），两份都真实占盘。
const defaultSysboxDataRoot = "/var/lib/sysbox"

// orbDiskEntry 是单个容器最近一次的可写层测量结果；key 不变才可复用。
type orbDiskEntry struct {
	key   string
	bytes int64
	at    time.Time
	took  time.Duration
}

// dockerOrbContainer 是 `docker container inspect` 中统计盘量所需的字段。
type dockerOrbContainer struct {
	ID    string `json:"Id"`
	Name  string `json:"Name"`
	State struct {
		Status     string `json:"Status"`
		StartedAt  string `json:"StartedAt"`
		FinishedAt string `json:"FinishedAt"`
	} `json:"State"`
	HostConfig struct {
		Runtime string `json:"Runtime"`
	} `json:"HostConfig"`
	GraphDriver struct {
		Name string            `json:"Name"`
		Data map[string]string `json:"Data"`
	} `json:"GraphDriver"`
}

// OrbDiskUsage 实现 OrbDiskSizer：统计所有带 label oryn-orb=1 的容器可写层在宿主机上的已分配字节数。
//
// 绝不使用 `docker ps --size` / `docker system df` / `inspect --size`：overlay2 不能走原生 diff 时
// （metacopy、sysbox 等），dockerd 对每个容器做 NaiveDiff，把新旧两层的完整文件树建在内存里，
// 且不随客户端断开而停止；曾因每分钟重采在 dockerd 内堆积 70+ 份遍历、吃掉 70G+ 内存。
// 这里只向 dockerd 要廉价的元数据（容器列表与可写层目录），由 provider 自己流式遍历：
//   - 按 st_blocks*512 计物理字节（稀疏文件、metacopy 只拷元数据的文件不虚报），同一 inode 的硬链接只计一次；
//   - 遍历随 ctx 取消立即返回，内存不随文件总数增长；
//   - sysbox 容器另计 <sysbox 数据目录>/<kind>/<容器 id>；
//   - 已停机（exited/created/dead）的容器只在状态变化后重扫，运行中容器按 orbDiskRewalkFactor 限频；
//     每个容器测完即入缓存，单次采样超时也不会丢掉已完成的部分。
//
// 需要读 Docker 数据目录（默认 /var/lib/docker）的权限，provider 应以 root 运行；遍历出错（含无权限）时整次返回失败。
func (d *Docker) OrbDiskUsage(ctx context.Context) (int64, map[string]int64, bool) {
	total, byOrb, err := d.orbDiskUsage(ctx)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("统计 docker orb 可写层大小失败（本轮不上报 orbDiskBytes）", "err", err)
		}
		return 0, nil, false
	}
	return total, byOrb, true
}

func (d *Docker) orbDiskUsage(ctx context.Context) (int64, map[string]int64, error) {
	var ids bytes.Buffer
	if err := d.exec(ctx, &ids, io.Discard, nil, "ps", "-a", "-q", "--no-trunc", "--filter", "label=oryn-orb=1"); err != nil {
		return 0, nil, err
	}
	containers, err := d.inspectOrbContainers(ctx, strings.Fields(ids.String()))
	if err != nil {
		return 0, nil, err
	}

	d.orbDiskMu.Lock()
	cache := maps.Clone(d.orbDiskCache)
	d.orbDiskMu.Unlock()

	sysboxRoot := d.sysboxRoot
	if sysboxRoot == "" {
		sysboxRoot = defaultSysboxDataRoot
	}
	byOrb := make(map[string]int64, len(containers))
	present := make(map[string]struct{}, len(containers))
	var total int64
	for _, c := range containers {
		present[c.ID] = struct{}{}
		upper := c.GraphDriver.Data["UpperDir"]
		if upper == "" {
			return 0, nil, fmt.Errorf("容器 %s 的存储驱动 %q 不提供可写层目录（GraphDriver.Data.UpperDir）", c.ID, c.GraphDriver.Name)
		}
		key := strings.Join([]string{c.State.Status, c.State.StartedAt, c.State.FinishedAt, upper, c.HostConfig.Runtime}, "|")
		now := d.orbDiskNow()
		e, hit := cache[c.ID]
		if !hit || e.key != key || !e.reusable(c.State.Status, now) {
			n, err := containerDiskBytes(ctx, upper, sysboxRoot, c)
			if errors.Is(err, fs.ErrNotExist) {
				continue // 列出之后被删除的容器
			}
			if err != nil {
				return 0, nil, fmt.Errorf("容器 %s: %w", c.ID, err)
			}
			e = orbDiskEntry{key: key, bytes: n, at: now, took: d.orbDiskNow().Sub(now)}
			d.orbDiskMu.Lock()
			if d.orbDiskCache == nil {
				d.orbDiskCache = map[string]orbDiskEntry{}
			}
			d.orbDiskCache[c.ID] = e
			d.orbDiskMu.Unlock()
		}
		byOrb[strings.TrimPrefix(c.Name, "/")] = e.bytes
		total += e.bytes
	}

	d.orbDiskMu.Lock()
	maps.DeleteFunc(d.orbDiskCache, func(id string, _ orbDiskEntry) bool {
		_, ok := present[id]
		return !ok
	})
	d.orbDiskMu.Unlock()
	return total, byOrb, nil
}

func (d *Docker) orbDiskNow() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

// reusable 判断缓存的测量在 key 不变的前提下能否复用：停机容器的可写层不再变化；运行中容器按耗时限频。
func (e orbDiskEntry) reusable(status string, now time.Time) bool {
	switch status {
	case "exited", "created", "dead":
		return true
	}
	return now.Sub(e.at) < orbDiskRewalkFactor*e.took
}

// inspectOrbContainers 读取容器元数据（不含 --size，不触发 dockerd 计算大小）。列出与 inspect 之间被删除的容器直接跳过。
func (d *Docker) inspectOrbContainers(ctx context.Context, ids []string) ([]dockerOrbContainer, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var stdout bytes.Buffer
	err := d.exec(ctx, &stdout, io.Discard, nil, append([]string{"container", "inspect"}, ids...)...)
	if err != nil && (!isNoSuch(err) || stdout.Len() == 0) {
		return nil, err
	}
	var out []dockerOrbContainer
	if jerr := json.Unmarshal(stdout.Bytes(), &out); jerr != nil {
		return nil, fmt.Errorf("解析 docker container inspect 输出: %w", jerr)
	}
	return out, nil
}

// containerDiskBytes 累加容器可写层目录，sysbox 容器再加上 sysbox 数据目录下属于它的部分。
func containerDiskBytes(ctx context.Context, upper, sysboxRoot string, c dockerOrbContainer) (int64, error) {
	n, err := physicalTreeBytes(ctx, upper)
	if err != nil || !isSysboxRuntime(c.HostConfig.Runtime) {
		return n, err
	}
	kinds, err := os.ReadDir(sysboxRoot)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return n, nil
		}
		return 0, err
	}
	for _, k := range kinds {
		// shiftfs/ 下是挂载标记点而不是数据，进去会重复统计容器 rootfs。
		if !k.IsDir() || k.Name() == "shiftfs" {
			continue
		}
		m, err := physicalTreeBytes(ctx, filepath.Join(sysboxRoot, k.Name(), c.ID))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, err
		}
		n += m
	}
	return n, nil
}

// physicalTreeBytes 流式遍历 root（不跟随符号链接），累加每个条目的已分配字节数；同一 inode 的硬链接只计一次。
// 遍历中途消失的条目忽略；root 不存在时返回 fs.ErrNotExist；ctx 取消时立即返回其错误。
func physicalTreeBytes(ctx context.Context, root string) (int64, error) {
	var total int64
	var linked map[fileKey]struct{}
	err := filepath.WalkDir(root, func(p string, de fs.DirEntry, err error) error {
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if err != nil {
			if p != root && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		info, err := de.Info()
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if !info.IsDir() {
			if k, ok := hardLinkKey(info); ok {
				if _, dup := linked[k]; dup {
					return nil
				}
				if linked == nil {
					linked = map[fileKey]struct{}{}
				}
				linked[k] = struct{}{}
			}
		}
		total += allocatedFileBytes(info)
		return nil
	})
	if err != nil {
		return 0, err
	}
	return total, nil
}

// OrbDiskUsage 实现 OrbDiskSizer：统计 Firecracker 每台 VM 可写盘（vms/<orbId>/disk.ext4）的已分配块字节数（st_blocks*512）。
// 注意：由于 CopySparse 使用 --reflink=auto，支持 CoW 的文件系统上 VM 盘与快照可能共享物理块，此值仅作独立参考读数，不得与宿主机 statfs 扣减。
func (d *FirecrackerDriver) OrbDiskUsage(ctx context.Context) (int64, map[string]int64, bool) {
	if ctx.Err() != nil {
		return 0, nil, false
	}
	entries, err := os.ReadDir(d.paths.vmsDir())
	if err != nil {
		if os.IsNotExist(err) {
			return 0, map[string]int64{}, true
		}
		return 0, nil, false
	}
	byOrb := make(map[string]int64, len(entries))
	var total int64
	for _, ent := range entries {
		if ctx.Err() != nil {
			return 0, nil, false
		}
		if !ent.IsDir() {
			continue
		}
		orbID := ent.Name()
		info, err := os.Stat(d.paths.vmDisk(orbID))
		if err != nil {
			continue
		}
		n := allocatedFileBytes(info)
		byOrb[orbID] = n
		total += n
	}
	return total, byOrb, true
}

// OrbDiskUsage 实现 OrbDiskSizer：统计 Process 驱动下各 orb 目录（<Root>/orbs/<orbId>）的实际物理磁盘占用。
func (p *Process) OrbDiskUsage(ctx context.Context) (int64, map[string]int64, bool) {
	if ctx.Err() != nil {
		return 0, nil, false
	}
	orbsDir := filepath.Join(p.Root, "orbs")
	entries, err := os.ReadDir(orbsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, map[string]int64{}, true
		}
		return 0, nil, false
	}
	byOrb := make(map[string]int64, len(entries))
	var total int64
	for _, ent := range entries {
		if ctx.Err() != nil {
			return 0, nil, false
		}
		if !ent.IsDir() {
			continue
		}
		orbID := ent.Name()
		var orbBytes int64
		walkErr := filepath.WalkDir(filepath.Join(orbsDir, orbID), func(_ string, d fs.DirEntry, err error) error {
			if cerr := ctx.Err(); cerr != nil {
				return cerr
			}
			if err != nil || !d.Type().IsRegular() {
				return nil
			}
			if info, statErr := d.Info(); statErr == nil {
				orbBytes += allocatedFileBytes(info)
			}
			return nil
		})
		if walkErr != nil && ctx.Err() != nil {
			return 0, nil, false
		}
		byOrb[orbID] = orbBytes
		total += orbBytes
	}
	return total, byOrb, true
}

// trimOrbDiskMap 在 orb 数量超过 orbDiskMaxEntries 时截断 map，防止心跳 JSON 过大。
func trimOrbDiskMap(byOrb map[string]int64) map[string]int64 {
	if len(byOrb) == 0 {
		return nil
	}
	if len(byOrb) <= orbDiskMaxEntries {
		return byOrb
	}
	out := make(map[string]int64, orbDiskMaxEntries)
	for k, v := range byOrb {
		out[k] = v
		if len(out) >= orbDiskMaxEntries {
			break
		}
	}
	return out
}
