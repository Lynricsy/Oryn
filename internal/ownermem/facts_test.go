package ownermem_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/memory"
	"github.com/Lynricsy/Oryn/internal/ownermem"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func (e *env) addFact(id, typ, text string, extra map[string]any) {
	e.setFake(func(f *fakeHS) {
		if f.facts == nil {
			f.facts = map[string]map[string]any{}
		}
		m := map[string]any{"id": id, "type": typ, "text": text, "state": "valid"}
		for k, v := range extra {
			m[k] = v
		}
		f.facts[id] = m
		f.factOrder = append(f.factOrder, id)
	})
}

// staleTopics 返回遗忘后等待刷新的主题 id。
func (e *env) staleTopics(t *testing.T) []string {
	t.Helper()
	list, err := e.svc.Topics(context.Background())
	require.NoError(t, err)
	var out []string
	for _, it := range list.Items {
		if it.Stale {
			out = append(out, it.ID)
		}
	}
	return out
}

func memErr(t *testing.T, err error) *memory.Error {
	t.Helper()
	var me *memory.Error
	require.ErrorAs(t, err, &me)
	return me
}

// TestOwnerMemoryFactsProvenance:出处——只含主人消息为 owner，含助手消息为 mixed（带线程与 seq 范围），
// 明确记忆为 explicit，observation 沿来源事实回溯，回溯不到为 unknown。
func TestOwnerMemoryFactsProvenance(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	e.enable(t)
	e.thread(t, "c1", "assistant", "idle", 1, time.Hour)
	e.addFact("f1", "world", "主人住在新加坡", map[string]any{
		"document_id": "conv:c1:0", "metadata": map[string]any{"seqs": "3", "roles": "owner"}})
	e.addFact("f2", "world", "主人决定用 OAuth App", map[string]any{
		"document_id": "conv:c1:0", "metadata": map[string]any{"seqs": "4,5", "roles": "owner,assistant"}})
	e.addFact("f3", "world", "主人喜欢狐狸", map[string]any{"document_id": "explicit:ome_X"})
	e.addFact("o1", "observation", "主人常驻新加坡", map[string]any{"source_memory_ids": []string{"f1"}})
	e.addFact("o2", "observation", "无来源", nil)

	list, err := e.svc.Facts(ctx, apigen.ListOwnerMemoryFactsParams{})
	require.NoError(t, err)
	require.Len(t, list.Items, 5)
	byID := map[string]apigen.OwnerMemoryProvenance{}
	for _, it := range list.Items {
		byID[it.ID] = it.Provenance
	}
	p := byID["f1"]
	assert.Equal(t, apigen.OwnerMemoryProvenanceOwner, p.Kind)
	assert.Equal(t, "c1", *p.ThreadID)
	assert.Equal(t, "标题c1", *p.ThreadTitle)
	assert.Equal(t, "assistant", *p.ThreadKind)
	assert.Equal(t, int64(3), *p.SeqFrom)
	p = byID["f2"]
	assert.Equal(t, apigen.OwnerMemoryProvenanceMixed, p.Kind)
	assert.Equal(t, int64(4), *p.SeqFrom)
	assert.Equal(t, int64(5), *p.SeqTo)
	assert.Equal(t, apigen.OwnerMemoryProvenanceExplicit, byID["f3"].Kind)
	assert.Equal(t, apigen.OwnerMemoryProvenanceOwner, byID["o1"].Kind, "observation 沿来源事实回溯")
	assert.Equal(t, "conv:c1:0", *byID["o1"].DocumentID)
	assert.Equal(t, apigen.OwnerMemoryProvenanceUnknown, byID["o2"].Kind)

	world := apigen.World
	lim := 2
	list, err = e.svc.Facts(ctx, apigen.ListOwnerMemoryFactsParams{Type: &world, Limit: &lim})
	require.NoError(t, err)
	assert.Len(t, list.Items, 2)
	assert.True(t, list.HasMore)

	// 召回：来源事实随结果给出
	e.setFake(func(f *fakeHS) {
		f.recallHits = []map[string]any{{"id": "o1", "text": "主人常驻新加坡", "type": "observation", "source_fact_ids": []string{"f2"}}}
	})
	q := "住在哪"
	list, err = e.svc.Facts(ctx, apigen.ListOwnerMemoryFactsParams{Q: &q})
	require.NoError(t, err)
	require.Len(t, list.Items, 1)
	assert.Equal(t, apigen.OwnerMemoryProvenanceMixed, list.Items[0].Provenance.Kind)
}

