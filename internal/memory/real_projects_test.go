package memory_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/memory"
)

// write 经项目的记忆网关写入一条，等于工作线程写的。
func write(t *testing.T, gw *httptest.Server, project, doc, content string) {
	t.Helper()
	ask(t, gw, "/memories", map[string]any{"async": true, "items": []any{
		// Core 总是带会话编号；中转靠它核对来源
		map[string]any{"content": content, "document_id": doc, "tags": []string{memory.ProjectTag(project)}, "metadata": map[string]any{"session_id": doc}},
	}})
}

// projectModel 给项目建一个整理后自动刷新的心智模型。
func (e *realEnv) projectModel(id, project string) {
	e.rig.call(e.key, http.MethodPost, "/v1/default/banks/oryn/mental-models", map[string]any{"id": id, "name": id, "source_query": "部署",
		"tags": []string{memory.ProjectTag(project)}, "trigger": map[string]any{"refresh_after_consolidation": true, "tags_match": "all_strict"}})
}

func (e *realEnv) toggle(t *testing.T, project string, on bool) {
	t.Helper()
	_, err := e.svc.PutProject(context.Background(), project, on)
	require.NoError(t, err)
}

func (e *realEnv) sync(t *testing.T) {
	t.Helper()
	require.NoError(t, e.svc.SyncProjects(context.Background()))
}

// auto 是 Hindsight 现在的自动整理设置。
func (e *realEnv) auto(t *testing.T) bool {
	t.Helper()
	var out struct {
		Config struct {
			Auto bool `json:"enable_auto_consolidation"`
		} `json:"config"`
	}
	require.NoError(t, json.Unmarshal([]byte(e.rig.call(e.key, http.MethodGet, "/v1/default/banks/oryn/config", nil)), &out))
	return out.Config.Auto
}

// unmerged 数出项目里还没整理的事实。
func (r *realRig) unmerged(project string) string {
	return r.sql("select count(*) from memory_units where fact_type in ('world','experience') and consolidated_at is null and tags @> array['" + memory.ProjectTag(project) + "']::varchar[]")
}

// stagger 让推迟的任务一个接一个到期：实际的推迟时间是随机错开的，不会全部撞在一起。
func (r *realRig) stagger() {
	r.sql(`update async_operations a set next_retry_at = now() + b.n * interval '700 ms' from (select operation_id, row_number() over (order by random()) as n
		from async_operations where status='pending' and next_retry_at is not null) b where a.operation_id = b.operation_id`)
	time.Sleep(4 * time.Second)
}

// settle 反复对齐并让推迟的任务到期，等于过了好几轮重试。
func (e *realEnv) settle(t *testing.T, rounds int) {
	t.Helper()
	for range rounds {
		e.sync(t)
		e.rig.stagger()
	}
	e.sync(t)
	time.Sleep(time.Second)
}

