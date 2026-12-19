package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
)

// M49：事项 REST。主人新建（createdBy = owner）、按编号或 id 读、列表与翻页；PATCH 带旧版本 → 409 item_changed；
// waiting 不带 note → 400；有在跑的线程时关闭 → 409 item_has_open_work，force + reason 放行；评论 → 201 并进事件时间线；
// 不存在 → 404。
func TestWorkItemREST(t *testing.T) {
	e, _, _ := newComputerREST(t)
	ctx := context.Background()
	decode := func(code int, body []byte, want int, v any) {
		t.Helper()
		require.Equal(t, want, code, string(body))
		if v != nil {
			require.NoError(t, json.Unmarshal(body, v))
		}
	}
	var it apigen.WorkItem
	// 图标必填且须是 Nerd Font 字形：缺失、emoji 都是 400，不占号
	code, body := e.do("POST", "/api/v1/work-items", map[string]any{"botId": bots.PrimaryID, "title": "no icon"})
	decode(code, body, 400, nil)
	code, body = e.do("POST", "/api/v1/work-items", map[string]any{"botId": bots.PrimaryID, "title": "emoji", "icon": "🧪"})
	decode(code, body, 400, nil)
	code, body = e.do("POST", "/api/v1/work-items", map[string]any{"botId": bots.PrimaryID, "title": "Ship the login fix", "doneMeans": "merged",
		"icon": "\U000F0093"})
	decode(code, body, 201, &it)
	assert.Equal(t, int64(1), it.Number)
	assert.Equal(t, "\U000F0093", it.Icon)
	assert.Equal(t, apigen.WorkItemCreatedByOwner, it.CreatedBy)
	assert.Equal(t, apigen.WorkItemStatusWorking, it.Status)
	assert.Empty(t, it.Links)
	assert.False(t, it.NeedsYou)

	code, body = e.do("POST", "/api/v1/work-items", map[string]any{"botId": bots.PrimaryID, "title": "Second", "icon": "\U000F0093"})
	decode(code, body, 201, nil)
	var list apigen.WorkItemList
	code, body = e.do("GET", "/api/v1/work-items?botId=bot_primary&limit=1", nil)
	decode(code, body, 200, &list)
	require.Len(t, list.Items, 1)
	assert.Equal(t, int64(2), list.Items[0].Number)
	require.NotNil(t, list.NextCursor)
	code, body = e.do("GET", fmt.Sprintf("/api/v1/work-items?botId=bot_primary&cursor=%d", *list.NextCursor), nil)
	decode(code, body, 200, &list)
	require.Len(t, list.Items, 1)
	assert.Equal(t, it.ID, list.Items[0].ID)

	var got apigen.WorkItem
	code, body = e.do("GET", "/api/v1/work-items/1", nil)
	decode(code, body, 200, &got)
	assert.Equal(t, it.ID, got.ID)
	code, body = e.do("GET", "/api/v1/work-items/"+it.ID, nil)
	decode(code, body, 200, &got)
	assert.Equal(t, int64(1), got.Number)

	// 挂一条在跑的线程：关闭被守卫拦下
	_, err := e.st.DB.ExecContext(ctx, `INSERT INTO threads (id, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind)
		VALUES ('T-live', 'auto', 'working', 0, 'd', 1, 1, 'work')`)
	require.NoError(t, err)
	code, body = e.do("PATCH", "/api/v1/work-items/1", map[string]any{"expectedVersion": it.Version, "addLinks": []map[string]string{{"kind": "thread", "ref": "T-live"}}})
	decode(code, body, 200, &got)
	assert.Equal(t, it.Version+1, got.Version)
	require.Len(t, got.Links, 1)
	assert.Equal(t, apigen.WorkItemLinkStateWorking, got.Links[0].State)
	require.Len(t, got.OpenWork, 1)

	code, body = e.do("PATCH", "/api/v1/work-items/1", map[string]any{"expectedVersion": it.Version, "title": "stale"})
	decode(code, body, 409, nil)
	assert.Contains(t, string(body), "item_changed")
	code, body = e.do("PATCH", "/api/v1/work-items/1", map[string]any{"expectedVersion": got.Version, "status": "waiting"})
	decode(code, body, 400, nil)
	code, body = e.do("PATCH", "/api/v1/work-items/1", map[string]any{"expectedVersion": got.Version, "status": "done"})
	decode(code, body, 409, nil)
	assert.Contains(t, string(body), "item_has_open_work")
	code, body = e.do("PATCH", "/api/v1/work-items/1", map[string]any{"expectedVersion": got.Version, "status": "done", "force": true, "reason": "shipped by hand"})
	decode(code, body, 200, &got)
	assert.Equal(t, apigen.WorkItemStatusDone, got.Status)
	assert.Equal(t, "shipped by hand", *got.CloseNote)

	code, body = e.do("POST", "/api/v1/work-items/1/comments", map[string]any{"text": "thanks"})
	decode(code, body, 201, nil)
	var evs apigen.WorkItemEventList
	code, body = e.do("GET", "/api/v1/work-items/1/events", nil)
	decode(code, body, 200, &evs)
	kinds := make([]apigen.WorkItemEventKind, len(evs.Events))
	for i, ev := range evs.Events {
		kinds[i] = ev.Kind
		assert.Equal(t, apigen.WorkItemActorOwner, ev.ActorKind)
	}
	assert.Equal(t, []apigen.WorkItemEventKind{"made", "linked", "status", "commented"}, kinds)
	assert.Equal(t, "thanks", evs.Events[3].Data["text"])

	code, body = e.do("GET", "/api/v1/work-items/99", nil)
	decode(code, body, 404, nil)
	code, body = e.do("POST", "/api/v1/work-items", map[string]any{"botId": "bot_nope", "title": "x", "icon": "\U000F0093"})
	decode(code, body, 404, nil)
}
