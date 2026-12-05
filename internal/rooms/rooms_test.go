package rooms

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

type svcFixture struct {
	t       *testing.T
	ctx     context.Context
	st      *store.Store
	bots    *bots.Service
	svc     *Service
	now     time.Time
	changed []string // Changed 收到的 roomID
	msgs    []int64  // Message 收到的 seq
	posted  []int64  // OwnerPosted 收到的 seq
	members [][]string
}

func newSvcFixture(t *testing.T) *svcFixture {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	f := &svcFixture{t: t, ctx: ctx, st: st, now: time.UnixMilli(1_700_000_000_000), bots: bots.New(bots.Config{}, st)}
	f.svc = New(Config{
		Store:   st,
		Now:     func() time.Time { return f.now },
		Changed: func(id string) { f.changed = append(f.changed, id) },
		Message: func(_ string, seq int64) { f.msgs = append(f.msgs, seq) },
		OwnerPosted: func(ctx context.Context, _ string, seq int64) {
			assert.NoError(t, ctx.Err())
			f.posted = append(f.posted, seq)
		},
		MembersChanged: func(_ context.Context, _ string, ids []string) { f.members = append(f.members, ids) },
	})
	return f
}

func (f *svcFixture) bot(name string) db.Bot {
	f.t.Helper()
	c, err := f.bots.Create(f.ctx, bots.CreateParams{Name: new(name), CreatedBy: bots.CreatedByOwner})
	require.NoError(f.t, err)
	return c.Bot
}

func (f *svcFixture) room(botIDs ...string) Room {
	f.t.Helper()
	r, err := f.svc.Create(f.ctx, CreateParams{Name: "讨论", BotIDs: botIDs, CreatedBy: CreatedByOwner})
	require.NoError(f.t, err)
	return r
}

func (f *svcFixture) rows(roomID string) []db.RoomMessage {
	f.t.Helper()
	rows, err := f.st.Q.ListRoomMessagesAfter(f.ctx, db.ListRoomMessagesAfterParams{RoomID: roomID, Limit: 100})
	require.NoError(f.t, err)
	return rows
}

func memberStates(r Room) map[string]string {
	out := map[string]string{}
	for _, m := range r.Members {
		s := "active"
		if m.InactiveReason != nil {
			s = *m.InactiveReason
		}
		out[m.BotID] = s
	}
	return out
}

func TestCreateValidation(t *testing.T) {
	f := newSvcFixture(t)
	a, b := f.bot("Ada"), f.bot("Bob")
	gone := f.bot("Gone")
	_, err := f.bots.Archive(f.ctx, gone.ID)
	require.NoError(t, err)
	seven := make([]string, 7)
	for i := range seven {
		seven[i] = f.bot("B" + string(rune('a'+i))).ID
	}

	for _, c := range []struct {
		name string
		p    CreateParams
		want error
	}{
		{"空名字", CreateParams{Name: "  ", BotIDs: []string{a.ID, b.ID}}, ErrInvalid},
		{"名字过长", CreateParams{Name: strings.Repeat("名", 73), BotIDs: []string{a.ID, b.ID}}, ErrInvalid},
		{"名字含控制字符", CreateParams{Name: "a\x01b", BotIDs: []string{a.ID, b.ID}}, ErrInvalid},
		{"话题过长", CreateParams{Name: "x", Topic: new(strings.Repeat("t", 281)), BotIDs: []string{a.ID, b.ID}}, ErrInvalid},
		{"一个成员", CreateParams{Name: "x", BotIDs: []string{a.ID}}, ErrTooFewMembers},
		{"去重后一个", CreateParams{Name: "x", BotIDs: []string{a.ID, a.ID, " "}}, ErrTooFewMembers},
		{"七个成员", CreateParams{Name: "x", BotIDs: seven}, ErrTooManyMembers},
		{"不存在的 Bot", CreateParams{Name: "x", BotIDs: []string{a.ID, "bot_nope"}}, ErrInvalid},
		{"已归档的 Bot", CreateParams{Name: "x", BotIDs: []string{a.ID, gone.ID}}, ErrBotArchived},
	} {
		c.p.CreatedBy = CreatedByOwner
		_, err := f.svc.Create(f.ctx, c.p)
		assert.ErrorIs(t, err, c.want, c.name)
	}
	_, err = f.svc.Create(f.ctx, CreateParams{Name: "x", BotIDs: []string{a.ID, b.ID}, CreatedBy: "someone"})
	assert.Error(t, err)
	assert.Empty(t, f.changed, "失败不通知")
	_, err = f.svc.Create(f.ctx, CreateParams{Name: "x", BotIDs: seven[:6], CreatedBy: CreatedByOwner})
	assert.NoError(t, err, "6 个可以")
}

