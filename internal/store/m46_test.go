package store

import (
	"context"
	"database/sql"
	"io/fs"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// m46Room 建一个房间并让给定的 Bot 加入。
func m46Room(ctx context.Context, t *testing.T, q *db.Queries, id, short string, bots ...string) {
	t.Helper()
	require.NoError(t, q.InsertRoom(ctx, db.InsertRoomParams{ID: id, ShortID: short, Name: "房间 " + short, CreatedBy: "owner", Now: 10}))
	for _, b := range bots {
		require.NoError(t, q.JoinRoomMember(ctx, db.JoinRoomMemberParams{RoomID: id, BotID: b, Now: 10}))
	}
}

// m46Post 分配下一个行号并写一条 Bot 帖，返回行号。
func m46Post(ctx context.Context, t *testing.T, q *db.Queries, room, bot, text string, toolCall *string) int64 {
	t.Helper()
	seq, err := q.AllocRoomSeq(ctx, db.AllocRoomSeqParams{ID: room, Now: 20})
	require.NoError(t, err)
	require.NoError(t, q.InsertRoomMessage(ctx, db.InsertRoomMessageParams{ID: "rmsg_" + room + "_" + text, RoomID: room, Seq: seq,
		AuthorKind: "bot", BotID: &bot, Kind: "text", Text: text, Depth: 1, ToolCallID: toolCall, TurnKey: new("rm_t1"), CreatedAt: 20}))
	return seq
}

// TestM46MigrationReplay 覆盖 0108：Up 建三张表与索引、给 notifications 加 bot_id；Down 全部删掉、结构退回 0107；再 Up 可重放。
func TestM46MigrationReplay(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	sub, err := fs.Sub(migrationsFS, "migrations")
	require.NoError(t, err)
	p, err := goose.NewProvider(database.DialectSQLite3, s.DB, sub)
	require.NoError(t, err)
	objects := func() int {
		return queryInt(ctx, t, s, `SELECT COUNT(*) FROM sqlite_master WHERE name IN ('rooms', 'room_members', 'room_messages',
			'rooms_updated', 'room_members_bot', 'room_members_running', 'room_messages_tool', 'room_messages_confirmation',
			'room_messages_bot')`)
	}
	assert.Equal(t, 9, objects())
	botCol := func() int {
		return queryInt(ctx, t, s, `SELECT COUNT(*) FROM pragma_table_info('notifications') WHERE name = 'bot_id'`)
	}
	assert.Equal(t, 1, botCol(), "Up 给 notifications 加 bot_id")

	m44Bot(ctx, t, s.Q, "bot_b")
	m46Room(ctx, t, s.Q, "room_1", "aaaa", "bot_b")
	m46Post(ctx, t, s.Q, "room_1", "bot_b", "hi", nil)
	_, err = s.Q.InsertNotification(ctx, db.InsertNotificationParams{ID: "ntf_room", Kind: "done", Title: "房间 aaaa",
		Link: new("/assistant/rooms/room_1"), BotID: new("bot_b"), CreatedAt: 30})
	require.NoError(t, err)
	n, err := s.Q.GetNotification(ctx, "ntf_room")
	require.NoError(t, err)
	require.NotNil(t, n.BotID)
	assert.Equal(t, "bot_b", *n.BotID)

	downTo(ctx, t, p, 107)
	assert.Zero(t, objects(), "Down 删掉表与索引")
	assert.Zero(t, botCol(), "Down 删掉 notifications.bot_id")
	assert.Equal(t, 1, queryInt(ctx, t, s, `SELECT COUNT(*) FROM notifications WHERE id = 'ntf_room'`), "通知行保留")
	assert.Equal(t, 1, queryInt(ctx, t, s, `SELECT COUNT(*) FROM bots WHERE id = 'bot_b'`), "bots 不受影响")

	_, err = p.UpTo(ctx, latestVersion(t, p))
	require.NoError(t, err)
	assert.Equal(t, 9, objects())
	assert.Equal(t, 1, botCol(), "再 Up 可重放")
	m46Room(ctx, t, s.Q, "room_1", "aaaa", "bot_b")
}

// TestM46RoomChecks 覆盖列上的 CHECK：created_by、名字与话题长度（按字符计）、short_id 唯一、inactive_reason、owed、
// author_kind / kind 枚举与组合、卡片帖必须带卡面。
func TestM46RoomChecks(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	q := s.Q
	m44Bot(ctx, t, q, "bot_b")
	ins := func(id, short, name string, topic *string, by string) error {
		return q.InsertRoom(ctx, db.InsertRoomParams{ID: id, ShortID: short, Name: name, Topic: topic, CreatedBy: by, Now: 1})
	}
	require.NoError(t, ins("room_1", "aaaa", strings.Repeat("房", 72), new(strings.Repeat("题", 280)), "owner"), "72 / 280 字以内")
	require.NoError(t, ins("room_2", "bbbb", "b", nil, "bot:bot_b"))
	assert.Error(t, ins("room_3", "cccc", "c", nil, "someone"), "created_by 只能是 owner 或 bot:<id>")
	assert.Error(t, ins("room_3", "cccc", "", nil, "owner"), "名字不能为空")
	assert.Error(t, ins("room_3", "cccc", strings.Repeat("房", 73), nil, "owner"), "名字至多 72 字")
	assert.Error(t, ins("room_3", "cccc", "c", new(strings.Repeat("题", 281)), "owner"), "话题至多 280 字")
	assert.Error(t, ins("room_3", "aaaa", "c", nil, "owner"), "short_id 唯一")

	exec := func(q string) error {
		_, err := s.DB.ExecContext(ctx, q)
		return err
	}
	require.NoError(t, q.JoinRoomMember(ctx, db.JoinRoomMemberParams{RoomID: "room_1", BotID: "bot_b", Now: 1}))
	assert.Error(t, exec(`UPDATE room_members SET inactive_reason = 'left'`), "inactive_reason 只有 removed / bot_archived")
	assert.Error(t, exec(`UPDATE room_members SET owed = 3`))
	assert.Error(t, exec(`UPDATE room_members SET running_tag = 'rm_x'`), "running_tag 与 running_since 同时有无")
	assert.Error(t, q.JoinRoomMember(ctx, db.JoinRoomMemberParams{RoomID: "room_1", BotID: "bot_none", Now: 1}), "bot_id 引用 bots")

	msg := func(seq int64, author string, bot *string, kind string, card *string) error {
		return q.InsertRoomMessage(ctx, db.InsertRoomMessageParams{ID: "rmsg_" + string(rune('a'+seq)), RoomID: "room_1", Seq: seq,
			AuthorKind: author, BotID: bot, Kind: kind, Text: "x", Card: card, CreatedAt: 1})
	}
	bot := new("bot_b")
	assert.Error(t, msg(1, "guest", nil, "text", nil), "author_kind 枚举")
	assert.Error(t, msg(1, "owner", nil, "note", nil), "kind 枚举")
	assert.Error(t, msg(1, "owner", bot, "text", nil), "主人的行不带 bot_id")
	assert.Error(t, msg(1, "bot", nil, "text", nil), "Bot 的行必须带 bot_id")
	assert.Error(t, msg(1, "bot", bot, "system", nil), "system 行只能由 system 写")
	assert.Error(t, msg(1, "bot", bot, "card", nil), "卡片帖必须带卡面")
	assert.Error(t, msg(1, "bot", bot, "text", new(`{}`)), "非卡片帖不带卡面")
	assert.Error(t, msg(0, "owner", nil, "text", nil), "seq 从 1 起")
	require.NoError(t, msg(1, "owner", nil, "text", nil))
	require.NoError(t, msg(2, "system", bot, "system", nil), "系统行可以说是哪个 Bot")
	require.NoError(t, msg(3, "bot", bot, "card", new(`{"state":"pending"}`)))
	assert.Error(t, msg(1, "system", nil, "system", nil), "(room_id, seq) 唯一")
}

// TestM46RoomsAndMembers 覆盖房间的建 / 取 / 改 / 归档与列表，成员加入（重入清 inactive 并丢掉旧唤醒）、移除、
// Bot 归档与恢复，以及删房间时成员与行一起级联、Bot 被引用时不能删。
func TestM46RoomsAndMembers(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	q := s.Q
	m44Bot(ctx, t, q, "bot_b")
	m44Bot(ctx, t, q, "bot_c")
	m46Room(ctx, t, q, "room_1", "aaaa", "bot_b", "bot_c")
	m46Room(ctx, t, q, "room_2", "bbbb", "bot_b")

	r, err := q.GetRoomByShortID(ctx, "aaaa")
	require.NoError(t, err)
	assert.Equal(t, "room_1", r.ID)
	assert.Equal(t, "owner", r.CreatedBy)
	n, err := q.UpdateRoom(ctx, db.UpdateRoomParams{ID: "room_1", Name: "发版", Topic: new("周五"), UpdatedAt: 30})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	r, err = q.GetRoom(ctx, "room_1")
	require.NoError(t, err)
	assert.Equal(t, "发版", r.Name)
	assert.Equal(t, new("周五"), r.Topic)

	ids := func(rooms []db.Room, err error) []string {
		t.Helper()
		require.NoError(t, err)
		out := []string{}
		for _, r := range rooms {
			out = append(out, r.ID)
		}
		return out
	}
	assert.Equal(t, []string{"room_1", "room_2"}, ids(q.ListRooms(ctx, false)), "按 updated_at 新到旧")
	_, err = q.StartRoomTrigger(ctx, db.StartRoomTriggerParams{ID: "room_2", TriggerID: "trg_1"})
	require.NoError(t, err)
	n, err = q.ArchiveRoom(ctx, db.ArchiveRoomParams{ID: "room_2", Now: 40})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	n, err = q.ArchiveRoom(ctx, db.ArchiveRoomParams{ID: "room_2", Now: 41})
	require.NoError(t, err)
	assert.Zero(t, n, "已归档")
	r, err = q.GetRoom(ctx, "room_2")
	require.NoError(t, err)
	assert.Nil(t, r.TriggerID, "归档取消进行中的触发")
	assert.Equal(t, []string{"room_1"}, ids(q.ListRooms(ctx, false)))
	assert.Equal(t, []string{"room_2"}, ids(q.ListRooms(ctx, true)))
	assert.Equal(t, []string{"room_1"}, ids(q.ListActiveRoomsForBot(ctx, "bot_b")), "归档的房间不算")
	n, err = q.UnarchiveRoom(ctx, db.UnarchiveRoomParams{ID: "room_2", UpdatedAt: 50})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	assert.Equal(t, []string{"room_2", "room_1"}, ids(q.ListActiveRoomsForBot(ctx, "bot_b")))
	assert.Equal(t, []string{"room_1"}, ids(q.ListActiveRoomsForBot(ctx, "bot_c")))

	// 移除后重新加入：清 inactive、丢掉离开前的唤醒、joined_at 保留首次
	_, err = q.WakeRoomMember(ctx, db.WakeRoomMemberParams{RoomID: "room_1", BotID: "bot_c", Seq: 5, Depth: 0})
	require.NoError(t, err)
	n, err = q.RemoveRoomMember(ctx, db.RemoveRoomMemberParams{RoomID: "room_1", BotID: "bot_c"})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	n, err = q.RemoveRoomMember(ctx, db.RemoveRoomMemberParams{RoomID: "room_1", BotID: "bot_c"})
	require.NoError(t, err)
	assert.Zero(t, n, "已移除")
	assert.Empty(t, ids(q.ListActiveRoomsForBot(ctx, "bot_c")))
	require.NoError(t, q.JoinRoomMember(ctx, db.JoinRoomMemberParams{RoomID: "room_1", BotID: "bot_c", Now: 60}))
	m, err := q.GetRoomMember(ctx, db.GetRoomMemberParams{RoomID: "room_1", BotID: "bot_c"})
	require.NoError(t, err)
	assert.Nil(t, m.InactiveReason)
	assert.Zero(t, m.WokenThrough, "旧唤醒丢掉")
	assert.EqualValues(t, 10, m.JoinedAt)
	members, err := q.ListRoomMembers(ctx, "room_1")
	require.NoError(t, err)
	require.Len(t, members, 2)

	// Bot 归档：活跃的成员行标 bot_archived；主人在此期间移除的不随取消归档回来
	rooms, err := q.MarkBotRoomMembersArchived(ctx, "bot_b")
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"room_1", "room_2"}, rooms)
	assert.Empty(t, ids(q.ListActiveRoomsForBot(ctx, "bot_b")))
	n, err = q.RemoveRoomMember(ctx, db.RemoveRoomMemberParams{RoomID: "room_2", BotID: "bot_b"})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n, "离席中的也能移除")
	rooms, err = q.RestoreBotRoomMembers(ctx, "bot_b")
	require.NoError(t, err)
	assert.Equal(t, []string{"room_1"}, rooms)
	assert.Equal(t, []string{"room_1"}, ids(q.ListActiveRoomsForBot(ctx, "bot_b")))

	// CASCADE：删房间带走成员与行；被引用的 Bot 不能删（不级联）
	m46Post(ctx, t, q, "room_1", "bot_b", "hello", nil)
	_, err = s.DB.ExecContext(ctx, `DELETE FROM bots WHERE id = 'bot_c'`)
	assert.Error(t, err, "引用 bots 的外键不级联")
	_, err = s.DB.ExecContext(ctx, `DELETE FROM rooms WHERE id = 'room_1'`)
	require.NoError(t, err)
	assert.Zero(t, queryInt(ctx, t, s, `SELECT COUNT(*) FROM room_members WHERE room_id = 'room_1'`))
	assert.Zero(t, queryInt(ctx, t, s, `SELECT COUNT(*) FROM room_messages WHERE room_id = 'room_1'`))
	assert.Equal(t, 1, queryInt(ctx, t, s, `SELECT COUNT(*) FROM room_members WHERE room_id = 'room_2'`))
}

