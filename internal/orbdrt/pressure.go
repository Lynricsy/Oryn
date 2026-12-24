package orbdrt

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 资源压力：看任务实际等了多久（内核的 PSI），不只看用量。用量高但不耽误事（例如页缓存占满内存）不算紧张。

const (
	// pressureWindow 是判定用的连续采样数（采样间隔 15 秒，合 1 分钟）：整段的平均值过线才算紧张，低于一半才算解除。
	pressureWindow = 4
	// pressureNoticeEvery 是同一种压力两次提醒 agent 的最短间隔。
	pressureNoticeEvery = 30 * time.Minute

	pressureCPUStall  = 40.0 // CPU：有任务在等 CPU 的时间占比（%）……
	pressureCPUUsage  = 85.0 // ……并且用量占上限的比例（%）。只有前者说明是宿主机忙，加核没有用
	pressureMemStall  = 10.0 // 内存：有任务在等内存回收或换入的时间占比（%）
	pressureDiskStall = 30.0 // 磁盘：全部任务都在等磁盘的时间占比（%）
	pressureTmpUsage  = 85.0 // /tmp：已用占上限的比例（%）
)

// pressurePoint 是一次采样时的压力数值，单位都是百分比。
type pressurePoint struct {
	cpuStall, cpuUsage, memStall, diskStall, tmpUsage float64
	oomKills                                          uint64 // 这次采样以来新杀掉的进程数
}

// pressureTracker 由各次采样判定持续的压力。只由 metricsLoop 使用，不加锁。
type pressureTracker struct {
	cpu, mem, io string // PSI 文件
	events       string // memory.events；空 = 没有
	tmpDir       string

	prevAt                   time.Time
	prevCPU, prevMem, prevIO uint64
	prevOOM                  uint64
	points                   []pressurePoint
	active                   map[apigen.OrbPressureKind]bool
	noticed                  map[apigen.OrbPressureKind]time.Time
}

// newPressureTracker：cgroup v2 可用时读 orb 自己的压力，否则（Firecracker guest）读整机的 /proc/pressure。
func newPressureTracker(cfg Config, now time.Time) *pressureTracker {
	p := &pressureTracker{tmpDir: "/tmp", active: map[apigen.OrbPressureKind]bool{}, noticed: map[apigen.OrbPressureKind]time.Time{}}
	if _, err := os.Stat(filepath.Join(cfg.CgroupDir, "memory.pressure")); err == nil {
		p.cpu, p.mem, p.io = filepath.Join(cfg.CgroupDir, "cpu.pressure"), filepath.Join(cfg.CgroupDir, "memory.pressure"), filepath.Join(cfg.CgroupDir, "io.pressure")
		p.events = filepath.Join(cfg.CgroupDir, "memory.events")
	} else {
		dir := filepath.Join(filepath.Dir(cfg.ProcStat), "pressure")
		p.cpu, p.mem, p.io = filepath.Join(dir, "cpu"), filepath.Join(dir, "memory"), filepath.Join(dir, "io")
	}
	p.prevAt = now
	p.prevCPU, p.prevMem, p.prevIO = psiTotal(p.cpu, "some"), psiTotal(p.mem, "some"), psiTotal(p.io, "full")
	p.prevOOM = memoryStat(p.events)["oom_kill"]
	return p
}

// read 取距上次采样这段时间的压力数值。
func (p *pressureTracker) read(now time.Time, s apigen.OrbMetricSample) pressurePoint {
	cpu, mem, io, oom := psiTotal(p.cpu, "some"), psiTotal(p.mem, "some"), psiTotal(p.io, "full"), memoryStat(p.events)["oom_kill"]
	wall := float64(now.Sub(p.prevAt).Microseconds())
	pct := func(cur, prev uint64) float64 {
		if wall <= 0 || cur < prev {
			return 0
		}
		return min(100, float64(cur-prev)/wall*100)
	}
	pt := pressurePoint{cpuStall: pct(cpu, p.prevCPU), memStall: pct(mem, p.prevMem), diskStall: pct(io, p.prevIO)}
	if oom > p.prevOOM {
		pt.oomKills = oom - p.prevOOM
	}
	if s.CPULimitCores != nil && *s.CPULimitCores > 0 {
		pt.cpuUsage = float64(s.CPUPct / *s.CPULimitCores)
	}
	if used, limit, ok := tmpfsUsage(p.tmpDir); ok && limit > 0 {
		pt.tmpUsage = float64(used) / float64(limit) * 100
	}
	p.prevAt, p.prevCPU, p.prevMem, p.prevIO, p.prevOOM = now, cpu, mem, io, oom
	return pt
}

