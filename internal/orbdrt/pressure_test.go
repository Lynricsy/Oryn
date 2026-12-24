package orbdrt

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

type pressureRig struct {
	t            *testing.T
	dir          string
	p            *pressureTracker
	now          time.Time
	cpu, mem, io int64 // 累计等待（微秒）
	oom          int
}

func newPressureRig(t *testing.T) *pressureRig {
	r := &pressureRig{t: t, dir: t.TempDir(), now: time.Unix(1_800_000_000, 0)}
	r.write()
	r.p = newPressureTracker(Config{CgroupDir: r.dir, ProcStat: "/proc/stat"}, r.now)
	r.p.tmpDir = r.dir // 不在内存盘上时不算 /tmp
	return r
}

func (r *pressureRig) write() {
	for n, v := range map[string]int64{"cpu": r.cpu, "memory": r.mem, "io": r.io} {
		// some 与 full 给不同的数：磁盘只看 full，CPU 与内存只看 some
		some, full := v, v
		if n == "io" {
			some = v + 1_000_000_000
		} else {
			full = 0
		}
		require.NoError(r.t, os.WriteFile(filepath.Join(r.dir, n+".pressure"),
			fmt.Appendf(nil, "some avg10=0.00 avg60=0.00 avg300=0.00 total=%d\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=%d\n", some, full), 0o644))
	}
	require.NoError(r.t, os.WriteFile(filepath.Join(r.dir, "memory.events"), fmt.Appendf(nil, "oom 0\noom_kill %d\n", r.oom), 0o644))
}

// step 过 15 秒：各资源在其中等了给定百分比的时间，CPU 用了 16 核里的 usage%。
func (r *pressureRig) step(cpu, usage, mem, io float64) (active, notice []apigen.OrbPressureKind) {
	const wall = 15 * time.Second
	r.now = r.now.Add(wall)
	add := func(v *int64, pct float64) { *v += int64(pct / 100 * float64(wall.Microseconds())) }
	add(&r.cpu, cpu)
	add(&r.mem, mem)
	add(&r.io, io)
	r.write()
	cores := float32(16)
	pt := r.p.read(r.now, apigen.OrbMetricSample{CPUPct: float32(usage) * cores, CPULimitCores: &cores})
	return r.p.observe(r.now, pt)
}

func TestPressureTracker(t *testing.T) {
	kinds := func(k ...apigen.OrbPressureKind) []apigen.OrbPressureKind { return k }

	t.Run("持续一分钟才算，只提醒一次，缓解后解除", func(t *testing.T) {
		r := newPressureRig(t)
		for range pressureWindow - 1 {
			a, n := r.step(80, 98, 0, 0)
			assert.Empty(t, a)
			assert.Empty(t, n)
		}
		a, n := r.step(80, 98, 0, 0)
		assert.Equal(t, kinds(apigen.OrbPressureCPU), a)
		assert.Equal(t, kinds(apigen.OrbPressureCPU), n)
		a, n = r.step(80, 98, 0, 0)
		assert.Equal(t, kinds(apigen.OrbPressureCPU), a)
		assert.Empty(t, n)
		for range pressureWindow {
			a, _ = r.step(0, 5, 0, 0)
		}
		assert.Empty(t, a)
		// 半小时内再次紧张：界面照样显示，不再打扰 agent
		for range pressureWindow {
			a, n = r.step(80, 98, 0, 0)
			assert.Empty(t, n)
		}
		assert.Equal(t, kinds(apigen.OrbPressureCPU), a)
	})
	t.Run("一次尖峰不算", func(t *testing.T) {
		r := newPressureRig(t)
		for _, v := range []float64{0, 100, 0, 0, 0} {
			a, _ := r.step(v, v, 0, 0)
			assert.Empty(t, a)
		}
	})
	t.Run("宿主机忙：在等 CPU，但没用到配额", func(t *testing.T) {
		r := newPressureRig(t)
		for range 2 * pressureWindow {
			a, _ := r.step(90, 30, 0, 0)
			assert.Empty(t, a)
		}
	})
	t.Run("内存与磁盘各自判定", func(t *testing.T) {
		r := newPressureRig(t)
		var a []apigen.OrbPressureKind
		for range pressureWindow {
			a, _ = r.step(0, 0, 20, 50)
		}
		assert.Equal(t, kinds(apigen.OrbPressureMemory, apigen.OrbPressureDisk), a)
	})
	t.Run("有进程因内存不足被杀时立即提醒", func(t *testing.T) {
		r := newPressureRig(t)
		r.oom = 1
		a, n := r.step(0, 0, 0, 0)
		assert.Equal(t, kinds(apigen.OrbPressureMemory), a)
		assert.Equal(t, a, n)
	})
}

func TestPressureNoticeSuggestsResizeOnlyWhenItHelps(t *testing.T) {
	assert.NotContains(t, pressureNotice([]apigen.OrbPressureKind{apigen.OrbPressureDisk}, pressurePoint{}), "request_orb_resize")
	assert.Contains(t, pressureNotice([]apigen.OrbPressureKind{apigen.OrbPressureDisk, apigen.OrbPressureTmp}, pressurePoint{}), "request_orb_resize")
}

// 只提醒正处于回合中的线程：给空闲线程 steer 会让它无缘无故开一个新回合。
func TestPressureNoticeGoesToWorkingThreads(t *testing.T) {
	e := newDeskEnv(t, nil)
	const busy, idle = "T-01932f6e-8d1a-7c3b-9f2e-0123456789ab", "T-01932f6e-8d1a-7c3b-9f2e-0123456789ac"
	in, idleIn := fakeAgent(t, e.rt, busy), fakeAgent(t, e.rt, idle)
	e.rt.readyAgent(busy).turnActive.Store(true)

	r := newPressureRig(t)
	r.oom = 1
	r.write()
	var s apigen.OrbMetricSample
	e.rt.observePressure(r.p, r.now.Add(15*time.Second), &s)
	assert.Equal(t, []apigen.OrbPressureKind{apigen.OrbPressureMemory}, s.Pressure)
	assert.Len(t, in.steers(t), 1)
	assert.Empty(t, idleIn.steers(t))
}
