package providerrt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/config"
)

// resize 任务的错误文本以这些码开头，控制面据此区分「晚点再试」与「这台 orb 不能原地调整」。
const (
	// ResizeBusy：现在的占用放不进目标规格。
	ResizeBusy = "resize_busy"
	// ResizeUnsupported：目标或来源规格不能原地调整，要换 orb。
	ResizeUnsupported = "resize_unsupported"
)

// resizeMemPercent 是降内存时，不可回收的内存最多占新上限的百分比：检查之后占用还会涨，低于实际占用的上限会让内核杀进程，
// 容器的主进程被杀时整个容器退出。
const resizeMemPercent = 70

// errTmpfsInUse 表示 /tmp 已用的空间超过要设的上限，内核拒绝缩小。
var errTmpfsInUse = errors.New("tmpfs usage exceeds the new size")

// dockerResizeState 是原地调整要看的容器状态。
type dockerResizeState struct {
	ID    string
	State struct {
		Status string
		Pid    int
	}
	HostConfig struct {
		Memory  int64
		Runtime string
		Tmpfs   map[string]string
	}
}

func (s dockerResizeState) live() bool { return s.State.Pid > 0 }

// resize 不重启容器，把 orb 改成类型 j.ResizeType 的 CPU 与内存，/tmp 的上限跟着改成内存的一半。
// 升配先放宽内存再放大 /tmp；降配反过来，并先确认占用放得下。
func (d *Docker) resize(ctx context.Context, j Job, out io.Writer) error {
	typ, ok := d.Cfg.Types[j.ResizeType]
	if !ok {
		return fmt.Errorf("%s: 没有类型 %q", ResizeUnsupported, j.ResizeType)
	}
	mem, err := typ.MemoryBytes()
	if err != nil {
		return fmt.Errorf("docker: 类型的 memory 无效: %w", err)
	}
	if mem == 0 || typ.CPUs <= 0 {
		// docker update 把 0 当作「不改」，去不掉已有的上限
		return fmt.Errorf("%s: 类型 %q 不限资源，不能原地调整", ResizeUnsupported, j.ResizeType)
	}
	st, err := d.resizeState(ctx, j.OrbID, out)
	if err != nil {
		return err
	}
	if typ.NestedDocker != isSysboxRuntime(st.HostConfig.Runtime) || typ.Runtime != "" && typ.Runtime != st.HostConfig.Runtime {
		return fmt.Errorf("%s: 类型 %q 的容器运行时不同", ResizeUnsupported, j.ResizeType)
	}
	update := func() error {
		// 总是连 swap 一起给（同 create 的缺省：内存的两倍），否则新内存超过原来的 memory-swap 时 docker 会拒绝
		return d.run(ctx, out, nil, "update", "--cpus", strconv.FormatFloat(typ.CPUs, 'f', -1, 64),
			"--memory", strconv.FormatInt(mem, 10), "--memory-swap", strconv.FormatInt(2*mem, 10), j.OrbID)
	}
	lower := st.HostConfig.Memory == 0 || mem < st.HostConfig.Memory
	tmp := st.live() && d.managesTmp(st)
	if !lower {
		if err := update(); err != nil {
			return err
		}
		if tmp {
			return d.setTmpSize(st.State.Pid, mem/2)
		}
		return nil
	}
	if tmp {
		if err := d.setTmpSize(st.State.Pid, mem/2); errors.Is(err, errTmpfsInUse) {
			return fmt.Errorf("%s: /tmp 已用的空间超过 %d MiB", ResizeBusy, mem/2>>20)
		} else if err != nil {
			return err
		}
	}
	err = nil
	if st.live() {
		err = d.memoryFits(st, mem)
	}
	if err == nil {
		err = update()
	}
	if err != nil && tmp && st.HostConfig.Memory > 0 {
		if rerr := d.setTmpSize(st.State.Pid, st.HostConfig.Memory/2); rerr != nil {
			err = errors.Join(err, fmt.Errorf("恢复 /tmp 上限: %w", rerr))
		}
	}
	return err
}

func (d *Docker) resizeState(ctx context.Context, orbID string, out io.Writer) (dockerResizeState, error) {
	var buf bytes.Buffer
	if err := d.exec(ctx, &buf, out, nil, "container", "inspect", "--format", "{{json .}}", orbID); err != nil {
		return dockerResizeState{}, err
	}
	var st dockerResizeState
	if err := json.Unmarshal(buf.Bytes(), &st); err != nil {
		return dockerResizeState{}, fmt.Errorf("docker: 解析容器状态: %w", err)
	}
	return st, nil
}

