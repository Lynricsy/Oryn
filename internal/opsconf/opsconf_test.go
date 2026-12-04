package opsconf_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/opsconf"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func rows(t *testing.T, st *store.Store) []db.ConfigOverride {
	t.Helper()
	rs, err := st.Q.ListConfigOverrides(context.Background())
	require.NoError(t, err)
	return rs
}

func TestApplyAndRevert(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	base := config.DefaultOrynd()
	c, err := opsconf.New(ctx, st, base)
	require.NoError(t, err)
	assert.Equal(t, opsconf.State{Effective: base, YAML: base, Overridden: []string{}}, c.State())

	var calls []config.Orynd
	c.Subscribe(func(o config.Orynd) { calls = append(calls, o) })

	s, err := c.Apply(ctx, opsconf.Patch{"idle.agent_idle": new(int64(600000))})
	require.NoError(t, err)
	assert.Equal(t, 10*time.Minute, c.Current().Idle.AgentIdle.D())
	assert.Equal(t, []string{"idle.agent_idle"}, s.Overridden)
	assert.Equal(t, 10*time.Minute, s.Effective.Idle.AgentIdle.D())
	assert.Equal(t, base.Idle.AgentIdle, s.YAML.Idle.AgentIdle)
	assert.Positive(t, s.UpdatedAt)
	require.Len(t, calls, 1)
	assert.Equal(t, 10*time.Minute, calls[0].Idle.AgentIdle.D())

	// 同一个库重新加载仍是 10m
	c2, err := opsconf.New(ctx, st, base)
	require.NoError(t, err)
	assert.Equal(t, 10*time.Minute, c2.Current().Idle.AgentIdle.D())

	s, err = c.Apply(ctx, opsconf.Patch{"idle.agent_idle": nil})
	require.NoError(t, err)
	assert.Equal(t, base.Idle.AgentIdle, c.Current().Idle.AgentIdle)
	assert.NotNil(t, s.Overridden)
	assert.Empty(t, s.Overridden)
	assert.Zero(t, s.UpdatedAt)
	assert.Empty(t, rows(t, st))
}

func TestApplyBoolAndInvalid(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	base := config.DefaultOrynd()
	c, err := opsconf.New(ctx, st, base)
	require.NoError(t, err)

	_, err = c.Apply(ctx, opsconf.Patch{"idle.wake_on_focus": new(int64(0))})
	require.NoError(t, err)
	assert.False(t, c.Current().Idle.WakeOnFocus)
	assert.Equal(t, []db.ConfigOverride{{Key: "idle.wake_on_focus", Value: "false", UpdatedAt: rows(t, st)[0].UpdatedAt}}, rows(t, st))
	_, err = c.Apply(ctx, opsconf.Patch{"idle.wake_on_focus": nil})
	require.NoError(t, err)

	// 基线总量 40，单个 50 不合法
	before := c.Current()
	_, err = c.Apply(ctx, opsconf.Patch{"snapshots.max_snapshot_gb": new(int64(50))})
	require.ErrorIs(t, err, opsconf.ErrInvalid)
	assert.Equal(t, before, c.Current())
	assert.Empty(t, rows(t, st))

	_, err = c.Apply(ctx, opsconf.Patch{"bogus.key": new(int64(1))})
	require.ErrorIs(t, err, opsconf.ErrInvalid)
}

func TestNewDropsInvalidRows(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	for _, r := range []db.UpsertConfigOverrideParams{
		{Key: "snapshots.max_snapshot_gb", Value: "30", UpdatedAt: 1},
		{Key: "stats.retention.samples", Value: "1000", UpdatedAt: 2},
		{Key: "bogus.key", Value: "1", UpdatedAt: 3},
	} {
		require.NoError(t, st.Q.UpsertConfigOverride(ctx, r))
	}
	base := config.DefaultOrynd()
	c, err := opsconf.New(ctx, st, base)
	require.NoError(t, err)
	assert.Equal(t, 30, c.Current().Snapshots.MaxSnapshotGB)
	assert.Equal(t, base.Stats.Retention.Samples, c.Current().Stats.Retention.Samples)
	s := c.State()
	assert.Equal(t, []string{"snapshots.max_snapshot_gb"}, s.Overridden)
	assert.Equal(t, int64(1), s.UpdatedAt)
	assert.Equal(t, []db.ConfigOverride{{Key: "snapshots.max_snapshot_gb", Value: "30", UpdatedAt: 1}}, rows(t, st))
}

func TestNewDropsOverrideInvalidAgainstBase(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	require.NoError(t, st.Q.UpsertConfigOverride(ctx, db.UpsertConfigOverrideParams{Key: "snapshots.max_snapshot_gb", Value: "30", UpdatedAt: 1}))
	base := config.DefaultOrynd()
	base.Snapshots.MaxTotalGB = 20
	c, err := opsconf.New(ctx, st, base)
	require.NoError(t, err)
	assert.Equal(t, base.Snapshots.MaxSnapshotGB, c.Current().Snapshots.MaxSnapshotGB)
	assert.Empty(t, c.State().Overridden)
	assert.Empty(t, rows(t, st))
}

