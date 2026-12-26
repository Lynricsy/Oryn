package orbs

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/jobs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 就地调整 orb 的 CPU 与内存（provider 任务 resize）。申请、批准与何时恢复由 internal/threads 决定，这里只管执行与规格落库。

// EventPressure 表示 orb 持续紧张的资源或终端里在跑的程序有变化（From == To == 当前状态）。
const EventPressure = "pressure"

// EventConfigKept 表示 orb 里改过的配置有了新的留底，或没能留底的文件有变化（From == To == 当前状态）。
const EventConfigKept = "config_kept"

// ConfigKept 推送一次 orb，让客户端重新取留底清单。
func (s *Service) ConfigKept(ctx context.Context, orbID string) {
	if orb, err := s.Get(ctx, orbID); err == nil {
		s.emitInfo(ctx, EventConfigKept, orb)
	}
}

// ResizeError 是 provider 明确报告的失败：配置没有变。Resize 返回的其它错误（写库失败、等待超时等）都不能说明变没变，
// 调用方应当重做（任务幂等）。
type ResizeError struct {
	// Busy 表示现在的内存或 /tmp 占用放不进目标类型。
	Busy bool
	// Detail 是失败原因，直接显示给主人。
	Detail string
}

func (e *ResizeError) Error() string { return e.Detail }

// CanResizeLive 报告 orb 能否不重启就改成类型 to：provider 支持，两种类型都有 CPU 与内存上限（docker 改不回「不限」），能力相同。
func CanResizeLive(prov db.Provider, from, to string) bool {
	var caps apigen.ProviderCapabilities
	if json.Unmarshal([]byte(prov.Capabilities), &caps) != nil || caps.Resize == nil || !*caps.Resize {
		return false
	}
	types := ProviderTypes(prov)
	find := func(name string) (apigen.OrbType, bool) {
		i := slices.IndexFunc(types, func(t apigen.OrbType) bool { return t.Name == name })
		if i < 0 {
			return apigen.OrbType{}, false
		}
		return types[i], types[i].Cpus > 0 && types[i].MemoryMB > 0
	}
	a, okA := find(from)
	b, okB := find(to)
	return okA && okB && slices.Equal(slices.Sorted(slices.Values(a.Features)), slices.Sorted(slices.Values(b.Features)))
}

// LargerType 返回比 from 更大的一档：CPU 与内存都不少于它、至少一项更多，能力不少于它。能就地换的优先，其次取最小的。
// pressure 是正在紧张的资源：CPU 紧张时核数要更多，内存或 /tmp（内存盘）紧张时内存要更多。没有这样的一档时为 nil。
func LargerType(prov db.Provider, from string, pressure []apigen.OrbPressureKind) (larger *apigen.OrbType, live bool) {
	types := ProviderTypes(prov)
	i := slices.IndexFunc(types, func(t apigen.OrbType) bool { return t.Name == from })
	if i < 0 {
		return nil, false
	}
	cur := types[i]
	quota := func(v float64) float64 { // 0 = 不限
		if v <= 0 {
			return math.Inf(1)
		}
		return v
	}
	cpu := func(t apigen.OrbType) float64 { return quota(float64(t.Cpus)) }
	mem := func(t apigen.OrbType) float64 { return quota(float64(t.MemoryMB)) }
	needCPU := slices.Contains(pressure, apigen.OrbPressureCPU)
	needMem := slices.Contains(pressure, apigen.OrbPressureMemory) || slices.Contains(pressure, apigen.OrbPressureTmp)
	for _, t := range types {
		if needCPU && cpu(t) == cpu(cur) || needMem && mem(t) == mem(cur) {
			continue
		}
		if cpu(t) < cpu(cur) || mem(t) < mem(cur) || cpu(t) == cpu(cur) && mem(t) == mem(cur) ||
			slices.ContainsFunc(cur.Features, func(f string) bool { return !slices.Contains(t.Features, f) }) {
			continue
		}
		l := CanResizeLive(prov, from, t.Name)
		if larger == nil || l && !live || l == live && (mem(t) < mem(*larger) || mem(t) == mem(*larger) && cpu(t) < cpu(*larger)) {
			larger, live = &t, l
		}
	}
	return larger, live
}

