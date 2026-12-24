package orbs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// View 把 orb 行转换成 API 形态：附 provider 名、挂在其上的线程、失败原因、最近一次 setup / resume 运行，
// 以及服务镜像与 portal（orb 已删除时省略）。runner 的 orb 带 kind = runner 与最近一次上报的特性；
// 活动 link 的特性不在这里（本函数只读库），由调用方用 Service.LiveFeatures 覆盖。
// REST（GET orbs…）与实时推送（WS `orb`、thread.snapshot）共用这一个转换。
func View(ctx context.Context, q *db.Queries, o db.Orb) (apigen.Orb, error) {
	var data viewData
	ids, err := q.ListThreadIDsByOrb(ctx, &o.ID)
	if err != nil {
		return apigen.Orb{}, err
	}
	data.threads = ids
	p, err := q.GetProvider(ctx, o.ProviderID)
	if err == nil {
		data.provider = providerView{name: &p.Name, types: ProviderTypes(p)}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return apigen.Orb{}, err
	}
	if !IsRunner(o) && !o.Coordinator {
		login, err := q.GetOrbGithubLogin(ctx, o.ID)
		if err == nil {
			data.login = &login
		} else if !errors.Is(err, sql.ErrNoRows) {
			return apigen.Orb{}, err
		}
	}
	for _, ph := range []apigen.SetupPhase{apigen.SetupPhaseSetup, apigen.SetupPhaseResume} {
		row, err := q.LatestOrbSetupRun(ctx, db.LatestOrbSetupRunParams{OrbID: o.ID, Phase: string(ph)})
		if err == nil {
			data.addRun(db.ListOrbSetupRunsRow(row))
		} else if !errors.Is(err, sql.ErrNoRows) {
			return apigen.Orb{}, err
		}
	}
	if o.State != StateDeleted {
		if data.services, err = q.ListOrbServices(ctx, o.ID); err != nil {
			return apigen.Orb{}, err
		}
		if len(data.services) > 0 {
			if data.shares, err = q.ListPortalSharesByOrb(ctx, o.ID); err != nil {
				return apigen.Orb{}, err
			}
		}
		if data.desktops, err = q.ListOrbDesktops(ctx, o.ID); err != nil {
			return apigen.Orb{}, err
		}
	}
	return data.view(ctx, q, o)
}

type providerView struct {
	name  *string
	types []apigen.OrbType
}

type viewData struct {
	threads       []string
	provider      providerView
	login         *string
	setup, resume *apigen.OrbSetupRun
	services      []db.OrbService
	shares        []db.PortalShare
	desktops      []db.OrbDesktop
}

func (d *viewData) addRun(row db.ListOrbSetupRunsRow) {
	run := SetupRunView(row)
	if run.Phase == apigen.SetupPhaseSetup {
		d.setup = &run
	} else {
		d.resume = &run
	}
}