// TestOwnerMemoryFactState:world 事实失效与恢复；失效后主题在刷新完成前不可注入；observation 不能直接失效。
func TestOwnerMemoryFactState(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	e.enable(t)
	e.addFact("f1", "world", "主人住在上海", nil)
	e.addFact("o1", "observation", "x", nil)
	assert.Empty(t, e.staleTopics(t))

	reason := "搬家了"
	require.NoError(t, e.svc.SetFactState(ctx, "f1", apigen.OwnerMemoryFactStateUpdate{State: apigen.Invalidated, Reason: &reason}))
	require.Len(t, e.hs.factPatches, 1)
	assert.Equal(t, "invalidated", e.hs.factPatches[0]["state"])
	assert.Equal(t, "搬家了", e.hs.factPatches[0]["reason"])
	assert.Equal(t, []string{ownermem.ProfileTopicID}, e.staleTopics(t), "刷新完成前主题不可注入")
	assert.Contains(t, e.hs.refreshes, ownermem.ProfileTopicID, "失效后提交刷新")

	list, err := e.svc.Facts(ctx, apigen.ListOwnerMemoryFactsParams{})
	require.NoError(t, err)
	assert.Equal(t, apigen.OwnerMemoryFactInvalidated, list.Items[0].State)

	require.NoError(t, e.svc.SetFactState(ctx, "f1", apigen.OwnerMemoryFactStateUpdate{State: apigen.Valid}))
	assert.Equal(t, "valid", e.hs.factPatches[1]["state"])

	assert.Equal(t, 400, memErr(t, e.svc.SetFactState(ctx, "o1", apigen.OwnerMemoryFactStateUpdate{State: apigen.Invalidated})).Status)
	assert.Equal(t, 404, memErr(t, e.svc.SetFactState(ctx, "nope", apigen.OwnerMemoryFactStateUpdate{State: apigen.Invalidated})).Status)
}

// TestOwnerMemoryForgetSource:按来源遗忘删除全部 document，主题在刷新完成前不可注入；没有新内容时不会被写回，
// 有新内容时重新写入。
func TestOwnerMemoryForgetSource(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	e.enable(t)
	e.thread(t, "c", "assistant", "idle", 1, time.Hour)
	require.Equal(t, 1, e.scan(t))

	out, err := e.svc.ForgetSource(ctx, "c")
	require.NoError(t, err)
	assert.Equal(t, apigen.MemoryForgetResult{Deleted: 1}, out)
	assert.Equal(t, []string{"conv:c:0"}, e.hs.deletes)
	assert.Equal(t, []string{ownermem.ProfileTopicID}, e.staleTopics(t))

	srcs, err := e.svc.Sources(ctx, apigen.ListOwnerMemorySourcesParams{})
	require.NoError(t, err)
	require.Len(t, srcs.Items, 1)
	assert.Equal(t, 0, srcs.Items[0].Chunks)
	assert.Equal(t, "标题c", *srcs.Items[0].ThreadTitle)

	assert.Equal(t, 0, e.scan(t), "没有新内容不写回")
	e.now = e.now.Add(2 * time.Hour)
	e.touch(t, "c", time.Hour)
	assert.Equal(t, 1, e.scan(t), "有新内容时重新写入")

	assert.Equal(t, 404, memErr(t, func() error { _, err := e.svc.ForgetSource(ctx, "none"); return err }()).Status)
}