// managesTmp 报告 /tmp 的上限是否由驱动决定：升级前建的 orb 的 /tmp 不是内存盘，extra_run_args 也可能另设了大小。
func (d *Docker) managesTmp(st dockerResizeState) bool {
	return st.HostConfig.Tmpfs["/tmp"] != "" && !slices.ContainsFunc(d.Cfg.ExtraRunArgs, func(a string) bool {
		return strings.HasPrefix(strings.TrimPrefix(a, "--tmpfs="), "/tmp:")
	})
}

// memoryFits 检查容器不可回收的内存（进程内存、/tmp 与 /dev/shm 里的文件、内核结构）和已换出的部分放得进 mem。
func (d *Docker) memoryFits(st dockerResizeState, mem int64) error {
	dir, err := containerCgroup(d.procRoot(), d.cgroupRoot(), st.State.Pid, st.ID)
	if err != nil {
		return err
	}
	stat := cgroupStat(filepath.Join(dir, "memory.stat"))
	if len(stat) == 0 {
		return fmt.Errorf("docker: 读不到 %s 的内存占用", dir)
	}
	used := stat["anon"] + stat["shmem"] + stat["unevictable"] + stat["slab_unreclaimable"] + stat["kernel_stack"] + stat["pagetables"]
	if b, err := os.ReadFile(filepath.Join(dir, "memory.swap.current")); err == nil {
		n, _ := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
		used += n
	}
	if limit := mem / 100 * resizeMemPercent; used > limit {
		return fmt.Errorf("%s: 不可回收的内存有 %d MiB，超过 %d MiB", ResizeBusy, used>>20, limit>>20)
	}
	return nil
}

// containerCgroup 返回容器自己的 cgroup 目录。容器的主进程可能在它的子 cgroup 里（sysbox、内层 systemd），取路径里带容器 id 的那一层。
func containerCgroup(procRoot, cgroupRoot string, pid int, id string) (string, error) {
	b, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "cgroup"))
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(string(b)) {
		p, ok := strings.CutPrefix(strings.TrimSpace(line), "0::")
		if !ok || id == "" {
			continue
		}
		parts := strings.Split(p, "/")
		for i, s := range parts {
			if strings.Contains(s, id) {
				return filepath.Join(cgroupRoot, filepath.Join(parts[:i+1]...)), nil
			}
		}
	}
	return "", fmt.Errorf("docker: 找不到容器 %s 的 cgroup v2 目录", id)
}

// cgroupStat 解析 memory.stat 这类「名字 数值」逐行的文件；读不到时为空。
func cgroupStat(p string) map[string]int64 {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	out := map[string]int64{}
	for line := range strings.Lines(string(b)) {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), " "); ok {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil {
				out[k] = n
			}
		}
	}
	return out
}

// restoreTmpSize 在容器重新启动之后把 /tmp 的上限改回内存的一半：docker 每次启动都按创建时的大小挂，而 orb 可能原地调整过。
// 失败只记日志：/tmp 仍可用，只是大小不对。
func (d *Docker) restoreTmpSize(ctx context.Context, orbID string, out io.Writer) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	st, err := d.resizeState(ctx, orbID, out)
	if err != nil {
		slog.Warn("读取容器状态失败，/tmp 沿用创建时的上限", "orb", orbID, "err", err)
		return
	}
	if !st.live() || st.HostConfig.Memory == 0 || !d.managesTmp(st) ||
		"/tmp:"+st.HostConfig.Tmpfs["/tmp"] == orbTmpfs(st.HostConfig.Memory) {
		return
	}
	if err := d.setTmpSize(st.State.Pid, st.HostConfig.Memory/2); err != nil {
		slog.Warn("恢复 /tmp 上限失败", "orb", orbID, "err", err)
	}
}

// setTmpSize 改容器 /tmp 的上限；hookTmpSize 供测试替换。
func (d *Docker) setTmpSize(pid int, size int64) error {
	if d.hookTmpSize != nil {
		return d.hookTmpSize(pid, size)
	}
	return setTmpfsSize(filepath.Join(d.procRoot(), strconv.Itoa(pid), "root", "tmp"), size)
}

func (d *Docker) procRoot() string {
	if d.hookProcRoot != "" {
		return d.hookProcRoot
	}
	return "/proc"
}

func (d *Docker) cgroupRoot() string {
	if d.hookCgroupRoot != "" {
		return d.hookCgroupRoot
	}
	return "/sys/fs/cgroup"
}

// canResize 报告本机能否原地调整：要读容器的 cgroup、改它的 /tmp，都需要 root。
func canResize(types map[string]config.DockerType) bool {
	return tmpfsResizable && os.Geteuid() == 0 && len(types) > 1
}