// 一关一开：关闭的项目一处内容都不外发，开着的照常写入、整理、刷新、召回；关了再归档、重启、连着开关都一样；重新打开后接着做完。
func TestRealProjectSwitch(t *testing.T) {
	e := newRealEnv(t, "HINDSIGHT_API_WORKER_TASK_RETRY_BACKOFF_SECONDS=2", "HINDSIGHT_API_LLM_MAX_RETRIES=1", "HINDSIGHT_API_BANK_STATS_CACHE_TTL_SECONDS=0",
		"HINDSIGHT_API_LLM_SEND_BANK_AS_USER=true", "HINDSIGHT_API_RERANKER_SEND_BANK_AS_HEADER=true")
	r := e.rig
	ctx := context.Background()
	_, err := e.svc.Status(ctx)
	require.NoError(t, err)
	on, off := e.project(t, "prj_on"), e.project(t, "prj_off")
	clean := func(what string) []outbound {
		t.Helper()
		got := r.take()
		t.Log(what, kinds(got))
		assert.Empty(t, leaked(got, "OFFTEXT"), what+"：关闭项目的内容不外发")
		assert.Equal(t, "0", r.ops("oryn", "failed"), what)
		return got
	}

	// 都开着
	write(t, on, "prj_on", "on1", "ONTEXT1 部署在一号机")
	write(t, off, "prj_off", "off1", "OFFTEXT1 部署在二号机")
	e.projectModel("m-on", "prj_on")
	e.projectModel("m-off", "prj_off")
	time.Sleep(time.Second)
	r.waitIdle(time.Minute)
	e.sync(t)
	assert.True(t, e.auto(t), "都开着时不动自动整理")
	got := r.take()
	require.NotEmpty(t, leaked(got, "OFFTEXT1"))
	require.NotEmpty(t, leaked(got, "ONTEXT1"))

	// 两个项目各留一条没整理的、一条排队写入的，再关掉一个
	r.failWith(map[string]int{"consolidation": 429})
	write(t, on, "prj_on", "on2", "ONTEXT2 数据库在三号机")
	write(t, off, "prj_off", "off2", "OFFTEXT2 数据库在四号机")
	require.Eventually(t, func() bool { return r.unmerged("prj_on") != "0" && r.unmerged("prj_off") != "0" }, 30*time.Second, 100*time.Millisecond)
	r.failWith(map[string]int{"consolidation": 429, "retain": 429})
	write(t, on, "prj_on", "on3", "ONTEXT3 排队")
	write(t, off, "prj_off", "off3", "OFFTEXT3 排队")
	r.call(e.key, http.MethodPost, "/v1/default/banks/oryn/mental-models/m-off/refresh", map[string]any{"mode": "full"})
	time.Sleep(500 * time.Millisecond)
	e.toggle(t, "prj_off", false)
	r.failWith(nil)
	time.Sleep(time.Second) // 已在途中的那次收不回来
	r.take()

	// 设置还没改成（SyncProjects 没跑）：靠出口拦，开着的项目照常写入
	for range 3 {
		r.stagger()
	}
	assert.True(t, e.auto(t))
	got = clean("只靠出口")
	assert.NotEmpty(t, leaked(got, "ONTEXT3"), "开着的项目照常写入")
	assert.NotEqual(t, "0", r.unmerged("prj_off"))

	// 对齐之后开着的项目整理完成
	e.settle(t, 5)
	assert.False(t, e.auto(t))
	got = clean("对齐后")
	assert.NotEmpty(t, leaked(got, "ONTEXT2"))
	assert.NotZero(t, kinds(got)["consolidation"])
	assert.NotZero(t, kinds(got)["mental_model"], "开着的项目照常刷新心智模型")
	assert.Equal(t, "0", r.unmerged("prj_on"))
	assert.Equal(t, "1", r.unmerged("prj_off"), "关闭前刚写进去的留着没整理")
	n := r.sql("select count(*) from async_operations where operation_type='consolidation'")
	e.sync(t)
	e.sync(t)
	assert.Equal(t, n, r.sql("select count(*) from async_operations where operation_type='consolidation'"), "没有新内容不再提交")

	// 新写入、召回、反思、管理页检索
	write(t, on, "prj_on", "on4", "ONTEXT4 缓存在五号机")
	time.Sleep(2 * time.Second)
	e.settle(t, 2)
	assert.Contains(t, ask(t, on, "/memories/recall", map[string]any{"query": "ONTEXT4 缓存在哪"}), "五号机")
	ask(t, on, "/reflect", map[string]any{"query": "机器都在哪"})
	p := "prj_off"
	hits, err := e.svc.Search(ctx, "部署在哪", &p)
	require.NoError(t, err)
	assert.Empty(t, hits.Items)
	// 第二轮：一直有项目关着，开着的照样再整理一遍
	before := kinds(r.take())
	assert.NotZero(t, before["consolidation"], "第二轮整理")
	assert.Equal(t, "0", r.unmerged("prj_on"))
	write(t, on, "prj_on", "on5", "ONTEXT5 队列在六号机")
	time.Sleep(2 * time.Second)
	e.settle(t, 2)
	ask(t, on, "/reflect", map[string]any{"query": "机器都在哪"})
	hits, err = e.svc.Search(ctx, "部署在哪", &p)
	require.NoError(t, err)
	assert.Empty(t, hits.Items)
	got = clean("开着的项目继续用，第三轮")
	assert.NotZero(t, kinds(got)["consolidation"], "第三轮整理")
	assert.NotEmpty(t, leaked(got, "ONTEXT5"))
	assert.NotZero(t, kinds(got)["reflect"])
	assert.NotZero(t, kinds(got)["rerank"])
	assert.Equal(t, "0", r.unmerged("prj_on"))

	// 关了再归档、连着开关、重启两边
	_, err = e.st.DB.Exec(`UPDATE projects SET archived_at = 1 WHERE id = 'prj_off'`)
	require.NoError(t, err)
	for _, v := range []bool{true, false, true, false} {
		e.toggle(t, "prj_off", v)
	}
	e.settle(t, 2)
	assert.False(t, e.auto(t))
	r.call(e.key, http.MethodPatch, "/v1/default/banks/oryn/config", map[string]any{"updates": map[string]any{"enable_auto_consolidation": true}})
	r.restart()
	e.svc = memory.New(e.cfg)
	r.serve(e.svc.RelayHandler())
	r.due()
	time.Sleep(3 * time.Second)
	e.settle(t, 2)
	assert.False(t, e.auto(t), "重启后自己核对并纠正")
	clean("归档、连着开关、重启")
	assert.Equal(t, "1", r.sql("select count(*) from async_operations where status='pending' and operation_type='retain'"), "关闭项目的写入还排着")
	assert.Equal(t, "1", r.unmerged("prj_off"))

	// 重新打开：排着的接着做完，不丢也不重复
	e.toggle(t, "prj_off", true)
	e.settle(t, 4)
	r.waitIdle(time.Minute)
	got = r.take()
	t.Log("重新打开", kinds(got))
	assert.NotEmpty(t, leaked(got, "OFFTEXT2"))
	assert.NotEmpty(t, leaked(got, "OFFTEXT3"))
	assert.True(t, e.auto(t), "恢复自动整理")
	assert.Equal(t, "0", r.unmerged("prj_off"))
	assert.Equal(t, "8", r.sql("select count(*) from documents"))
	assert.Equal(t, "8", r.sql("select count(distinct id) from documents"))
	assert.Equal(t, "0", r.ops("oryn", "pending", "processing", "failed"))
}

