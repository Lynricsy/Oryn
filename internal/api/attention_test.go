package api_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/coord"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// M48：`GET assistant/attention`。主 Bot 派出的等你的工作线程进 waiting、在跑的计入 running、交给助手的定时进 upcoming；
// botId 过滤到别的 Bot 时为空；不存在 → 404。
func TestAssistantAttentionREST(t *testing.T) {
	e, _, _ := newComputerREST(t)
	ctx := context.Background()
	origin := bots.PrimaryID
	worker := func(state string) string {
		id := ids.Thread()
		require.NoError(t, e.st.Q.CreateThread(ctx, db.CreateThreadParams{ID: id, Kind: threads.KindWork, Title: "w " + state, TitleSource: "user",
			State: state, StateChangedAt: 10, SessionDir: "x", CreatedAt: 1, UpdatedAt: 1, OriginBotID: &origin}))
		return id
	}
	waiting := worker(threads.StateAwaitingInput)
	worker(threads.StateWorking)
	_, err := e.st.DB.ExecContext(ctx, `INSERT INTO schedules (id, mode, name, kind, spec, timezone, prompt, enabled, next_run_at, created_by,
		created_at, updated_at, hand_to_assistant) VALUES ('sch_a', 'new_thread', 'Daily digest', 'every', '1h0m0s', 'UTC', 'p', 1, 99, 'user', 1, 1, 1)`)
	require.NoError(t, err)
	b, err := bots.New(bots.Config{}, e.st).Create(ctx, bots.CreateParams{Name: new("Scout"), CreatedBy: bots.CreatedByOwner})
	require.NoError(t, err)

	get := func(query string) apigen.AssistantAttention {
		t.Helper()
		code, body := e.do("GET", "/api/v1/assistant/attention"+query, nil)
		require.Equal(t, 200, code, string(body))
		var out apigen.AssistantAttention
		require.NoError(t, json.Unmarshal(body, &out))
		return out
	}
	for _, q := range []string{"", "?botId=" + bots.PrimaryID} {
		got := get(q)
		require.Len(t, got.Waiting, 1, q)
		w := got.Waiting[0]
		assert.Equal(t, apigen.AttentionWorker, w.Kind)
		assert.Equal(t, waiting, w.ThreadID)
		assert.Equal(t, bots.PrimaryID, w.BotID)
		assert.Equal(t, map[string]int{bots.PrimaryID: 1}, got.Running)
		require.Len(t, got.Upcoming, 1)
		assert.Equal(t, apigen.AttentionSchedule, got.Upcoming[0].Kind)
		assert.Equal(t, "Daily digest", got.Upcoming[0].Name)
		assert.EqualValues(t, 99, *got.Upcoming[0].NextRunAt)
	}

	e.apiSrv.DiskLow = func() *apigen.DiskLow { return &apigen.DiskLow{FreeBytes: 5, TotalBytes: 1000} }
	assert.Equal(t, &apigen.DiskLow{FreeBytes: 5, TotalBytes: 1000}, get("").DiskLow)
	assert.Nil(t, get("?botId="+bots.PrimaryID).DiskLow, "单个 Bot 的查询不带")

	other := get("?botId=" + b.Bot.ID)
	assert.Empty(t, other.Waiting)
	assert.Empty(t, other.Running)
	assert.Empty(t, other.Upcoming)

	code, body := e.do("GET", "/api/v1/assistant/attention?botId=bot_nope", nil)
	assert.Equal(t, 404, code, string(body))
	assert.Equal(t, coord.CodeNotFound, errCode(body))
}
