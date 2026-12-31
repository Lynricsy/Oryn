package api_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/ownermem"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// m49MemoryEnv 装配主人记忆服务（不连 Hindsight：M16 记忆未配置），并给出进程内入口（主体为全局助手对话）。
func m49MemoryEnv(t *testing.T) (*h2Env, *api.Internal) {
	t.Helper()
	var internal *api.Internal
	e := newH2EnvWith(t, func(s *api.Server) {
		s.OwnerMemory = &api.OwnerMemoryDeps{Service: ownermem.New(ownermem.Config{Store: s.Store})}
		internal = api.NewInternal(s)
	})
	return e, internal
}

// TestNotesVersionsAPI（M49）：PUT 备忘时旧文本存为旧版（by = owner）；列出旧版；恢复后当前文本也成了旧版，可以再恢复；
// 别的 Bot 的旧版 404；Bot 不存在 404。
func TestNotesVersionsAPI(t *testing.T) {
	e := newH2Env(t)
	c := h2DeviceToken(t, e)
	r := e.do("POST", "/api/v1/bots", c, map[string]any{"name": "Ada"})
	require.Equal(t, 201, r.status, string(r.body))
	var created struct {
		Bot botJSON `json:"bot"`
	}
	r.json(t, &created)
	ada := created.Bot.ID

	for _, text := range []string{"v1", "v2", "v3"} {
		require.Equal(t, 200, e.do("PUT", "/api/v1/bots/"+ada+"/notes", c, map[string]any{"text": text}).status)
	}
	type version struct {
		ID      int64  `json:"id"`
		Text    string `json:"text"`
		By      string `json:"by"`
		SavedAt int64  `json:"savedAt"`
	}
	list := func(bot string) []version {
		t.Helper()
		r := e.do("GET", "/api/v1/bots/"+bot+"/notes/versions", c, nil)
		require.Equal(t, 200, r.status, string(r.body))
		var out struct {
			Items []version `json:"items"`
		}
		r.json(t, &out)
		return out.Items
	}
	vs := list(ada)
	require.Len(t, vs, 2)
	assert.Equal(t, "v2", vs[0].Text)
	assert.Equal(t, "owner", vs[0].By)
	assert.Equal(t, "v1", vs[1].Text)

	r = e.do("POST", "/api/v1/bots/"+ada+"/notes/restore", c, map[string]any{"versionId": vs[1].ID})
	require.Equal(t, 200, r.status, string(r.body))
	var notes struct {
		Text string `json:"text"`
	}
	r.json(t, &notes)
	assert.Equal(t, "v1", notes.Text)
	vs = list(ada)
	require.Len(t, vs, 3)
	assert.Equal(t, "v3", vs[0].Text)
	assert.Equal(t, "restore", vs[0].By)

	// 恢复可以再撤
	require.Equal(t, 200, e.do("POST", "/api/v1/bots/"+ada+"/notes/restore", c, map[string]any{"versionId": vs[0].ID}).status)
	r = e.do("GET", "/api/v1/bots/"+ada+"/notes", c, nil)
	r.json(t, &notes)
	assert.Equal(t, "v3", notes.Text)

	r = e.do("POST", "/api/v1/bots/bot_primary/notes/restore", c, map[string]any{"versionId": vs[0].ID})
	assert.Equal(t, 404, r.status, "别的 Bot 的旧版")
	assert.Equal(t, "not_found", r.code(t))
	assert.Empty(t, list("bot_primary"))
	assert.Equal(t, 404, e.do("GET", "/api/v1/bots/bot_nope/notes/versions", c, nil).status)
}

