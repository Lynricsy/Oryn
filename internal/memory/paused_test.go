package memory_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/memory"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// pause 换成正式版本里的服务：同一个库、同样的设置，记忆暂停。
func (e *relayEnv) pause() {
	cfg := e.cfg
	cfg.Active = false
	e.svc = memory.New(cfg)
	e.h = e.svc.RelayHandler()
}

// 总开关存的是「启用」、有任务在跑、有旧的多条任务，中转也一个都不放；去掉这道关，同样的请求会到达上游。
func TestPausedRelay(t *testing.T) {
	e, f := newProjectEnv(t)
	send := func() (codes []int) {
		chat := map[string]any{"model": "x", "messages": []any{map[string]any{"role": "user", "content": "你好"}}}
		for _, p := range []string{"default", "retain", "reflect", "consolidation", "mental_model"} {
			codes = append(codes, e.post(t, p+"/chat/completions", "", e.token, chat).Code)
		}
		return append(codes, e.post(t, "embed/embeddings", "", e.token, map[string]any{"model": "x", "input": []string{"你好"}}).Code,
			e.post(t, "embed/embeddings", "", e.token, map[string]any{"model": "x", "input": []string{"你好"}, "user": "oryn-owner"}).Code,
			e.post(t, "rerank/v1/rerank", "", e.token, map[string]any{"model": "x", "query": "你好", "documents": []string{"甲"}}).Code)
	}
	seen := func() int { return len(e.gw.calls) + len(e.up.reqs) }
	send()
	require.NotZero(t, seen(), "对照：没有暂停时会外发")
	before := seen()
	e.pause()
	f.set(retainOp("a", "prj_on", "processing", "a"), retainOp("old", "prj_on", "failed", "b", "c"))
	f.visits()
	for _, c := range send() {
		assert.Equal(t, http.StatusTooManyRequests, c)
	}
	for _, q := range []string{`DELETE FROM memory_models`, `DELETE FROM memory_endpoints`} {
		_, err := e.st.DB.Exec(q)
		require.NoError(t, err)
	}
	for _, c := range send() {
		assert.Equal(t, http.StatusTooManyRequests, c, "没选模型、没配接口也是推迟，不算失败")
	}
	assert.Equal(t, before, seen())
	assert.Zero(t, f.visits(), "也不去问 Hindsight")
}

// 主人保存的开关原样保留、也能照常改别的设置；生效值一律是关。
func TestPausedKeepsSettings(t *testing.T) {
	e, _ := newProjectEnv(t)
	ctx, p := context.Background(), "prj_on"
	am, err := e.svc.AgentMemory(ctx, "T", &p)
	require.NoError(t, err)
	require.NotNil(t, am, "对照")
	e.pause()
	am, err = e.svc.AgentMemory(ctx, "T", &p)
	require.NoError(t, err)
	assert.Nil(t, am, "新会话不带记忆")
	assert.False(t, e.svc.Enabled(ctx))
	assert.False(t, e.svc.ProjectEnabled(ctx, p))
	u := "http://127.0.0.1:9999"
	set, err := e.svc.Settings(ctx)
	require.NoError(t, err)
	set, err = e.svc.PutSettings(ctx, apigen.MemorySettingsUpdate{Enabled: set.Enabled, HindsightURL: &u})
	require.NoError(t, err)
	assert.True(t, set.Enabled)
	list, err := e.svc.ListProjects(ctx)
	require.NoError(t, err)
	for _, it := range list.Items {
		assert.Equal(t, it.ProjectID != "prj_off", it.Enabled, it.ProjectID)
	}
	st, err := e.svc.Status(ctx)
	require.NoError(t, err)
	assert.Equal(t, apigen.MemoryStateDisabled, st.State)
	assert.Equal(t, apigen.MemoryHoldPaused, *st.Hold)
	assert.True(t, memory.New(e.cfg).Enabled(ctx), "恢复后按原值生效")
}

// 旧会话还带着记忆工具：立即得到 503，它的线程标为需重启；内容不进 Hindsight，也不登记。
func TestPausedGateway(t *testing.T) {
	e, f := newProjectEnv(t)
	e.pause()
	f.visits()
	p := "prj_on"
	for _, path := range []string{"/memories", "/memories/recall", "/reflect"} {
		r := httptest.NewRequest(http.MethodPost, "/v1/default/banks/oryn"+path, nil)
		w := httptest.NewRecorder()
		memory.NewGateway(e.svc).ServeHTTP(w, r.WithContext(memory.WithCaller(r.Context(), memory.Caller{OrbID: "o", ThreadID: "T", ProjectID: &p})))
		assert.Equal(t, http.StatusServiceUnavailable, w.Code)
		assert.Contains(t, w.Body.String(), "memory_paused")
	}
	assert.Zero(t, f.visits())
}

