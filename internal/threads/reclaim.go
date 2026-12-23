package threads

import (
	"context"
	"log/slog"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// Reclaimer 是工作区回收（M39，docs/plan-m39.md 第 5 节；internal/wsarchive.Service 实现）给线程服务的钩子。
type Reclaimer interface {
	// Reclaiming 报告 orb 是否在维护中（有 exporting / verifying 的归档：回收的维护唤醒、跨 provider 热换的导出）：
	// 此时 orb 就绪不拉起任何 agent。
	Reclaiming(orbID string) bool
	// AbortReclaim 在维护期内有人使用 orb（命令、自动化投递、唤醒）时取消这次回收（归档置 failed(user_activity)），
	// 返回是否取消了一次；返回时维护标记已经撤掉。热换的导出不受影响（它的命令另由搬迁闸门暂持）。
	AbortReclaim(ctx context.Context, orbID string) bool
	// ReleaseIfUnused 在没有线程再引用归档时释放它（删文件、软删行）：线程删除后调用，归档跟随线程。
	ReleaseIfUnused(ctx context.Context, archiveID string)
	// ApplyReclaim 填 Orb.reclaimAt / reclaimNoticeAt（预计回收时刻与提示条起始时刻；不会被回收的 orb 两者都不填）。
	ApplyReclaim(ctx context.Context, v *apigen.Orb)
}

// SetReclaimer 设置工作区回收的钩子（nil = 不回收）。须在服务对外可用之前调用。
func (s *Service) SetReclaimer(r Reclaimer) { s.reclaimer = r }

// threadOrb 返回线程当前的 orb（可能为空）。
func (s *Service) threadOrb(t *thread) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.orbID
}

// abortReclaim 在用户活动（命令、自动化投递、唤醒）到达时取消 orb 正在进行的回收：必须先于命令入队、先于唤醒，
// 回收的删盘提交才不会落在一条已受理的消息之后（删盘事务只看库里的活动时间，看不到内存里的队列）。取消了一次而 orb
// 已经就绪（维护唤醒跳过了 agent 启动）时，补启动它上面的线程。不持 t.mu 调用。
func (s *Service) abortReclaim(ctx context.Context, orbID string) {
	if s.reclaimer == nil || orbID == "" || !s.reclaimer.AbortReclaim(ctx, orbID) {
		return
	}
	slog.Info("threads: 维护期间有人使用 orb，回收已取消", "orb", orbID)
	if s.orbState(orbID) != orbStateReady {
		// 还没就绪：就绪事件照常启动（维护标记已撤）
		return
	}
	s.go_(func(ctx context.Context) {
		rows, err := s.st.Q.ListThreadsByOrb(ctx, &orbID)
		if err != nil {
			slog.Warn("threads: 回收取消后读取 orb 线程失败", "orb", orbID, "err", err)
			return
		}
		s.startOrbThreads(ctx, rows)
	})
}

// CancelReclaim 在主人经线程以外的入口（文件、改动、服务、桌面、portal）改动 orb 时取消它正在进行的回收，见 abortReclaim。
func (s *Service) CancelReclaim(ctx context.Context, orbID string) { s.abortReclaim(ctx, orbID) }

// releaseArchive 在线程删除后释放它引用的工作区归档（没有别的线程再引用时；与 releaseOrb 对称）。
func (s *Service) releaseArchive(ctx context.Context, archiveID *string) {
	if s.reclaimer == nil || archiveID == nil || *archiveID == "" {
		return
	}
	s.reclaimer.ReleaseIfUnused(ctx, *archiveID)
}
