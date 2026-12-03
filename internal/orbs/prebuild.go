package orbs

// 项目快照后台预构建（M35，docs/plan-m35.md）：基线前进、快照缺失或血统将到期时，由不绑定线程的构建 orb
// （pool_state = prebuild）制作项目快照；开启后用户线程的 orb 不再发布快照（见 projsnap.go publisher）。
//
// 构建 orb 走与任何项目 orb 相同的 spawn → setup → 拍快照（afterSetupSnapshot）→ ready 路径；进 ready 即构建结束，
// 按项目预热台数转为 idle 池 orb 或回收（D2）。对账只在 Run 的循环里串行执行；状态持久化在 project_prebuilds，
// 重启后 min_interval 与失败退避不清零。

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"sort"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// Baseline 是预构建读取项目基线的能力（*repos.Service 实现）。
type Baseline interface {
	// BaselineSHA 返回控制面读到的基线提交与读取时间（毫秒）；读不到时 ok = false。
	BaselineSHA(ctx context.Context, projectID string) (sha string, readAt int64, ok bool, err error)
	// BaselineCompatible 报告从 old 到 new 能否在 old 的快照上增量刷新（快进且 setup 输入不变）。
	BaselineCompatible(ctx context.Context, projectID, old, new string) (bool, error)
	// Kick 让项目镜像尽快同步一次。
	Kick(projectID string)
}

// SetBaseline 设置基线来源（在服务对外可用之前调用）。
func (s *Service) SetBaseline(b Baseline) { s.baseline = b }

// PrebuildKick 立即触发一次预构建对账（容量 1，合并重复触发）。
func (s *Service) PrebuildKick() {
	select {
	case s.prebuildKick <- struct{}{}:
	default:
	}
}

// SnapshotConfig 返回当前生效的快照配置（含预构建；运维参数覆盖之后的值）。
func (s *Service) SnapshotConfig() config.Snapshots { return s.snapCfg() }

// PrebuildStatus 把预构建状态行转换成 API 形态（不含 providerName）。readyCommit 是同键就绪快照的 base_commit
// （没有就绪快照时为空）；状态的判断与 prebuildProject 的闸门一致。
func PrebuildStatus(r db.ProjectPrebuild, readyCommit string, cfg config.Prebuild, now int64) apigen.ProjectPrebuild {
	out := apigen.ProjectPrebuild{
		ProviderID: r.ProviderID, Type: r.Type, State: apigen.ProjectPrebuildStateIdle,
		OrbID: r.OrbID, StartedAt: r.StartedAt, LastError: r.LastError,
	}
	if r.TargetSha != "" {
		out.TargetCommit = &r.TargetSha
	}
	switch {
	case r.OrbID != nil:
		out.State = apigen.ProjectPrebuildStateBuilding
	case r.FailedSha != nil && *r.FailedSha == r.TargetSha && r.BackoffUntil != nil && now < *r.BackoffUntil:
		out.State, out.NextAt = apigen.ProjectPrebuildStateBackoff, r.BackoffUntil
	case r.TargetSha != "" && r.TargetSha != readyCommit:
		out.State = apigen.ProjectPrebuildStateWaiting
		next := int64(0)
		if r.SeenAt != nil {
			next = *r.SeenAt + cfg.Debounce.D().Milliseconds()
		}
		if r.StartedAt != nil {
			next = max(next, *r.StartedAt+cfg.MinInterval.D().Milliseconds())
		}
		if next > now {
			out.NextAt = &next
		}
	}
	return out
}

// 构建原因（写进构建 orb 的事件备注）。
const (
	prebuildMiss    = "miss"    // 没有就绪快照
	prebuildAdvance = "advance" // 基线前进，增量构建
	prebuildRenew   = "renew"   // 血统将到期或刷新次数将用尽，从基础镜像续期（不退役旧快照）
	prebuildConfig  = RetireConfigChanged
	prebuildSetup   = RetireSetupChanged
)

// prebuildStuckSlack 是构建 orb 的最长存活时间在两次 SetupTimeout 之外的余量（setup、快照任务各一次）。
const prebuildStuckSlack = snapshotPrepareTimeout + 5*time.Minute

