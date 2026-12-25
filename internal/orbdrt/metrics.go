package orbdrt

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

const mib = 1 << 20

// procUserHZ 是 /proc/stat 的时钟节拍（USER_HZ，Linux 用户态 ABI 固定为 100）。
const procUserHZ = 100

// metricsSource 是 CPU 与内存的数据源：容器内读 cgroup v2，runner 与 Firecracker guest 读 /proc（M11b）。
type metricsSource interface {
	// cpuUsageUsec 返回累计 CPU 时间（微秒）；读不到时 ok=false。
	cpuUsageUsec() (usec uint64, ok bool)
	// memory 返回已用（working set，不含可回收页缓存）、未计入已用的可回收页缓存与上限（字节），读不到的项为 0。
	memory() (used, cache, limit uint64)
	// cpuLimitCores 返回可用的 CPU 核数（可为小数，例如 cpu.max 给 1.5 核）；总能给出正数。
	cpuLimitCores() float64
}

// metricsReader 采集 CPU / 内存（数据源见 metricsSource）、statfs 与网卡计数（H6.1）。缺失的数据一律记 0。
type metricsReader struct {
	src       metricsSource
	diskPath  string
	netDir    string
	prevUsage uint64
	prevAt    time.Time
}

// newMetricsReader 选择数据源：runner 形态或 <CgroupDir>/memory.current 不存在（例如 Firecracker guest 的根
// cgroup）时用 /proc，否则用 cgroup v2。
func newMetricsReader(cfg Config) *metricsReader {
	var src metricsSource = cgroupSource{dir: cfg.CgroupDir, memInfo: cfg.MemInfo}
	if _, err := os.Stat(filepath.Join(cfg.CgroupDir, "memory.current")); cfg.Runner != nil || err != nil {
		src = procSource{stat: cfg.ProcStat, memInfo: cfg.MemInfo}
	}
	m := &metricsReader{src: src, diskPath: cfg.DiskPath, netDir: cfg.NetDir}
	m.prevUsage, _ = m.src.cpuUsageUsec()
	m.prevAt = time.Now()
	return m
}

func (r *Runtime) metricsLoop(ctx context.Context) {
	tick := time.NewTicker(r.cfg.MetricsInterval)
	defer tick.Stop()
	// runner 是主人自己的机器，沙箱里没有线程：都不判定压力
	var pressure *pressureTracker
	if r.cfg.Runner == nil && !r.cfg.Sandbox {
		pressure = newPressureTracker(r.cfg, time.Now())
	}
	for {
		select {
		case <-tick.C:
			now := time.Now()
			s := r.metrics.sample(now)
			if pressure != nil {
				r.observePressure(pressure, now, &s)
				s.Terminals = r.terminalPrograms(ctx)
			}
			r.notify("metrics.sample", s)
		case <-ctx.Done():
			return
		}
	}
}

// sample 生成一条样本。cpuPct 以单核为 100%（与 docker stats 一致，多核可超过 100）；cpuLimitCores 是可用核数，
// cpuPct / cpuLimitCores 即占可用 CPU 的比例。核数每次采样都读：cpu.max 可能被热改，读两个小文件开销可忽略。
func (m *metricsReader) sample(now time.Time) apigen.OrbMetricSample {
	s := apigen.OrbMetricSample{TS: apigen.TimestampMs(now.UnixMilli())}
	if usage, ok := m.src.cpuUsageUsec(); ok {
		if wall := now.Sub(m.prevAt).Microseconds(); wall > 0 && usage >= m.prevUsage {
			s.CPUPct = float32(float64(usage-m.prevUsage) / float64(wall) * 100)
		}
		m.prevUsage, m.prevAt = usage, now
	}
	if cores := m.src.cpuLimitCores(); cores > 0 {
		c := float32(cores)
		s.CPULimitCores = &c
	}
	used, cache, limit := m.src.memory()
	s.MemUsedMB = float32(float64(used) / mib)
	cacheMB := float32(float64(cache) / mib)
	s.MemCacheMB = &cacheMB
	s.MemLimitMB = float32(float64(limit) / mib)
	if used, ok := diskUsedBytes(m.diskPath); ok {
		s.DiskUsedMB = float32(float64(used) / mib)
	}
	if v, ok := readUint(filepath.Join(m.netDir, "statistics", "rx_bytes")); ok {
		s.NetRxBytes = int64(v)
	}
	if v, ok := readUint(filepath.Join(m.netDir, "statistics", "tx_bytes")); ok {
		s.NetTxBytes = int64(v)
	}
	return s
}

// cgroupSource 读 cgroup v2：cpu.stat 的 usage_usec；已用 = memory.current − memory.stat 的 inactive_file（与
// docker stats、kubelet 驱逐判断同口径：memory.current 含页缓存，inactive_file 是内存一紧就会被回收的那部分）；
// 上限 = memory.max（"max" 或缺失时取 MemTotal）；核数见 cpuLimitCores。
type cgroupSource struct{ dir, memInfo string }

func (c cgroupSource) cpuUsageUsec() (uint64, bool) {
	f, err := os.Open(filepath.Join(c.dir, "cpu.stat"))
	if err != nil {
		return 0, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), " ")
		if ok && k == "usage_usec" {
			n, err := strconv.ParseUint(strings.TrimSpace(v), 10, 64)
			return n, err == nil
		}
	}
	return 0, false
}

