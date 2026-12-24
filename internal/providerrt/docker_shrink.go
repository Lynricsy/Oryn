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
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// 缩小运行中的 orb 的内存，不能让内核为此杀掉它的程序：memory.max 低于实际占用时，内核先回收，回收不动就开始杀进程。
//
// 所以在冻结状态下读占用、写上限：占用不会在两步之间变化。冻结期间 orbd 不回心跳（link 每 10 秒一次），也接不了请求，
// 因此只做读写内核文件的事，不在里面等 docker 命令或大量回收：平时几毫秒。
const (
	// shrinkFreezeWait 是等容器里全部进程停住的上限：有进程卡在等磁盘时停不住，超时就放弃。
	shrinkFreezeWait = time.Second
	// shrinkFrozenReclaim 是冻结期间回收文件缓存的上限：缓存大多在冻结之前已经回收，这里只补这期间新涨的。
	shrinkFrozenReclaim = 500 * time.Millisecond
	// shrinkReclaim 是冻结之前回收文件缓存的上限。
	shrinkReclaim = 15 * time.Second
	// shrinkWatch 是缩小运行中的 orb 之前观察占用的时长，shrinkGuard 是缩小并解冻之后继续盯着的时长。
	shrinkWatch, shrinkGuard = 3 * time.Second, 5 * time.Second
	// shrinkHorizon 是按观察到的涨速往后推算的时长。
	shrinkHorizon      = time.Minute
	shrinkReclaimChunk = 256 << 20
)

// shrinkRoom 是缩小之后要给 orb 自己留的内存。线上 98 个 omp 进程的历史峰值比平时平均高 0.4 GiB，最多高 2.1 GiB
// （2026-12-24）：线程恢复工作时会涨这么多，不留就会在恢复之后马上碰到上限。小规格按比例留。
func shrinkRoom(mem int64) int64 { return min(mem/8, 2<<30) }

func resizeBusy(format string, a ...any) error {
	return fmt.Errorf(ResizeBusy+": "+format, a...)
}

// shrink 把运行中或已冻结的容器的内存上限降到 mem，/tmp 的上限降到 mem 的一半，再由 persist 记进 docker。放不下时什么都不变；
// 中途失败时还原。没冻结的容器结束后仍在运行，已冻结的仍冻结。
func (d *Docker) shrink(ctx context.Context, st dockerResizeState, mem int64, tmp bool, persist func() error) error {
	cg, err := d.containerCgroup(st)
	if err != nil {
		return err
	}
	if err := d.settle(st, cg); err != nil { // 上次中途退出留下的
		return err
	}
	running := st.State.Status == "running"
	if running {
		if err := cg.steady(ctx, mem, d.shrinkTime(shrinkWatch)); err != nil {
			return err
		}
		cg.reclaim(ctx, mem, shrinkReclaim)
	}
	if err := d.lowerLimits(ctx, st, cg, mem, tmp, running); err != nil {
		return errors.Join(err, d.settle(st, cg))
	}
	if running {
		err := cg.steady(ctx, mem, d.shrinkTime(shrinkGuard))
		if err == nil {
			err = cg.write("memory.high", "max")
		}
		if err != nil {
			return errors.Join(err, d.settle(st, cg))
		}
	}
	// 内核已经按新上限执行，docker 这一步不再有竞态，慢一点也没关系
	if err := persist(); err != nil {
		if serr := d.settle(st, cg); serr != nil {
			err = errors.Join(err, serr)
		}
		return err
	}
	return nil
}

func (d *Docker) lowerLimits(ctx context.Context, st dockerResizeState, cg containerCgroup, mem int64, tmp, freeze bool) (err error) {
	if freeze {
		began := time.Now()
		defer func() {
			if terr := cg.thaw(); terr != nil {
				err = errors.Join(err, terr)
			}
			slog.Info("缩小 orb 的内存时短暂冻结", "orb", st.name(), "took", time.Since(began), "err", err)
		}()
		if err := cg.freeze(ctx, shrinkFreezeWait); err != nil {
			return err
		}
	}
	used, err := cg.used()
	if err != nil {
		return err
	}
	if err := fits(used, mem); err != nil {
		return err
	}
	if !cg.reclaim(ctx, mem, shrinkFrozenReclaim) {
		return resizeBusy("文件缓存还没来得及写回磁盘，稍后再试")
	}
	if tmp {
		if err := d.setTmpSize(st.State.Pid, mem/2); errors.Is(err, errTmpfsInUse) {
			return resizeBusy("/tmp 已用的空间超过 %d MiB", mem/2>>20)
		} else if err != nil {
			return err
		}
	}
	if freeze { // 见 steady
		err = cg.write("memory.high", strconv.FormatInt(mem-shrinkRoom(mem), 10))
	}
	if err == nil {
		err = cg.write("memory.max", strconv.FormatInt(mem, 10))
	}
	if err != nil && tmp && st.HostConfig.Memory > 0 {
		err = errors.Join(err, d.setTmpSize(st.State.Pid, st.HostConfig.Memory/2))
	}
	return err
}