// MM1-02：按来源遗忘后同一对话又来了新消息，之后的写入只写遗忘之后的内容，遗忘前的原文不再写回 bank；
// 再往后的增量写入也保持这一点。
func TestOwnerMemoryForgetSourceWritesOnlyNewContent(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	e.enable(t)
	e.thread(t, "c", "assistant", "idle", 3, time.Hour)
	require.Equal(t, 1, e.scan(t))

	_, err := e.svc.ForgetSource(ctx, "c")
	require.NoError(t, err)
	written := func(from int) string {
		e.hs.mu.Lock()
		defer e.hs.mu.Unlock()
		raw, err := json.Marshal(e.hs.retains[from:])
		require.NoError(t, err)
		return string(raw)
	}

	for i := 3; i < 5; i++ {
		before := e.retainCount()
		e.now = e.now.Add(2 * time.Hour)
		e.turns(t, "c", i, 1) // 遗忘后主人在同一对话继续发一条
		e.touch(t, "c", time.Hour)
		require.Equal(t, 1, e.scan(t))
		body := written(before)
		require.Contains(t, body, fmt.Sprintf("第 %d 个问题", i), "新消息应写入")
		for j := range 3 {
			assert.NotContains(t, body, fmt.Sprintf("第 %d 个问题", j), "遗忘前的原文不应被写回 bank（第 %d 轮）", i)
		}
	}
}

// TestOwnerMemoryExclusions:排除对话或项目时已写入的立即遗忘；列表带名称；取消排除。
func TestOwnerMemoryExclusions(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	e.enable(t)
	require.NoError(t, e.st.Q.CreateProject(ctx, db.CreateProjectParams{ID: "p", Name: "项目P", CreatedAt: 1, UpdatedAt: 1}))
	e.thread(t, "a", "assistant", "idle", 1, time.Hour)
	e.thread(t, "b", "work", "idle", 1, time.Hour)
	e.exec(t, `UPDATE threads SET project_id = 'p' WHERE id = 'b'`)
	require.Equal(t, 2, e.scan(t))

	out, err := e.svc.PutExclusion(ctx, apigen.OwnerMemoryExclusionThread, "a")
	require.NoError(t, err)
	assert.Equal(t, 1, out.Deleted)
	out, err = e.svc.PutExclusion(ctx, apigen.OwnerMemoryExclusionProject, "p")
	require.NoError(t, err)
	assert.Equal(t, 1, out.Deleted)
	assert.ElementsMatch(t, []string{"conv:a:0", "thread:b:0"}, e.hs.deletes)

	list, err := e.svc.Exclusions(ctx)
	require.NoError(t, err)
	require.Len(t, list.Items, 2)
	names := []string{*list.Items[0].Name, *list.Items[1].Name}
	assert.ElementsMatch(t, []string{"项目P", "标题a"}, names)

	_, err = e.svc.PutExclusion(ctx, apigen.OwnerMemoryExclusionThread, "missing")
	assert.Equal(t, 404, memErr(t, err).Status)

	require.NoError(t, e.svc.DeleteExclusion(ctx, apigen.OwnerMemoryExclusionThread, "a", nil))
	assert.Equal(t, 404, memErr(t, e.svc.DeleteExclusion(ctx, apigen.OwnerMemoryExclusionThread, "a", nil)).Status)
	before := e.retainCount()
	assert.Equal(t, 1, e.scan(t), "取消排除后重新写入")
	assert.Contains(t, e.retainedText(before), "第 0 个问题", "只排除、没有按来源遗忘，旧对话也会重写")
}

