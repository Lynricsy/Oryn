package ownermem_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// TestJobs：M16 记忆未启用时两条都未启用；启用后整理的下次 = 上次 + 24 小时，上次整理出错算失败。不请求 Hindsight。
func TestJobs(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, false)
	e.enable(t, "Ling")
	jobs, err := e.svc.Jobs(ctx)
	require.NoError(t, err)
	require.Len(t, jobs, 2)
	assert.Equal(t, "memory.retain", jobs[0].ID)
	assert.Equal(t, apigen.SystemJobMemoryRetain, jobs[0].Kind)
	assert.Equal(t, 300, *jobs[0].EverySeconds)
	assert.Equal(t, "memory.curate", jobs[1].ID)
	assert.Equal(t, apigen.SystemJobMemoryCurate, jobs[1].Kind)
	assert.Equal(t, 86400, *jobs[1].EverySeconds)
	for _, j := range jobs {
		assert.False(t, j.Enabled, j.ID)
		assert.Nil(t, j.NextRunAt, j.ID)
		assert.Nil(t, j.LastRunAt, j.ID)
		assert.Nil(t, j.LastStatus, j.ID)
	}

	e2 := newEnv(t, true)
	e2.enable(t, "Ling")
	at := e2.now.Add(-time.Hour).UnixMilli()
	cur := `{"at":1799996400000,"error":"reflect timed out"}`
	require.NoError(t, e2.st.Q.SetOwnerMemoryCuration(ctx, db.SetOwnerMemoryCurationParams{LastCuratedAt: &at, LastCuration: &cur}))
	e2.hs.mu.Lock()
	e2.hs.down = true // Jobs 只读库：Hindsight 不可用不影响
	e2.hs.mu.Unlock()
	jobs, err = e2.svc.Jobs(ctx)
	require.NoError(t, err)
	require.Len(t, jobs, 2)
	assert.True(t, jobs[0].Enabled)
	assert.Nil(t, jobs[0].LastStatus, "还没写入过")
	c := jobs[1]
	assert.True(t, c.Enabled)
	require.NotNil(t, c.LastRunAt)
	assert.Equal(t, at, *c.LastRunAt)
	require.NotNil(t, c.NextRunAt)
	assert.Equal(t, at+24*time.Hour.Milliseconds(), *c.NextRunAt)
	require.NotNil(t, c.LastStatus)
	assert.Equal(t, apigen.SystemJobLastFailed, *c.LastStatus)
	assert.Equal(t, "reflect timed out", *c.LastDetail)
}