// M39：workspace 四个键可覆盖、0 合法；reclaim_notice 不小于非 0 的 reclaim_after 被拒。
func TestWorkspaceOverrides(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	base := config.DefaultOrynd()
	c, err := opsconf.New(ctx, st, base)
	require.NoError(t, err)
	var got []config.Workspace
	c.Subscribe(func(o config.Orynd) { got = append(got, o.Workspace) })

	s, err := c.Apply(ctx, opsconf.Patch{
		"workspace.reclaim_after":        new(int64(48 * time.Hour / time.Millisecond)),
		"workspace.reclaim_notice":       new(int64(24 * time.Hour / time.Millisecond)),
		"workspace.archive_retention":    new(int64(720 * time.Hour / time.Millisecond)),
		"workspace.archive_max_total_gb": new(int64(50)),
	})
	require.NoError(t, err)
	want := config.Workspace{
		ReclaimAfter:      config.Duration(48 * time.Hour),
		ReclaimNotice:     config.Duration(24 * time.Hour),
		ArchiveRetention:  config.Duration(720 * time.Hour),
		ArchiveMaxTotalGB: 50,
	}
	assert.Equal(t, want, c.Current().Workspace)
	assert.Equal(t, base.Workspace, s.YAML.Workspace)
	assert.Equal(t, []string{"workspace.archive_max_total_gb", "workspace.archive_retention", "workspace.reclaim_after", "workspace.reclaim_notice"}, s.Overridden)
	assert.Equal(t, []config.Workspace{want}, got)

	// 0 全部合法：永不回收、不提示、跟随线程、不限
	zero := new(int64(0))
	_, err = c.Apply(ctx, opsconf.Patch{
		"workspace.reclaim_after": zero, "workspace.reclaim_notice": zero,
		"workspace.archive_retention": zero, "workspace.archive_max_total_gb": zero,
	})
	require.NoError(t, err)
	assert.Equal(t, config.Workspace{}, c.Current().Workspace)

	// reclaim_after 为 0 时不校验 reclaim_notice
	_, err = c.Apply(ctx, opsconf.Patch{"workspace.reclaim_notice": new(int64(1000 * time.Hour / time.Millisecond))})
	require.NoError(t, err)

	before := c.Current()
	for _, p := range []opsconf.Patch{
		{"workspace.reclaim_after": new(int64(1000 * time.Hour / time.Millisecond))},                                 // 等于 notice
		{"workspace.reclaim_after": new(int64(time.Hour / time.Millisecond))},                                        // 小于 notice
		{"workspace.reclaim_after": nil, "workspace.reclaim_notice": new(int64(168 * time.Hour / time.Millisecond))}, // 等于基线 168h
	} {
		_, err = c.Apply(ctx, p)
		require.ErrorIs(t, err, opsconf.ErrInvalid)
		assert.Equal(t, before, c.Current())
	}

	s, err = c.Apply(ctx, opsconf.Patch{
		"workspace.reclaim_after": nil, "workspace.reclaim_notice": nil,
		"workspace.archive_retention": nil, "workspace.archive_max_total_gb": nil,
	})
	require.NoError(t, err)
	assert.Equal(t, base.Workspace, c.Current().Workspace)
	assert.Empty(t, s.Overridden)
}

func TestParsePatch(t *testing.T) {
	ok := map[string]opsconf.Patch{
		`{"idle":{"agentIdleMs":null}}`:              {"idle.agent_idle": nil},
		`{"idle":{"wakeOnFocus":false}}`:             {"idle.wake_on_focus": new(int64(0))},
		`{"repos":{"maxMirrorGb":7},"snapshots":{}}`: {"repos.max_mirror_gb": new(int64(7))},
		`{"statsRetention":{"samplesMs":86400000}}`:  {"stats.retention.samples": new(int64(86400000))},
		`{"workspace":{"reclaimAfterMs":0,"reclaimNoticeMs":null,"archiveRetentionMs":86400000,"archiveMaxTotalGb":0}}`: {
			"workspace.reclaim_after":        new(int64(0)),
			"workspace.reclaim_notice":       nil,
			"workspace.archive_retention":    new(int64(86400000)),
			"workspace.archive_max_total_gb": new(int64(0)),
		},
		`{}`: {},
	}
	for body, want := range ok {
		got, err := opsconf.ParsePatch([]byte(body))
		require.NoError(t, err, body)
		assert.Equal(t, want, got, body)
	}
	for _, body := range []string{
		`{"idle":{"agentIdleMs":1.5}}`,
		`{"nope":{}}`,
		`{"idle":{"x":1}}`,
		`[]`,
		`null`,
		`{"idle":null}`,
		`{"repos":{"maxMirrorGb":-1}}`,
		`{"repos":{"maxMirrorGb":"5"}}`,
		`{"repos":{"maxMirrorGb":1000001}}`,
		`{"idle":{"wakeOnFocus":1}}`,
		`{"idle":{"agentIdleMs":[1]}}`,
		`{"workspace":{"reclaimAfterMs":-1}}`,
		`{"workspace":{"archiveMaxTotalGb":-1}}`,
		`{"workspace":{"archiveMaxTotalGb":1000001}}`,
	} {
		_, err := opsconf.ParsePatch([]byte(body))
		assert.True(t, errors.Is(err, opsconf.ErrInvalid), body)
	}
}