func TestRememberSkillOwnerQuote(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	e.enable(t)
	e.thread(t, "x", "assistant", "idle", 0, time.Hour)
	c := &chain{e: e}
	c.skill(t, "记住技能正文", "记住茶不加糖\n\n<oryn-draft-edits>\nThe user edited these drafts from your earlier replies in place.\n<draft kind=\"doc\" title=\"稿\">\n记住原稿\n</draft>\n</oryn-draft-edits>")
	c.skill(t, "", " [Oryn GitHub comment]\n记住评论")
	c.skill(t, "", "[Oryn webhook]\n记住通知")
	c.skill(t, "", "<system-reminder>记住提醒</system-reminder>[Oryn email]\n记住邮件")
	c.skill(t, "", "<system-reminder>提醒</system-reminder>记住前半<advisory>记住建议</advisory>后半")
	c.add(t, "custom_message", map[string]any{"customType": "skill-prompt", "attribution": "agent",
		"details": map[string]any{"args": "记住代理"}})
	c.say(t, "user", "请看\n\n<oryn-attachments>\nThe user attached these files. They are stored outside the repository; read them when relevant and do not copy them into the repository unless asked.\n- /home/user/记住路径 (image/png, 3 bytes)\n</oryn-attachments>")
	c.say(t, "toolResult", "记住网页")
	c.say(t, "assistant", "记住答复")
	check := func(quote string, want apigen.OwnerMemoryExplicitStatus) {
		t.Helper()
		got, err := e.svc.Remember(ctx, "x", "偏好", &quote)
		require.NoError(t, err)
		assert.Equal(t, want, got.Status, quote)
	}
	for _, q := range []string{"记住技能正文", "记住原稿", "记住评论", "记住通知", "记住提醒", "记住邮件", "记住代理", "记住网页", "记住答复"} {
		check(q, apigen.OwnerMemoryExplicitPending)
	}
	check("记住路径", apigen.OwnerMemoryExplicitPending)
	check("记住建议", apigen.OwnerMemoryExplicitPending)
	check("记住前半后半", apigen.OwnerMemoryExplicitPending)
	check("记住茶不加糖", apigen.OwnerMemoryExplicitActive)
	assert.Equal(t, 1, e.retainCount())

	require.Equal(t, 1, e.scan(t))
	_, err := e.svc.ForgetSource(ctx, "x")
	require.NoError(t, err)
	check("记住茶不加糖", apigen.OwnerMemoryExplicitPending)
	gone, err := e.st.Q.IsThreadForgotten(ctx, "x")
	require.NoError(t, err)
	assert.False(t, gone, "按来源遗忘助手对话只记水位")
	c.say(t, "user", "记住新的要求")
	c.skill(t, "", "记住新的技能参数")
	check("记住新的要求", apigen.OwnerMemoryExplicitActive)
	check("记住新的技能参数", apigen.OwnerMemoryExplicitActive)
}

// 排除的是自动提取的对话来源，不是主人另行要求保存的明确记忆。
func TestRememberExcludedSource(t *testing.T) {
	for _, kind := range []string{"thread", "project", "forgotten"} {
		t.Run(kind, func(t *testing.T) {
			ctx := context.Background()
			e := newEnv(t, true)
			e.enable(t)
			e.thread(t, "x", "assistant", "idle", 0, time.Hour)
			switch kind {
			case "thread":
				_, err := e.svc.PutExclusion(ctx, apigen.OwnerMemoryExclusionThread, "x")
				require.NoError(t, err)
			case "project":
				e.exec(t, `INSERT INTO projects (id, name, created_at, updated_at) VALUES ('p', '项目', 1, 1)`)
				e.exec(t, `UPDATE threads SET project_id = 'p' WHERE id = 'x'`)
				_, err := e.svc.PutExclusion(ctx, apigen.OwnerMemoryExclusionProject, "p")
				require.NoError(t, err)
			case "forgotten":
				e.exec(t, `INSERT INTO owner_memory_exclusions(kind, target_id, created_at) VALUES ('thread', 'forgotten:x', 1)`)
			}
			c := &chain{e: e}
			c.say(t, "user", "记住普通消息")
			c.skill(t, "", "记住技能参数")
			require.Zero(t, c.scan(t))
			require.Zero(t, e.retainCount(), "排除后不自动写入")
			for _, quote := range []string{"记住普通消息", "记住技能参数"} {
				got, err := e.svc.Remember(ctx, "x", quote, &quote)
				require.NoError(t, err)
				assert.Equal(t, apigen.OwnerMemoryExplicitActive, got.Status, quote)
			}
			assert.Equal(t, 2, e.retainCount())
		})
	}
}

