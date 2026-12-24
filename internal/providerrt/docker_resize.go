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

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
)

// resize 任务的错误文本以这些码开头，控制面据此区分「晚点再试」与「这台 orb 不能原地调整」。
const (
	// ResizeBusy：现在的占用放不进目标规格。
	ResizeBusy = "resize_busy"
	// ResizeUnsupported：目标或来源规格不能原地调整，要换 orb。
	ResizeUnsupported = "resize_unsupported"
	// ResizeNoCapacity：宿主机的核数或可用内存不够。
	ResizeNoCapacity = "resize_no_capacity"
)

// errTmpfsInUse 表示 /tmp 已用的空间超过要设的上限，内核拒绝缩小。
var errTmpfsInUse = errors.New("tmpfs usage exceeds the new size")

// dockerResizeState 是原地调整要看的容器状态。
type dockerResizeState struct {
	ID    string
	Name  string
	State struct {
		Status string
		Pid    int
	}
	HostConfig struct {
		Memory     int64
		MemorySwap int64
		NanoCpus   int64
		Runtime    string
		Tmpfs      map[string]string
	}
}

// name 是容器名，即 orb id（docker 给的带前导斜杠）。
func (s dockerResizeState) name() string { return strings.TrimPrefix(s.Name, "/") }

func (s dockerResizeState) live() bool { return s.State.Pid > 0 }

// resize 不重启容器，把 orb 改成类型 j.ResizeType 的 CPU 与内存，/tmp 的上限跟着改成内存的一半。
// 升配先确认宿主机给得了，再放大 /tmp、放宽内存；降配见 shrink。中途失败时还原已经改了的部分。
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
	more := int64(0) // 还要宿主机多给多少内存；停机的 orb 现在不占
	if !lower && st.live() {
		more = mem - st.HostConfig.Memory
	}
	if err := d.hostHasRoom(typ.CPUs, mem, more); err != nil {
		return err
	}
	switch {
	case !st.live():
		return update()
	case lower:
		return d.shrink(ctx, st, mem, tmp, update)
	}
	// 先放大 /tmp：它只是上限，多出来的随时能收回；反过来的话，/tmp 放大失败时要把内存再降回去，可能杀掉程序
	if tmp {
		if err := d.setTmpSize(st.State.Pid, mem/2); err != nil {
			return err
		}
	}
	if err := update(); err != nil {
		if tmp {
			if rerr := d.setTmpSize(st.State.Pid, st.HostConfig.Memory/2); rerr != nil {
				slog.Warn("扩容失败后还原 /tmp 上限失败", "orb", j.OrbID, "err", rerr)
			}
		}
		return err
	}
	return nil
}

// hostHasRoom 检查宿主机给得了目标规格。docker 只拦超过总核数的 CPU；内存上限不是预留，超过宿主机剩余的也照收，
// 等 orb 真用起来时，被内核杀掉的可能是别的 orb。
func (d *Docker) hostHasRoom(cpus float64, mem, more int64) error {
	h := d.hostMetrics()
	if cpus > float64(h.CPUCores) {
		return fmt.Errorf("%s: 宿主机只有 %d 核，不够 %g 核", ResizeNoCapacity, h.CPUCores, cpus)
	}
	if total := h.MemTotalMB; total > 0 && mem>>20 > total {
		return fmt.Errorf("%s: 宿主机总共只有 %d MiB 内存，不够 %d MiB", ResizeNoCapacity, total, mem>>20)
	}
	if avail := h.MemAvailableMB; more > 0 && avail != nil && more>>20 > *avail {
		return fmt.Errorf("%s: 宿主机现在只剩 %d MiB 可用内存，扩容要再加 %d MiB", ResizeNoCapacity, *avail, more>>20)
	}
	return nil
}

func (d *Docker) hostMetrics() *apigen.ProviderHostMetrics {
	if d.hookHostMetrics != nil {
		return d.hookHostMetrics()
	}
	return newHostMetricsSampler().Sample(time.Now(), "", nil)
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