// prebuildCounts 是进行中的构建 orb 计数（全局与按 provider）。
type prebuildCounts struct {
	total      int
	byProvider map[string]int
}

// prebuildReconcile 是预构建对账：先清理失联或超时的构建，再为每个合格的项目决定要不要建、从哪里建。
func (s *Service) prebuildReconcile(ctx context.Context) {
	s.sweepPrebuilds(ctx)
	cfg := s.snapCfg()
	if !cfg.Enabled || !cfg.Prebuild.Enabled {
		return
	}
	counts, err := s.countPrebuilds(ctx)
	if err != nil {
		slog.Warn("预构建对账失败", "err", err)
		return
	}
	archived := false
	projects, err := s.st.Q.ListProjects(ctx, &archived)
	if err != nil {
		slog.Warn("预构建对账失败", "err", err)
		return
	}
	sort.Slice(projects, func(i, j int) bool { return projects[i].ID < projects[j].ID })
	for i := range projects {
		s.prebuildProject(ctx, &projects[i], &counts)
	}
}

// countPrebuilds 统计进行中（未失效）的构建 orb。
func (s *Service) countPrebuilds(ctx context.Context) (prebuildCounts, error) {
	c := prebuildCounts{byProvider: map[string]int{}}
	rows, err := s.st.Q.ListPoolOrbs(ctx, nil)
	if err != nil {
		return c, err
	}
	for _, o := range rows {
		if derefStr(o.PoolState) == PoolPrebuild && !poolDead(o.State) {
			c.total++
			c.byProvider[o.ProviderID]++
		}
	}
	return c, nil
}

// sweepPrebuilds 结束失联的构建与回收孤儿构建 orb：
//   - 记录指向的 orb 已删除或失效、已不是构建 orb：结束记录；
//   - 构建 orb 已进 ready（进 ready 即构建结束，runPhase 的收尾没做完，例如进程在两步之间退出）：结束记录并回收；
//   - 超过最长存活时间：结束记录并回收；
//   - 存活的构建 orb 没有任何记录指向它（不该出现：登记与建 orb 同一事务，见 insertOrb）：回收，不让它占并发名额。
func (s *Service) sweepPrebuilds(ctx context.Context) {
	rows, err := s.st.Q.ListRunningProjectPrebuilds(ctx)
	if err != nil {
		slog.Warn("预构建清理失败", "err", err)
		return
	}
	now := s.nowMs()
	stuck := (2*s.cfg.SetupTimeout + prebuildStuckSlack).Milliseconds()
	tracked := map[string]bool{}
	for _, r := range rows {
		orbID := derefStr(r.OrbID)
		tracked[orbID] = true
		o, err := s.st.Q.GetOrb(ctx, orbID)
		switch {
		case errors.Is(err, sql.ErrNoRows) || (err == nil && (o.DeletedAt != nil || poolDead(o.State))):
			s.endPrebuild(ctx, orbID, "构建 orb 已失效")
		case err != nil:
			slog.Warn("读取构建 orb 失败", "orb", orbID, "err", err)
		case derefStr(o.PoolState) != PoolPrebuild:
			// 已转为 idle 或进入回收：结束标记在 runPhase 里没写成
			s.endPrebuild(ctx, orbID, "构建结束但没有发布快照（原因见 orb 事件）")
		case o.State == StateReady:
			s.endPrebuild(ctx, orbID, "构建结束但没有发布快照（原因见 orb 事件）")
			s.retirePoolOrb(ctx, orbID, PoolPrebuild, "prebuild_done")
		case r.StartedAt != nil && now-*r.StartedAt >= stuck:
			slog.Warn("预构建超时，回收构建 orb", "orb", orbID, "project", r.ProjectID)
			s.endPrebuild(ctx, orbID, "构建超时")
			s.retirePoolOrb(ctx, orbID, PoolPrebuild, "prebuild_stuck")
		}
	}
	orbs, err := s.st.Q.ListPoolOrbs(ctx, nil)
	if err != nil {
		slog.Warn("预构建清理失败", "err", err)
		return
	}
	for _, o := range orbs {
		if derefStr(o.PoolState) == PoolPrebuild && !poolDead(o.State) && !tracked[o.ID] {
			slog.Warn("回收没有构建记录的构建 orb", "orb", o.ID, "project", derefStr(o.ProjectID))
			s.retirePoolOrb(ctx, o.ID, PoolPrebuild, "prebuild_orphan")
		}
	}
}

