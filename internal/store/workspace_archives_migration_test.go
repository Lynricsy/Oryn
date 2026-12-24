package store

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// TestWorkspaceArchivesMigration 覆盖 0101：Down 删表删列、Up 重建（up / down / up 往返，带数据）；已有行的新列默认值
// （sandboxes.purpose = agent，threads.workspace_archive_id 与 swap_ops.archive_id 为 NULL）；purpose / state 的 CHECK；
// 归档状态按期望值条件推进；删盘提交挂线程、恢复改绑 CAS、释放清引用；总量与到期列表；回收候选口径与排除集。
func TestWorkspaceArchivesMigration(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	p := githubProvider(t, s)
	exec := func(q string, args ...any) error {
		_, err := s.DB.ExecContext(ctx, q, args...)
		return err
	}
	schema := func() (tables, cols int) {
		return queryInt(ctx, t, s, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'workspace_archives'`),
			queryInt(ctx, t, s, `SELECT (SELECT COUNT(*) FROM pragma_table_info('threads') WHERE name = 'workspace_archive_id')
				+ (SELECT COUNT(*) FROM pragma_table_info('swap_ops') WHERE name = 'archive_id')
				+ (SELECT COUNT(*) FROM pragma_table_info('sandboxes') WHERE name = 'purpose')`)
	}

	downTo(ctx, t, p, 100)
	tables, cols := schema()
	assert.Zero(t, tables+cols, "Down 删表与三列")
	require.NoError(t, exec(`INSERT INTO providers (id, name, token_hash, created_at) VALUES ('prov_1', 'p', 'h', 1)`))
	orb := func(id, state string, extra string) {
		t.Helper()
		require.NoError(t, exec(`INSERT INTO orbs (id, provider_id, type, cpus, memory_mb, image, state, state_changed_at, token_hash, created_at)
			VALUES (?, 'prov_1', 'small', 1, 1, '', ?, 1, ?, 1)`, id, state, "t-"+id))
		if extra != "" {
			require.NoError(t, exec(`UPDATE orbs SET `+extra+` WHERE id = ?`, id))
		}
	}
	everReady := func(id string) {
		t.Helper()
		require.NoError(t, exec(`INSERT INTO orb_events (orb_id, ts, from_state, to_state, detail) VALUES (?, 1, 'starting', 'ready', '')`, id))
	}
	thread := func(id, orbID, kind string, lastMsg any, archived any) {
		t.Helper()
		require.NoError(t, exec(`INSERT INTO threads (id, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind, orb_id,
			last_message_at, archived_at) VALUES (?, 'auto', 'idle', 0, 'd', 1, 1, ?, ?, ?, ?)`, id, kind, orbID, lastMsg, archived))
	}
	orb("orb-a", "stopped", "")
	orb("orb-sbx", "ready", "sandbox_network = 'none'")
	thread("T-1", "orb-a", "work", 100, nil)
	require.NoError(t, exec(`INSERT INTO swap_ops (id, kind, stage, from_orb_id, target_provider, target_type, requested_by, created_at, updated_at,
		finished_at) VALUES ('swp_old', 'snapshot', 'done', 'orb-a', 'prov_1', 'small', 'owner', 1, 1, 1)`))
	require.NoError(t, exec(`INSERT INTO sandboxes (id, orb_id, owner_orb_id, owner_thread_id, backend, provider_name, type, created_network,
		network, state, idle_sec, last_active_at, hard_deadline, created_at)
		VALUES ('sbx_old', 'orb-sbx', 'orb-a', 'T-1', 'docker', 'p', 'small', 'none', 'none', 'ready', 60, 1, 99, 1)`))

	_, err := p.Up(ctx)
	require.NoError(t, err)
	tables, cols = schema()
	assert.Equal(t, 4, tables+cols)
	sbx, err := s.Q.GetSandbox(ctx, "sbx_old")
	require.NoError(t, err)
	assert.Equal(t, "agent", sbx.Purpose, "已有沙箱的 purpose 默认 agent")
	th, err := s.Q.GetThread(ctx, "T-1")
	require.NoError(t, err)
	assert.Nil(t, th.WorkspaceArchiveID)
	op, err := s.Q.GetSwapOp(ctx, "swp_old")
	require.NoError(t, err)
	assert.Nil(t, op.ArchiveID)
	assert.Error(t, exec(`UPDATE sandboxes SET purpose = 'bogus' WHERE id = 'sbx_old'`), "purpose 的 CHECK")

	// CreateSandbox：purpose 缺省 agent，可显式 restore_check
	orb("orb-sbx2", "ready", "sandbox_network = 'none'")
	require.NoError(t, s.Q.CreateSandbox(ctx, db.CreateSandboxParams{ID: "sbx_probe", OrbID: "orb-sbx2", OwnerOrbID: "orb-a", OwnerThreadID: "",
		Backend: "kvm", ProviderName: "p", Type: "small", CreatedNetwork: "none", Network: "none", IdleSec: 60, LastActiveAt: 1,
		HardDeadline: 99, CreatedAt: 1, Purpose: ptr("restore_check")}))
	sbx, err = s.Q.GetSandbox(ctx, "sbx_probe")
	require.NoError(t, err)
	assert.Equal(t, "restore_check", sbx.Purpose)
	n, err := s.Q.CountLiveSandboxesByOwnerOrb(ctx, "orb-a")
	require.NoError(t, err)
	assert.EqualValues(t, 1, n, "每台 orb 的配额只算 agent 沙箱")
	n, err = s.Q.CountLiveSandboxes(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 2, n, "总量算全部")

	// 归档：exporting → verifying → ready；条件推进
	archive := func(id, orbID, purpose string) {
		t.Helper()
		require.NoError(t, s.Q.CreateWorkspaceArchive(ctx, db.CreateWorkspaceArchiveParams{ID: id, OrbID: orbID, ProviderID: "prov_1",
			Type: "small", GithubIdentity: "agent", Automation: true, Untrusted: true, DesktopState: []byte(`{"profileId":""}`),
			Purpose: purpose, StartedAt: 10}))
	}
	archive("wsa_1", "orb-a", "reclaim")
	a, err := s.Q.GetWorkspaceArchive(ctx, "wsa_1")
	require.NoError(t, err)
	assert.Equal(t, "exporting", a.State)
	assert.True(t, a.Automation)
	assert.True(t, a.Untrusted)
	assert.Equal(t, "agent", a.GithubIdentity)
	assert.Nil(t, a.ProjectID)
	assert.JSONEq(t, `{"profileId":""}`, string(a.DesktopState))
	assert.Error(t, exec(`UPDATE workspace_archives SET state = 'bogus' WHERE id = 'wsa_1'`), "state 的 CHECK")
	assert.Error(t, exec(`UPDATE workspace_archives SET purpose = 'bogus' WHERE id = 'wsa_1'`), "purpose 的 CHECK")
	active, err := s.Q.GetActiveArchiveByOrb(ctx, "orb-a")
	require.NoError(t, err)
	assert.Equal(t, "wsa_1", active.ID)
	n, err = s.Q.MarkWorkspaceArchiveReady(ctx, db.MarkWorkspaceArchiveReadyParams{Now: 20, ID: "wsa_1"})
	require.NoError(t, err)
	assert.Zero(t, n, "exporting 不能直接 ready")
	n, err = s.Q.SetWorkspaceArchiveExported(ctx, db.SetWorkspaceArchiveExportedParams{State: "verifying", SizeBytes: 1000,
		ContentSha256: ptr("abc"), Manifest: []byte(`{"version":1}`), Now: 15, ID: "wsa_1"})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	n, err = s.Q.SetWorkspaceArchiveExported(ctx, db.SetWorkspaceArchiveExportedParams{State: "verifying", SizeBytes: 1, Now: 16, ID: "wsa_1"})
	require.NoError(t, err)
	assert.Zero(t, n, "只从 exporting 推进")
	a, err = s.Q.GetWorkspaceArchive(ctx, "wsa_1")
	require.NoError(t, err)
	assert.Equal(t, "verifying", a.State)
	assert.EqualValues(t, 1000, a.SizeBytes)
	assert.Nil(t, a.ReadyAt, "reclaim 到 verifying 不写 ready_at")
	archive("wsa_t", "orb-a", "transfer")
	n, err = s.Q.SetWorkspaceArchiveExported(ctx, db.SetWorkspaceArchiveExportedParams{State: "ready", SizeBytes: 500, Now: 17, ID: "wsa_t"})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	tr, err := s.Q.GetWorkspaceArchive(ctx, "wsa_t")
	require.NoError(t, err)
	assert.Equal(t, "ready", tr.State)
	require.NotNil(t, tr.ReadyAt)
	assert.EqualValues(t, 17, *tr.ReadyAt, "transfer 导出即 ready")
	archive("wsa_f", "orb-a", "reclaim")
	sum, err := s.Q.SumArchiveBytes(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 1500, sum)
	n, err = s.Q.FailWorkspaceArchive(ctx, db.FailWorkspaceArchiveParams{ErrorCode: "user_activity", Error: ptr("message"), ID: "wsa_f"})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	n, err = s.Q.FailWorkspaceArchive(ctx, db.FailWorkspaceArchiveParams{ErrorCode: "x", ID: "wsa_t"})
	require.NoError(t, err)
	assert.Zero(t, n, "ready 的归档不再 fail")
	failed, err := s.Q.ListArchivesByState(ctx, "failed")
	require.NoError(t, err)
	require.Len(t, failed, 1)
	assert.Equal(t, "user_activity", *failed[0].ErrorCode)

	// 删盘提交：挂上全部线程（含已归档）、ready + 到期
	thread("T-2", "orb-a", "work", 200, 5)
	thread("T-other", "orb-sbx", "work", 1, nil)
	n, err = s.Q.AttachArchiveToOrbThreads(ctx, db.AttachArchiveToOrbThreadsParams{ArchiveID: "wsa_1", OrbID: "orb-a"})
	require.NoError(t, err)
	assert.EqualValues(t, 2, n)
	n, err = s.Q.MarkWorkspaceArchiveReady(ctx, db.MarkWorkspaceArchiveReadyParams{Now: 20, ExpiresAt: ptr(int64(100)), ID: "wsa_1"})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	_, err = s.Q.GetActiveArchiveByOrb(ctx, "orb-a")
	assert.ErrorIs(t, err, sql.ErrNoRows)
	cnt, err := s.Q.CountThreadsByArchive(ctx, "wsa_1")
	require.NoError(t, err)
	assert.EqualValues(t, 2, cnt)
	expired, err := s.Q.ListExpiredArchives(ctx, 99)
	require.NoError(t, err)
	assert.Empty(t, expired)
	expired, err = s.Q.ListExpiredArchives(ctx, 100)
	require.NoError(t, err)
	require.Len(t, expired, 1, "只列有期限的 ready 归档")
	assert.Equal(t, "wsa_1", expired[0].ID)

	// 恢复改绑：只动 orb_id 为空、仍挂着该归档的线程
	n, err = s.Q.RebindArchivedThreadsCAS(ctx, db.RebindArchivedThreadsCASParams{ToOrb: "orb-sbx", UpdatedAt: 30, ArchiveID: "wsa_1"})
	require.NoError(t, err)
	assert.Zero(t, n, "orb 尚未删除（orb_id 非空）时不改绑")
	require.NoError(t, exec(`UPDATE threads SET orb_id = NULL WHERE orb_id = 'orb-a'`))
	require.NoError(t, exec(`DELETE FROM threads WHERE id = 'T-2'`))
	cnt, err = s.Q.CountThreadsByArchive(ctx, "wsa_1")
	require.NoError(t, err)
	n, err = s.Q.RebindArchivedThreadsCAS(ctx, db.RebindArchivedThreadsCASParams{ToOrb: "orb-sbx", UpdatedAt: 30, ArchiveID: "wsa_1"})
	require.NoError(t, err)
	assert.Equal(t, cnt, n, "行数等于同一时刻的计数")
	th, err = s.Q.GetThread(ctx, "T-1")
	require.NoError(t, err)
	assert.Equal(t, "orb-sbx", *th.OrbID)
	assert.Nil(t, th.WorkspaceArchiveID)

	// 释放：清引用、软删
	require.NoError(t, exec(`UPDATE threads SET workspace_archive_id = 'wsa_1' WHERE id = 'T-1'`))
	n, err = s.Q.ClearThreadsArchive(ctx, "wsa_1")
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	n, err = s.Q.SetWorkspaceArchiveDeleted(ctx, db.SetWorkspaceArchiveDeletedParams{Now: 40, ID: "wsa_1"})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	n, err = s.Q.SetWorkspaceArchiveDeleted(ctx, db.SetWorkspaceArchiveDeletedParams{Now: 41, ID: "wsa_1"})
	require.NoError(t, err)
	assert.Zero(t, n)
	sum, err = s.Q.SumArchiveBytes(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 500, sum, "已删除与失败的不计总量")

	// swap_ops.archive_id
	str := func(v string) *string { return &v }
	require.NoError(t, s.Q.CreateSwapOp(ctx, db.CreateSwapOpParams{ID: "swp_r", Kind: "restore", Stage: "create_orb", FromOrbID: str("orb-a"),
		ArchiveID: str("wsa_t"), TargetProvider: "prov_1", TargetType: "small", RequestedBy: "owner", Now: 50}))
	op, err = s.Q.GetSwapOp(ctx, "swp_r")
	require.NoError(t, err)
	assert.Equal(t, "wsa_t", *op.ArchiveID)
	require.NoError(t, s.Q.CreateSwapOp(ctx, db.CreateSwapOpParams{ID: "swp_x", Kind: "transfer", Stage: "export", FromOrbID: str("orb-sbx"),
		TargetProvider: "prov_1", TargetType: "small", RequestedBy: "owner", Now: 50}))
	n, err = s.Q.SetSwapOpArchive(ctx, db.SetSwapOpArchiveParams{ArchiveID: "wsa_t", Now: 51, ID: "swp_x"})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)

	// 回收候选：口径 = max(线程最后消息（含已归档）, orb 最后 agent 活动, orb 创建)；只要 stopped；排除集逐个
	for _, c := range []struct {
		id, state, extra, kind string
		lastMsg                any
		ready                  bool
	}{
		{"c-ok", "stopped", "last_agent_activity_at = 200", "work", 300, true},
		{"c-created", "stopped", "created_at = 5", "work", nil, true},
		{"c-recent", "stopped", "", "work", 900, true},
		{"c-agent", "stopped", "last_agent_activity_at = 800", "work", 50, true},
		{"c-frozen", "frozen", "", "work", 10, true},
		{"c-never", "stopped", "", "work", 10, false},
		{"c-runner", "stopped", "kind = 'runner'", "work", 10, true},
		{"c-box", "stopped", "box = 1", "work", 10, true},
		{"c-computer", "stopped", "computer = 1", "work", 10, true},
		{"c-coord", "stopped", "coordinator = 1", "work", 10, true},
		{"c-sandbox", "stopped", "sandbox_network = 'none'", "work", 10, true},
		{"c-pool", "stopped", "pool_state = 'idle'", "work", 10, true},
		{"c-space", "stopped", "", "space", 10, true},
		{"c-swap", "stopped", "", "work", 10, true},
		{"c-archiving", "stopped", "", "work", 10, true},
		{"c-nothreads", "stopped", "", "", nil, true},
	} {
		orb(c.id, c.state, c.extra)
		if c.ready {
			everReady(c.id)
		}
		if c.kind != "" {
			thread("T-"+c.id, c.id, c.kind, c.lastMsg, nil)
		}
	}
	thread("T-c-ok-archived", "c-ok", "work", 400, 7) // 已归档线程的消息同样计入
	require.NoError(t, exec(`INSERT INTO swap_ops (id, kind, stage, from_orb_id, target_provider, target_type, requested_by, created_at, updated_at)
		VALUES ('swp_c', 'snapshot', 'quiesce', 'c-swap', 'prov_1', 'small', 'owner', 1, 1)`))
	archive("wsa_c", "c-archiving", "reclaim")

	cands, err := s.Q.ListReclaimCandidates(ctx, db.ListReclaimCandidatesParams{Before: 500})
	require.NoError(t, err)
	assert.Equal(t, []db.ListReclaimCandidatesRow{{ID: "c-created", LastActivity: 5}, {ID: "c-ok", LastActivity: 400}}, cands)
	cands, err = s.Q.ListReclaimCandidates(ctx, db.ListReclaimCandidatesParams{Before: 4})
	require.NoError(t, err)
	assert.Empty(t, cands)
	last, err := s.Q.OrbReclaimAt(ctx, "c-frozen")
	require.NoError(t, err)
	assert.EqualValues(t, 10, last, "提示条不要求已停机")
	last, err = s.Q.OrbReclaimAt(ctx, "c-agent")
	require.NoError(t, err)
	assert.EqualValues(t, 800, last)
	for _, id := range []string{"c-never", "c-runner", "c-box", "c-computer", "c-coord", "c-sandbox", "c-pool", "c-space", "c-swap", "c-archiving", "c-nothreads"} {
		_, err = s.Q.OrbReclaimAt(ctx, id)
		assert.ErrorIs(t, err, sql.ErrNoRows, id)
	}

	// 带数据再往返一次。
	downTo(ctx, t, p, 100)
	tables, cols = schema()
	assert.Zero(t, tables+cols)
	_, err = p.Up(ctx)
	require.NoError(t, err)
	tables, cols = schema()
	assert.Equal(t, 4, tables+cols)
}
