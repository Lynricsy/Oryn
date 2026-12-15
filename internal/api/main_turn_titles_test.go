package api_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 主线回合标题：只列生成成功的，按回合时间从新到旧分页、游标续接；线程不存在 → 404，坏游标 → 400；
// 补生成：线程不存在 → 404，不是主线 → 400。
func TestMainTurnTitlesAPI(t *testing.T) {
	e := newH2Env(t)
	c := h2DeviceToken(t, e)
	ctx := context.Background()
	const id = "T-01932f6e-8d1a-7c3b-9f2e-0123456789ab"
	require.NoError(t, e.st.Q.CreateThread(ctx, db.CreateThreadParams{
		ID: id, Title: "Main", TitleSource: "user", State: "idle", StateChangedAt: 1, SessionDir: "d",
		CreatedAt: 1, UpdatedAt: 1, Kind: "assistant",
	}))
	for i := 1; i <= 4; i++ {
		entry := fmt.Sprintf("e%d", i)
		_, err := e.st.Q.ClaimMainTurnTitle(ctx, db.ClaimMainTurnTitleParams{
			ThreadID: id, TurnEntryID: entry, BotID: "bot_primary", TurnAt: int64(i * 1000), AttemptedAt: 1,
		})
		require.NoError(t, err)
		status := "ok"
		if i == 2 {
			status = "failed"
		}
		require.NoError(t, e.st.Q.FinishMainTurnTitle(ctx, db.FinishMainTurnTitleParams{
			Status: status, Title: "标题 " + entry, Summary: "结果 " + entry, UpdatedAt: 9, ThreadID: id, TurnEntryID: entry,
		}))
	}

	type page struct {
		Items      []map[string]any `json:"items"`
		NextCursor *string          `json:"nextCursor"`
	}
	var p1, p2 page
	r := e.do("GET", "/api/v1/threads/"+id+"/turn-titles?limit=2", c, nil)
	require.Equal(t, 200, r.status, string(r.body))
	r.json(t, &p1)
	require.Len(t, p1.Items, 2)
	assert.Equal(t, "e4", p1.Items[0]["turnEntryId"])
	assert.Equal(t, "标题 e3", p1.Items[1]["title"])
	assert.Equal(t, "结果 e3", p1.Items[1]["summary"])
	assert.EqualValues(t, 3000, p1.Items[1]["turnAt"])
	require.NotNil(t, p1.NextCursor)
	r = e.do("GET", "/api/v1/threads/"+id+"/turn-titles?limit=2&cursor="+*p1.NextCursor, c, nil)
	require.Equal(t, 200, r.status, string(r.body))
	r.json(t, &p2)
	require.Len(t, p2.Items, 1, "失败的回合不列出")
	assert.Equal(t, "e1", p2.Items[0]["turnEntryId"])
	assert.Nil(t, p2.NextCursor)

	assert.Equal(t, 404, e.do("GET", "/api/v1/threads/T-01932f6e-8d1a-7c3b-9f2e-0123456789ac/turn-titles", c, nil).status)
	assert.Equal(t, 400, e.do("GET", "/api/v1/threads/"+id+"/turn-titles?cursor=bad", c, nil).status)
	assert.Equal(t, 404, e.do("POST", "/api/v1/threads/T-01932f6e-8d1a-7c3b-9f2e-0123456789ac/turn-titles/backfill", c, nil).status)
	assert.Equal(t, 400, e.do("POST", "/api/v1/threads/"+id+"/turn-titles/backfill", c, nil).status, "不是主线")
}