// 删除项目：排队的、正在跑的、已放弃的写入都不再外发，也不会把内容写回来；别的项目不受影响。
func TestRealProjectDelete(t *testing.T) {
	e := newRealEnv(t, "HINDSIGHT_API_WORKER_TASK_RETRY_BACKOFF_SECONDS=2", "HINDSIGHT_API_LLM_MAX_RETRIES=1", "HINDSIGHT_API_BANK_STATS_CACHE_TTL_SECONDS=0",
		"HINDSIGHT_API_LLM_SEND_BANK_AS_USER=true", "HINDSIGHT_API_RERANKER_SEND_BANK_AS_HEADER=true")
	r := e.rig
	ctx := context.Background()
	_, err := e.svc.Status(ctx)
	require.NoError(t, err)
	on, gone := e.project(t, "prj_on"), e.project(t, "prj_gone")
	write(t, gone, "prj_gone", "g-done", "GONETEXT 已写入")
	time.Sleep(time.Second)
	r.waitIdle(time.Minute)
	e.projectModel("m-gone", "prj_gone")
	r.waitIdle(time.Minute)
	r.failWith(map[string]int{"retain": 500}) // 限流只会推迟，出错才会放弃
	write(t, gone, "prj_gone", "g-failed", "GONETEXT 已放弃")
	require.Eventually(t, func() bool { return r.ops("oryn", "failed") != "0" }, time.Minute, 300*time.Millisecond)
	r.failWith(map[string]int{"retain": 429})
	write(t, gone, "prj_gone", "g-queued", "GONETEXT 排队")
	write(t, on, "prj_on", "on1", "ONTEXT 排队")
	time.Sleep(500 * time.Millisecond)
	r.failWith(map[string]int{"retain": slow})
	write(t, gone, "prj_gone", "g-running", "GONETEXT 正在跑")
	require.Eventually(t, func() bool { return len(leaked(r.take(), "正在跑")) > 0 }, 30*time.Second, 50*time.Millisecond)

	_, err = e.st.DB.Exec(`DELETE FROM projects WHERE id = 'prj_gone'`)
	require.NoError(t, err)
	require.NoError(t, e.svc.PurgeProject(ctx, "prj_gone"))
	r.take()
	r.failWith(nil)
	for i := range 8 {
		if i%2 == 0 { // 已推迟的要等到期才会再跑；隔一轮催一次，另一轮留给清理
			r.stagger()
		}
		_, err = e.st.DB.Exec(`UPDATE memory_tombstones SET next_attempt_at = 0`)
		require.NoError(t, err)
		_, err = e.svc.RetryTombstones(ctx)
		require.NoError(t, err)
		e.sync(t)
	}
	r.waitIdle(time.Minute)
	got := r.take()
	t.Log("删除之后", kinds(got))
	assert.Empty(t, leaked(got, "GONETEXT"), "删掉的内容不外发")
	// on1 可能在清零计数之前就写完了，所以看库里的结果
	assert.Equal(t, "on1", r.sql("select string_agg(id, ',') from documents"), "别的项目照常写入，删掉的没有写回来")
	assert.Equal(t, "0", r.sql("select count(*) from async_operations where status in ('pending','processing','failed','cancelled') and task_payload::text like '%GONETEXT%'"), r.table())
	assert.Equal(t, "0", r.sql("select count(*) from mental_models where id='m-gone'"))
	var n int
	require.NoError(t, e.st.DB.QueryRow(`SELECT count(*) FROM memory_tombstones`).Scan(&n))
	assert.Zero(t, n, "清理完了")
	e.sync(t)
	assert.True(t, e.auto(t))
	assert.Equal(t, "0", r.unmerged("prj_on"))
}