// TestM46Messages 覆盖行号分配单调、tool_call_id 幂等（按成员）、keyset 分页、seq 之后的行、自己的帖、每回合计数、
// 判官结果补写、卡片帖按 confirmation_id 查与改状态、未读与 owner_read_seq 只增不减。
func TestM46Messages(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	q := s.Q
	m44Bot(ctx, t, q, "bot_b")
	m44Bot(ctx, t, q, "bot_c")
	m46Room(ctx, t, q, "room_1", "aaaa", "bot_b", "bot_c")
	m46Room(ctx, t, q, "room_2", "bbbb", "bot_b")

	var seqs []int64
	for i, text := range []string{"a", "b", "c", "d", "e"} {
		bot := "bot_b"
		if i%2 == 1 {
			bot = "bot_c"
		}
		seqs = append(seqs, m46Post(ctx, t, q, "room_1", bot, text, new("call_"+text)))
	}
	assert.Equal(t, []int64{1, 2, 3, 4, 5}, seqs, "行号单调")
	assert.EqualValues(t, 1, m46Post(ctx, t, q, "room_2", "bot_b", "x", new("call_a")), "各房间各自编号；别的房间同一调用 id 不冲突")
	r, err := q.GetRoom(ctx, "room_1")
	require.NoError(t, err)
	assert.EqualValues(t, 5, r.Seq)
	assert.EqualValues(t, 20, r.UpdatedAt, "分配行号即活跃")

	// 幂等：同一成员的同一调用 id 第二次写入被唯一索引拒绝（服务层先按它查，命中就不再分配行号）
	got, err := q.GetRoomMessageByToolCall(ctx, db.GetRoomMessageByToolCallParams{RoomID: "room_1", BotID: "bot_b", ToolCallID: "call_a"})
	require.NoError(t, err)
	assert.EqualValues(t, 1, got.Seq)
	err = q.InsertRoomMessage(ctx, db.InsertRoomMessageParams{ID: "rmsg_dup", RoomID: "room_1", Seq: 6, AuthorKind: "bot",
		BotID: new("bot_b"), Kind: "text", Text: "a", ToolCallID: new("call_a"), CreatedAt: 1})
	assert.Error(t, err, "同一成员同一调用 id 只写一次")
	seq, err := q.AllocRoomSeq(ctx, db.AllocRoomSeqParams{ID: "room_1", Now: 20})
	require.NoError(t, err)
	require.NoError(t, q.InsertRoomMessage(ctx, db.InsertRoomMessageParams{ID: "rmsg_other", RoomID: "room_1", Seq: seq, AuthorKind: "bot",
		BotID: new("bot_c"), Kind: "text", Text: "a", ToolCallID: new("call_a"), CreatedAt: 1}), "别的成员同一调用 id 不冲突")
	_, err = q.GetRoomMessageByToolCall(ctx, db.GetRoomMessageByToolCallParams{RoomID: "room_1", BotID: "bot_b", ToolCallID: "call_z"})
	assert.ErrorIs(t, err, sql.ErrNoRows)

	seqOf := func(rows []db.RoomMessage, err error) []int64 {
		t.Helper()
		require.NoError(t, err)
		out := []int64{}
		for _, r := range rows {
			out = append(out, r.Seq)
		}
		return out
	}
	assert.Equal(t, []int64{6, 5}, seqOf(q.ListRoomMessages(ctx, db.ListRoomMessagesParams{RoomID: "room_1", Limit: 2})))
	assert.Equal(t, []int64{4, 3}, seqOf(q.ListRoomMessages(ctx, db.ListRoomMessagesParams{RoomID: "room_1", BeforeSeq: new(int64(5)), Limit: 2})))
	assert.Empty(t, seqOf(q.ListRoomMessages(ctx, db.ListRoomMessagesParams{RoomID: "room_1", BeforeSeq: new(int64(1)), Limit: 2})))
	assert.Equal(t, []int64{3, 4}, seqOf(q.ListRoomMessagesAfter(ctx, db.ListRoomMessagesAfterParams{RoomID: "room_1", AfterSeq: 2, Limit: 2})))
	assert.Equal(t, []int64{5, 3}, seqOf(q.ListRoomPostsByBot(ctx, db.ListRoomPostsByBotParams{RoomID: "room_1", BotID: "bot_b", Limit: 2})))
	posts, err := q.CountRoomPostsInTurn(ctx, db.CountRoomPostsInTurnParams{RoomID: "room_1", BotID: "bot_b", TurnKey: "rm_t1"})
	require.NoError(t, err)
	assert.EqualValues(t, 3, posts)
	m, err := q.GetRoomMessageBySeq(ctx, db.GetRoomMessageBySeqParams{RoomID: "room_1", Seq: 2})
	require.NoError(t, err)
	assert.Equal(t, new("bot_c"), m.BotID)
	n, err := q.SetRoomMessageAudience(ctx, db.SetRoomMessageAudienceParams{RoomID: "room_1", Seq: 2, Audience: `{"kind":"open"}`})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)

	// 卡片帖：按 confirmation_id 查、改状态（卡面其余字段不动），每张卡至多一条
	seq, err = q.AllocRoomSeq(ctx, db.AllocRoomSeqParams{ID: "room_1", Now: 30})
	require.NoError(t, err)
	assert.EqualValues(t, 7, seq)
	card := func(id string, seq int64) error {
		return q.InsertRoomMessage(ctx, db.InsertRoomMessageParams{ID: id, RoomID: "room_1", Seq: seq, AuthorKind: "bot", BotID: new("bot_c"),
			Kind: "card", Card: new(`{"confirmationId":"cnf_1","action":"identity","state":"pending"}`), ConfirmationID: new("cnf_1"), CreatedAt: 30})
	}
	require.NoError(t, card("rmsg_card", seq))
	assert.Error(t, card("rmsg_card2", 8), "同一张卡只有一条卡片帖")
	at, err := q.SetRoomCardState(ctx, db.SetRoomCardStateParams{ConfirmationID: "cnf_1", State: "approved"})
	require.NoError(t, err)
	assert.Equal(t, db.SetRoomCardStateRow{RoomID: "room_1", Seq: 7}, at)
	c, err := q.GetRoomCardByConfirmation(ctx, "cnf_1")
	require.NoError(t, err)
	assert.JSONEq(t, `{"confirmationId":"cnf_1","action":"identity","state":"approved"}`, *c.Card)
	_, err = q.SetRoomCardState(ctx, db.SetRoomCardStateParams{ConfirmationID: "cnf_none", State: "approved"})
	assert.ErrorIs(t, err, sql.ErrNoRows)

	// 未读：读标之后、不是主人写的行；读标只增不减，且不超过已分配的行号
	seq, err = q.AllocRoomSeq(ctx, db.AllocRoomSeqParams{ID: "room_1", Now: 40})
	require.NoError(t, err)
	require.NoError(t, q.InsertRoomMessage(ctx, db.InsertRoomMessageParams{ID: "rmsg_owner", RoomID: "room_1", Seq: seq,
		AuthorKind: "owner", Kind: "text", Text: "好", CreatedAt: 40}))
	unread := func() int64 {
		t.Helper()
		n, err := q.CountRoomUnread(ctx, "room_1")
		require.NoError(t, err)
		return n
	}
	assert.EqualValues(t, 7, unread(), "主人自己的行不算")
	read := func(seq int64) int64 {
		t.Helper()
		n, err := q.AdvanceRoomOwnerRead(ctx, db.AdvanceRoomOwnerReadParams{ID: "room_1", Seq: seq})
		require.NoError(t, err)
		return n
	}
	assert.EqualValues(t, 1, read(5))
	assert.EqualValues(t, 2, unread())
	assert.Zero(t, read(3), "不回退")
	assert.Zero(t, read(5))
	assert.EqualValues(t, 1, read(99))
	r, err = q.GetRoom(ctx, "room_1")
	require.NoError(t, err)
	assert.EqualValues(t, 8, r.OwnerReadSeq, "不超过已分配的行号")
	assert.Zero(t, unread())
}

