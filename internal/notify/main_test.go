package notify

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M19 步骤 3.1：主线对话的通知标题是全局助手的名字；未设置时跟随 agent 身份，都没有则为 Assistant。普通线程仍用线程标题。
func TestMainNotificationTitle(t *testing.T) {
	f := newFixture(t)
	main := f.thread("Main")
	f.exec(`UPDATE threads SET kind = 'assistant', main = 1 WHERE id = ?`, main)
	plain := f.thread("数数")

	f.done(main)
	f.done(plain)
	titles := map[string]string{}
	for _, n := range f.notifications() {
		titles[*n.ThreadID] = n.Title
	}
	assert.Equal(t, "Assistant", titles[main], "没有所有者行：回落到 Assistant")
	assert.Equal(t, "数数", titles[plain])

	require.NoError(t, f.st.Q.CreateOwner(f.ctx, db.CreateOwnerParams{DisplayName: "o", UserHandle: []byte("h"), CreatedAt: 1}))
	_, err := f.st.Q.SetOwnerAgentIdentity(f.ctx, db.SetOwnerAgentIdentityParams{AgentName: new("Lin")})
	require.NoError(t, err)
	f.clock.Advance(time.Second)
	f.done(main)
	assert.Equal(t, "Lin", f.notifications()[0].Title, "助手名字未设置：跟随 agent 身份")

	require.NoError(t, f.st.Q.UpdateBotIdentity(f.ctx, db.UpdateBotIdentityParams{ID: "bot_primary", Name: new("小狐")}))
	f.clock.Advance(time.Second)
	f.done(main)
	assert.Equal(t, "小狐", f.notifications()[0].Title)
}

func (f *fixture) exec(q string, args ...any) {
	f.t.Helper()
	_, err := f.st.DB.ExecContext(f.ctx, q, args...)
	require.NoError(f.t, err)
}

// M44：推送标题与头像取线程所属的 Bot：专职 Bot 的主线用它自己的名字与头像，主 Bot 的主线不受影响。
func TestMainNotificationTitlePerBot(t *testing.T) {
	f := newFixture(t)
	require.NoError(t, f.st.Q.UpdateBotIdentity(f.ctx, db.UpdateBotIdentityParams{ID: "bot_primary", Name: new("小狐"), AvatarIcon: new("🦊")}))
	require.NoError(t, f.st.Q.InsertBot(f.ctx, db.InsertBotParams{
		ID: "bot_ops", Name: new("运维"), AvatarIcon: new("🛠"), SpeechSince: 1, CreatedAt: 1, UpdatedAt: 1,
		CreatedBy: "owner", ComputerBinding: "shared", ShortID: "opsbot22",
	}))
	primary := f.thread("Main")
	f.exec(`UPDATE threads SET kind = 'assistant', main = 1, bot_id = 'bot_primary' WHERE id = ?`, primary)
	ops := f.thread("Main")
	f.exec(`UPDATE threads SET kind = 'assistant', main = 1, bot_id = 'bot_ops' WHERE id = ?`, ops)

	f.done(primary)
	f.done(ops)
	titles := map[string]string{}
	for _, n := range f.notifications() {
		titles[*n.ThreadID] = n.Title
	}
	assert.Equal(t, "小狐", titles[primary])
	assert.Equal(t, "运维", titles[ops])
	av := f.s.resolveAvatar(f.ctx, &ops, nil, "")
	require.NotNil(t, av.Icon)
	assert.Equal(t, "🛠", *av.Icon)
	av = f.s.resolveAvatar(f.ctx, &primary, nil, "")
	require.NotNil(t, av.Icon)
	assert.Equal(t, "🦊", *av.Icon)
}