// 暂停时的删除只登记：重启、反复重试都不丢，不计次数；恢复后真的删掉。新增、修改、批准如实报没有执行，候选留着。
func TestPausedDeletesAreKept(t *testing.T) {
	e, f := newProjectEnv(t)
	ctx, p, th, gone := context.Background(), "prj_on", "T-1", "prj_off"
	for _, d := range []db.UpsertMemoryDocumentParams{{DocumentID: "one", ProjectID: &p}, {DocumentID: "keep", ProjectID: &p},
		{DocumentID: "t1", ProjectID: &p, ThreadID: &th}, {DocumentID: "g", ProjectID: &gone}, {DocumentID: "global"}} {
		d.Now = 1
		require.NoError(t, e.st.Q.UpsertMemoryDocument(ctx, d))
	}
	require.NoError(t, e.st.Q.InsertMemoryCandidate(ctx, db.InsertMemoryCandidateParams{ID: "c1", Content: "候选", SourceThreadID: &th, CreatedAt: 1}))
	e.pause()
	f.take()
	f.visits()
	ids := func(project *string) (out []string) {
		l, err := e.svc.ListDocuments(ctx, project, project == nil, 0, 0)
		require.NoError(t, err)
		for _, d := range l.Items {
			out = append(out, d.ID)
		}
		return out
	}
	assert.ElementsMatch(t, []string{"one", "keep", "t1"}, ids(&p))
	assert.Equal(t, []string{"global"}, ids(nil))

	require.NoError(t, e.svc.DeleteDocument(ctx, "one"))
	require.Error(t, e.svc.DeleteDocument(ctx, "没有这条"))
	r, err := e.svc.ForgetThread(ctx, th)
	require.NoError(t, err)
	assert.Equal(t, apigen.MemoryForgetResult{Pending: 1}, r)
	_, err = e.st.DB.Exec(`DELETE FROM projects WHERE id = 'prj_off'`)
	require.NoError(t, err)
	require.NoError(t, e.svc.PurgeProject(ctx, gone))
	assert.Equal(t, []string{"keep"}, ids(&p))

	_, err = e.svc.CreateGlobal(ctx, "新的")
	assert.ErrorIs(t, err, memory.ErrPaused)
	_, err = e.svc.UpdateGlobal(ctx, "global", "改过的")
	assert.ErrorIs(t, err, memory.ErrPaused)
	_, err = e.svc.ApproveCandidate(ctx, "c1", nil)
	assert.ErrorIs(t, err, memory.ErrPaused)
	assert.ErrorIs(t, e.svc.RefreshMentalModel(ctx, memory.UserPrefsModelID), memory.ErrPaused)
	_, err = e.svc.Search(ctx, "甲", nil)
	assert.ErrorIs(t, err, memory.ErrPaused)
	cands, err := e.svc.ListCandidates(ctx)
	require.NoError(t, err)
	assert.Len(t, cands.Items, 1)

	e.pause() // 重启
	_, err = e.st.DB.Exec(`UPDATE memory_tombstones SET next_attempt_at = 0`)
	require.NoError(t, err)
	n, err := e.svc.RetryTombstones(ctx)
	require.NoError(t, err)
	assert.Zero(t, n)
	require.NoError(t, e.svc.SyncProjects(ctx))
	pending, err := e.svc.ListPendingDeletes(ctx)
	require.NoError(t, err)
	assert.Len(t, pending.Items, 5, "单条、线程、项目的一条与它的两个心智模型")
	for _, it := range pending.Items {
		assert.Zero(t, it.Attempts)
	}
	assert.Zero(t, f.visits(), "暂停期间一个请求都没有发给 Hindsight")

	e.svc = memory.New(e.cfg) // 恢复
	n, err = e.svc.RetryTombstones(ctx)
	require.NoError(t, err)
	assert.Equal(t, 5, n)
	assert.Subset(t, f.take(), []string{"DELETE /documents/one", "DELETE /documents/t1", "DELETE /documents/g"})
}

// 暂停期间改记忆设置、开关项目、重新生成 .env，都不会让会话列进「需重启」（恢复前没有要生效的东西）。
func TestPausedNeverAsksRestart(t *testing.T) {
	change := func(e *relayEnv) {
		ctx := context.Background()
		cur, err := e.svc.Settings(ctx)
		require.NoError(t, err)
		for _, on := range []bool{false, true} {
			_, err := e.svc.PutProject(ctx, "prj_on", on)
			require.NoError(t, err)
			_, err = e.svc.PutSettings(ctx, apigen.MemorySettingsUpdate{Enabled: on, HindsightURL: cur.HindsightURL})
			require.NoError(t, err)
		}
		_, err = e.svc.GenerateEnvFile(ctx)
		require.NoError(t, err)
	}
	e, _ := newProjectEnv(t)
	n := 0
	e.cfg.Restart = func(context.Context, *string) { n++ }
	e.svc = memory.New(e.cfg)
	change(e)
	require.NotZero(t, n, "对照：没有暂停时会列出")
	e.pause()
	n = 0
	change(e)
	assert.Zero(t, n)
}