// TestM46TriggersAndCursors 覆盖触发预算（开新触发重置、帖与派发按上限扣、没有触发时扣不到）、成员游标：唤醒只前进且
// 深度取未派发里最小的、到期列表、认领回合（在跑时不能再认领）、按标签找回、超时列表、整行写回、开新触发归零每触发状态。
func TestM46TriggersAndCursors(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	q := s.Q
	m44Bot(ctx, t, q, "bot_b")
	m44Bot(ctx, t, q, "bot_c")
	m46Room(ctx, t, q, "room_1", "aaaa", "bot_b", "bot_c")
	m46Room(ctx, t, q, "room_2", "bbbb", "bot_b")

	_, err := q.TakeRoomTriggerPost(ctx, db.TakeRoomTriggerPostParams{ID: "room_1", MaxPosts: 10})
	assert.ErrorIs(t, err, sql.ErrNoRows, "没有进行中的触发")
	n, err := q.StartRoomTrigger(ctx, db.StartRoomTriggerParams{ID: "room_1", TriggerID: "trg_1"})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	for i := int64(1); i <= 2; i++ {
		got, err := q.TakeRoomTriggerPost(ctx, db.TakeRoomTriggerPostParams{ID: "room_1", MaxPosts: 2})
		require.NoError(t, err)
		assert.Equal(t, db.TakeRoomTriggerPostRow{TriggerID: new("trg_1"), TriggerPosts: i}, got)
	}
	_, err = q.TakeRoomTriggerPost(ctx, db.TakeRoomTriggerPostParams{ID: "room_1", MaxPosts: 2})
	assert.ErrorIs(t, err, sql.ErrNoRows, "帖数用完")
	d, err := q.TakeRoomTriggerDispatch(ctx, db.TakeRoomTriggerDispatchParams{ID: "room_1", MaxDispatches: 36})
	require.NoError(t, err)
	assert.EqualValues(t, 1, d.TriggerDispatches)

	// 唤醒：woken_through 只前进；有未派发的唤醒时深度取较小的，没有时直接取新深度
	wake := func(bot string, seq, depth int64) {
		t.Helper()
		_, err := q.WakeRoomMember(ctx, db.WakeRoomMemberParams{RoomID: "room_1", BotID: bot, Seq: seq, Depth: depth})
		require.NoError(t, err)
	}
	member := func(room, bot string) db.RoomMember {
		t.Helper()
		m, err := q.GetRoomMember(ctx, db.GetRoomMemberParams{RoomID: room, BotID: bot})
		require.NoError(t, err)
		return m
	}
	wake("bot_b", 3, 2)
	wake("bot_b", 4, 1)
	wake("bot_b", 2, 3)
	m := member("room_1", "bot_b")
	assert.EqualValues(t, 4, m.WokenThrough)
	assert.EqualValues(t, 1, m.WokeDepth)
	wake("bot_c", 4, 1)
	_, err = q.WakeRoomMember(ctx, db.WakeRoomMemberParams{RoomID: "room_2", BotID: "bot_b", Seq: 1, Depth: 0})
	require.NoError(t, err)

	due := func(room *string) []string {
		t.Helper()
		rows, err := q.ListDueRoomMembers(ctx, room)
		require.NoError(t, err)
		out := []string{}
		for _, r := range rows {
			out = append(out, r.RoomID+"/"+r.BotID)
		}
		return out
	}
	assert.Equal(t, []string{"room_1/bot_b", "room_1/bot_c", "room_2/bot_b"}, due(nil))
	assert.Equal(t, []string{"room_2/bot_b"}, due(new("room_2")))
	_, err = q.ArchiveRoom(ctx, db.ArchiveRoomParams{ID: "room_2", Now: 5})
	require.NoError(t, err)
	assert.Equal(t, []string{"room_1/bot_b", "room_1/bot_c"}, due(nil), "归档的房间不派发")

	// 认领回合：推进派发 / 展示 / 看到的游标并记标签；在跑时不能再认领，也不再到期
	claim := func(bot, tag string, through, now int64) int64 {
		t.Helper()
		n, err := q.ClaimRoomMemberTurn(ctx, db.ClaimRoomMemberTurnParams{RoomID: "room_1", BotID: bot, Through: through, RunningTag: tag, Now: now})
		require.NoError(t, err)
		return n
	}
	assert.EqualValues(t, 1, claim("bot_b", "rm_1", 4, 100))
	assert.Zero(t, claim("bot_b", "rm_2", 4, 101), "已在跑")
	assert.EqualValues(t, 1, claim("bot_c", "rm_3", 4, 200))
	m = member("room_1", "bot_b")
	assert.EqualValues(t, 4, m.DispatchedThrough)
	assert.EqualValues(t, 4, m.ShownThrough)
	assert.EqualValues(t, 4, m.SeenThrough)
	assert.Empty(t, due(nil))
	wake("bot_b", 6, 2)
	assert.Empty(t, due(nil), "在跑的成员不到期（结束后再派）")

	got, err := q.GetRoomMemberByRunningTag(ctx, "rm_1")
	require.NoError(t, err)
	assert.Equal(t, "bot_b", got.BotID)
	stale, err := q.ListStaleRoomMembers(ctx, 150)
	require.NoError(t, err)
	require.Len(t, stale, 1, "只有 running_since 早于界限的")
	assert.Equal(t, "bot_b", stale[0].BotID)

	// 回合失败结算：整行写回（回退派发游标、失败计数 +1、清标签），于是重新到期
	m = member("room_1", "bot_b")
	n, err = q.UpdateRoomMemberCursors(ctx, db.UpdateRoomMemberCursorsParams{RoomID: "room_1", BotID: "bot_b",
		WokenThrough: m.WokenThrough, WokeDepth: m.WokeDepth, DispatchedThrough: 0, ShownThrough: 0, Owed: 1,
		FailedInARow: m.FailedInARow + 1, SeenThrough: m.SeenThrough})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	m = member("room_1", "bot_b")
	assert.Nil(t, m.RunningTag)
	assert.Nil(t, m.RunningSince)
	assert.EqualValues(t, 1, m.FailedInARow)
	assert.Equal(t, []string{"room_1/bot_b"}, due(nil))
	_, err = q.GetRoomMemberByRunningTag(ctx, "rm_1")
	assert.ErrorIs(t, err, sql.ErrNoRows)

	n, err = q.AdvanceRoomMemberSeen(ctx, db.AdvanceRoomMemberSeenParams{RoomID: "room_1", BotID: "bot_b", Seq: 2})
	require.NoError(t, err)
	assert.Zero(t, n, "seen_through 不回退")

	// 开新触发：预算与每触发的成员状态归零，旧触发没派发的唤醒作废（bot_b 原本到期）
	_, err = q.StartRoomTrigger(ctx, db.StartRoomTriggerParams{ID: "room_1", TriggerID: "trg_2"})
	require.NoError(t, err)
	require.NoError(t, q.ResetRoomMembersForTrigger(ctx, "room_1"))
	r, err := q.GetRoom(ctx, "room_1")
	require.NoError(t, err)
	assert.Equal(t, new("trg_2"), r.TriggerID)
	assert.Zero(t, r.TriggerPosts)
	assert.Zero(t, r.TriggerDispatches)
	m = member("room_1", "bot_b")
	assert.Zero(t, m.Owed)
	assert.Zero(t, m.FailedInARow)
	assert.Equal(t, m.DispatchedThrough, m.WokenThrough)
	assert.Empty(t, due(nil), "旧触发遗留的唤醒不随新触发派发")
	n, err = q.ClearRoomTrigger(ctx, "room_1")
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	_, err = q.TakeRoomTriggerDispatch(ctx, db.TakeRoomTriggerDispatchParams{ID: "room_1", MaxDispatches: 36})
	assert.ErrorIs(t, err, sql.ErrNoRows, "触发取消后不再派发")

	// 离席的成员唤醒不到
	_, err = q.MarkBotRoomMembersArchived(ctx, "bot_c")
	require.NoError(t, err)
	n, err = q.WakeRoomMember(ctx, db.WakeRoomMemberParams{RoomID: "room_1", BotID: "bot_c", Seq: 9, Depth: 0})
	require.NoError(t, err)
	assert.Zero(t, n)
}