func (c cgroupSource) memory() (used, cache, limit uint64) {
	current, _ := readUint(filepath.Join(c.dir, "memory.current"))
	// memory.stat 读不到时 inactive_file 按 0；两个文件不是同一时刻读的，inactive_file 偶尔可能大于 current，夹到 current。
	cache = min(memoryStat(filepath.Join(c.dir, "memory.stat"))["inactive_file"], current)
	used = current - cache
	if lim, ok := readUint(filepath.Join(c.dir, "memory.max")); ok {
		limit = lim
	} else {
		limit = meminfo(c.memInfo)["MemTotal"]
	}
	return used, cache, limit
}

// cpuLimitCores：cpu.max 为 "<quota> <period>" 时取 quota/period；cpuset.cpus.effective 能读到时它也是上限（配额
// 比可用核还多时以核数为准）；cpu.max 为 "max" 或缺失时取 cpuset 核数，再缺失取 runtime.NumCPU()。
func (c cgroupSource) cpuLimitCores() float64 {
	cpuset := 0
	if b, err := os.ReadFile(filepath.Join(c.dir, "cpuset.cpus.effective")); err == nil {
		cpuset = countCPUList(string(b))
	}
	if b, err := os.ReadFile(filepath.Join(c.dir, "cpu.max")); err == nil {
		if q, p, ok := strings.Cut(strings.TrimSpace(string(b)), " "); ok {
			quota, err1 := strconv.ParseFloat(q, 64)
			period, err2 := strconv.ParseFloat(strings.TrimSpace(p), 64)
			if err1 == nil && err2 == nil && quota > 0 && period > 0 {
				if cores := quota / period; cpuset == 0 || cores < float64(cpuset) {
					return cores
				}
			}
		}
	}
	if cpuset > 0 {
		return float64(cpuset)
	}
	return float64(runtime.NumCPU())
}

// countCPUList 数 cpuset 列表（"0-3,5"）里的核数；格式不对的段忽略。
func countCPUList(s string) int {
	n := 0
	for part := range strings.SplitSeq(strings.TrimSpace(s), ",") {
		lo, hi, isRange := strings.Cut(part, "-")
		a, err := strconv.Atoi(lo)
		if err != nil {
			continue
		}
		b := a
		if isRange {
			if b, err = strconv.Atoi(hi); err != nil || b < a {
				continue
			}
		}
		n += b - a + 1
	}
	return n
}

// memoryStat 读 cgroup v2 的 memory.stat（"key value"，单位字节）；读不到时为空表。
func memoryStat(path string) map[string]uint64 {
	out := map[string]uint64{}
	f, err := os.Open(path)
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), " ")
		if !ok {
			continue
		}
		if n, err := strconv.ParseUint(strings.TrimSpace(v), 10, 64); err == nil {
			out[k] = n
		}
	}
	return out
}

// procSource 读整机计数：/proc/stat 首行（user + nice + system + irq + softirq + steal 的节拍数，guest 已含在
// user 里）与 /proc/meminfo（已用 = MemTotal − MemAvailable，上限 = MemTotal）。可回收缓存取 MemAvailable − MemFree：
// 内核估算 MemAvailable 时在 MemFree 之上加的正是可回收的页缓存与 slab，也就是被计入「占用」却没算进已用的那部分，
// 与 cgroup 源的 inactive_file 同义（Cached 还含 shmem 与活跃页，不都能回收，故不用）。核数为 /proc/stat 的 cpuN 行数
// （在线 CPU，Firecracker guest 即 vCPU 数）。
type procSource struct{ stat, memInfo string }

func (p procSource) cpuUsageUsec() (uint64, bool) {
	f, err := os.Open(p.stat)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	if !sc.Scan() {
		return 0, false
	}
	fields := strings.Fields(sc.Text())
	// cpu user nice system idle iowait irq softirq steal …
	if len(fields) < 5 || fields[0] != "cpu" {
		return 0, false
	}
	var busy uint64
	for _, idx := range []int{1, 2, 3, 6, 7, 8} {
		if idx >= len(fields) {
			break // 极老的内核没有 irq / softirq / steal 列
		}
		n, err := strconv.ParseUint(fields[idx], 10, 64)
		if err != nil {
			return 0, false
		}
		busy += n
	}
	return busy * (1_000_000 / procUserHZ), true
}

func (p procSource) memory() (used, cache, limit uint64) {
	mi := meminfo(p.memInfo)
	total, avail, free := mi["MemTotal"], mi["MemAvailable"], mi["MemFree"]
	if total >= avail && avail > 0 {
		used = total - avail
		if avail > free {
			cache = avail - free
		}
	}
	return used, cache, total
}

func (p procSource) cpuLimitCores() float64 {
	n := 0
	if f, err := os.Open(p.stat); err == nil {
		defer f.Close()
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := sc.Text()
			if len(line) > 3 && strings.HasPrefix(line, "cpu") && line[3] >= '0' && line[3] <= '9' {
				n++
			}
		}
	}
	if n == 0 {
		n = runtime.NumCPU()
	}
	return float64(n)
}

func readUint(path string) (uint64, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	n, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
	return n, err == nil
}

// meminfo 读 /proc/meminfo 格式的文件，返回各项的字节数（kB 换算）；读不到时为空表。
func meminfo(path string) map[string]uint64 {
	out := map[string]uint64{}
	f, err := os.Open(path)
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		n, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		if len(fields) >= 3 && fields[2] == "kB" {
			n *= 1024
		}
		out[strings.TrimSuffix(fields[0], ":")] = n
	}
	return out
}