// prebuildProject 按 docs/plan-m35.md 第 4 节的决策表与闸门处理一个项目的默认目标（D1）。
func (s *Service) prebuildProject(ctx context.Context, prj *db.Project, counts *prebuildCounts) {
	if derefStr(prj.RepoUrl) == "" && !prj.Hosted {
		return
	}
	t, err := s.resolveTarget(ctx, CreateParams{ProjectID: prj.ID})
	if err != nil || !s.snapshotsOn(t.prj, t.prov) {
		return
	}
	now := s.now()
	nowMs := now.UnixMilli()
	if t.prov.LeaseUntil == nil || *t.prov.LeaseUntil <= nowMs {
		return // provider 离线
	}
	last, err := s.st.Q.MaxThreadCreatedAtByProject(ctx, prj.ID)
	if err != nil || last < now.Add(-s.cfg.Pool.ActiveWindow.D()).UnixMilli() {
		return // 冷项目不占资源
	}
	hash, err := s.configHash(ctx, s.st.Q, *prj, t.prov, t.typ)
	if err != nil {
		slog.Warn("预构建：计算配置哈希失败", "project", prj.ID, "err", err)
		return
	}
	key := db.GetProjectPrebuildParams{ProjectID: prj.ID, ProviderID: t.prov.ID, Type: t.typ}
	row, err := s.st.Q.GetProjectPrebuild(ctx, key)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		slog.Warn("预构建：读取状态失败", "project", prj.ID, "err", err)
		return
	}
	if row.OrbID != nil {
		return // 构建进行中
	}
	building, err := s.st.Q.HasBuildingProjectSnapshot(ctx, db.HasBuildingProjectSnapshotParams{ProjectID: prj.ID, ProviderID: t.prov.ID, Type: t.typ})
	if err != nil || building {
		return // 别的 orb 正在拍这个键
	}
	ready, err := s.st.Q.GetReadyProjectSnapshot(ctx, db.GetReadyProjectSnapshotParams{ProjectID: prj.ID, ProviderID: t.prov.ID, Type: t.typ})
	hasReady := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		slog.Warn("预构建：读取项目快照失败", "project", prj.ID, "err", err)
		return
	}

	// 基线读数
	sha, readAt, ok := "", int64(0), false
	if s.baseline != nil {
		var berr error
		sha, readAt, ok, berr = s.baseline.BaselineSHA(ctx, prj.ID)
		if berr != nil {
			slog.Warn("预构建：读取基线失败", "project", prj.ID, "err", berr)
			ok = false
		}
		s.prebuildSync(prj.ID, ok, readAt, now)
	}
	seenAt := row.SeenAt
	if ok && sha != row.TargetSha {
		if err := s.st.Q.ObserveProjectPrebuildTarget(ctx, db.ObserveProjectPrebuildTargetParams{
			ProjectID: prj.ID, ProviderID: t.prov.ID, Type: t.typ, TargetSha: sha, SeenAt: nowMs,
		}); err != nil {
			slog.Warn("预构建：记录基线失败", "project", prj.ID, "err", err)
			return
		}
		seenAt = &nowMs
	}

	// 决策表（按序匹配）
	cfg := s.snapCfg()
	renewDue := hasReady && (nowMs-ready.LineageAt >= (cfg.MaxAge.D()-cfg.Prebuild.RenewBefore.D()).Milliseconds() ||
		ready.Depth >= int64(cfg.MaxDepth))
	fromBase, reason := false, ""
	switch {
	case !hasReady:
		if s.prebuildFast(ctx, prj.ID, row, hash, sha, ok) {
			return
		}
		fromBase, reason = true, prebuildMiss
	case ready.ConfigHash != hash:
		s.retireSnapshot(ctx, ready.ID, RetireConfigChanged)
		fromBase, reason = true, prebuildConfig
	case !ok || ready.ReadyAt == nil || readAt <= *ready.ReadyAt || sha == ready.BaseCommit || ready.BaseCommit == "":
		// 读不到基线、读数不新鲜（早于快照）、基线未变，或快照没记下提交（无从比较，也不能当作回滚退役）：只看续期
		if !renewDue {
			return
		}
		fromBase, reason = true, prebuildRenew
	default:
		compat, err := s.baseline.BaselineCompatible(ctx, prj.ID, ready.BaseCommit, sha)
		if err != nil {
			slog.Warn("预构建：判断基线兼容失败", "project", prj.ID, "err", err)
			return
		}
		switch {
		case !compat:
			// 回滚、分叉、setup 输入变化或判断不了：立即退役，之后的新线程从干净的基础镜像起
			s.retireSnapshot(ctx, ready.ID, RetireSetupChanged)
			fromBase, reason = true, prebuildSetup
		case renewDue || ready.Depth+1 > int64(cfg.MaxDepth):
			fromBase, reason = true, prebuildRenew
		default:
			reason = prebuildAdvance
		}
	}

	// 闸门
	pb := cfg.Prebuild
	if ok && seenAt != nil && nowMs < *seenAt+pb.Debounce.D().Milliseconds() {
		return
	}
	if row.StartedAt != nil && nowMs < *row.StartedAt+pb.MinInterval.D().Milliseconds() {
		return
	}
	target := ""
	if ok {
		target = sha
	}
	if row.FailedSha != nil && *row.FailedSha == target && row.BackoffUntil != nil && nowMs < *row.BackoffUntil {
		return
	}
	if counts.total >= pb.MaxTotal || counts.byProvider[t.prov.ID] >= pb.MaxConcurrent {
		return
	}

	// 构建记录与 orb、spawn 任务同一事务写入（insertOrb）：不存在「orb 已在跑、记录没指向它」的中间状态
	orb, cerr := s.Create(ctx, CreateParams{ProjectID: prj.ID, Prebuild: true, FromBase: fromBase, PrebuildTarget: target})
	if cerr != nil {
		slog.Warn("预构建：新建构建 orb 失败", "project", prj.ID, "err", cerr)
		// 创建失败也记开建时间：min_interval 照样约束重试
		if err := s.st.Q.StartProjectPrebuild(ctx, db.StartProjectPrebuildParams{
			ProjectID: prj.ID, ProviderID: t.prov.ID, Type: t.typ, StartedAt: nowMs, StartedSha: &target,
		}); err != nil {
			slog.Warn("预构建：记录开建失败", "project", prj.ID, "err", err)
		}
		return
	}
	counts.total++
	counts.byProvider[t.prov.ID]++
	slog.Info("开始预构建项目快照", "orb", orb.ID, "project", prj.ID, "reason", reason, "fromBase", fromBase, "target", target)
	s.noteOrb(ctx, orb.ID, map[string]any{"prebuild": reason, "fromBase": fromBase, "target": target})
}

