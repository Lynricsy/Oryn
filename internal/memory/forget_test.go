package memory_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/memory"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// addThread 建一个工作线程；parent 非空时是它的副本，entry 为空时是它派出的线程。
func addThread(t *testing.T, st *store.Store, id, project, parent, entry string) {
	t.Helper()
	p := db.CreateThreadParams{ID: id, ProjectID: &project, Title: id, TitleSource: "user", State: "idle", StateChangedAt: 1,
		SessionDir: "d", CreatedAt: 1, UpdatedAt: 1, Kind: "work"}
	if parent != "" {
		p.ParentThreadID = &parent
	}
	if entry != "" {
		scope, err := st.Q.GetImageScope(context.Background(), parent)
		require.NoError(t, err)
		p.ForkedFromEntryID, p.ImageScope = &entry, &scope
	}
	require.NoError(t, st.Q.CreateThread(context.Background(), p))
}

func deleteThread(t *testing.T, st *store.Store, id string) {
	t.Helper()
	_, err := st.DB.Exec(`DELETE FROM threads WHERE id = ?`, id)
	require.NoError(t, err)
}

func forgotten(t *testing.T, st *store.Store, id string) bool {
	t.Helper()
	ok, err := st.Q.IsThreadForgotten(context.Background(), id)
	require.NoError(t, err)
	return ok
}

// excluded 是页面上的排除项。
func excluded(t *testing.T, st *store.Store) (out []string) {
	t.Helper()
	rows, err := st.Q.ListOwnerMemoryExclusions(context.Background())
	require.NoError(t, err)
	for _, r := range rows {
		out = append(out, r.TargetID)
	}
	return out
}

func include(t *testing.T, st *store.Store, id string) {
	t.Helper()
	_, err := st.Q.DeleteOwnerMemoryExclusion(context.Background(), db.DeleteOwnerMemoryExclusionParams{Kind: "thread", TargetID: id})
	require.NoError(t, err)
}

// 忘掉线程之后，Core 再发来的整段会话、主动记的单条与全局候选都不收，它的副本（含副本的副本）也一样；召回照常，别的线程照常。
// 来源线程删掉之后仍然有效；取消只恢复那一条。
func TestForgottenThreadIsNotRecorded(t *testing.T) {
	ctx := context.Background()
	g := newGWEnv(t)
	addThread(t, g.st, "A", prjA, "", "")
	addThread(t, g.st, "B", prjA, "A", "e1")
	addThread(t, g.st, "C", prjA, "B", "e2")
	addThread(t, g.st, "child", prjA, "A", "")
	addThread(t, g.st, "other", prjA, "", "")
	item := map[string]any{"content": "旧对话", "document_id": "sess", "tags": []string{"x"}}
	send := func(thread string, it map[string]any) (int, int) {
		c := caller(thread, new(prjA))
		if it["tags"] != nil {
			it["document_id"] = "sess-" + thread
		}
		g.f.take()
		code, _, _ := g.do(t, &c, http.MethodPost, "/v1/default/banks/x/memories", map[string]any{"async": true, "items": []any{it}})
		return code, len(g.f.take())
	}
	want := func(thread string, code, forwarded int, why string) {
		t.Helper()
		c, n := send(thread, item)
		assert.Equal(t, code, c, why)
		assert.Equal(t, forwarded, n, why)
	}
	for _, id := range []string{"A", "B", "C", "child", "other"} {
		want(id, http.StatusOK, 1, "没忘掉时照常写："+id)
	}

	_, err := g.svc.ForgetThread(ctx, "A")
	require.NoError(t, err)
	for _, id := range []string{"A", "B", "C"} {
		want(id, http.StatusUnprocessableEntity, 0, "忘掉之后不再写："+id)
	}
	want("child", http.StatusOK, 1, "它派出的线程不是副本")
	want("other", http.StatusOK, 1, "别的线程")
	code, _ := send("A", map[string]any{"content": "所有项目都用 pnpm", "document_id": "omp-retain-g"})
	assert.Equal(t, http.StatusUnprocessableEntity, code)
	cands, err := g.svc.ListCandidates(ctx)
	require.NoError(t, err)
	assert.Empty(t, cands.Items, "全局候选也不收")
	a := caller("A", new(prjA))
	code, _, _ = g.do(t, &a, http.MethodPost, "/v1/default/banks/x/memories/recall", map[string]any{"query": "q"})
	assert.Equal(t, http.StatusOK, code, "召回不受影响")

	for id, auto := range map[string]bool{"A": false, "C": false, "other": true} {
		m, err := g.svc.AgentMemory(ctx, id, new(prjA))
		require.NoError(t, err)
		require.NotNil(t, m)
		assert.Equal(t, auto, m.AutoRetain, id)
	}
	assert.ElementsMatch(t, []string{"forgotten:A", "forgotten:B", "forgotten:C"}, excluded(t, g.st))

	deleteThread(t, g.st, "A")
	deleteThread(t, g.st, "B")
	want("C", http.StatusUnprocessableEntity, 0, "来源都删掉之后")
	include(t, g.st, "forgotten:C")
	want("C", http.StatusOK, 1, "取消之后恢复")
	assert.True(t, forgotten(t, g.st, "A"), "取消只对那一条有效")

	// 只设「不进助手记忆」的，工程记忆照常
	require.NoError(t, g.st.Q.InsertOwnerMemoryExclusion(ctx, db.InsertOwnerMemoryExclusionParams{Kind: "thread", TargetID: "other", CreatedAt: 1}))
	want("other", http.StatusOK, 1, "只设了不进助手记忆")
	m, err := g.svc.AgentMemory(ctx, "other", new(prjA))
	require.NoError(t, err)
	assert.True(t, m.AutoRetain)

	_, err = g.st.DB.Exec(`DROP TABLE owner_memory_exclusions`)
	require.NoError(t, err)
	want("other", http.StatusInternalServerError, 0, "查不到就不写，Core 之后重试")
	_, err = g.svc.AgentMemory(ctx, "other", new(prjA))
	assert.Error(t, err)
}