// settle 让容器实际的状态与 docker 记着的一致：docker 认为在运行却冻着的解冻，内存上限比记着的低的改回去（/tmp 一起）。
// 两种情况都只会是 shrink 没走完：写库失败，或 provider 在中途被杀。
func (d *Docker) settle(st dockerResizeState, cg containerCgroup) error {
	var errs []error
	frozen := st.State.Status == "running" && cg.read("cgroup.freeze") == "1"
	want := st.HostConfig.Memory
	cur, err := strconv.ParseInt(cg.read("memory.max"), 10, 64)
	low := err == nil && want > 0 && cur+int64(os.Getpagesize()) <= want // 内核按页取整
	if !frozen && !low {
		return nil
	}
	if want > 0 && d.managesTmp(st) {
		if err := d.setTmpSize(st.State.Pid, want/2); err != nil {
			errs = append(errs, fmt.Errorf("还原 /tmp 上限: %w", err))
		}
	}
	if low {
		errs = append(errs, cg.write("memory.max", strconv.FormatInt(want, 10)))
	}
	errs = append(errs, cg.write("memory.high", "max"))
	if frozen {
		errs = append(errs, cg.thaw())
	}
	slog.Warn("还原没有完成的内存调整", "orb", st.name(), "frozen", frozen, "low", low)
	return errors.Join(errs...)
}

// settleAll 在 provider 启动时对全部运行中的 orb 执行 settle。
func (d *Docker) settleAll(ctx context.Context) {
	var names, buf bytes.Buffer
	if err := d.exec(ctx, &names, io.Discard, nil, "ps", "--filter", "name=^orb-", "--format", "{{.Names}}"); err != nil {
		slog.Warn("检查没有完成的内存调整：列出容器失败", "err", err)
		return
	}
	ids := strings.Fields(names.String())
	if len(ids) == 0 {
		return
	}
	// 期间删掉的容器会让 inspect 报错，其余的照样输出
	_ = d.exec(ctx, &buf, io.Discard, nil, append([]string{"container", "inspect", "--format", "{{json .}}"}, ids...)...)
	for line := range strings.Lines(buf.String()) {
		var st dockerResizeState
		if json.Unmarshal([]byte(line), &st) != nil || !st.live() {
			continue
		}
		func() {
			defer d.lockOrb(st.name())()
			// 列出之后可能已被别的任务改过
			st, err := d.resizeState(ctx, st.name(), io.Discard)
			if err != nil || !st.live() {
				return
			}
			cg, err := d.containerCgroup(st)
			if err == nil {
				err = d.settle(st, cg)
			}
			if err != nil {
				slog.Warn("还原没有完成的内存调整失败", "orb", st.name(), "err", err)
			}
		}()
	}
}

func fits(used, mem int64) error {
	if limit := mem - shrinkRoom(mem); used > limit {
		return resizeBusy("程序和内存盘占着 %d MiB 内存，缩到 %d MiB 要先降到 %d MiB 以下", used>>20, mem>>20, limit>>20)
	}
	return nil
}

func (d *Docker) shrinkTime(t time.Duration) time.Duration {
	if d.hookShrinkTime > 0 {
		return d.hookShrinkTime
	}
	return t
}

// containerCgroup 是容器自己的 cgroup v2 目录。
type containerCgroup string

// containerCgroup 找到容器的 cgroup 目录。容器的主进程可能在它的子 cgroup 里（sysbox、内层 systemd），取路径里带容器 id 的那一层。
func (d *Docker) containerCgroup(st dockerResizeState) (containerCgroup, error) {
	b, err := os.ReadFile(filepath.Join(d.procRoot(), strconv.Itoa(st.State.Pid), "cgroup"))
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(string(b)) {
		p, ok := strings.CutPrefix(strings.TrimSpace(line), "0::")
		if !ok || st.ID == "" {
			continue
		}
		parts := strings.Split(p, "/")
		for i, s := range parts {
			if strings.Contains(s, st.ID) {
				return containerCgroup(filepath.Join(d.cgroupRoot(), filepath.Join(parts[:i+1]...))), nil
			}
		}
	}
	return "", fmt.Errorf("docker: 找不到容器 %s 的 cgroup v2 目录", st.ID)
}