// observe 记一次采样，返回现在紧张的种类，以及其中这次要提醒 agent 的（刚开始紧张，且距上次提醒够久）。
func (p *pressureTracker) observe(now time.Time, pt pressurePoint) (active, notice []apigen.OrbPressureKind) {
	p.points = append(p.points, pt)
	if len(p.points) > pressureWindow {
		p.points = p.points[1:]
	}
	full := len(p.points) == pressureWindow
	var avg pressurePoint
	for _, v := range p.points {
		n := float64(len(p.points))
		avg.cpuStall += v.cpuStall / n
		avg.cpuUsage += v.cpuUsage / n
		avg.memStall += v.memStall / n
		avg.diskStall += v.diskStall / n
		avg.tmpUsage += v.tmpUsage / n
		avg.oomKills += v.oomKills
	}
	set := func(k apigen.OrbPressureKind, on, off bool) {
		switch {
		case on && !p.active[k]:
			p.active[k] = true
			if last, ok := p.noticed[k]; !ok || now.Sub(last) >= pressureNoticeEvery {
				p.noticed[k] = now
				notice = append(notice, k)
			}
		case off:
			delete(p.active, k)
		}
		if p.active[k] {
			active = append(active, k)
		}
	}
	set(apigen.OrbPressureCPU, full && avg.cpuStall >= pressureCPUStall && avg.cpuUsage >= pressureCPUUsage,
		avg.cpuStall < pressureCPUStall/2 || avg.cpuUsage < pressureCPUUsage/2)
	// 有进程因内存不足被杀，不等满一段
	set(apigen.OrbPressureMemory, avg.oomKills > 0 || full && avg.memStall >= pressureMemStall, avg.oomKills == 0 && avg.memStall < pressureMemStall/2)
	// /tmp 满了写入就报错，也不等
	set(apigen.OrbPressureTmp, pt.tmpUsage >= pressureTmpUsage, pt.tmpUsage < pressureTmpUsage-10)
	set(apigen.OrbPressureDisk, full && avg.diskStall >= pressureDiskStall, avg.diskStall < pressureDiskStall/2)
	return active, notice
}

// pressureNotice 是送给 agent 的提醒。
func pressureNotice(kinds []apigen.OrbPressureKind, pt pressurePoint) string {
	var what []string
	upgrade := false
	for _, k := range kinds {
		switch k {
		case apigen.OrbPressureCPU:
			upgrade = true
			what = append(what, fmt.Sprintf("CPU 已用满配额的 %.0f%%，任务在排队等 CPU。先考虑降低并行度", pt.cpuUsage))
		case apigen.OrbPressureMemory:
			upgrade = true
			if pt.oomKills > 0 {
				what = append(what, "内存不足，已有进程被系统杀掉。先停掉不用的进程、清理 /tmp")
			} else {
				what = append(what, "内存紧张，任务在等内存回收。先停掉不用的进程、清理 /tmp")
			}
		case apigen.OrbPressureTmp:
			upgrade = true
			what = append(what, fmt.Sprintf("/tmp 已用 %.0f%%，写满后写入会报错。先清理不用的文件，大文件改放 /var/tmp", pt.tmpUsage))
		case apigen.OrbPressureDisk:
			what = append(what, "磁盘繁忙，任务大多在等磁盘。减少写盘（复用缓存与构建产物、临时文件放 /tmp）；换更大的配置没有用")
		}
	}
	msg := "[Oryn] 这台 orb 的资源持续紧张：" + strings.Join(what, "；") + "。"
	if upgrade {
		msg += "仍然不够、而任务确实需要更多资源时，可以用 request_orb_resize 向主人申请更大的配置，主人批准后才会生效；不急需就不要申请。"
	}
	return msg + "这是自动提醒，继续手头的工作，不需要回复。"
}

// psiTotal 取 PSI 文件里 some / full 一行的累计等待微秒数；内核没开 PSI 时为 0。
func psiTotal(p, line string) uint64 {
	b, err := os.ReadFile(p)
	if err != nil {
		return 0
	}
	for l := range strings.Lines(string(b)) {
		if f := strings.Fields(l); len(f) > 1 && f[0] == line {
			for _, kv := range f[1:] {
				if v, ok := strings.CutPrefix(kv, "total="); ok {
					n, _ := strconv.ParseUint(v, 10, 64)
					return n
				}
			}
		}
	}
	return 0
}

// observePressure 更新样本里的压力，并提醒正在工作的线程。
func (r *Runtime) observePressure(p *pressureTracker, now time.Time, s *apigen.OrbMetricSample) {
	pt := p.read(now, *s)
	active, notice := p.observe(now, pt)
	if len(active) > 0 {
		s.Pressure = active
	}
	if len(notice) > 0 {
		r.steer(r.workingThreads(), pressureNotice(notice, pt))
	}
}

// workingThreads 返回正处于回合中的线程（按 id 排序）。空闲的线程不提醒：steer 会为它开一个新回合。
func (r *Runtime) workingThreads() []string {
	r.threadsMu.Lock()
	ids := slices.Sorted(maps.Keys(r.threads))
	r.threadsMu.Unlock()
	return slices.DeleteFunc(ids, func(id string) bool {
		p := r.readyAgent(id)
		return p == nil || !p.turnActive.Load()
	})
}
