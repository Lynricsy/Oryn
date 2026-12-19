package api_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 主线发给主人的消息（M41）：从新到旧分页，游标续接；带 speechSince；线程不存在 → 404，坏游标 → 400。
func TestMainMessagesAPI(t *testing.T) {
	e := newH2Env(t)
	c := h2DeviceToken(t, e)
	ctx := context.Background()
	require.NoError(t, e.st.Q.CreateThread(ctx, db.CreateThreadParams{
		ID: "T-01932f6e-8d1a-7c3b-9f2e-0123456789ab", Title: "Main", TitleSource: "user", State: "idle", StateChangedAt: 1, SessionDir: "d",
		CreatedAt: 1, UpdatedAt: 1, Kind: "assistant",
	}))
	for i := 1; i <= 3; i++ {
		p := db.InsertMainMessageParams{
			ID: fmt.Sprintf("mmsg_%d", i), ThreadID: "T-01932f6e-8d1a-7c3b-9f2e-0123456789ab", BotID: "bot_primary", Text: fmt.Sprintf("msg %d", i),
			Source: "tool", ToolCallID: new(fmt.Sprintf("c%d", i)), CreatedAt: int64(i * 1000), Class: "agreed",
		}
		if i == 3 {
			p.Source, p.ToolCallID, p.AnchorEntryID, p.TurnKey = "fallback", nil, new("e9"), new("u9")
		}
		_, err := e.st.Q.InsertMainMessage(ctx, p)
		require.NoError(t, err)
	}
	bot, err := e.st.Q.GetPrimaryBot(ctx)
	require.NoError(t, err)

	type page struct {
		Items       []map[string]any `json:"items"`
		NextCursor  *string          `json:"nextCursor"`
		SpeechSince int64            `json:"speechSince"`
	}
	var p1 page
	r := e.do("GET", "/api/v1/threads/T-01932f6e-8d1a-7c3b-9f2e-0123456789ab/main-messages?limit=2", c, nil)
	require.Equal(t, 200, r.status, string(r.body))
	r.json(t, &p1)
	assert.Equal(t, bot.SpeechSince, p1.SpeechSince)
	require.Len(t, p1.Items, 2)
	assert.Equal(t, "mmsg_3", p1.Items[0]["id"])
	assert.Equal(t, "fallback", p1.Items[0]["source"])
	assert.Equal(t, "e9", p1.Items[0]["anchorEntryId"])
	assert.NotContains(t, p1.Items[0], "toolCallId")
	assert.Equal(t, "c2", p1.Items[1]["toolCallId"])
	require.NotNil(t, p1.NextCursor)

	var p2 page
	r = e.do("GET", "/api/v1/threads/T-01932f6e-8d1a-7c3b-9f2e-0123456789ab/main-messages?limit=2&cursor="+*p1.NextCursor, c, nil)
	require.Equal(t, 200, r.status, string(r.body))
	r.json(t, &p2)
	require.Len(t, p2.Items, 1)
	assert.Equal(t, "msg 1", p2.Items[0]["text"])
	assert.Nil(t, p2.NextCursor)

	assert.Equal(t, 404, e.do("GET", "/api/v1/threads/T-01932f6e-8d1a-7c3b-9f2e-0123456789ac/main-messages", c, nil).status)
	assert.Equal(t, 400, e.do("GET", "/api/v1/threads/T-01932f6e-8d1a-7c3b-9f2e-0123456789ab/main-messages?cursor=bad", c, nil).status)
}
