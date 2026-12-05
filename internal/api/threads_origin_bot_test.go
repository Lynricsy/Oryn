package api_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M48：GET threads?originBot= 只列该 Bot 派出的线程，Thread.originBotId 随列表返回；没有来源的线程省略该字段。
func TestThreadsListOriginBotFilter(t *testing.T) {
	e := newThreadsEnv(t)
	ctx := context.Background()
	for _, row := range []struct {
		id     string
		origin *string
	}{{"T-m48-a", new("bot_primary")}, {"T-m48-b", nil}} {
		require.NoError(t, e.st.Q.CreateThread(ctx, db.CreateThreadParams{ID: row.id, Kind: "work", TitleSource: "auto", State: "idle",
			SessionDir: "d", CreatedAt: 1, UpdatedAt: 1, OriginBotID: row.origin}))
	}
	list := func(query string) map[string]*string {
		code, body := e.do("GET", "/api/v1/threads"+query, nil)
		require.Equal(t, 200, code, string(body))
		var l apigen.ThreadList
		require.NoError(t, json.Unmarshal(body, &l))
		out := map[string]*string{}
		for _, th := range l.Threads {
			out[th.ID] = th.OriginBotID
		}
		return out
	}
	assert.Equal(t, map[string]*string{"T-m48-a": new("bot_primary")}, list("?originBot=bot_primary"))
	assert.Empty(t, list("?originBot=bot_other"))
	assert.Equal(t, map[string]*string{"T-m48-a": new("bot_primary"), "T-m48-b": nil}, list(""))
}
