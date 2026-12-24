package providerrt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
)

const gib = int64(1) << 30

type resizeRig struct {
	fd   *fakeDockerEnv
	d    *Docker
	tmp  []int64 // 依次设过的 /tmp 上限
	fail map[int64]error
	cg   string
}

// newResizeRig 造一台 4g 的 orb：/tmp 是驱动挂的 2g 内存盘，主进程在容器 cgroup 的子目录里（同 sysbox）。
func newResizeRig(t *testing.T, stat string, edit func(st map[string]any)) *resizeRig {
	r := &resizeRig{fd: newFakeDocker(t), fail: map[int64]error{}}
	r.fd.set(t, "running", false)
	r.d = NewDocker(config.Docker{Image: "oryn-orb:dev", DefaultType: "small", Types: map[string]config.DockerType{
		"tiny":  {CPUs: 1, Memory: "2g"},
		"small": {CPUs: 2, Memory: "4g"},
		"large": {CPUs: 4.5, Memory: "8g"},
		"free":  {Memory: "0"},
		"dind":  {CPUs: 4, Memory: "8g", Runtime: config.SysboxRuntime, NestedDocker: true},
	}})
	root := t.TempDir()
	r.d.hookProcRoot, r.d.hookCgroupRoot = filepath.Join(root, "proc"), filepath.Join(root, "cg")
	r.cg = filepath.Join(root, "cg", "system.slice", "docker-cid1.scope")
	require.NoError(t, os.MkdirAll(r.cg, 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "proc", "42"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "proc", "42", "cgroup"), []byte("0::/system.slice/docker-cid1.scope/init.scope\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(r.cg, "memory.stat"), []byte(stat), 0o644))
	for name, v := range map[string]string{
		"memory.max": fmt.Sprint(4 * gib), "memory.current": fmt.Sprint(gib),
		"memory.high": "max", "cgroup.freeze": "0", "cgroup.events": "populated 1\nfrozen 1\n",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(r.cg, name), []byte(v), 0o644))
	}
	r.d.hookShrinkTime = 60 * time.Millisecond
	r.d.hookTmpSize = func(pid int, size int64) error {
		assert.Equal(t, 42, pid)
		r.tmp = append(r.tmp, size)
		return r.fail[size]
	}
	r.d.hookHostMetrics = func() *apigen.ProviderHostMetrics {
		return &apigen.ProviderHostMetrics{CPUCores: 8, MemTotalMB: 16 << 10, MemAvailableMB: new(int64(4 << 10))}
	}
	st := map[string]any{
		"ID":         "cid1",
		"Name":       "/orb-x",
		"State":      map[string]any{"Status": "running", "Pid": 42},
		"HostConfig": map[string]any{"Memory": 4 * gib, "Runtime": "runc", "Tmpfs": map[string]string{"/tmp": strings.TrimPrefix(orbTmpfs(4*gib), "/tmp:")}},
	}
	if edit != nil {
		edit(st)
	}
	b, err := json.Marshal(st)
	require.NoError(t, err)
	r.fd.write(t, "inspect.json", string(b))
	return r
}

func (r *resizeRig) run(t *testing.T, typ string) (updates []string, err error) {
	t.Helper()
	err = execErr(r.d, context.Background(), Job{Op: "resize", OrbID: "orb-x", ResizeType: typ}, newTailBuffer(1<<16))
	if _, serr := os.Stat(filepath.Join(r.fd.dir, "log")); os.IsNotExist(serr) {
		return nil, err // 没调用过 docker
	}
	for _, l := range r.fd.log(t) {
		if strings.HasPrefix(l, "update ") {
			updates = append(updates, l)
		}
	}
	return updates, err
}

func memStat(anon, shmem, file int64) string {
	return fmt.Sprintf("anon %d\nfile %d\nshmem %d\n", anon, file+shmem, shmem)
}