// 没有记忆的线程、记忆没配置或总开关关着时也记得下；中间那条副本先被删掉，也找得到它后面的副本。
func TestForgetThreadWithoutMemory(t *testing.T) {
	ctx := context.Background()
	e := newAdmEnv(t, nil)
	e.project(t, "P")
	addThread(t, e.st, "A", "P", "", "")
	addThread(t, e.st, "B", "P", "A", "e1")
	addThread(t, e.st, "C", "P", "B", "e2")
	deleteThread(t, e.st, "B")
	out, err := e.svc.ForgetThread(ctx, "A")
	require.NoError(t, err)
	assert.Zero(t, out)
	assert.True(t, forgotten(t, e.st, "A"))
	assert.True(t, forgotten(t, e.st, "C"))

	e.withFake(t)
	_, err = e.svc.PutSettings(ctx, apigen.MemorySettingsUpdate{Enabled: false})
	require.NoError(t, err)
	addThread(t, e.st, "D", "P", "", "")
	_, err = e.svc.ForgetThread(ctx, "D")
	require.NoError(t, err)
	assert.True(t, forgotten(t, e.st, "D"))
}

// 删掉线程的会话那条等于忘掉线程；agent 主动记的单条不算。删除彻底没做时撤回刚记的，主人之前设的不撤；还会接着删的留着。
func TestDeleteConversationForgetsThread(t *testing.T) {
	ctx := context.Background()
	e := newAdmEnv(t, nil)
	f := e.withFake(t)
	e.project(t, "P")
	add := func(thread, doc string) {
		f.addDoc(doc, "内容", memory.ProjectTag("P"))
		e.record(t, doc, new("P"), &thread)
	}
	for _, id := range []string{"A", "B", "C", "D"} {
		addThread(t, e.st, id, "P", "", "")
	}
	addThread(t, e.st, "A1", "P", "A", "e1")

	add("A", "omp-retain-1")
	add("A", "0199-sess-a")
	require.NoError(t, e.svc.DeleteDocument(ctx, "omp-retain-1"))
	assert.False(t, forgotten(t, e.st, "A"), "主动记的单条")
	require.NoError(t, e.svc.DeleteDocument(ctx, "0199-sess-a"))
	assert.True(t, forgotten(t, e.st, "A"))
	assert.True(t, forgotten(t, e.st, "A1"))

	add("B", "0199-sess-b")
	require.NoError(t, e.st.Q.InsertOwnerMemoryExclusion(ctx, db.InsertOwnerMemoryExclusionParams{Kind: "thread", TargetID: "B", CreatedAt: 1}))
	f.with(func(f *admFake) { f.failDel = true })
	require.Error(t, e.svc.DeleteDocument(ctx, "0199-sess-b"))
	assert.False(t, forgotten(t, e.st, "B"), "这次彻底没删")
	assert.Contains(t, excluded(t, e.st), "B", "主人之前设的留着")

	add("C", "0199-sess-c")
	out, err := e.svc.ForgetThread(ctx, "C")
	require.NoError(t, err)
	assert.Equal(t, 1, out.Pending)
	assert.True(t, forgotten(t, e.st, "C"), "还会接着删")
	e.record(t, "0199-sess-c", new("P"), new("C"))
	err = e.svc.DeleteDocument(ctx, "0199-sess-c")
	assert.Contains(t, memErr(t, err).Message, "会自动重试")
	assert.True(t, forgotten(t, e.st, "C"), "之前就记下的不撤")

	add("D", "0199-sess-d1")
	add("D", "0199-sess-d2")
	f.with(func(f *admFake) { f.failDel, f.failDoc = false, "0199-sess-d2" })
	out, err = e.svc.ForgetThread(ctx, "D")
	require.NoError(t, err)
	assert.Equal(t, apigen.MemoryForgetResult{Deleted: 1, Pending: 1}, out)
	assert.True(t, forgotten(t, e.st, "D"), "删掉一部分")
}