func TestCreateAndGet(t *testing.T) {
	f := newSvcFixture(t)
	a, b := f.bot("Ada"), f.bot("Bob")
	r, err := f.svc.Create(f.ctx, CreateParams{Name: "  设计评审 ", Topic: new("  "), BotIDs: []string{a.ID, b.ID, a.ID},
		CreatedBy: bots.CreatedByBot(a.ID)})
	require.NoError(t, err)
	assert.Regexp(t, `^room_[0-9A-Z]{26}$`, r.ID)
	assert.Regexp(t, `^[a-z2-7]{8}$`, r.ShortID)
	assert.Equal(t, "设计评审", r.Name)
	assert.Nil(t, r.Topic, "空白话题即没有")
	assert.Equal(t, "bot:"+a.ID, r.CreatedBy)
	assert.Equal(t, []string{a.ID, b.ID}, r.ActiveMembers())
	assert.Equal(t, int64(1), r.Seq)
	assert.Equal(t, int64(1), r.Unread, "系统行算未读")
	require.NotNil(t, r.Last)
	assert.Equal(t, AuthorSystem, r.Last.AuthorKind)
	assert.Equal(t, "Ada创建了房间，成员：Ada、Bob", r.Last.Text)
	assert.Equal(t, []string{r.ID}, f.changed)
	assert.Equal(t, []int64{1}, f.msgs)
	assert.Equal(t, [][]string{{a.ID, b.ID}}, f.members)

	got, err := f.svc.Get(f.ctx, strings.ToUpper(r.ShortID))
	require.NoError(t, err)
	assert.Equal(t, r.ID, got.ID, "短 id 也认")
	_, err = f.svc.Get(f.ctx, "room_nope")
	assert.ErrorIs(t, err, ErrNotFound)
	_, err = f.svc.Get(f.ctx, "zzzzzzzz")
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestCreateShortIDCollision(t *testing.T) {
	f := newSvcFixture(t)
	a, b := f.bot("Ada"), f.bot("Bob")
	f.svc.newShortID = func() string { return "aaaaaaaa" }
	first := f.room(a.ID, b.ID)
	calls := 0
	f.svc.newShortID = func() string {
		calls++
		if calls < 3 {
			return "aaaaaaaa"
		}
		return "bbbbbbbb"
	}
	second := f.room(a.ID, b.ID)
	assert.Equal(t, "aaaaaaaa", first.ShortID)
	assert.Equal(t, "bbbbbbbb", second.ShortID)
	assert.Len(t, f.rows(second.ID), 1, "撞车回滚的尝试不留行")
}

func TestUpdateAndList(t *testing.T) {
	f := newSvcFixture(t)
	a, b := f.bot("Ada"), f.bot("Bob")
	r1 := f.room(a.ID, b.ID)
	f.now = f.now.Add(time.Second)
	r2 := f.room(a.ID, b.ID)
	f.changed, f.members = nil, nil
	f.now = f.now.Add(time.Second)

	topic := new("  新话题 ")
	r, err := f.svc.Update(f.ctx, r1.ID, nil, &topic)
	require.NoError(t, err)
	assert.Equal(t, "新话题", *r.Topic)
	assert.Empty(t, f.members, "只改话题不刷新提示词")
	r, err = f.svc.Update(f.ctx, r1.ID, new("改名"), nil)
	require.NoError(t, err)
	assert.Equal(t, "改名", r.Name)
	assert.Equal(t, "新话题", *r.Topic, "省略的字段不变")
	assert.Equal(t, [][]string{{a.ID, b.ID}}, f.members, "改名刷新提示词")
	var clear *string
	r, err = f.svc.Update(f.ctx, r1.ID, nil, &clear)
	require.NoError(t, err)
	assert.Nil(t, r.Topic)
	assert.Equal(t, []string{r1.ID, r1.ID, r1.ID}, f.changed)
	_, err = f.svc.Update(f.ctx, r1.ID, new(""), nil)
	assert.ErrorIs(t, err, ErrInvalid)
	_, err = f.svc.Update(f.ctx, "room_nope", new("x"), nil)
	assert.ErrorIs(t, err, ErrNotFound)

	list, err := f.svc.List(f.ctx, false)
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, r1.ID, list[0].ID, "最近改过的在前")
	assert.Equal(t, r2.ID, list[1].ID)

	_, err = f.svc.Archive(f.ctx, r2.ID)
	require.NoError(t, err)
	list, err = f.svc.List(f.ctx, false)
	require.NoError(t, err)
	assert.Len(t, list, 1)
	list, err = f.svc.List(f.ctx, true)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, r2.ID, list[0].ID)
}