// TestOwnerMemoryExplicit:管理页新建直接写入 explicit: document；remember 的原话出现在主人消息里才直接生效，
// 否则待确认，批准（可改写）后写入；修改已生效的重写 document；删除已生效的删除 document。
func TestOwnerMemoryExplicit(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	e.enable(t)
	e.thread(t, "c", "assistant", "idle", 1, time.Hour)

	created, err := e.svc.CreateExplicit(ctx, "  主人的猫叫团子 ")
	require.NoError(t, err)
	assert.Equal(t, apigen.OwnerMemoryExplicitActive, created.Status)
	assert.Equal(t, "主人的猫叫团子", created.Content)
	require.Equal(t, 1, e.retainCount())
	it := e.hs.retains[0][0]
	assert.Equal(t, "explicit:"+created.ID, it["document_id"])
	assert.Contains(t, it["tags"], "src:explicit")
	assert.Contains(t, it["content"], "主人的猫叫团子")

	// 原话出现在主人消息里（e.turns 写的是「第 0 个问题：…」）
	quote := "第 0 个问题"
	direct, err := e.svc.Remember(ctx, "c", "主人问过第 0 个问题", &quote)
	require.NoError(t, err)
	assert.Equal(t, apigen.OwnerMemoryExplicitActive, direct.Status)
	assert.Equal(t, 2, e.retainCount())

	// 原话只出现在助手回复里 -> 待确认，不写入
	fake := "第 0 个回答"
	pending, err := e.svc.Remember(ctx, "c", "助手编的", &fake)
	require.NoError(t, err)
	assert.Equal(t, apigen.OwnerMemoryExplicitPending, pending.Status)
	assert.Equal(t, "标题c", *pending.SourceThreadTitle)
	assert.Equal(t, 2, e.retainCount())
	st, err := e.svc.Status(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, st.PendingExplicit)

	list, err := e.svc.ListExplicit(ctx)
	require.NoError(t, err)
	require.Len(t, list.Items, 3)
	assert.Equal(t, pending.ID, list.Items[0].ID, "待确认的在前")

	fixed := "改写后的内容"
	approved, err := e.svc.ApproveExplicit(ctx, pending.ID, &fixed)
	require.NoError(t, err)
	assert.Equal(t, apigen.OwnerMemoryExplicitActive, approved.Status)
	require.Equal(t, 3, e.retainCount())
	assert.Equal(t, "explicit:"+pending.ID, e.hs.retains[2][0]["document_id"])
	assert.Contains(t, e.hs.retains[2][0]["content"], "改写后的内容")
	_, err = e.svc.ApproveExplicit(ctx, pending.ID, nil)
	assert.Equal(t, 409, memErr(t, err).Status)

	updated, err := e.svc.UpdateExplicit(ctx, created.ID, "主人的猫叫年糕")
	require.NoError(t, err)
	assert.Equal(t, "主人的猫叫年糕", updated.Content)
	require.Equal(t, 4, e.retainCount())
	assert.Equal(t, "replace", e.hs.retains[3][0]["update_mode"])

	require.NoError(t, e.svc.DeleteExplicit(ctx, created.ID))
	assert.Contains(t, e.hs.deletes, "explicit:"+created.ID)
	_, err = e.svc.UpdateExplicit(ctx, created.ID, "x")
	assert.Equal(t, 404, memErr(t, err).Status)
}

