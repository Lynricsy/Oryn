package jobs

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 就绪过的 orb 的 spawn：交出去时写明必须已存在；查不到时放回去、到点才再给，间隔越来越长但有上限，不消耗次数；
// 认领后没有回报（provider 重启、租约到期）同样只是等，不算失败。没就绪过的照旧按次数失败。
func TestMissingMachineRetriesLater(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	clock := time.Now()
	f.q.Now = func() time.Time { return clock }
	f.q.MinFreeBytes = func() int64 { return 7 << 30 }
	require.Equal(t, http.StatusOK, f.post(t, "/provider/v1/hello", hello("a"), nil))
	seed := func(id string, ready bool) string {
		_, err := f.st.DB.ExecContext(ctx, `INSERT INTO orbs (id, provider_id, type, cpus, memory_mb, image, state, state_changed_at, token_hash, created_at)
			VALUES (?, ?, 'small', 1, 1, 'i', 'waking', 1, ?, 1)`, id, f.prov.ID, id)
		require.NoError(t, err)
		if ready {
			_, err = f.st.DB.ExecContext(ctx, `INSERT INTO orb_events (orb_id, ts, from_state, to_state, detail) VALUES (?, 1, 'connecting', 'ready', '{}')`, id)
			require.NoError(t, err)
		}
		j, err := f.q.Enqueue(ctx, f.prov.ID, id, OpSpawn, map[string]any{"type": "small"})
		require.NoError(t, err)
		return j.ID
	}
	claim := func() *apigen.ProviderJob {
		t.Helper()
		var res apigen.ProviderClaimResponse
		if f.post(t, "/provider/v1/jobs/claim", apigen.ProviderClaimRequest{InstanceID: "a"}, &res) == http.StatusNoContent {
			return nil
		}
		require.NotEmpty(t, res.Job.ID)
		return &res.Job
	}
	params := func(j *apigen.ProviderJob) (p apigen.JobSpawnParams) {
		raw, err := json.Marshal(j.Params)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, &p))
		return p
	}
	fail := func(j *apigen.ProviderJob, msg string) {
		t.Helper()
		row, err := f.st.Q.GetJob(ctx, j.ID)
		require.NoError(t, err)
		require.NoError(t, f.q.Complete(ctx, f.prov.ID, j.ID, row.ClaimGen, Result{Error: msg}))
	}

	old := seed("orb-old", true)
	var waits []time.Duration
	for range 12 {
		j := claim()
		require.NotNil(t, j)
		assert.Equal(t, old, j.ID)
		assert.Equal(t, new(true), params(j).MustExist)
		assert.Equal(t, new(int64(7<<30)), params(j).MinFreeBytes)
		fail(j, "orb_unavailable: runtime_unreachable: down")
		row, err := f.st.Q.GetJob(ctx, old)
		require.NoError(t, err)
		require.Equal(t, StateQueued, row.State)
		assert.Zero(t, row.Attempt)
		wait := time.UnixMilli(*row.LeaseUntil).Sub(clock)
		waits = append(waits, wait.Round(time.Second))
		clock = clock.Add(wait - 10*time.Millisecond)
		assert.Nil(t, claim(), "没到点不给")
		clock = clock.Add(20 * time.Millisecond)
	}
	assert.Equal(t, 2*time.Second, waits[0])
	assert.IsNonDecreasing(t, waits)
	clock = clock.Add(time.Hour)
	require.NotNil(t, claim())
	for range DefaultMaxAttempts + 1 { // 执行到一半没了音信
		clock = clock.Add(f.q.ClaimLease + time.Second)
		require.NoError(t, f.q.Sweep(ctx))
		row, err := f.st.Q.GetJob(ctx, old)
		require.NoError(t, err)
		require.Equal(t, StateQueued, row.State)
		assert.LessOrEqual(t, time.UnixMilli(*row.LeaseUntil).Sub(clock), time.Minute)
		clock = clock.Add(time.Minute)
		require.NotNil(t, claim())
	}
	row, err := f.st.Q.GetJob(ctx, old)
	require.NoError(t, err)
	require.NoError(t, f.q.Complete(ctx, f.prov.ID, old, row.ClaimGen, Result{Error: "orb_lost: missing: gone"}))
	row, err = f.st.Q.GetJob(ctx, old)
	require.NoError(t, err)
	assert.Equal(t, StateFailed, row.State, "确认不在了：一次就结束")

	seed("orb-new", false)
	for range DefaultMaxAttempts {
		j := claim()
		require.NotNil(t, j)
		assert.Equal(t, new(false), params(j).MustExist)
		fail(j, "docker create: boom")
	}
	assert.Nil(t, claim())
}