func TestSetMembers(t *testing.T) {
	f := newSvcFixture(t)
	a, b, c := f.bot("Ada"), f.bot("Bob"), f.bot("Cy")
	r := f.room(a.ID, b.ID)
	f.changed, f.msgs, f.members = nil, nil, nil

	got, err := f.svc.SetMembers(f.ctx, r.ShortID, []string{b.ID, c.ID})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{a.ID: InactiveRemoved, b.ID: "active", c.ID: "active"}, memberStates(got))
	rows := f.rows(r.ID)
	require.Len(t, rows, 3)
	assert.Equal(t, "Cy 加入了房间", rows[1].Text)
	assert.Equal(t, c.ID, *rows[1].BotID)
	assert.Equal(t, "Ada 离开了房间", rows[2].Text)
	assert.Equal(t, a.ID, *rows[2].BotID)
	assert.Equal(t, []int64{2, 3}, f.msgs)
	assert.Equal(t, []string{r.ID}, f.changed)
	require.Len(t, f.members, 1)
	assert.ElementsMatch(t, []string{a.ID, b.ID, c.ID}, f.members[0], "新旧成员都刷新")

	// 不变：不写行、不通知
	_, err = f.svc.SetMembers(f.ctx, r.ID, []string{c.ID, b.ID})
	require.NoError(t, err)
	assert.Len(t, f.rows(r.ID), 3)
	assert.Len(t, f.members, 1)

	// 离开过的回来
	got, err = f.svc.SetMembers(f.ctx, r.ID, []string{a.ID, b.ID, c.ID})
	require.NoError(t, err)
	assert.Equal(t, []string{a.ID, b.ID, c.ID}, got.ActiveMembers(), "joined_at 保持第一次加入")

	// 因 Bot 归档离开的成员被移出：标 removed，不再写「离开」
	_, err = f.st.Q.MarkBotRoomMembersArchived(f.ctx, c.ID)
	require.NoError(t, err)
	before := len(f.rows(r.ID))
	got, err = f.svc.SetMembers(f.ctx, r.ID, []string{a.ID, b.ID})
	require.NoError(t, err)
	assert.Equal(t, InactiveRemoved, memberStates(got)[c.ID])
	assert.Len(t, f.rows(r.ID), before)

	_, err = f.svc.SetMembers(f.ctx, r.ID, []string{a.ID})
	assert.ErrorIs(t, err, ErrTooFewMembers)
	_, err = f.svc.SetMembers(f.ctx, "room_nope", []string{a.ID, b.ID})
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestArchive(t *testing.T) {
	f := newSvcFixture(t)
	a, b := f.bot("Ada"), f.bot("Bob")
	r := f.room(a.ID, b.ID)
	_, err := f.svc.PostOwner(f.ctx, r.ID, "开始", nil)
	require.NoError(t, err)
	f.changed, f.msgs, f.members = nil, nil, nil

	got, err := f.svc.Archive(f.ctx, r.ID)
	require.NoError(t, err)
	require.NotNil(t, got.ArchivedAt)
	assert.Nil(t, got.TriggerID, "归档取消进行中的触发")
	assert.Equal(t, "主人归档了房间", got.Last.Text)
	assert.Equal(t, []string{r.ID}, f.changed)
	assert.Equal(t, [][]string{{a.ID, b.ID}}, f.members)

	again, err := f.svc.Archive(f.ctx, r.ID)
	require.NoError(t, err)
	assert.Equal(t, got.Seq, again.Seq, "已归档时原样返回")
	assert.Len(t, f.changed, 1)

	_, err = f.svc.PostOwner(f.ctx, r.ID, "还在吗", nil)
	assert.ErrorIs(t, err, ErrArchived)
	_, err = f.svc.SetMembers(f.ctx, r.ID, []string{a.ID, b.ID})
	assert.ErrorIs(t, err, ErrArchived)
	_, _, err = f.svc.Append(f.ctx, AppendParams{RoomID: r.ID, AuthorKind: AuthorBot, Kind: KindText, Text: "hi", BotID: &a.ID})
	assert.ErrorIs(t, err, ErrArchived)
	_, fresh, err := f.svc.Append(f.ctx, AppendParams{RoomID: r.ID, AuthorKind: AuthorSystem, Kind: KindSystem, Text: "系统"})
	require.NoError(t, err)
	assert.True(t, fresh, "系统行总能写")

	got, err = f.svc.Unarchive(f.ctx, r.ID)
	require.NoError(t, err)
	assert.Nil(t, got.ArchivedAt)
	assert.Equal(t, "主人取消了房间的归档", got.Last.Text)
	_, err = f.svc.PostOwner(f.ctx, r.ID, "回来了", nil)
	assert.NoError(t, err)
}