// 按来源遗忘工作线程之后，它已有的、以后的副本都不会把遗忘前的对话写回助手记忆；工程记忆不受影响，别的线程照常。
func TestForgetWorkSourceCoversForks(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	e.enable(t)
	fork := func(id string) {
		e.thread(t, id, "work", "idle", 2, time.Hour)
		_, err := e.st.DB.Exec(`UPDATE threads SET parent_thread_id = 'src', forked_from_entry_id = 'x', image_scope = 'src' WHERE id = ?`, id)
		require.NoError(t, err)
		require.NoError(t, e.st.Q.CopyThreadExclusion(ctx, db.CopyThreadExclusionParams{Source: "src", Fork: id}))
		require.NoError(t, e.st.Q.InheritOwnerMemoryBoundary(ctx, db.InheritOwnerMemoryBoundaryParams{Source: "src", Fork: id, Now: 1}))
	}
	e.thread(t, "src", "work", "idle", 2, time.Hour)
	require.Equal(t, 1, e.scan(t))
	fork("before")
	_, err := e.svc.ForgetSource(ctx, "src")
	require.NoError(t, err)
	fork("after")
	n := e.retainCount()
	e.turns(t, "src", 2, 1)
	e.touch(t, "src", time.Hour)
	e.thread(t, "other", "work", "idle", 1, time.Hour)
	assert.Equal(t, 1, e.scan(t))
	assert.Equal(t, []string{"thread:other:0"}, e.docsSince(n))
	off, err := e.st.Q.IsThreadForgotten(ctx, "src")
	require.NoError(t, err)
	assert.False(t, off, "工程记忆照常")

	// 副本重排了序号，取消自己的两种标记也不能解除继承的遗忘；副本独有的消息要留下。
	e.exec(t, `DELETE FROM entries WHERE thread_id = 'after'`)
	e.turns(t, "after", 0, 3)
	_, err = e.mem.ForgetThread(ctx, "after")
	require.NoError(t, err)
	require.NoError(t, e.svc.DeleteExclusion(ctx, apigen.OwnerMemoryExclusionThread, "after", new(true)))
	for _, id := range []string{"src", "before", "after"} {
		require.NoError(t, e.svc.DeleteExclusion(ctx, apigen.OwnerMemoryExclusionThread, id, new(false)))
	}
	n = e.retainCount()
	e.scan(t)
	assert.ElementsMatch(t, []string{"thread:src:0", "thread:after:0"}, e.docsSince(n))
	body := e.retainedText(n)
	assert.NotContains(t, body, "第 0 个问题")
	assert.NotContains(t, body, "第 1 个问题")
	assert.Equal(t, 2, strings.Count(body, "第 2 个问题"))
}

// 忘掉的线程也不进助手记忆：已写入的随之清掉，不占扫描名额，不计入回填，近况里也不列；排除项里两种各列一条、都带标题。
func TestForgottenLeavesAssistantMemory(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	e.enable(t)
	for _, id := range []string{"now", "later"} { // 正在进行的助手对话，只用来读近况
		require.NoError(t, e.st.Q.CreateThread(ctx, db.CreateThreadParams{ID: id, TitleSource: "auto", State: "idle", StateChangedAt: 1, SessionDir: "d", CreatedAt: 1, UpdatedAt: 1, Kind: "assistant"}))
	}
	for _, id := range []string{"gone", "kept"} {
		e.thread(t, id, "work", "idle", 1, time.Hour)
		_, err := e.st.DB.Exec(`UPDATE threads SET title = 'title-' || id WHERE id = ?`, id)
		require.NoError(t, err)
	}
	require.Equal(t, 2, e.scan(t))
	require.Contains(t, e.brief(t, "now"), "title-gone")
	_, err := e.mem.ForgetThread(ctx, "gone")
	require.NoError(t, err)

	e.turns(t, "gone", 1, 1)
	e.touch(t, "gone", 40*time.Minute)
	since := int64(0)
	due, err := e.st.Q.ListDueOwnerMemoryThreads(ctx, db.ListDueOwnerMemoryThreadsParams{Since: &since, Now: new(e.now.UnixMilli()), IdleBefore: new(e.now.UnixMilli()), Lim: 20})
	require.NoError(t, err)
	assert.Empty(t, due, "不占扫描名额")
	n := e.retainCount()
	e.scan(t)
	assert.Equal(t, n, e.retainCount())
	src, err := e.svc.Sources(ctx, apigen.ListOwnerMemorySourcesParams{})
	require.NoError(t, err)
	require.Len(t, src.Items, 1)
	assert.Equal(t, "kept", src.Items[0].ThreadID)
	st, err := e.svc.Status(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, st.BackfillTotal)
	brief := e.brief(t, "later")
	assert.NotContains(t, brief, "title-gone")
	assert.Contains(t, brief, "title-kept")
	list, err := e.svc.Exclusions(ctx)
	require.NoError(t, err)
	require.Len(t, list.Items, 1)
	assert.Equal(t, "title-gone", *list.Items[0].Name)
}