// TestJournalAPI（M49）：主 Bot 没有私有日志 400；记忆不可用 409；不是日志的 document 404（不碰 Hindsight）；Bot 不存在 404。
func TestJournalAPI(t *testing.T) {
	e, _ := m49MemoryEnv(t)
	c := h2DeviceToken(t, e)
	r := e.do("POST", "/api/v1/bots", c, map[string]any{"name": "Ada"})
	require.Equal(t, 201, r.status, string(r.body))
	var created struct {
		Bot botJSON `json:"bot"`
	}
	r.json(t, &created)
	ada := created.Bot.ID

	r = e.do("GET", "/api/v1/bots/bot_primary/journal", c, nil)
	assert.Equal(t, 400, r.status)
	assert.Equal(t, "primary_bot_no_private_memory", r.code(t))
	r = e.do("GET", "/api/v1/bots/"+ada+"/journal?limit=5", c, nil)
	assert.Equal(t, 409, r.status)
	assert.Equal(t, "bot_memory_unavailable", r.code(t))
	r = e.do("DELETE", "/api/v1/bots/"+ada+"/journal/journal:2026-12-05:bj_01JZZZZZZZZZZZZZZZZZZZZZZZ", c, nil)
	assert.Equal(t, 409, r.status)
	r = e.do("DELETE", "/api/v1/bots/"+ada+"/journal/conv:c:0", c, nil)
	assert.Equal(t, 404, r.status, "只删日志")
	assert.Equal(t, "not_found", r.code(t))
	assert.Equal(t, 404, e.do("GET", "/api/v1/bots/bot_nope/journal", c, nil).status)
}

// TestOwnerMemoryChangesAPI（M49）：改动清单记下改动方（主人经 REST 为 owner，全局助手经 oryn 工具为 bot 并带对话）；
// 撤销：可撤的 204 并改回主题，已撤 409，不可撤 409；主题版本与固定：主题不存在 404。
func TestOwnerMemoryChangesAPI(t *testing.T) {
	e, internal := m49MemoryEnv(t)
	c := h2DeviceToken(t, e)
	ctx := context.Background()
	for _, id := range []string{"T-a", "T-b"} {
		require.NoError(t, e.st.Q.CreateThread(ctx, db.CreateThreadParams{
			ID: id, Title: "标题" + id, TitleSource: "auto", State: "idle", StateChangedAt: 1, SessionDir: "d", CreatedAt: 1, UpdatedAt: 1, Kind: "assistant",
		}))
	}
	// 主人排除 T-a；助手排除 T-b（助手记忆没开：只记排除项与改动）
	require.Equal(t, 200, e.do("PUT", "/api/v1/owner-memory/exclusions/thread/T-a", c, nil).status)
	status, _, body, _ := internal.Do(ctx, "T-main", http.MethodPut, "/api/v1/owner-memory/exclusions/thread/T-b", "", nil, 1<<20)
	require.Equal(t, 200, status, string(body))

	type change struct {
		ID       string  `json:"id"`
		Kind     string  `json:"kind"`
		By       string  `json:"by"`
		ThreadID *string `json:"threadId"`
		Subject  *string `json:"subject"`
		Undoable bool    `json:"undoable"`
		UndoneAt *int64  `json:"undoneAt"`
	}
	list := func() []change {
		t.Helper()
		r := e.do("GET", "/api/v1/owner-memory/changes?limit=10", c, nil)
		require.Equal(t, 200, r.status, string(r.body))
		var out struct {
			Items   []change `json:"items"`
			HasMore bool     `json:"hasMore"`
		}
		r.json(t, &out)
		return out.Items
	}
	items := list()
	require.Len(t, items, 2)
	assert.Equal(t, "bot", items[0].By)
	assert.Equal(t, "T-b", *items[0].ThreadID)
	assert.Equal(t, "owner", items[1].By)
	assert.Equal(t, "标题T-a", *items[1].Subject)
	assert.Equal(t, "source_forgotten", items[1].Kind)
	assert.False(t, items[1].Undoable)
	r := e.do("POST", "/api/v1/owner-memory/changes/"+items[1].ID+"/undo", c, nil)
	assert.Equal(t, 409, r.status)
	assert.Equal(t, "not_undoable", r.code(t))

	// 一条可撤的归档：撤销即恢复
	_, err := e.st.DB.ExecContext(ctx, `INSERT INTO owner_memory_topics (model_id, name, scope, status, created_at, updated_at)
		VALUES ('owner-topic-a', 'A', 'a', 'archived', 1, 1)`)
	require.NoError(t, err)
	_, err = e.st.DB.ExecContext(ctx, `INSERT INTO owner_memory_changes (id, at, kind, actor, topic_id, subject, undoable)
		VALUES ('omc_01JZZZZZZZZZZZZZZZZZZZZZZZ', 9999999999999, 'topic_archived', 'daily', 'owner-topic-a', 'A', 1)`)
	require.NoError(t, err)
	assert.Equal(t, 204, e.do("POST", "/api/v1/owner-memory/changes/omc_01JZZZZZZZZZZZZZZZZZZZZZZZ/undo", c, nil).status)
	var st string
	require.NoError(t, e.st.DB.QueryRowContext(ctx, `SELECT status FROM owner_memory_topics WHERE model_id = 'owner-topic-a'`).Scan(&st))
	assert.Equal(t, "active", st)
	r = e.do("POST", "/api/v1/owner-memory/changes/omc_01JZZZZZZZZZZZZZZZZZZZZZZZ/undo", c, nil)
	assert.Equal(t, 409, r.status)
	assert.Equal(t, "already_undone", r.code(t))
	assert.Equal(t, 404, e.do("POST", "/api/v1/owner-memory/changes/omc_01JYYYYYYYYYYYYYYYYYYYYYYY/undo", c, nil).status)

	// 主题版本：没有版本时为空；主题不存在 404；固定不存在的版本 404
	r = e.do("GET", "/api/v1/owner-memory/topics/owner-topic-a/versions", c, nil)
	require.Equal(t, 200, r.status, string(r.body))
	assert.JSONEq(t, `{"items":[]}`, string(r.body))
	assert.Equal(t, 404, e.do("GET", "/api/v1/owner-memory/topics/owner-topic-none/versions", c, nil).status)
	assert.Equal(t, 404, e.do("PUT", "/api/v1/owner-memory/topics/owner-topic-a/pin", c, map[string]any{"versionId": "omv_x"}).status)
	assert.Equal(t, 204, e.do("PUT", "/api/v1/owner-memory/topics/owner-topic-a/pin", c, map[string]any{"versionId": nil}).status)
}