func TestPostOwner(t *testing.T) {
	f := newSvcFixture(t)
	a, b := f.bot("Ada"), f.bot("Bob")
	r := f.room(a.ID, b.ID)
	// 上一触发留下的成员状态
	_, err := f.st.Q.UpdateRoomMemberCursors(f.ctx, db.UpdateRoomMemberCursorsParams{RoomID: r.ID, BotID: a.ID, Owed: 2, FailedInARow: 1})
	require.NoError(t, err)

	_, err = f.svc.PostOwner(f.ctx, r.ID, "  ", nil)
	assert.ErrorIs(t, err, ErrInvalid)
	_, err = f.svc.PostOwner(f.ctx, r.ID, strings.Repeat("字", MaxPostChars+1), nil)
	assert.ErrorIs(t, err, ErrInvalid)
	_, err = f.svc.PostOwner(f.ctx, r.ID, "hi", new(int64(99)))
	assert.ErrorIs(t, err, ErrInvalid)
	_, err = f.svc.PostOwner(f.ctx, "room_nope", "hi", nil)
	assert.ErrorIs(t, err, ErrNotFound)
	assert.Empty(t, f.posted)

	m, err := f.svc.PostOwner(f.ctx, r.ShortID, strings.Repeat("字", MaxPostChars), new(int64(1)))
	require.NoError(t, err)
	assert.Equal(t, int64(2), m.Seq)
	assert.Equal(t, AuthorOwner, m.AuthorKind)
	assert.Equal(t, int64(0), m.Depth)
	assert.Equal(t, int64(1), *m.ReplyToSeq)
	require.NotNil(t, m.TriggerID)
	assert.Equal(t, []int64{2}, f.posted)

	got, err := f.svc.Get(f.ctx, r.ID)
	require.NoError(t, err)
	assert.Equal(t, m.TriggerID, got.TriggerID)
	assert.Equal(t, int64(0), got.TriggerPosts)
	assert.Equal(t, int64(2), got.OwnerReadSeq, "主人发言即读到这里")
	assert.Equal(t, int64(0), got.Unread)
	for _, mem := range got.Members {
		assert.Equal(t, int64(0), mem.Owed, mem.BotID)
		assert.Equal(t, int64(0), mem.FailedInARow, mem.BotID)
	}

	// 新发言开新触发
	m2, err := f.svc.PostOwner(f.ctx, r.ID, "再说一句", nil)
	require.NoError(t, err)
	assert.NotEqual(t, *m.TriggerID, *m2.TriggerID)

	// 活跃成员不足 2 个时主人照样能说
	_, err = f.st.Q.MarkBotRoomMembersArchived(f.ctx, b.ID)
	require.NoError(t, err)
	_, err = f.svc.PostOwner(f.ctx, r.ID, "只剩 Ada 了", nil)
	assert.NoError(t, err)
}

