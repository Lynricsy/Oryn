package ownermem_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/memory"
	"github.com/Lynricsy/Oryn/internal/ownermem"
	"github.com/Lynricsy/Oryn/internal/secrets"
)

// 记忆暂停时助手记忆一样停下：有积压、有候选、重启之后，Hindsight 与直连的判断模型都收不到请求；写入与召回如实报暂停，
// 提示词里的整段消失；忘掉来源与删除明确记忆只登记。
func TestPaused(t *testing.T) {
	e, d := decideEnv(t)
	ctx := context.Background()
	e.enable(t, "阿岚")
	e.thread(t, "a", "assistant", "idle", 1, time.Hour)
	require.Equal(t, 1, e.scan(t))
	ex, err := e.svc.CreateExplicit(ctx, "主人喝茶")
	require.NoError(t, err)
	e.thread(t, "c", "assistant", "idle", 1, time.Minute)
	brief, err := e.svc.Brief(ctx, "c")
	require.NoError(t, err)
	require.Contains(t, brief, "最近 14 天", "对照")
	require.NoError(t, e.svc.RerankTexts(ctx, "喝什么", []string{"甲"}).Err, "对照：没有暂停时直连判断模型")
	asked := len(d.bodies)
	e.thread(t, "b", "assistant", "idle", 1, time.Hour)

	var hits atomic.Int64
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { hits.Add(1); w.WriteHeader(500) }))
	defer hs.Close()
	_, err = e.st.DB.Exec(`UPDATE memory_settings SET hindsight_url = ?`, hs.URL)
	require.NoError(t, err)
	box, err := secrets.New(bytes.Repeat([]byte{7}, 32))
	require.NoError(t, err)
	now := func() time.Time { return e.now }
	for range 2 { // 第二遍相当于重启
		mem := memory.New(memory.Config{Q: e.st.Q, Box: box, Now: now})
		svc := ownermem.New(ownermem.Config{Q: e.st.Q, Box: box, Memory: mem, Now: now, HTTP: http.DefaultClient})
		n, err := svc.Scan(ctx)
		require.NoError(t, err)
		assert.Zero(t, n)
		assert.ErrorIs(t, svc.RerankTexts(ctx, "喝什么", []string{"甲"}).Err, memory.ErrPaused)
		_, err = svc.Recall(ctx, "喝什么")
		assert.ErrorIs(t, err, memory.ErrPaused)
		_, err = svc.RecallBot(ctx, botA, "喝什么", 100)
		assert.ErrorIs(t, err, memory.ErrPaused)
		_, err = svc.WriteBotJournal(ctx, botA, "", "日志")
		assert.ErrorIs(t, err, memory.ErrPaused)
		_, err = svc.CreateExplicit(ctx, "新的")
		assert.ErrorIs(t, err, memory.ErrPaused)
		_, err = svc.Remember(ctx, "a", "助手提议的", nil)
		assert.ErrorIs(t, err, memory.ErrPaused)
		_, err = svc.Curate(ctx)
		assert.ErrorIs(t, err, memory.ErrPaused)
		_, err = svc.RefreshDue(ctx)
		assert.True(t, err == nil || strings.Contains(err.Error(), "暂停"), err)
		text, err := svc.Brief(ctx, "c")
		require.NoError(t, err)
		assert.Empty(t, text, "近况标题也不再进提示词")
		st, err := svc.Settings(ctx)
		require.NoError(t, err)
		assert.True(t, st.Enabled, "主人保存的值不动")
		assert.False(t, st.Available)
		e.svc = svc
	}
	r, err := e.svc.ForgetSource(ctx, "a")
	require.NoError(t, err)
	assert.Equal(t, apigen.MemoryForgetResult{Pending: 1}, r)
	require.NoError(t, e.svc.DeleteExplicit(ctx, ex.ID))
	tombs, err := e.st.Q.ListMemoryTombstones(ctx, ownermem.BankID)
	require.NoError(t, err)
	assert.Len(t, tombs, 2)
	assert.Len(t, d.bodies, asked, "判断模型没有再收到请求")
	assert.Zero(t, hits.Load(), "Hindsight 没有收到请求")
}

// 从没配置过记忆的安装：「不进助手记忆」照样记下，不报错。
func TestPausedExclusionUnconfigured(t *testing.T) {
	e := newEnv(t, false)
	ctx := context.Background()
	e.thread(t, "a", "assistant", "idle", 1, time.Hour)
	box, err := secrets.New(bytes.Repeat([]byte{7}, 32))
	require.NoError(t, err)
	mem := memory.New(memory.Config{Q: e.st.Q, Box: box})
	svc := ownermem.New(ownermem.Config{Q: e.st.Q, Box: box, Memory: mem, Now: func() time.Time { return e.now }})
	_, err = svc.PutExclusion(ctx, apigen.OwnerMemoryExclusionThread, "a")
	require.NoError(t, err)
	var n int
	require.NoError(t, e.st.DB.QueryRow(`SELECT count(*) FROM owner_memory_exclusions WHERE target_id = 'a'`).Scan(&n))
	assert.Equal(t, 1, n)
}
