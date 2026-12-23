package orbs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/jobs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 就地调整 orb 的 CPU 与内存（provider 任务 resize）。申请、批准与何时恢复由 internal/threads 决定，这里只管执行与规格落库。

// EventPressure 表示 orb 持续紧张的资源有变化（From == To == 当前状态）。
const EventPressure = "pressure"

// ErrResizeBusy 表示现在的内存或 /tmp 占用放不进目标类型，规格没有变。
var ErrResizeBusy = errors.New("resize_busy")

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

// Resize 就地把 orb 改成类型 typ 并等待完成。成功时 orbs 行的规格已更新；占用放不下时返回 ErrResizeBusy。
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
		s.resized(ctx, orbID, done) // 等待者可能先于任务结算被唤醒，调用方接着就要用新规格
		return nil
	}
	msg := "resize failed"
	if done.Error != nil {
		msg = *done.Error
	}
	if _, detail, ok := strings.Cut(msg, "resize_busy: "); ok {
		return fmt.Errorf("%w: %s", ErrResizeBusy, detail)
	}
	return errors.New(msg)
}

// resized 在 resize 任务成功后把新规格写回 orbs。任务结算时也调用，不依赖发起方还在等待；只认这台 orb 最近一次 resize，
// 免得迟到的结算盖掉更新的规格。
func (s *Service) resized(ctx context.Context, orbID string, job db.Job) {
	var p apigen.JobResizeParams
	if err := json.Unmarshal([]byte(job.Params), &p); err != nil {
		slog.Warn("resize 任务参数无法解析", "orb", orbID, "job", job.ID, "err", err)
		return
	}
	latest, err := s.st.Q.LatestOrbJob(ctx, db.LatestOrbJobParams{OrbID: &orbID, Op: jobs.OpResize})
	if err != nil {
		slog.Warn("读取 resize 任务失败，orb 规格没有更新", "orb", orbID, "err", err)
		return
	}
	if latest.ID != job.ID {
		return
	}
	prov, err := s.st.Q.GetProvider(ctx, job.ProviderID)
	if err != nil {
		slog.Warn("读取 provider 失败，orb 规格没有更新", "orb", orbID, "err", err)
		return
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
			slog.Warn("更新 orb 规格失败", "orb", orbID, "err", err)
		}
		return
	}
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