// prebuildSync 在基线读数过旧（或读不到）时踢一次镜像同步，同一项目至多每 poll_interval 一次。托管项目的读数
// 总是当前时间，Kick 对它也是空操作。
func (s *Service) prebuildSync(projectID string, ok bool, readAt int64, now time.Time) {
	poll := s.snapCfg().Prebuild.PollInterval.D()
	if ok && now.UnixMilli()-readAt < poll.Milliseconds() {
		return
	}
	if last, seen := s.prebuildSynced[projectID]; seen && now.Sub(last) < poll {
		return
	}
	s.prebuildSynced[projectID] = now
	s.baseline.Kick(projectID)
}

// prebuildFast 报告上一次从基础镜像构建因 setup 短于 min_setup 没有发布、且此后配置哈希与 setup 输入都没变：
// 这时再建也拍不出快照，不必每隔 min_interval 空建一次。
func (s *Service) prebuildFast(ctx context.Context, projectID string, row db.ProjectPrebuild, hash, sha string, ok bool) bool {
	if row.FastHash == nil || *row.FastHash != hash {
		return false
	}
	fastSha := derefStr(row.FastSha)
	switch {
	case !ok || fastSha == sha:
		return true // 读不到基线时沿用上次的结论
	case fastSha == "":
		return false
	}
	compat, err := s.baseline.BaselineCompatible(ctx, projectID, fastSha, sha)
	return err == nil && compat
}

