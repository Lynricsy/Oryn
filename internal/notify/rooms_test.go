package notify

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/rooms"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// roomFixture 是通知测试里的一个房间：两个专职 Bot（运维带字形头像、开发没有），新行经 rooms.Config.Message 交给 PostRoom。
type roomFixture struct {
	*fixture
	svc      *rooms.Service
	room     rooms.Room
	ops, dev string
	watched  map[string]bool
}

func newRoomFixture(t *testing.T) *roomFixture {
	t.Helper()
	f := &roomFixture{fixture: newFixture(t), ops: "bot_ops", dev: "bot_dev", watched: map[string]bool{}}
	for _, b := range []db.InsertBotParams{
		{ID: f.ops, Name: new("运维"), AvatarIcon: new("🛠"), ShortID: "opsbot22"},
		{ID: f.dev, Name: new("开发"), ShortID: "devbot22"},
	} {
		b.SpeechSince, b.CreatedAt, b.UpdatedAt, b.CreatedBy, b.ComputerBinding = 1, 1, 1, "owner", "shared"
		require.NoError(t, f.st.Q.InsertBot(f.ctx, b))
	}
	f.s.cfg.RoomWatched = func(id string) bool { return f.watched[id] }
	f.svc = rooms.New(rooms.Config{Store: f.st, Now: f.clock.Now, Message: f.s.PostRoom})
	r, err := f.svc.Create(f.ctx, rooms.CreateParams{Name: "发布群", BotIDs: []string{f.ops, f.dev}, CreatedBy: rooms.CreatedByOwner})
	require.NoError(t, err)
	f.room = r
	f.s.processEvents(f.ctx) // 建房的系统行
	return f
}

func (f *roomFixture) owner(text string) {
	f.t.Helper()
	_, err := f.svc.PostOwner(f.ctx, f.room.ID, text, nil)
	require.NoError(f.t, err)
	f.s.processEvents(f.ctx)
}

func (f *roomFixture) say(botID, text string) {
	f.t.Helper()
	_, _, err := f.svc.Append(f.ctx, rooms.AppendParams{RoomID: f.room.ID, AuthorKind: rooms.AuthorBot, Kind: rooms.KindText, Text: text, BotID: &botID})
	require.NoError(f.t, err)
	f.s.processEvents(f.ctx)
}

// 同一触发的 Bot 帖 3 秒去抖合并成一条：标题房间名，正文「首个发言者 等 N 条新消息」+ 末帖，落点 /assistant/rooms/<id>，
// 头像为首个发言 Bot；主人自己的行、系统行与卡片帖不通知。
func TestPostRoomMergesTrigger(t *testing.T) {
	f := newRoomFixture(t)
	link := RoomPathPrefix + f.room.ID

	f.owner("@运维 @开发 看看发布计划")
	assert.Zero(t, f.timers.Active(), "主人的行不通知")

	f.say(f.ops, "**第一条**：我先看")
	f.clock.Advance(time.Second)
	f.say(f.dev, "第二条：没问题")
	assert.Equal(t, []time.Duration{3 * time.Second}, f.timers.Delays(), "同一触发合并、定时器重排")
	f.flush()

	ns := f.notifications()
	require.Len(t, ns, 1)
	n := ns[0]
	assert.Nil(t, n.ThreadID)
	assert.Equal(t, KindDone, n.Kind)
	assert.Equal(t, "发布群", n.Title)
	assert.Equal(t, "运维 等 2 条新消息\n开发：第二条：没问题", n.Body)
	require.NotNil(t, n.Link)
	assert.Equal(t, link, *n.Link)
	assert.Empty(t, f.s.unread, "没有线程就没有线程未读")

	notes := f.out.Notes()
	require.Len(t, notes, 1)
	assert.Equal(t, link, notes[0].URL)
	require.NotNil(t, notes[0].Avatar)
	assert.Equal(t, apigen.NotificationAvatarKindAssistant, notes[0].Avatar.Kind, "头像取首个发言 Bot")
	require.NotNil(t, notes[0].Avatar.Icon)
	assert.Equal(t, "🛠", *notes[0].Avatar.Icon)
	list, err := f.s.List(f.ctx, 10, 0, false)
	require.NoError(t, err)
	require.Len(t, list.Notifications, 1)
	assert.Equal(t, link, list.Notifications[0].URL)
	require.NotNil(t, list.Notifications[0].Avatar.Icon)
	assert.Equal(t, "🛠", *list.Notifications[0].Avatar.Icon)
	assert.Nil(t, list.Notifications[0].QuickAnswer)

	m := f.s.message(f.ctx, n, db.NotificationDelivery{})
	assert.Equal(t, "https://oryn.test"+link, m.URL)
	require.NotNil(t, m.Avatar.Icon)
	tag, path := pushTag(m)
	assert.Equal(t, link, path)
	assert.Equal(t, "oryn-room-"+f.room.ID[len(f.room.ID)-12:], tag, "按房间合并，不与定时 / 预算通知互相顶掉")

	// 系统行与卡片帖不通知
	card := `{"confirmationId":"cfm_1","action":"run","what":"deploy","state":"pending"}`
	_, _, err = f.svc.Append(f.ctx, rooms.AppendParams{RoomID: f.room.ID, AuthorKind: rooms.AuthorBot, Kind: rooms.KindCard, Text: "deploy", BotID: &f.dev, Card: &card})
	require.NoError(t, err)
	_, _, err = f.svc.Append(f.ctx, rooms.AppendParams{RoomID: f.room.ID, AuthorKind: rooms.AuthorSystem, Kind: rooms.KindSystem, Text: "开发 离开了房间"})
	require.NoError(t, err)
	f.s.processEvents(f.ctx)
	assert.Zero(t, f.timers.Active())
	f.flush()
	assert.Len(t, f.notifications(), 1)

	// 单帖：正文「发言者：正文」；开发没有头像设置 → 默认助手标记
	f.clock.Advance(time.Second)
	f.say(f.dev, "好的")
	f.flush()
	ns = f.notifications()
	require.Len(t, ns, 2)
	assert.Equal(t, "开发：好的", ns[0].Body)
	require.NotNil(t, ns[0].BotID)
	assert.Equal(t, f.dev, *ns[0].BotID)
	assert.Nil(t, ns[0].RequestID, "不借用待答请求列")
	last := f.out.Notes()[1].Avatar
	assert.Equal(t, apigen.NotificationAvatarKindAssistant, last.Kind)
	assert.Nil(t, last.Icon)
}