// kept 是 prefix 开头的 document 与它们的记忆，逐条带内容。
func (r *realRig) kept(prefix string) string {
	r.t.Helper()
	return r.sql("select id, original_text, tags::text from documents where id like '"+prefix+"%' order by id") + "\n" +
		r.sql("select document_id, fact_type, text, tags::text, consolidated_at is null from memory_units where document_id like '"+prefix+"%' order by document_id, id::text")
}

// 删单条、忘掉一个线程、删掉一个项目之后，其他项目与全局记忆一条不少、内容不变，照样召回得到；对话在召回失败时照常。
func TestRealDeleteKeepsOthers(t *testing.T) {
	e := newRealEnv(t, "HINDSIGHT_API_LLM_SEND_BANK_AS_USER=true", "HINDSIGHT_API_RERANKER_SEND_BANK_AS_HEADER=true",
		"HINDSIGHT_API_LLM_MAX_RETRIES=1", "HINDSIGHT_API_BANK_STATS_CACHE_TTL_SECONDS=0")
	r := e.rig
	ctx := context.Background()
	_, err := e.svc.Status(ctx)
	require.NoError(t, err)
	on, gone := e.project(t, "prj_on"), e.project(t, "prj_gone")
	side := e.thread(t, "T-side", "prj_on")
	write(t, on, "prj_on", "keep-1", "KEEPTEXT1 部署在一号机")
	write(t, on, "prj_on", "keep-2", "KEEPTEXT2 数据库在二号机")
	write(t, on, "prj_on", "one", "ONETEXT 单条删除")
	write(t, side, "prj_on", "side-1", "SIDETEXT1 另一个线程")
	write(t, side, "prj_on", "side-2", "SIDETEXT2 另一个线程")
	write(t, gone, "prj_gone", "gone-1", "GONETEXT 要删的项目")
	global, err := e.svc.CreateGlobal(ctx, "GLOBALTEXT 主人喜欢简短的回答")
	require.NoError(t, err)
	time.Sleep(time.Second)
	r.waitIdle(time.Minute)
	keep, glob := r.kept("keep-"), r.kept(global.ID)
	require.Contains(t, keep, "KEEPTEXT1")
	require.Contains(t, glob, "GLOBALTEXT")

	check := func(what string, left string) {
		t.Helper()
		for range 2 {
			_, err := e.st.DB.Exec(`UPDATE memory_tombstones SET next_attempt_at = 0`)
			require.NoError(t, err)
			_, err = e.svc.RetryTombstones(ctx)
			require.NoError(t, err)
			e.sync(t)
			time.Sleep(time.Second)
		}
		r.waitIdle(time.Minute)
		assert.Equal(t, keep, r.kept("keep-"), what+"：开着的项目")
		assert.Equal(t, glob, r.kept(global.ID), what+"：全局记忆")
		assert.Equal(t, left, r.sql("select count(*) from documents"), what)
		hit := ask(t, on, "/memories/recall", map[string]any{"query": "KEEPTEXT1 部署在哪"})
		assert.Contains(t, hit, "一号机", what)
		assert.Contains(t, hit, "GLOBALTEXT", what)
	}
	require.NoError(t, e.svc.DeleteDocument(ctx, "one"))
	check("删单条", "6")
	res, err := e.svc.ForgetThread(ctx, "T-side")
	require.NoError(t, err)
	assert.Equal(t, 2, res.Deleted)
	check("忘掉线程", "4")
	_, err = e.st.DB.Exec(`DELETE FROM projects WHERE id = 'prj_gone'`)
	require.NoError(t, err)
	require.NoError(t, e.svc.PurgeProject(ctx, "prj_gone"))
	check("删项目", "3")
	assert.True(t, e.auto(t))

	// 召回失败（嵌入被推迟或限流）时对话照常
	r.failWith(map[string]int{"embed": 429})
	runOmp(t, on, "prj_on", "记一条", "召回失败时也要回答")
}
