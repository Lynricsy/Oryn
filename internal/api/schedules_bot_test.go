package api_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M44：定时的 REST 带 botId——读出时总带（主 Bot 为 bot_primary），新建缺省主 Bot、替换缺省沿用；
// 指向不存在或已归档的 Bot 回 400 invalid_request。
func TestScheduleBotID(t *testing.T) {
	e, _ := newScheduleEnv(t)
	ctx := context.Background()
	for _, id := range []string{"bot_ops", "bot_old"} {
		require.NoError(t, e.st.Q.InsertBot(ctx, db.InsertBotParams{ID: id, Persona: "p", CreatedAt: 1, UpdatedAt: 1,
			CreatedBy: "owner", ComputerBinding: "shared", ShortID: "s" + id}))
	}
	_, err := e.st.DB.ExecContext(ctx, `UPDATE bots SET archived_at = 1 WHERE id = 'bot_old'`)
	require.NoError(t, err)

	nt := map[string]any{"mode": "new_thread", "name": "digest", "kind": "every", "every": "1h", "prompt": "p", "handToAssistant": true}
	code, b := e.do(http.MethodPost, "/api/v1/schedules", nt)
	require.Equal(t, http.StatusCreated, code, string(b))
	sc := decode[apigen.Schedule](t, b)
	assert.Equal(t, "bot_primary", sc.BotID, "省略 = 主 Bot，读出时显式")

	nt["botId"] = "bot_old"
	nt["name"] = "old"
	code, b = e.do(http.MethodPost, "/api/v1/schedules", nt)
	assert.Equal(t, http.StatusBadRequest, code, string(b))
	assert.Equal(t, "invalid_request", decode[apigen.Error](t, b).Code, "已归档的 Bot")
	nt["botId"] = "bot_nope"
	code, b = e.do(http.MethodPost, "/api/v1/schedules", nt)
	assert.Equal(t, http.StatusBadRequest, code, string(b))
	assert.Equal(t, "invalid_request", decode[apigen.Error](t, b).Code, "不存在的 Bot")

	nt["botId"] = "bot_ops"
	nt["name"] = "ops"
	code, b = e.do(http.MethodPost, "/api/v1/schedules", nt)
	require.Equal(t, http.StatusCreated, code, string(b))
	ops := decode[apigen.Schedule](t, b)
	assert.Equal(t, "bot_ops", ops.BotID)

	delete(nt, "botId")
	nt["prompt"] = "q"
	code, b = e.do(http.MethodPut, "/api/v1/schedules/"+ops.ID, nt)
	require.Equal(t, http.StatusOK, code, string(b))
	assert.Equal(t, "bot_ops", decode[apigen.Schedule](t, b).BotID, "替换时省略 = 沿用")
	code, b = e.do(http.MethodGet, "/api/v1/schedules/"+ops.ID, nil)
	require.Equal(t, http.StatusOK, code, string(b))
	assert.Equal(t, "bot_ops", decode[apigen.Schedule](t, b).BotID)
}
