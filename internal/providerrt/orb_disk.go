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
	"os/exec"
	"path/filepath"
	"slices"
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

// orbDiskEntry 是单个容器最近一次的可写层测量；key（状态、启停时间、目录、runtime）变了就作废。
type orbDiskEntry struct {
	key string
	// upper 是可写层目录，同一个容器不变；key 变了仍可沿用。
	upper string
	// measured 为真时 bytes 有效：at 开始、耗时 took 的一次完整遍历。
	measured  bool
	bytes     int64
	truncated bool
	at        time.Time
	took      time.Duration
	// retryAt 之前不再遍历：上次遍历被采样时限打断，按已耗时退避。
	retryAt time.Time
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
// 这里只向 dockerd 要廉价的元数据（容器列表与可写层目录），由 provider 自己遍历：
//   - 按 st_blocks*512 计物理字节（稀疏文件、metacopy 只拷元数据的文件不虚报），多链接文件每条链接分摊 1/nlink；
//   - 遍历按固定批次读目录项、逐项检查 ctx，内存与 fd 只随目录深度增长且有上限（见 physicalTreeBytes）；
//   - sysbox 容器另计 <sysbox 数据目录>/<kind>/<容器 id>；
//   - 已停机（exited/created/dead）的容器只在状态变化后重扫，运行中容器按 orbDiskRewalkFactor 限频；
//   - 待测容器按「从未测过优先、其余最久未测优先」排队，每测完一个即入缓存；采样时限到时，被打断的容器
//     按已耗时 × orbDiskRewalkFactor 退避，其余容器沿用同一状态下的上次测量，下一轮从没测到的接着做。
//     有容器在当前状态下一次都没测完时，本轮不给总量（不以缺项的和冒充完整值）。
//
// 需要读 Docker 数据目录（默认 /var/lib/docker）的权限，provider 应以 root 运行；遍历出错（含无权限）时整次返回失败。
func (d *Docker) OrbDiskUsage(ctx context.Context) (int64, map[string]int64, bool) {
	total, byOrb, err := d.orbDiskUsage(ctx)
	d.orbDiskMu.Lock()
	defer d.orbDiskMu.Unlock()
	if err != nil {
		// 同一原因只告警一次，持续失败不刷屏（Runner 另按连续失败次数告警）。
		if msg := err.Error(); ctx.Err() == nil && msg != d.orbDiskLastErr {
			slog.Warn("统计 docker orb 可写层大小失败（本轮不上报 orbDiskBytes）", "err", err)
			d.orbDiskLastErr = msg
		}
		return 0, nil, false
	}
	d.orbDiskLastErr = ""
	return total, byOrb, true
}

// orbDiskTask 是本轮需要重新遍历的一个容器。
type orbDiskTask struct {
	c     dockerOrbContainer
	name  string
	key   string
	upper string
	// prev 是同一 key 下的上次测量（key 变了则为零值）。
	prev orbDiskEntry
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

	// 拿到完整容器清单就清理已删除容器的缓存，不等本轮遍历成功。
	present := make(map[string]struct{}, len(containers))
	for _, c := range containers {
		present[c.ID] = struct{}{}
	}
	d.orbDiskMu.Lock()
	maps.DeleteFunc(d.orbDiskCache, func(id string, _ orbDiskEntry) bool {
		_, ok := present[id]
		return !ok
	})
	cache := maps.Clone(d.orbDiskCache)
	d.orbDiskMu.Unlock()

	byOrb := make(map[string]int64, len(containers))
	var todo []orbDiskTask
	now := d.orbDiskNow()
	for _, c := range containers {
		upper := c.GraphDriver.Data["UpperDir"]
		if upper == "" {
			// containerd 镜像存储（Docker 29 新装的机器默认如此）：inspect 里没有目录
			if upper = cache[c.ID].upper; upper == "" {
				if upper, err = d.containerdUpper(ctx, c.ID); err != nil {
					return 0, nil, fmt.Errorf("容器 %s 的存储驱动 %q 不提供可写层目录: %w", c.ID, c.GraphDriver.Name, err)
				}
				d.storeOrbDisk(c.ID, orbDiskEntry{upper: upper}) // 本轮没测完也不用再问一次
			}
		}
		t := orbDiskTask{c: c, name: strings.TrimPrefix(c.Name, "/"), upper: upper,
			key: strings.Join([]string{c.State.Status, c.State.StartedAt, c.State.FinishedAt, upper, c.HostConfig.Runtime}, "|")}
		if e, ok := cache[c.ID]; ok && e.key == t.key {
			t.prev = e
		}
		switch {
		case t.prev.fresh(c.State.Status, now):
			byOrb[t.name] = t.prev.bytes
		case now.Before(t.prev.retryAt):
			if !t.prev.measured {
				return 0, nil, fmt.Errorf("容器 %s 的可写层遍历超出采样时限，退避中", c.ID)
			}
			byOrb[t.name] = t.prev.bytes
		default:
			todo = append(todo, t)
		}
	}
	slices.SortStableFunc(todo, func(a, b orbDiskTask) int {
		if a.prev.measured != b.prev.measured {
			if !a.prev.measured {
				return -1
			}
			return 1
		}
		return a.prev.at.Compare(b.prev.at)
	})

	sysboxRoot := d.sysboxRoot
	if sysboxRoot == "" {
		sysboxRoot = defaultSysboxDataRoot
	}
	for i, t := range todo {
		start := d.orbDiskNow()
		n, truncated, err := containerDiskBytes(ctx, t.upper, sysboxRoot, t.c)
		switch {
		case err == nil:
			if truncated && !t.prev.truncated {
				slog.Warn("orb 容器可写层目录过深，超出部分未计入盘量", "container", t.c.ID, "maxDepth", treeWalkMaxDepth)
			}
			d.storeOrbDisk(t.c.ID, orbDiskEntry{key: t.key, upper: t.upper, measured: true, bytes: n, truncated: truncated,
				at: start, took: d.orbDiskNow().Sub(start)})
			byOrb[t.name] = n
		case errors.Is(err, fs.ErrNotExist):
			// 列出之后被删除的容器
		case ctx.Err() != nil:
			e := t.prev
			e.key, e.upper = t.key, t.upper
			e.retryAt = d.orbDiskNow().Add(orbDiskRewalkFactor * d.orbDiskNow().Sub(start))
			d.storeOrbDisk(t.c.ID, e)
			for _, r := range todo[i:] {
				if !r.prev.measured {
					return 0, nil, fmt.Errorf("采样时限内未测完容器 %s: %w", r.c.ID, ctx.Err())
				}
				byOrb[r.name] = r.prev.bytes
			}
			return sumOrbDisk(byOrb), byOrb, nil
		default:
			return 0, nil, fmt.Errorf("容器 %s: %w", t.c.ID, err)
		}
	}
	return sumOrbDisk(byOrb), byOrb, nil
}

// containerdUpper 向 containerd 要容器可写层的目录：容器的可写层是以容器 id 为键的快照。只读元数据，不遍历也不挂载。
// ctr 随 containerd 一起安装；地址与命名空间由 dockerd 给出。
func (d *Docker) containerdUpper(ctx context.Context, id string) (string, error) {
	var info bytes.Buffer
	if err := d.exec(ctx, &info, io.Discard, nil, "info", "--format", "{{.Containerd.Address}} {{.Containerd.Namespaces.Containers}}"); err != nil {
		return "", err
	}
	at := strings.Fields(info.String())
	if len(at) != 2 {
		return "", fmt.Errorf("docker info 没有给出 containerd 的地址: %q", info.String())
	}
	ctr := d.ctrBin
	if ctr == "" {
		ctr = "ctr"
	}
	out, err := exec.CommandContext(ctx, ctr, "--address", at[0], "--namespace", at[1], "snapshots", "mounts", "/mnt", id).Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return "", fmt.Errorf("ctr snapshots mounts: %s", bytes.TrimSpace(ee.Stderr))
		}
		return "", fmt.Errorf("ctr snapshots mounts: %w", err)
	}
	// mount -t overlay overlay /mnt -o index=off,workdir=…/76/work,upperdir=…/76/fs,lowerdir=…
	for opt := range strings.FieldsFuncSeq(string(out), func(r rune) bool { return r == ',' || r == ' ' || r == '\n' }) {
		if dir, ok := strings.CutPrefix(opt, "upperdir="); ok {
			return dir, nil
		}
	}
	return "", errors.New("containerd 的快照没有可写层目录")
}