// 新触发的帖另起一条；正文截到 200 字。
func TestPostRoomPerTrigger(t *testing.T) {
	f := newRoomFixture(t)
	f.owner("第一件事")
	f.say(f.ops, "收到一")
	f.owner("第二件事")
	long := ""
	for range 300 {
		long += "长"
	}
	f.say(f.ops, long)
	assert.Len(t, f.timers.Delays(), 2, "不同触发各自去抖")
	f.flush()
	ns := f.notifications()
	require.Len(t, ns, 2)
	bodies := []string{ns[0].Body, ns[1].Body}
	assert.Contains(t, bodies, "运维：收到一")
	for _, b := range bodies {
		assert.LessOrEqual(t, len([]rune(b)), 200)
	}
}

// 主人正在看房间时不发：帖到达时在看则不排；排上之后才打开房间，到期时也不发。房间已归档时不发。
func TestPostRoomWatchedAndArchived(t *testing.T) {
	f := newRoomFixture(t)
	f.owner("开始")

	f.watched[f.room.ID] = true
	f.say(f.ops, "看着呢")
	assert.Zero(t, f.timers.Active())

	f.watched[f.room.ID] = false
	f.say(f.ops, "离开了")
	assert.Equal(t, 1, f.timers.Active())
	f.watched[f.room.ID] = true
	f.flush()
	assert.Empty(t, f.notifications(), "到期时主人在看")

	f.watched[f.room.ID] = false
	f.say(f.dev, "归档前")
	_, err := f.svc.Archive(f.ctx, f.room.ID)
	require.NoError(t, err)
	f.flush()
	assert.Empty(t, f.notifications(), "房间已归档")

	// 丢弃的批次已清空：取消归档后的帖单独成一条
	_, err = f.svc.Unarchive(f.ctx, f.room.ID)
	require.NoError(t, err)
	f.say(f.dev, "回来了")
	f.flush()
	ns := f.notifications()
	require.Len(t, ns, 1)
	assert.Equal(t, "开发：回来了", ns[0].Body, "之前丢弃的批次不并进来")
}

func TestRoomOfPath(t *testing.T) {
	id, ok := roomOf("/assistant/rooms/room_01J")
	assert.True(t, ok)
	assert.Equal(t, "room_01J", id)
	for _, p := range []string{"/assistant/rooms/", "/assistant/rooms/x/y", "/assistant/b/bot_1", "/settings/automations"} {
		_, ok := roomOf(p)
		assert.False(t, ok, p)
	}
	assert.True(t, isAssistantPath("/assistant/rooms/room_01J"), "助手页路径判断已覆盖房间")
}
