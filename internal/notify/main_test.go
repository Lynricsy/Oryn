package notify

import (
	"strings"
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
	av := f.s.newAvatarResolver().resolve(f.ctx, db.Notification{ThreadID: &ops})
	require.NotNil(t, av.Icon)
	assert.Equal(t, "🛠", *av.Icon)
	av = f.s.newAvatarResolver().resolve(f.ctx, db.Notification{ThreadID: &primary})
	require.NotNil(t, av.Icon)
	assert.Equal(t, "🦊", *av.Icon)
}

// M44：点击落点按线程所属的 Bot：专职 Bot 的主线到 /assistant/b/<botId>，它的其它对话到 /assistant/<id>；
// 主 Bot 的对话与普通线程保持 /t/<id>。Web 列表、实时推送、Web 推送载荷与渠道链接一致。
func TestNotificationPathPerBot(t *testing.T) {
	f := newFixture(t)
	require.NoError(t, f.st.Q.InsertBot(f.ctx, db.InsertBotParams{
		ID: "bot_ops", Name: new("运维"), SpeechSince: 1, CreatedAt: 1, UpdatedAt: 1,
		CreatedBy: "owner", ComputerBinding: "shared", ShortID: "opsbot22",
	}))
	primary := f.thread("Main")
	f.exec(`UPDATE threads SET kind = 'assistant', main = 1, bot_id = 'bot_primary' WHERE id = ?`, primary)
	opsMain := f.thread("Main")
	f.exec(`UPDATE threads SET kind = 'assistant', main = 1, bot_id = 'bot_ops' WHERE id = ?`, opsMain)
	opsChat := f.thread("聊聊")
	f.exec(`UPDATE threads SET kind = 'assistant', bot_id = 'bot_ops' WHERE id = ?`, opsChat)
	plain := f.thread("数数")
	want := map[string]string{
		primary: "/t/" + primary, opsMain: "/assistant/b/bot_ops", opsChat: "/assistant/" + opsChat, plain: "/t/" + plain,
	}
	for id := range want {
		f.done(id)
	}

	list, err := f.s.List(f.ctx, 50, 0, false)
	require.NoError(t, err)
	require.Len(t, list.Notifications, len(want))
	for _, n := range list.Notifications {
		assert.Equal(t, want[*n.ThreadID], n.URL, "列表")
	}
	for _, n := range f.out.Notes() {
		assert.Equal(t, want[*n.ThreadID], n.URL, "实时推送")
	}
	for _, n := range f.notifications() {
		m := f.s.message(f.ctx, n, db.NotificationDelivery{})
		_, path := pushTag(m)
		assert.Equal(t, want[*n.ThreadID], path, "推送载荷")
		assert.True(t, strings.HasSuffix(m.URL, want[*n.ThreadID]), "渠道链接 %s", m.URL)
	}
}