// 忘掉的标记与「不进助手记忆」在排除项里各列一条，取消时写明是哪一种；没写明的（旧网页）遇到忘掉的要求刷新，带前缀的编号一律不认。
func TestOwnerMemoryForgottenExclusionAPI(t *testing.T) {
	e, _ := m49MemoryEnv(t)
	c := h2DeviceToken(t, e)
	ctx := context.Background()
	require.NoError(t, e.st.Q.CreateThread(ctx, db.CreateThreadParams{
		ID: "T-a", Title: "甲", TitleSource: "auto", State: "idle", StateChangedAt: 1, SessionDir: "d", CreatedAt: 1, UpdatedAt: 1, Kind: "work",
	}))
	const root = "/api/v1/owner-memory/exclusions"
	type item struct {
		TargetID  string `json:"targetId"`
		Name      string `json:"name"`
		Forgotten bool   `json:"forgotten"`
	}
	list := func() []item {
		t.Helper()
		var out struct {
			Items []item `json:"items"`
		}
		e.do("GET", root, c, nil).json(t, &out)
		return out.Items
	}
	del := func(target string) int { return e.do("DELETE", root+"/thread/"+target, c, nil).status }
	plain, gone := item{"T-a", "甲", false}, item{"T-a", "甲", true}
	assert.Equal(t, 404, e.do("PUT", root+"/thread/forgotten%3AT-a", c, nil).status)
	require.Equal(t, 200, e.do("PUT", root+"/thread/T-a", c, nil).status)
	require.NoError(t, e.st.Q.InsertOwnerMemoryExclusion(ctx, db.InsertOwnerMemoryExclusionParams{Kind: "thread", TargetID: "forgotten:T-a", CreatedAt: 9e15}))
	assert.Equal(t, []item{plain, gone}, list())
	for _, target := range []string{"forgotten%3AT-a", "forgotten%3AT-a?forgotten=false", "forgotten%3AT-a?forgotten=true"} {
		assert.Equal(t, 404, del(target), target)
	}
	r := e.do("DELETE", root+"/thread/T-a", c, nil)
	assert.Equal(t, 409, r.status)
	assert.Equal(t, "not_found", r.code(t), "0.3.4 的网页对这个码显示「刷新页面后再试」")
	assert.Equal(t, []item{plain, gone}, list())
	assert.Equal(t, 204, del("T-a?forgotten=true"))
	assert.Equal(t, 204, del("T-a?forgotten=true"), "应答丢了重试")
	assert.Equal(t, []item{plain}, list())
	assert.Equal(t, 204, del("T-a?forgotten=false"))
	assert.Empty(t, list())
}