func (d *viewData) view(ctx context.Context, q *db.Queries, o db.Orb) (apigen.Orb, error) {
	if d.threads == nil {
		d.threads = []string{}
	}
	v := apigen.Orb{
		ID: o.ID, ProviderID: o.ProviderID, Type: o.Type, Cpus: float32(o.Cpus), MemoryMB: int(o.MemoryMb),
		Image: o.Image, ProjectID: o.ProjectID, State: apigen.OrbState(o.State), StateChangedAt: o.StateChangedAt,
		SnapshotOf: o.SnapshotOf, LastAgentActivityAt: o.LastAgentActivityAt, LastUserInteractionAt: o.LastUserInteractionAt,
		OrbdVersion: o.OrbdVersion, AgentVersion: o.AgentVersion, CreatedAt: o.CreatedAt, DeletedAt: o.DeletedAt,
		ThreadIds: d.threads, ProviderName: d.provider.name, GithubLogin: d.login, LastSetup: d.setup, LastResume: d.resume,
	}
	if o.Coordinator {
		yes := true
		v.Coordinator = &yes
	}
	if o.Automation {
		v.Automation = new(true)
	}
	if o.Computer == 1 {
		v.Computer = new(true)
	}
	if o.Box == 1 {
		v.Box = new(true)
	}
	if IsSandbox(o) {
		v.Sandbox = new(true)
	}
	if IsRunner(o) {
		v.Kind = new(apigen.OrbKindRunner)
		r, err := q.GetRunnerByOrb(ctx, o.ID)
		switch {
		case err == nil:
			v.Features = parseFeatures(r.Features)
		case !errors.Is(err, sql.ErrNoRows):
			return apigen.Orb{}, err
		}
	}
	for _, t := range d.provider.types {
		if t.Name == o.Type && slices.Contains(t.Features, FeatureDocker) {
			v.NestedDocker = new(true)
			break
		}
	}
	// 预热池状态：retiring 不对外暴露（只给出 warming / idle / claimed / prebuild）
	switch ps := derefStr(o.PoolState); ps {
	case PoolWarming, PoolIdle, PoolClaimed, PoolPrebuild:
		v.Pool = new(apigen.OrbPoolState(ps))
	}
	if o.SnapshotOf != nil && *o.SnapshotOf != "" {
		kind := apigen.OrbSnapshotKindFork
		if _, err := q.GetProjectSnapshot(ctx, *o.SnapshotOf); err == nil {
			kind = apigen.OrbSnapshotKindProject
		} else if !errors.Is(err, sql.ErrNoRows) {
			return apigen.Orb{}, err
		} else if swap, err := q.IsSwapSnapshot(ctx, *o.SnapshotOf); err != nil {
			return apigen.Orb{}, err
		} else if swap {
			// M37：热换受理时生成、记在 swap_ops.snapshot_id 的快照
			kind = apigen.OrbSnapshotKindSwap
		}
		v.SnapshotKind = &kind
	}
	if o.State == StateFailed {
		reason, err := FailureReason(ctx, q, o.ID)
		if err != nil {
			return apigen.Orb{}, err
		}
		if reason != "" {
			v.FailureReason = &reason
		}
	}
	var err error
	if v.Missing, err = Missing(ctx, q, o); err != nil {
		return apigen.Orb{}, err
	}
	if o.Rescue != nil && o.State != StateDeleted {
		var r apigen.JobRescue
		if err := json.Unmarshal([]byte(*o.Rescue), &r); err != nil {
			return apigen.Orb{}, err
		}
		if r.Until > time.Now().UnixMilli() {
			v.Rescue = &r
		}
	}
	if o.State != StateDeleted {
		v.Services, v.Portals = serviceViews(o.ID, d.services, d.shares, time.Now().UnixMilli())
		if len(d.desktops) > 0 && d.desktops[0].Screen == MainScreen {
			if v.Desktop, err = desktopView(ctx, q, d.desktops[0]); err != nil {
				return apigen.Orb{}, err
			}
		}
		// 控制状态与应用 / 窗口只在 orb 运行时有意义：冻结 / 停机后镜像停在最后一次上报，不再对外给出
		if v.Desktop != nil && o.State != StateReady {
			v.Desktop.Control, v.Desktop.Apps, v.Desktop.Windows = nil, nil, nil
		}
		// 助手的电脑与 box 的转发器固定直连，出口不可选
		if v.Desktop != nil && v.Desktop.Proxy != nil && !DesktopProxyKind(o) {
			v.Desktop.Proxy.Supported = false
		}
		// M45：共享电脑上的每块屏（main 一项复用上面裁剪过的 Orb.desktop）
		if v.Screens, err = screenViews(ctx, q, o, v.Desktop, d.desktops); err != nil {
			return apigen.Orb{}, err
		}
	}
	return v, nil
}

// SetupRunView 把 orb_setup_runs 行（不含日志）转换成 API 形态。
func SetupRunView(r db.ListOrbSetupRunsRow) apigen.OrbSetupRun {
	return apigen.OrbSetupRun{
		ID: r.ID, OrbID: r.OrbID, Phase: apigen.SetupPhase(r.Phase), Trigger: apigen.SetupTrigger(r.Trigger),
		StartedAt: r.StartedAt, FinishedAt: r.FinishedAt, Ok: r.Ok != 0, SetupRan: r.SetupRan != 0,
		Error: r.Error, DurationMs: r.DurationMs, HasRepoScript: r.HasRepoScript != 0, HasProjectScript: r.HasProjectScript != 0,
		Prepared: new(r.Prepared), BaseCommit: r.BaseCommit,
	}
}

// FailureReason 返回导致 orb 进入 failed 的原因：最近一条 to_state=failed 的 orb_events.detail.reason，
// 没有则取 detail.error（任务失败），再没有则为空。
func FailureReason(ctx context.Context, q *db.Queries, orbID string) (string, error) {
	detail, err := q.GetLatestOrbFailureEvent(ctx, orbID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return ParseFailureDetail(detail), nil
}

// ParseFailureDetail 从 orb_events.detail JSON 解析失败原因（reason 优先，其次 error）。
func ParseFailureDetail(detail string) string {
	if detail == "" {
		return ""
	}
	var d struct {
		Reason string `json:"reason"`
		Error  string `json:"error"`
	}
	_ = json.Unmarshal([]byte(detail), &d)
	if d.Reason != "" {
		return d.Reason
	}
	return d.Error
}
