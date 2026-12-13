package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/attachments"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/library"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M52 GET intake/targets：设备令牌可调；全局助手 → 最近 8 条工作线程（主人发话时间降序，没发过话的按更新时间）→
// 未归档的专职 Bot → 未归档的 Space；归档、隐藏的不出现；主线没有时省略 threadId 且不因此创建；项目只列未归档的。
func TestListIntakeTargets(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	att, err := attachments.New(st, dir, nil, 7<<20)
	require.NoError(t, err)
	cfg := config.DefaultOrynd()
	cfg.PublicURL, cfg.DataDir = h2PublicURL, dir
	s := &api.Server{Deps: api.Deps{Config: cfg, Store: st, AuthMiddleware: auth.Middleware(st)}}
	s.Attachments = &api.AttachmentsDeps{Service: att}
	srv := httptest.NewServer(api.NewRouter(s))
	t.Cleanup(srv.Close)
	_, tok, err := auth.CreateDevice(ctx, st, "t", "cli", "")
	require.NoError(t, err)

	exec := func(q string, args ...any) {
		t.Helper()
		_, err := st.DB.ExecContext(ctx, q, args...)
		require.NoError(t, err)
	}
	thread := func(id, kind, title string, updatedAt int64) {
		t.Helper()
		require.NoError(t, st.Q.CreateThread(ctx, db.CreateThreadParams{ID: id, Kind: kind, Title: title, TitleSource: "auto",
			State: "idle", SessionDir: "/s/" + id, CreatedAt: 1, UpdatedAt: updatedAt}))
	}
	exec(`UPDATE bots SET name = 'Fox', avatar_icon = '🦊' WHERE id = ?`, bots.PrimaryID)

	// 工作线程：w3 / w2 / w1 排在前面，其后按 updated_at 取 5 条凑满 8 条；归档与隐藏的再新也不出现
	thread("T-w1", "work", "🔧 LOGIN: 修登录", 1)
	exec(`UPDATE threads SET last_prompt_at = 100, color = 'blue' WHERE id = 'T-w1'`)
	thread("T-w2", "work", "没发过话", 200)
	thread("T-w3", "work", "最新", 1)
	exec(`UPDATE threads SET last_prompt_at = 300 WHERE id = 'T-w3'`)
	thread("T-archived", "work", "归档", 1)
	exec(`UPDATE threads SET last_prompt_at = 999, archived_at = 5 WHERE id = 'T-archived'`)
	thread("T-hidden", "work", "隐藏", 900)
	exec(`UPDATE threads SET hidden = 1 WHERE id = 'T-hidden'`)
	for i := range 7 {
		thread(fmt.Sprintf("T-old%d", i), "work", "旧", int64(10+i))
	}

	// 专职 Bot：Ada 没有主线、Cy 有主线、Bea 已归档
	for i, name := range []string{"Ada", "Bea", "Cy"} {
		require.NoError(t, st.Q.InsertBot(ctx, db.InsertBotParams{ID: "bot_" + name, Name: new(name), AvatarIcon: new("🔬"),
			CreatedAt: int64(10 + i), UpdatedAt: 1, CreatedBy: "owner", ComputerBinding: "none", ShortID: "s" + name}))
	}
	exec(`UPDATE bots SET archived_at = 5 WHERE id = 'bot_Bea'`)
	thread("T-cy", "assistant", "Main", 1)
	exec(`UPDATE threads SET main = 1, bot_id = 'bot_Cy' WHERE id = 'T-cy'`)

	// Space：Alpha 在用、Beta 已归档
	for _, name := range []string{"Alpha", "Beta"} {
		thread("T-"+name, "space", "🛰 SPC: "+name, 1)
		require.NoError(t, st.Q.CreateSpace(ctx, db.CreateSpaceParams{ID: "spc_" + name, Name: name, ThreadID: "T-" + name, CreatedAt: 1, UpdatedAt: 1}))
	}
	exec(`UPDATE threads SET color = 'teal' WHERE id = 'T-Alpha'`)
	exec(`UPDATE spaces SET archived_at = 5 WHERE id = 'spc_Beta'`)

	require.NoError(t, st.Q.CreateProject(ctx, db.CreateProjectParams{ID: "prj_a", Name: "a", CreatedAt: 1, UpdatedAt: 1}))
	require.NoError(t, st.Q.CreateProject(ctx, db.CreateProjectParams{ID: "prj_b", Name: "b", CreatedAt: 1, UpdatedAt: 1}))
	exec(`UPDATE projects SET archived_at = 5 WHERE id = 'prj_b'`)

	get := func(bearer string) (int, []byte) {
		t.Helper()
		req, err := http.NewRequest("GET", srv.URL+"/api/v1/intake/targets", nil)
		require.NoError(t, err)
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b
	}
	code, _ := get("")
	assert.Equal(t, http.StatusUnauthorized, code)
	code, body := get(tok)
	require.Equal(t, http.StatusOK, code, string(body))
	var out apigen.IntakeTargets
	require.NoError(t, json.Unmarshal(body, &out))

	type row struct {
		kind, thread, title string
		pool                apigen.IntakeTargetPool
	}
	var got []row
	for _, tg := range out.Targets {
		r := row{kind: string(tg.Kind), title: tg.Title, pool: tg.Pool}
		if tg.ThreadID != nil {
			r.thread = *tg.ThreadID
		}
		got = append(got, r)
	}
	lib, att2 := apigen.IntakeTargetPoolLibrary, apigen.IntakeTargetPoolAttachments
	assert.Equal(t, []row{
		{"assistant", "", "Fox", lib},
		{"thread", "T-w3", "最新", att2},
		{"thread", "T-w2", "没发过话", att2},
		{"thread", "T-w1", "修登录", att2},
		{"thread", "T-old6", "旧", att2},
		{"thread", "T-old5", "旧", att2},
		{"thread", "T-old4", "旧", att2},
		{"thread", "T-old3", "旧", att2},
		{"thread", "T-old2", "旧", att2},
		{"bot", "", "Ada", lib},
		{"bot", "T-cy", "Cy", lib},
		{"space", "T-Alpha", "Alpha", lib},
	}, got)

	// 头像：助手与 Bot 用 Bot 自己的设置，工作线程与 Space 用标题卡图标与线程色
	assert.Equal(t, apigen.NotificationAvatarKindAssistant, out.Targets[0].Avatar.Kind)
	assert.Equal(t, "🦊", *out.Targets[0].Avatar.Icon)
	assert.Equal(t, apigen.NotificationAvatar{Kind: apigen.NotificationAvatarKindThread, Icon: new("🔧"), Color: new("blue")}, out.Targets[3].Avatar)
	assert.Equal(t, apigen.NotificationAvatar{Kind: apigen.NotificationAvatarKindThread, Icon: new("🛰"), Color: new("teal")}, out.Targets[11].Avatar)
	assert.Equal(t, "bot_Ada", *out.Targets[9].BotID)
	assert.Nil(t, out.Targets[0].BotID)
	assert.Equal(t, "spc_Alpha", *out.Targets[11].SpaceID)

	assert.Equal(t, []apigen.IntakeProject{{ID: "prj_a", Name: "a"}}, out.Projects)
	assert.Equal(t, apigen.IntakeLimits{AttachmentBytes: 7 << 20, LibraryBytes: library.MaxBytes, MaxFiles: 20}, out.Limits)

	// 只读：没有主线的全局助手与 Bot 调用后仍没有主线
	for _, id := range []string{bots.PrimaryID, "bot_Ada"} {
		_, err := st.Q.GetMainThreadByBot(ctx, id)
		assert.ErrorIs(t, err, sql.ErrNoRows, id)
	}
}