func sumOrbDisk(byOrb map[string]int64) int64 {
	var total int64
	for _, n := range byOrb {
		total += n
	}
	return total
}

func (d *Docker) storeOrbDisk(id string, e orbDiskEntry) {
	d.orbDiskMu.Lock()
	defer d.orbDiskMu.Unlock()
	if d.orbDiskCache == nil {
		d.orbDiskCache = map[string]orbDiskEntry{}
	}
	d.orbDiskCache[id] = e
}

func (d *Docker) orbDiskNow() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

// fresh 判断同一 key 下的上次测量能否直接复用：停机容器的可写层不再变化；运行中容器按耗时限频。
func (e orbDiskEntry) fresh(status string, now time.Time) bool {
	if !e.measured {
		return false
	}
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
func containerDiskBytes(ctx context.Context, upper, sysboxRoot string, c dockerOrbContainer) (int64, bool, error) {
	n, truncated, err := physicalTreeBytes(ctx, upper)
	if err != nil || !isSysboxRuntime(c.HostConfig.Runtime) {
		return n, truncated, err
	}
	kinds, err := os.ReadDir(sysboxRoot)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return n, truncated, nil
		}
		return 0, false, err
	}
	for _, k := range kinds {
		// shiftfs/ 下是挂载标记点而不是数据，进去会重复统计容器 rootfs。
		if !k.IsDir() || k.Name() == "shiftfs" {
			continue
		}
		m, tr, err := physicalTreeBytes(ctx, filepath.Join(sysboxRoot, k.Name(), c.ID))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, false, err
		}
		n += m
		truncated = truncated || tr
	}
	return n, truncated, nil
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