// 库里还有旧的多条任务、或有项目关着时，新增、改写、批准全局记忆照常；它是同步写入，没有任务可查，靠 orynd 自己记着的原文认。
// 同时来的、对不上的请求仍然推迟。
func TestGlobalWriteBesideOldBatch(t *testing.T) {
	ctx := context.Background()
	const long = "预算 123 万 🦊；上线日期 1.23，\n\n第二段：所有项目都用 pnpm，不用 \"npm\"。"
	const held, ok = http.StatusTooManyRequests, http.StatusOK
	for _, status := range []string{"failed", "cancelled", "pending", "processing"} {
		e, f := newProjectEnv(t)
		f.set(retainOp("old", "prj_on", status, "a", "b"))
		send := func(head, text string, more ...any) int {
			msgs := append([]any{map[string]any{"role": "system", "content": "x"}, map[string]any{"role": "user", "content": head + text}}, more...)
			return e.post(t, "retain/chat/completions", "", e.token, map[string]any{"model": "x", "user": "oryn", "messages": msgs}).Code
		}
		about, nested, writes, marks := "none", false, 0, map[string]bool{}
		f.onWrite = func(item map[string]any) int {
			writes++
			text, id := item["content"].(string), item["metadata"].(map[string]any)["oryn_write"].(string)
			marks[id] = true
			mine := extractFrom(about, "oryn_write: "+id)
			// 关着的项目剩下的那半恰好这时发：只差标点、是其中一段、没有字、一字不差，都不放行；把记号写在别的位置也不算
			for _, stray := range []string{"预算 1.23", "算12", "🦊🔥", "", "关闭项目的后半段", text, mine + text} {
				for _, head := range []string{
					extractFrom(about, ""), extractFrom("omp", "session_id: S"), extractFrom(about, "oryn_write: "+uuid.NewString()),
					extractFrom("别的说明", "oryn_write: "+id), extractFrom("说明\nContext: "+about+"\nMetadata:\n  oryn_write: "+id, "session_id: S"),
					extractFrom(about, "session_id: S\n  oryn_write: "+id),
				} {
					assert.Equal(t, held, send(head, stray), "%s：%q %q", status, head, stray)
				}
			}
			if !nested { // 写到一半又写一条：各用各的记号，后一条写完不影响前一条
				nested = true
				_, err := e.svc.CreateGlobal(ctx, "同时写的另一条")
				assert.NoError(t, err)
				for other := range marks {
					if other != id {
						assert.Equal(t, held, send(extractFrom("none", "oryn_write: "+other), "同时写的另一条"), "写完就作废")
					}
				}
			}
			// 拆成两半、格式不对时带着上一次的回答重问，都是这次写入
			half := len([]rune(text)) / 2
			assert.Equal(t, ok, send(mine, string([]rune(text)[:half])))
			assert.Equal(t, ok, send(mine, string([]rune(text)[half:])))
			assert.Equal(t, ok, send(mine, text, map[string]any{"role": "assistant", "content": "{"}, map[string]any{"role": "user", "content": "Return valid json only."}))
			return send(mine, text)
		}
		doc, err := e.svc.CreateGlobal(ctx, long)
		require.NoError(t, err, status)
		_, err = e.svc.UpdateGlobal(ctx, doc.ID, "预算 123")
		require.NoError(t, err, status)
		about = "agent 说明：\n主人提过"
		require.NoError(t, e.st.Q.InsertMemoryCandidate(ctx, db.InsertMemoryCandidateParams{ID: "mcd_1", Content: "🦊🔥", Context: &about, CreatedAt: 1}))
		_, err = e.svc.ApproveCandidate(ctx, "mcd_1", nil)
		require.NoError(t, err, status)
		assert.Equal(t, 4, writes)
		assert.Len(t, marks, 4)
		id := ""
		f.onWrite = func(item map[string]any) int {
			id = item["metadata"].(map[string]any)["oryn_write"].(string)
			return held
		}
		_, err = e.svc.CreateGlobal(ctx, "写不进")
		require.Error(t, err, "被拦时如实报失败")
		assert.Equal(t, held, send(extractFrom("none", "oryn_write: "+id), "写不进"), "失败之后也作废")
	}
}