// 「忘掉」与「不进助手记忆」各设各的、各取消各的。时钟不走，几行的时间戳全都相同。每种次序之后两种记忆都真的写一次：
// 工程记忆经网关，助手记忆经扫描。
func TestForgottenAndExcludedAreSeparate(t *testing.T) {
	ctx := context.Background()
	const thread = apigen.OwnerMemoryExclusionThread
	type step func(t *testing.T, e *env, id string)
	exclude := func(t *testing.T, e *env, id string) {
		_, err := e.svc.PutExclusion(ctx, thread, id)
		require.NoError(t, err)
	}
	forget := func(t *testing.T, e *env, id string) {
		_, err := e.mem.ForgetThread(ctx, id)
		require.NoError(t, err)
	}
	undoExclude := func(t *testing.T, e *env, id string) {
		require.NoError(t, e.svc.DeleteExclusion(ctx, thread, id, new(false)))
	}
	undoForget := func(t *testing.T, e *env, id string) {
		require.NoError(t, e.svc.DeleteExclusion(ctx, thread, id, new(true)))
	}
	// 旧网页不写明取消哪一种：成功、请主人刷新（409）、没有这一条（404）
	oldPage := func(want int) step {
		return func(t *testing.T, e *env, id string) {
			err := e.svc.DeleteExclusion(ctx, thread, id, nil)
			if want == http.StatusNoContent {
				require.NoError(t, err)
				return
			}
			require.Equal(t, want, memErr(t, err).Status)
		}
	}
	// 副本照建线程时的做法抄标记，之后只动副本
	copied := func(t *testing.T, e *env, id string) {
		require.NoError(t, e.st.Q.CopyThreadExclusion(ctx, db.CopyThreadExclusionParams{Source: "src", Fork: id}))
	}
	onSource := func(s step) step { return func(t *testing.T, e *env, _ string) { s(t, e, "src") } }
	// 删会话那条，Hindsight 报错：这次彻底没删
	failDelete := func(t *testing.T, e *env, id string) {
		require.NoError(t, e.st.Q.UpsertMemoryDocument(ctx, db.UpsertMemoryDocumentParams{DocumentID: "sess-" + id, ThreadID: &id, Now: 1}))
		require.Error(t, e.mem.DeleteDocument(ctx, "sess-"+id))
		e.hs.mu.Lock()
		defer e.hs.mu.Unlock()
		require.Equal(t, 1, e.hs.projectDeletes)
	}
	for _, c := range []struct {
		name               string
		steps              []step
		project, assistant bool
	}{
		{"都没设", nil, true, true},
		{"只设不进助手记忆", []step{exclude}, true, false},
		{"只忘掉", []step{forget}, false, false},
		{"忘掉再取消", []step{forget, undoForget}, true, true},
		{"先设后忘，取消忘掉", []step{exclude, forget, undoForget}, true, false},
		{"先设后忘，取消不进助手记忆", []step{exclude, forget, undoExclude}, false, false},
		{"先忘后设，取消忘掉", []step{forget, exclude, undoForget}, true, false},
		{"先忘后设，取消不进助手记忆", []step{forget, exclude, undoExclude}, false, false},
		{"两个都取消", []step{exclude, forget, undoForget, undoExclude}, true, true},
		{"取消忘掉连发两遍", []step{exclude, forget, undoForget, undoForget}, true, false},
		{"取消不进助手记忆连发两遍", []step{exclude, forget, undoExclude, undoExclude}, false, false},
		{"取消忘掉后又单独设，应答丢了再重试", []step{forget, undoForget, exclude, undoForget}, true, false},
		{"旧网页，两种都有", []step{exclude, forget, oldPage(409), oldPage(409)}, false, false},
		{"旧网页，只有忘掉", []step{forget, oldPage(409), oldPage(409)}, false, false},
		{"旧网页，只有不进助手记忆", []step{exclude, oldPage(204), oldPage(404)}, true, true},
		{"副本只抄到不进助手记忆", []step{onSource(exclude), copied}, true, false},
		{"副本只抄到不进助手记忆，取消", []step{onSource(exclude), copied, undoExclude}, true, true},
		{"副本只抄到忘掉", []step{onSource(forget), copied}, false, false},
		{"副本只抄到忘掉，取消", []step{onSource(forget), copied, undoForget}, true, true},
		{"副本抄到两种，取消忘掉", []step{onSource(exclude), onSource(forget), copied, undoForget}, true, false},
		{"副本抄到两种，取消不进助手记忆", []step{onSource(exclude), onSource(forget), copied, undoExclude}, false, false},
		{"来源取消，副本不变", []step{onSource(forget), copied, onSource(undoForget)}, false, false},
		{"删除失败，之前没设", []step{failDelete}, true, true},
		{"删除失败，之前设过不进助手记忆", []step{exclude, failDelete}, true, false},
		{"删除失败，之前忘掉过", []step{forget, failDelete}, false, false},
		{"删除失败，之前两种都有", []step{exclude, forget, failDelete}, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, true)
			e.enable(t)
			require.NoError(t, e.st.Q.CreateProject(ctx, db.CreateProjectParams{ID: "p", Name: "p", CreatedAt: 1, UpdatedAt: 1}))
			for _, id := range []string{"src", "x"} {
				e.thread(t, id, "work", "idle", 1, time.Hour)
			}
			for _, s := range c.steps {
				s(t, e, "x")
			}
			// 工程记忆
			req := httptest.NewRequest("POST", "/v1/default/banks/any/memories", strings.NewReader(
				`{"items":[{"content":"甲","document_id":"sess-new","tags":["project:p"]}],"async":true}`))
			p := "p"
			rec := httptest.NewRecorder()
			memory.NewGateway(e.mem).ServeHTTP(rec, req.WithContext(memory.WithCaller(ctx, memory.Caller{OrbID: "o", ThreadID: "x", ProjectID: &p})))
			e.hs.mu.Lock()
			got := e.hs.projectRetains
			e.hs.mu.Unlock()
			if c.project {
				assert.Equal(t, 1, got, "工程记忆应写入：%d %s", rec.Code, rec.Body)
			} else {
				assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)
				assert.Zero(t, got, "工程记忆不应写入")
			}
			// 助手记忆
			e.scan(t)
			assert.Equal(t, c.assistant, slices.Contains(e.docsSince(0), "thread:x:0"), "助手记忆")
		})
	}
}

// 扫描已经列出、还没轮到写就被忘掉的线程，轮到时不再写进助手记忆。
func TestForgottenWhileQueued(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	e.enable(t)
	ids := []string{"a", "b"}
	for _, id := range ids {
		e.thread(t, id, "work", "idle", 1, time.Hour)
	}
	first := ""
	e.svc.SetAfterDueCheck(func(cur string) {
		if first != "" {
			return
		}
		first = cur
		for _, id := range ids {
			if id != cur {
				_, err := e.mem.ForgetThread(ctx, id)
				assert.NoError(t, err)
			}
		}
	})
	e.scan(t)
	assert.Equal(t, []string{"thread:" + first + ":0"}, e.docsSince(0))
}