// markPrebuildFast 记下构建 orb 的 setup 短于 min_setup、没有发布（见 prebuildFast）。
func (s *Service) markPrebuildFast(ctx context.Context, orbID, hash, sha string) {
	if err := s.st.Q.MarkProjectPrebuildFast(ctx, db.MarkProjectPrebuildFastParams{FastHash: &hash, FastSha: &sha, OrbID: &orbID}); err != nil {
		slog.Warn("记录预构建结果失败", "orb", orbID, "err", err)
	}
}

// endPrebuild 结束构建 orb 的构建记录：发布过快照即成功（清掉以前的失败），否则以 msg 记为失败并让开建时的目标
// 提交进入退避。重复调用无操作。
func (s *Service) endPrebuild(ctx context.Context, orbID, msg string) {
	published, err := s.st.Q.SnapshotPublishedFromOrb(ctx, &orbID)
	if err != nil {
		slog.Warn("查询预构建结果失败，按失败处理", "orb", orbID, "err", err)
	}
	s.endPrebuildAs(ctx, orbID, !published, msg)
}

// endPrebuildAs 以给定结果结束构建记录。
func (s *Service) endPrebuildAs(ctx context.Context, orbID string, failed bool, msg string) {
	p := db.EndProjectPrebuildParams{Failed: failed, OrbID: &orbID}
	if failed {
		until := s.now().Add(s.snapCfg().Prebuild.FailureBackoff.D()).UnixMilli()
		p.BackoffUntil, p.LastError = &until, &msg
	}
	n, err := s.st.Q.EndProjectPrebuild(ctx, p)
	if err != nil {
		slog.Warn("结束预构建记录失败", "orb", orbID, "err", err)
		return
	}
	if n > 0 {
		slog.Info("预构建结束", "orb", orbID, "failed", failed, "error", msg)
		s.PrebuildKick() // 基线可能在构建期间又前进了
	}
}

// failPrebuild 处理构建 orb 的 setup 失败：结束记录（失败退避）并回收它。
func (s *Service) failPrebuild(ctx context.Context, orbID, msg string) {
	s.endPrebuildAs(ctx, orbID, true, "setup 失败："+msg)
	s.retirePoolOrb(ctx, orbID, PoolPrebuild, "setup_failed")
}

// prebuildKeep 报告构建结束的 orb 是否转为 idle 池 orb（D2）：项目要预热、这台 orb 与预热目标同 provider、类型与
// 配置哈希，且项目与全局的池都还没满。
func (s *Service) prebuildKeep(ctx context.Context, orb db.Orb) bool {
	if orb.ProjectID == nil {
		return false
	}
	prj, err := s.st.Q.GetProject(ctx, *orb.ProjectID)
	if err != nil {
		return false
	}
	pl := s.planPool(ctx, &prj, s.now())
	if pl.want == 0 || orb.ProviderID != pl.t.prov.ID || orb.Type != pl.t.typ {
		return false
	}
	cur, err := s.Get(ctx, orb.ID)
	if err != nil || derefStr(cur.ConfigHash) != pl.hash {
		return false
	}
	rows, err := s.st.Q.ListPoolOrbs(ctx, nil)
	if err != nil {
		return false
	}
	mine, total := 0, 0
	for _, o := range rows {
		if IsRunner(o) || !poolUsable(o) || poolDead(o.State) {
			continue
		}
		total++
		if derefStr(o.ProjectID) == prj.ID {
			mine++
		}
	}
	return mine < pl.want && total < s.cfg.Pool.MaxTotal
}