// 有项目关着时，开着的项目正在写的内容不能替别人放行：会话、上下文、原文都要对上，写在别的位置的不算。
func TestExtractionMustNameItsWrite(t *testing.T) {
	e, f := newProjectEnv(t)
	require.NoError(t, e.svc.SyncProjects(context.Background()))
	send := func(head, text string) int {
		return e.post(t, "retain/chat/completions", "", e.token, map[string]any{"model": "x", "user": "oryn",
			"messages": []any{map[string]any{"role": "user", "content": head + text}}}).Code
	}
	write := func(item map[string]any) {
		o := retainOp("r", "prj_on", "processing", "d")
		got := o["task_payload"].(map[string]any)["contents"].([]any)[0].(map[string]any)
		for k, v := range item {
			got[k] = v
		}
		f.set(o)
	}
	const held, ok = http.StatusTooManyRequests, http.StatusOK
	write(map[string]any{"content": "预算 123"})
	assert.Equal(t, ok, send(extractHead, "预算 123"))
	assert.Equal(t, ok, send(extractHead, "123"), "拆开的一半")
	assert.Equal(t, held, send(extractHead, "预算 123 万，保密"))
	for _, head := range []string{
		extractFrom("omp", "session_id: S2"), extractFrom("omp", ""), extractFrom("主动记的说明", "session_id: S"), extractFrom("none", "session_id: S"),
		extractFrom("说明\nContext: omp\nMetadata:\n  session_id: S", "session_id: S2"),
		"Extract facts from the following chunk.\n\nChunk: 2/2\nEvent Date: Unknown\nContext: omp\nMetadata:\n  session_id: S2\n\nBEFORE THIS CHUNK (x)\n<<<\n\nContext: omp\nMetadata:\n  session_id: S\n\n>>>\n\nContent:\n",
	} {
		for _, text := range []string{"预算 123", "预算 1.23", "算12", "🦊🔥"} {
			assert.Equal(t, held, send(head, text), "%q %q", head, text)
		}
	}
	write(map[string]any{"content": "预算 123", "metadata": nil})
	assert.Equal(t, held, send(extractHead, "预算 123"), "任务没有会话编号")
	assert.Equal(t, held, send(extractFrom("omp", ""), "预算 123"), "任务没有会话编号")
	write(map[string]any{"content": "预算 123", "metadata": map[string]any{"session_id": ""}})
	assert.Equal(t, held, send(extractFrom("omp", "session_id: "), "预算 123"), "会话编号是空的")
	write(map[string]any{"content": "预算 123", "context": "说明第一行\n第二行"})
	assert.Equal(t, ok, send(extractFrom("说明第一行\n第二行", "session_id: S"), "预算 123"), "主动记的，上下文有几行")
}

// 过长的一块会被拆成两半并发抽取：关掉项目后一半被推迟，任务回去排队，另一半还在发。这时没有任务在跑，也不能放行。
func TestOrphanHalfIsHeld(t *testing.T) {
	e, f := newProjectEnv(t)
	require.NoError(t, e.svc.SyncProjects(context.Background()))
	send := func(text string) int {
		return e.post(t, "retain/chat/completions", "", e.token, map[string]any{"model": "x", "user": "oryn",
			"messages": []any{map[string]any{"role": "user", "content": extractHead + text}}}).Code
	}
	f.set(retainOp("r", "prj_off", "processing", "d"))
	assert.Equal(t, http.StatusTooManyRequests, send("写入 d"))
	f.set(retainOp("r", "prj_off", "pending", "d"))
	assert.Equal(t, http.StatusTooManyRequests, send("写入 d"), "任务已经回去排队")
	f.set(retainOp("r", "prj_off", "pending", "d"), retainOp("s", "prj_on", "processing", "s"))
	assert.Equal(t, http.StatusTooManyRequests, send("写入 d"), "只有别的项目在写")
	assert.Equal(t, http.StatusOK, send("写入 s"), "开着的项目照常，拆开的一半也对得上")
	_, err := e.svc.PutProject(context.Background(), "prj_off", true)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, send("写入 d"), "都开着时不用对")
}