// read 读一个单值文件；读不到时为空。
func (c containerCgroup) read(name string) string {
	b, _ := os.ReadFile(filepath.Join(string(c), name))
	return strings.TrimSpace(string(b))
}

func (c containerCgroup) write(name, v string) error {
	f, err := os.OpenFile(filepath.Join(string(c), name), os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return err
	}
	_, err = f.WriteString(v)
	return errors.Join(err, f.Close())
}

// stat 解析 memory.stat、cgroup.events 这类「名字 数值」逐行的文件；读不到时为空。
func (c containerCgroup) stat(name string) map[string]int64 {
	out := map[string]int64{}
	for line := range strings.Lines(c.read(name)) {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), " "); ok {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil {
				out[k] = n
			}
		}
	}
	return out
}

// used 是不可回收的占用：进程内存、/tmp 与 /dev/shm 里的文件、内核结构，以及已换出的部分（用到时还要换回来）。
// 不含文件缓存：它能随时丢掉。
func (c containerCgroup) used() (int64, error) {
	stat := c.stat("memory.stat")
	if len(stat) == 0 {
		return 0, fmt.Errorf("docker: 读不到 %s 的内存占用", string(c))
	}
	used := stat["anon"] + stat["shmem"] + stat["unevictable"] + stat["slab_unreclaimable"] + stat["kernel_stack"] + stat["pagetables"]
	swap, _ := strconv.ParseInt(c.read("memory.swap.current"), 10, 64)
	return used + swap, nil
}

// steady 观察一段时间，确认占用一直放得进 mem，并且按这段时间的涨速不会很快超过它。冻结只能保证缩小的那一刻不出事，
// 之后程序照样往上涨的话，仍会因为新上限被杀。
//
// 缩小前后各看一次。缩小之后这一次，memory.high 压在留出的余量之下：超过它时内核只让分配内存的进程等着，不杀进程，
// 调用方有时间把上限放回去。
func (c containerCgroup) steady(ctx context.Context, mem int64, watch time.Duration) error {
	first, err := c.used()
	if err != nil {
		return err
	}
	began, last := time.Now(), first
	tick := time.NewTicker(min(watch/10, 20*time.Millisecond))
	defer tick.Stop()
	for time.Since(began) < watch {
		if err := fits(last, mem); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
		if last, err = c.used(); err != nil {
			return err
		}
		first = min(first, last)
	}
	if err := fits(last, mem); err != nil {
		return err
	}
	ahead := last + int64(float64(last-first)*float64(shrinkHorizon)/float64(time.Since(began)))
	if fits(ahead, mem) != nil {
		return resizeBusy("内存占用还在快速上涨（现在 %d MiB），等它稳定下来再试", last>>20)
	}
	return nil
}

// reclaim 回收文件缓存，直到全部占用不超过 target 或用完 budget，返回是否达到。先回收、后降上限：直接降上限时，
// 内核回收不动就会杀进程，写 memory.reclaim 不会。
func (c containerCgroup) reclaim(ctx context.Context, target int64, budget time.Duration) bool {
	for end := time.Now().Add(budget); ; {
		cur, err := strconv.ParseInt(c.read("memory.current"), 10, 64)
		if err != nil {
			return false
		}
		if cur <= target {
			return true
		}
		if ctx.Err() != nil || time.Now().After(end) {
			return false
		}
		n := strconv.FormatInt(min(cur-target, shrinkReclaimChunk), 10)
		err = c.write("memory.reclaim", n+" swappiness=0") // 只丢缓存，不把程序换出去
		if errors.Is(err, syscall.EINVAL) {
			err = c.write("memory.reclaim", n) // 旧内核不认 swappiness
		}
		if errors.Is(err, fs.ErrNotExist) {
			return false
		}
		if err != nil { // EAGAIN：这一轮没回收够，多半在等脏页写回
			time.Sleep(10 * time.Millisecond)
		}
	}
}

// freeze 冻结容器里的全部进程并等它们停住；停不住时返回错误，由调用方解冻。
func (c containerCgroup) freeze(ctx context.Context, wait time.Duration) error {
	if err := c.write("cgroup.freeze", "1"); err != nil {
		return err
	}
	for end := time.Now().Add(wait); c.stat("cgroup.events")["frozen"] != 1; time.Sleep(time.Millisecond) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Now().After(end) {
			return resizeBusy("有进程卡在等磁盘，暂时停不下来，稍后再试")
		}
	}
	return nil
}

// thaw 解冻。容器已经没了不算失败。
func (c containerCgroup) thaw() error {
	err := c.write("cgroup.freeze", "0")
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENODEV) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("解冻: %w", err)
	}
	return nil
}