// Resize 就地把 orb 改成类型 typ 并等待完成。成功时 orbs 行的规格已更新；provider 报告的失败是 *ResizeError。
func (s *Service) Resize(ctx context.Context, orbID, typ string) error {
	orb, err := s.Get(ctx, orbID)
	if err != nil {
		return err
	}
	switch orb.State {
	case StateReady, StateFrozen, StateStopped:
	default:
		return fmt.Errorf("%w: orb is %s", ErrInvalidState, orb.State)
	}
	job, err := s.jobs.Enqueue(ctx, orb.ProviderID, orb.ID, jobs.OpResize, apigen.JobResizeParams{Type: typ})
	if err != nil {
		return err
	}
	done, err := s.jobs.Wait(ctx, job.ID)
	if err != nil {
		return err
	}
	if done.State == jobs.StateSucceeded {
		return s.resized(ctx, orbID, done) // 等待者可能先于任务结算被唤醒，调用方接着就要用新规格
	}
	msg := "resize failed"
	if done.Error != nil {
		msg = *done.Error
	}
	if _, detail, ok := strings.Cut(msg, "resize_busy: "); ok {
		return &ResizeError{Busy: true, Detail: detail}
	}
	for _, code := range []string{"resize_no_capacity: ", "resize_unsupported: "} {
		if _, detail, ok := strings.Cut(msg, code); ok {
			msg = detail
		}
	}
	return &ResizeError{Detail: msg}
}

// resized 在 resize 任务成功后把新规格写回 orbs。任务结算时也调用，不依赖发起方还在等待；只认这台 orb 最近一次 resize，
// 免得迟到的结算盖掉更新的规格。
func (s *Service) resized(ctx context.Context, orbID string, job db.Job) error {
	var p apigen.JobResizeParams
	if err := json.Unmarshal([]byte(job.Params), &p); err != nil {
		return fmt.Errorf("解析 resize 任务参数: %w", err)
	}
	latest, err := s.st.Q.LatestOrbJob(ctx, db.LatestOrbJobParams{OrbID: &orbID, Op: jobs.OpResize})
	if err != nil {
		return fmt.Errorf("读取最近的 resize 任务: %w", err)
	}
	if latest.ID != job.ID {
		return nil
	}
	prov, err := s.st.Q.GetProvider(ctx, job.ProviderID)
	if err != nil {
		return fmt.Errorf("读取 provider: %w", err)
	}
	for _, t := range ProviderTypes(prov) {
		if t.Name != p.Type {
			continue
		}
		cpus := int64(0)
		if t.Cpus > 0 {
			cpus = max(1, int64(math.Round(float64(t.Cpus))))
		}
		if err := s.st.Q.SetOrbSpec(ctx, db.SetOrbSpecParams{Type: t.Name, Cpus: cpus, MemoryMb: int64(t.MemoryMB), ID: orbID}); err != nil {
			return fmt.Errorf("更新 orb 规格: %w", err)
		}
		return nil
	}
	return fmt.Errorf("provider 已不再提供类型 %q", p.Type)
}

// Pressure 返回 orb 现在持续紧张的资源；没有 link 时为空。
func (s *Service) Pressure(orbID string) []apigen.OrbPressureKind {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l := s.links[orbID]; l != nil {
		return l.pressure
	}
	return nil
}

// Terminals 返回 orb 的终端里正在运行的程序；没有 link 时为空。
func (s *Service) Terminals(orbID string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l := s.links[orbID]; l != nil {
		return l.terminals
	}
	return nil
}

// setTerminals 记下终端里正在运行的程序，有变化时推送 orb。有程序在跑就记一次 agent 活动：人离开之后空闲评估也不会让 orb
// 休眠，程序结束后重新计时。
func (s *Service) setTerminals(ctx context.Context, l *orbLink, names []string) {
	if len(names) > 0 {
		s.TouchAgent(ctx, l.orbID)
	}
	s.mu.Lock()
	changed := !slices.Equal(l.terminals, names)
	l.terminals = names
	s.mu.Unlock()
	if !changed {
		return
	}
	if orb, err := s.Get(ctx, l.orbID); err == nil {
		s.emitInfo(ctx, EventPressure, orb)
	}
}

// setPressure 记下 link 上报的压力，有变化时推送 orb。
func (s *Service) setPressure(ctx context.Context, l *orbLink, kinds []apigen.OrbPressureKind) {
	s.mu.Lock()
	changed := !slices.Equal(l.pressure, kinds)
	l.pressure = kinds
	s.mu.Unlock()
	if !changed {
		return
	}
	if orb, err := s.Get(ctx, l.orbID); err == nil {
		s.emitInfo(ctx, EventPressure, orb)
	}
}