// limits 是内核里的状态：内存上限（GiB）与有没有冻着。
func (r *resizeRig) limits(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(r.cg, "memory.max"))
	require.NoError(t, err)
	n, err := strconv.ParseInt(string(b), 10, 64)
	require.NoError(t, err)
	f, err := os.ReadFile(filepath.Join(r.cg, "cgroup.freeze"))
	require.NoError(t, err)
	h, err := os.ReadFile(filepath.Join(r.cg, "memory.high"))
	require.NoError(t, err)
	assert.Equal(t, "max", string(h), "memory.high 只在盯着的几秒里用")
	return fmt.Sprintf("%dg frozen=%s", n/gib, f)
}

func (r *resizeRig) get(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(r.cg, name))
	require.NoError(t, err)
	return string(b)
}

func (r *resizeRig) put(t *testing.T, name, v string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(r.cg, name), []byte(v), 0o644))
}

func TestDockerResize(t *testing.T) {
	const up = "update --cpus 4.5 --memory 8589934592 --memory-swap 17179869184 orb-x"
	const down = "update --cpus 1 --memory 2147483648 --memory-swap 4294967296 orb-x"
	small := memStat(gib/2, gib/4, 0)

	t.Run("升配：先放大 /tmp 再放宽内存", func(t *testing.T) {
		r := newResizeRig(t, small, nil)
		got, err := r.run(t, "large")
		require.NoError(t, err)
		assert.Equal(t, []string{up}, got)
		assert.Equal(t, []int64{4 * gib}, r.tmp)
	})
	t.Run("升配：docker update 失败时还原 /tmp", func(t *testing.T) {
		r := newResizeRig(t, small, nil)
		r.fd.write(t, "fail.update", "")
		_, err := r.run(t, "large")
		require.ErrorContains(t, err, "injected")
		assert.Equal(t, []int64{4 * gib, 2 * gib}, r.tmp)
	})
	t.Run("升配：/tmp 放大失败时不动 CPU 与内存", func(t *testing.T) {
		r := newResizeRig(t, small, nil)
		r.fail[4*gib] = errors.New("remount failed")
		got, err := r.run(t, "large")
		require.ErrorContains(t, err, "remount failed")
		assert.Empty(t, got)
	})
	for name, tc := range map[string]struct {
		cores        int
		total, avail int64 // MiB
		stopped      bool
		want         string
	}{
		"核数不够":       {4, 16 << 10, 8 << 10, false, "宿主机只有 4 核，不够 4.5 核"},
		"总内存不够":      {8, 6 << 10, 5 << 10, false, "宿主机总共只有 6144 MiB 内存，不够 8192 MiB"},
		"剩余内存不够":     {8, 16 << 10, 4<<10 - 1, false, "宿主机现在只剩 4095 MiB 可用内存，扩容要再加 4096 MiB"},
		"停机的不看现在剩多少": {8, 16 << 10, 1 << 10, true, ""},
	} {
		t.Run("升配："+name, func(t *testing.T) {
			r := newResizeRig(t, small, func(st map[string]any) {
				if tc.stopped {
					st["State"] = map[string]any{"Status": "exited", "Pid": 0}
				}
			})
			r.d.hookHostMetrics = func() *apigen.ProviderHostMetrics {
				return &apigen.ProviderHostMetrics{CPUCores: tc.cores, MemTotalMB: tc.total, MemAvailableMB: &tc.avail}
			}
			got, err := r.run(t, "large")
			if tc.want == "" {
				require.NoError(t, err)
				assert.Equal(t, []string{up}, got)
				return
			}
			assert.ErrorContains(t, err, ResizeNoCapacity+": "+tc.want)
			assert.Empty(t, got, "什么都没改")
			assert.Empty(t, r.tmp)
		})
	}
	t.Run("内存变小但核数不够：同样先拒绝", func(t *testing.T) {
		r := newResizeRig(t, small, nil)
		r.d.Cfg.Types["tiny"] = config.DockerType{CPUs: 9, Memory: "2g"}
		got, err := r.run(t, "tiny")
		assert.ErrorContains(t, err, ResizeNoCapacity+": 宿主机只有 8 核，不够 9 核")
		assert.Empty(t, got)
		assert.Empty(t, r.tmp)
	})
	t.Run("降配：占用放得下", func(t *testing.T) {
		// 页缓存能回收，占满也不挡降配
		r := newResizeRig(t, memStat(gib/2, gib/4, 3*gib), nil)
		got, err := r.run(t, "tiny")
		require.NoError(t, err)
		assert.Equal(t, []string{down}, got)
		assert.Equal(t, []int64{gib}, r.tmp)
		assert.Equal(t, "2g frozen=0", r.limits(t))
	})
	const before = "4g frozen=0"
	for name, tc := range map[string]struct {
		set  func(r *resizeRig)
		want string
		tmp  []int64
	}{
		"进程内存放不下":    {set: func(r *resizeRig) { r.put(t, "memory.stat", memStat(gib*9/5, 0, 0)) }, want: "缩到 2048 MiB 要先降到 1792 MiB 以下"},
		"已换出的内存也算占用": {set: func(r *resizeRig) { r.put(t, "memory.swap.current", fmt.Sprintln(5*gib/4)) }, want: "占着 2048 MiB"},
		"/tmp 放不下":   {set: func(r *resizeRig) { r.fail[gib] = errTmpfsInUse }, want: "/tmp 已用的空间超过 1024 MiB", tmp: []int64{gib}},
		"缓存回收不下来":    {set: func(r *resizeRig) { r.put(t, "memory.current", fmt.Sprint(3*gib)) }, want: "文件缓存还没来得及写回磁盘"},
		"有进程停不住":     {set: func(r *resizeRig) { r.put(t, "cgroup.events", "populated 1\nfrozen 0\n") }, want: "有进程卡在等磁盘"},
	} {
		t.Run("降配："+name, func(t *testing.T) {
			r := newResizeRig(t, small, nil)
			tc.set(r)
			got, err := r.run(t, "tiny")
			assert.ErrorContains(t, err, ResizeBusy+": ")
			assert.ErrorContains(t, err, tc.want)
			assert.Empty(t, got)
			if tc.tmp != nil {
				// 内核拒绝缩小 /tmp 时它没有变；解冻之后也没有别的改动
				assert.Contains(t, r.tmp, gib)
			}
			assert.Equal(t, before, r.limits(t), "上限没变，也没留在冻结状态")
		})
	}
	t.Run("降配：占用还在快速上涨", func(t *testing.T) {
		r := newResizeRig(t, small, nil)
		stop := make(chan struct{})
		var wg sync.WaitGroup
		wg.Go(func() {
			for n := gib / 2; ; n += 8 << 20 {
				select {
				case <-stop:
					return
				case <-time.After(2 * time.Millisecond):
					tmp := filepath.Join(r.cg, "stat.tmp")
					_ = os.WriteFile(tmp, []byte(memStat(n, 0, 0)), 0o644)
					_ = os.Rename(tmp, filepath.Join(r.cg, "memory.stat"))
				}
			}
		})
		got, err := r.run(t, "tiny")
		close(stop)
		wg.Wait()
		assert.ErrorContains(t, err, "还在快速上涨")
		assert.Empty(t, got)
		assert.Empty(t, r.tmp)
		assert.Equal(t, before, r.limits(t))
	})
	t.Run("降配：读不到占用时不动手", func(t *testing.T) {
		r := newResizeRig(t, "", nil)
		got, err := r.run(t, "tiny")
		require.Error(t, err)
		assert.Empty(t, got)
		assert.Empty(t, r.tmp)
		assert.Equal(t, before, r.limits(t))
	})
	t.Run("降配：已冻结的不看涨速，结束后仍由 docker 冻着", func(t *testing.T) {
		r := newResizeRig(t, small, func(st map[string]any) { st["State"] = map[string]any{"Status": "paused", "Pid": 42} })
		r.put(t, "cgroup.freeze", "1")
		got, err := r.run(t, "tiny")
		require.NoError(t, err)
		assert.Equal(t, []string{down}, got)
		assert.Equal(t, "2g frozen=1", r.limits(t))
	})
	t.Run("provider 中途被杀：先放回上限，生效之后才解冻", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root 写得了只读文件，造不出写失败")
		}
		// docker update 被取消时，它的记录是原来的，内核里的 CPU 与 swap 已经改小
		r := newResizeRig(t, small, func(st map[string]any) {
			h := st["HostConfig"].(map[string]any)
			h["NanoCpus"], h["MemorySwap"] = 2_000_000_000, 8*gib
		})
		r.d.hookShrinkTime = 10 * time.Second
		r.fd.write(t, "ps", "orb-x\n")
		for name, v := range map[string]string{
			"cgroup.freeze": "1", "memory.max": fmt.Sprint(2 * gib), "memory.high": fmt.Sprint(gib),
			"cpu.max": "100000 100000", "memory.swap.max": fmt.Sprint(2 * gib),
		} {
			r.put(t, name, v)
		}
		limit := filepath.Join(r.cg, "memory.max")
		require.NoError(t, os.Chmod(limit, 0o444))
		done := make(chan struct{})
		go func() { defer close(done); r.d.settleAll(context.Background()) }()
		assert.Never(t, func() bool {
			b, _ := os.ReadFile(filepath.Join(r.cg, "cgroup.freeze"))
			return string(b) != "1"
		}, 300*time.Millisecond, 5*time.Millisecond, "上限还没放回去就解冻了")
		require.NoError(t, os.Chmod(limit, 0o644))
		<-done
		assert.Equal(t, before, r.limits(t))
		assert.Equal(t, []int64{2 * gib}, r.tmp)
		assert.Equal(t, "200000 100000", r.get(t, "cpu.max"))
		assert.Equal(t, fmt.Sprint(4*gib), r.get(t, "memory.swap.max"))
	})
	t.Run("上限一直放不回去：不一直冻着，留着 memory.high 并报告", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root 写得了只读文件，造不出写失败")
		}
		r := newResizeRig(t, small, nil)
		r.put(t, "cgroup.freeze", "1")
		r.put(t, "memory.max", fmt.Sprint(2*gib))
		require.NoError(t, os.Chmod(filepath.Join(r.cg, "memory.max"), 0o444))
		_, err := r.run(t, "tiny")
		require.ErrorContains(t, err, "内存上限没能恢复到 4096 MiB，现在仍是 2048 MiB")
		assert.False(t, strings.HasPrefix(err.Error(), "resize_"), "要让控制面重试")
		assert.Equal(t, "0", r.get(t, "cgroup.freeze"))
		assert.Equal(t, fmt.Sprint(2*gib-gib/4), r.get(t, "memory.high"))
	})
	t.Run("provider 中途被杀：本来就由 docker 冻着的只放回上限", func(t *testing.T) {
		r := newResizeRig(t, small, func(st map[string]any) { st["State"] = map[string]any{"Status": "paused", "Pid": 42} })
		r.put(t, "cgroup.freeze", "1")
		r.put(t, "memory.max", fmt.Sprint(2*gib))
		r.fd.write(t, "ps", "orb-x\n")
		r.d.settleAll(context.Background())
		assert.Equal(t, "4g frozen=1", r.limits(t))
	})
	t.Run("provider 死在记录写好之后：放开 memory.high", func(t *testing.T) {
		r := newResizeRig(t, small, nil)
		r.put(t, "memory.high", fmt.Sprint(3*gib))
		r.fd.write(t, "ps", "orb-x\n")
		r.d.settleAll(context.Background())
		assert.Equal(t, before, r.limits(t))
		assert.Empty(t, r.tmp)
	})
	t.Run("降配：docker update 失败时还原内存与 /tmp", func(t *testing.T) {
		r := newResizeRig(t, small, nil)
		r.fd.write(t, "fail.update", "")
		_, err := r.run(t, "tiny")
		require.Error(t, err)
		assert.Equal(t, []int64{gib, 2 * gib}, r.tmp)
		assert.Equal(t, before, r.limits(t))
	})
	t.Run("降配：刚缩小占用就涨上来，放回原上限", func(t *testing.T) {
		r := newResizeRig(t, small, nil)
		done := make(chan struct{})
		go func() {
			defer close(done)
			for range 5000 {
				if b, _ := os.ReadFile(filepath.Join(r.cg, "memory.max")); string(b) == fmt.Sprint(2*gib) {
					_ = os.WriteFile(filepath.Join(r.cg, "stat.tmp"), []byte(memStat(gib*9/5, 0, 0)), 0o644)
					_ = os.Rename(filepath.Join(r.cg, "stat.tmp"), filepath.Join(r.cg, "memory.stat"))
					return
				}
				time.Sleep(time.Millisecond)
			}
		}()
		got, err := r.run(t, "tiny")
		<-done
		assert.ErrorContains(t, err, ResizeBusy+": 程序和内存盘占着 1843 MiB")
		assert.Empty(t, got)
		assert.Equal(t, []int64{gib, 2 * gib}, r.tmp)
		assert.Equal(t, before, r.limits(t))
	})
	t.Run("升级前建的 orb 的 /tmp 不是内存盘", func(t *testing.T) {
		r := newResizeRig(t, small, func(st map[string]any) { st["HostConfig"].(map[string]any)["Tmpfs"] = nil })
		got, err := r.run(t, "large")
		require.NoError(t, err)
		assert.Equal(t, []string{up}, got)
		assert.Empty(t, r.tmp)
	})
	t.Run("extra_run_args 自定义了 /tmp", func(t *testing.T) {
		r := newResizeRig(t, small, nil)
		r.d.Cfg.ExtraRunArgs = []string{"--tmpfs", "/tmp:exec,mode=1777,size=1g"}
		_, err := r.run(t, "large")
		require.NoError(t, err)
		assert.Empty(t, r.tmp)
	})
	t.Run("停机的 orb 只改配置", func(t *testing.T) {
		r := newResizeRig(t, "", func(st map[string]any) { st["State"] = map[string]any{"Status": "exited", "Pid": 0} })
		got, err := r.run(t, "tiny")
		require.NoError(t, err)
		assert.Equal(t, []string{down}, got)
		assert.Empty(t, r.tmp)
	})
	for _, typ := range []string{"free", "dind", "nope"} {
		t.Run("不能原地改成 "+typ, func(t *testing.T) {
			r := newResizeRig(t, small, nil)
			got, err := r.run(t, typ)
			assert.ErrorContains(t, err, ResizeUnsupported)
			assert.Empty(t, got)
			assert.Empty(t, r.tmp)
		})
	}
}

// docker 每次启动都按创建时的大小挂 /tmp：原地调整过的 orb 重新启动后要改回内存的一半，没调整过的不动。
func TestDockerRestoreTmpSizeOnStart(t *testing.T) {
	for name, tc := range map[string]struct {
		mem  int64
		want []int64
	}{"调整过": {8 * gib, []int64{4 * gib}}, "没调整过": {4 * gib, nil}} {
		t.Run(name, func(t *testing.T) {
			r := newResizeRig(t, "", func(st map[string]any) { st["HostConfig"].(map[string]any)["Memory"] = tc.mem })
			r.d.restoreTmpSize(context.Background(), "orb-x", newTailBuffer(1<<16))
			assert.Equal(t, tc.want, r.tmp)
		})
	}
	t.Run("失败不影响启动", func(t *testing.T) {
		r := newResizeRig(t, "", func(st map[string]any) { st["HostConfig"].(map[string]any)["Memory"] = 8 * gib })
		r.fail[4*gib] = errors.New("boom")
		r.d.restoreTmpSize(context.Background(), "orb-x", newTailBuffer(1<<16))
		assert.Equal(t, []int64{4 * gib}, r.tmp)
	})
}