func TestAppend(t *testing.T) {
	f := newSvcFixture(t)
	a, b := f.bot("Ada"), f.bot("Bob")
	r := f.room(a.ID, b.ID)
	owner, err := f.svc.PostOwner(f.ctx, r.ID, "@Ada 看看", nil)
	require.NoError(t, err)
	f.msgs = nil

	p := AppendParams{RoomID: r.ID, AuthorKind: AuthorBot, Kind: KindText, Text: "好的", BotID: &a.ID, Depth: 1,
		ToolCallID: new("call_1"), TurnKey: new("rm_x")}
	m, fresh, err := f.svc.Append(f.ctx, p)
	require.NoError(t, err)
	assert.True(t, fresh)
	assert.Equal(t, owner.Seq+1, m.Seq)
	assert.Equal(t, owner.TriggerID, m.TriggerID, "缺省取房间当前的触发")
	assert.Equal(t, []int64{m.Seq}, f.msgs)

	again, fresh, err := f.svc.Append(f.ctx, p)
	require.NoError(t, err)
	assert.False(t, fresh, "同一工具调用幂等")
	assert.Equal(t, m.Seq, again.Seq)
	assert.Equal(t, m.ID, again.ID)
	assert.Len(t, f.msgs, 1)

	card := `{"confirmationId":"cf_1","action":"x","what":"y","state":"pending"}`
	c, _, err := f.svc.Append(f.ctx, AppendParams{RoomID: r.ID, AuthorKind: AuthorBot, Kind: KindCard, BotID: &b.ID,
		Card: &card, ConfirmationID: new("cf_1")})
	require.NoError(t, err)
	assert.Equal(t, m.Seq+1, c.Seq)

	for name, bad := range map[string]AppendParams{
		"bot 行缺 Bot": {RoomID: r.ID, AuthorKind: AuthorBot, Kind: KindText, Text: "x"},
		"主人行带 Bot":   {RoomID: r.ID, AuthorKind: AuthorOwner, Kind: KindText, Text: "x", BotID: &a.ID},
		"系统行种类不对":    {RoomID: r.ID, AuthorKind: AuthorSystem, Kind: KindText, Text: "x"},
		"卡片帖缺卡":      {RoomID: r.ID, AuthorKind: AuthorBot, Kind: KindCard, BotID: &a.ID},
		"空正文":        {RoomID: r.ID, AuthorKind: AuthorBot, Kind: KindText, BotID: &a.ID},
		"未知作者":       {RoomID: r.ID, AuthorKind: "ghost", Kind: KindText, Text: "x"},
		"正文过长":       {RoomID: r.ID, AuthorKind: AuthorBot, Kind: KindText, BotID: &a.ID, Text: strings.Repeat("x", MaxPostChars+1)},
	} {
		_, _, err := f.svc.Append(f.ctx, bad)
		assert.ErrorIs(t, err, ErrInvalid, name)
	}
	_, _, err = f.svc.Append(f.ctx, AppendParams{RoomID: "room_nope", AuthorKind: AuthorSystem, Kind: KindSystem, Text: "x"})
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestMessagesAndRead(t *testing.T) {
	f := newSvcFixture(t)
	a, b := f.bot("Ada"), f.bot("Bob")
	r := f.room(a.ID, b.ID) // seq 1：系统行
	for i := range 4 {
		_, _, err := f.svc.Append(f.ctx, AppendParams{RoomID: r.ID, AuthorKind: AuthorBot, Kind: KindText, Text: "帖" + string(rune('0'+i)), BotID: &a.ID})
		require.NoError(t, err)
	}
	rows, next, err := f.svc.Messages(f.ctx, r.ID, nil, 2)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, []int64{5, 4}, []int64{rows[0].Seq, rows[1].Seq}, "新到旧")
	require.NotNil(t, next)
	assert.Equal(t, int64(4), *next)
	rows, next, err = f.svc.Messages(f.ctx, r.ShortID, next, 2)
	require.NoError(t, err)
	assert.Equal(t, []int64{3, 2}, []int64{rows[0].Seq, rows[1].Seq})
	require.NotNil(t, next)
	rows, next, err = f.svc.Messages(f.ctx, r.ID, next, 2)
	require.NoError(t, err)
	assert.Len(t, rows, 1)
	assert.Nil(t, next, "到头了")
	rows, next, err = f.svc.Messages(f.ctx, r.ID, nil, 0)
	require.NoError(t, err)
	assert.Len(t, rows, 5, "缺省页长")
	assert.Nil(t, next)
	_, _, err = f.svc.Messages(f.ctx, "room_nope", nil, 0)
	assert.ErrorIs(t, err, ErrNotFound)

	got, err := f.svc.Get(f.ctx, r.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(5), got.Unread)
	f.changed = nil
	require.NoError(t, f.svc.MarkRead(f.ctx, r.ID, 3))
	require.NoError(t, f.svc.MarkRead(f.ctx, r.ID, 2), "不回退")
	require.NoError(t, f.svc.MarkRead(f.ctx, r.ID, 99), "夹到已分配的行号")
	assert.Equal(t, []string{r.ID, r.ID}, f.changed, "推进了才通知")
	got, err = f.svc.Get(f.ctx, r.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(5), got.OwnerReadSeq)
	assert.Equal(t, int64(0), got.Unread)
	assert.ErrorIs(t, f.svc.MarkRead(f.ctx, r.ID, -1), ErrInvalid)
	assert.ErrorIs(t, f.svc.MarkRead(f.ctx, "room_nope", 1), ErrNotFound)
}

func TestInvalidReason(t *testing.T) {
	err := invalid("name is required")
	assert.True(t, errors.Is(err, ErrInvalid))
	assert.Equal(t, "name is required", InvalidReason(err))
}
