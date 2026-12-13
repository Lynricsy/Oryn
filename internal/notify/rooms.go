package notify

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/rooms"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M46 方案 6：群聊房间的通知。房间不是线程：通知没有 thread_id，kind = done，link = /assistant/rooms/<房间 id>，
// 标题为房间名。只有 Bot 的文本帖通知（主人自己的行、系统行不通知；卡片帖不单独通知，卡本身在 1:1 已有通知）；
// 同一 (房间, 触发) 的帖按 DoneDelay（默认 3 秒）去抖合并成一条；主人正在看该房间（room.watch）时不发。
// 头像取这条通知里首个发言的 Bot：它的 id 记在通知行的 bot_id 列（见 avatarResolver）。

// RoomPathPrefix 是房间在 Web 上的落点前缀（/assistant/rooms/<房间 id>）。
const RoomPathPrefix = "/assistant/rooms/"

// roomBodyRunes 是房间通知正文的字数上限。
const roomBodyRunes = 200

// roomKey 是房间通知的去抖键：房间与触发（没有触发的帖共用空触发）。
type roomKey struct {
	room, trigger string
}

// roomBatch 是一个去抖中的房间通知：首帖与末帖（首帖定头像与发言者），帖数；gen 在每次重排定时器时递增，
// 让已触发、尚未处理的旧定时器失效。
type roomBatch struct {
	stop                func()
	gen                 uint64
	count               int
	firstBot, firstText string
	lastBot, lastText   string
}

// roomOf 从站内路径取房间 id；不是房间路径时 ok 为假。
func roomOf(link string) (string, bool) {
	id, ok := strings.CutPrefix(link, RoomPathPrefix)
	if !ok || id == "" || strings.ContainsAny(id, "/?#") {
		return "", false
	}
	return id, true
}

// PostRoom 接 rooms.Config.Message：房间新写入了第 seq 行。只入队（读行、过滤与去抖在事件循环里），不阻塞调用方。
func (s *Service) PostRoom(roomID string, seq int64) {
	s.mu.Lock()
	s.queue = append(s.queue, event{kind: evRoomPost, room: roomKey{room: roomID}, seq: seq})
	s.mu.Unlock()
	signal(s.wake)
}

// roomWatched 报告主人是否正打开着房间。
func (s *Service) roomWatched(roomID string) bool {
	return s.cfg.RoomWatched != nil && s.cfg.RoomWatched(roomID)
}

// roomPosted 处理一行房间新帖：Bot 的文本帖并入 (房间, 触发) 的去抖批次并重排定时器；其余的行与主人正在看时忽略。
func (s *Service) roomPosted(ctx context.Context, roomID string, seq int64) {
	row, err := s.st.Q.GetRoomMessageBySeq(ctx, db.GetRoomMessageBySeqParams{RoomID: roomID, Seq: seq})
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("notify: 读取房间行失败", "room", roomID, "seq", seq, "err", err)
		}
		return
	}
	if row.AuthorKind != rooms.AuthorBot || row.Kind != rooms.KindText || row.BotID == nil || s.roomWatched(roomID) {
		return
	}
	key := roomKey{room: roomID}
	if row.TriggerID != nil {
		key.trigger = *row.TriggerID
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.roomBatches[key]
	if b == nil {
		b = &roomBatch{firstBot: *row.BotID, firstText: row.Text}
		s.roomBatches[key] = b
	} else {
		b.stop()
	}
	b.count++
	b.lastBot, b.lastText = *row.BotID, row.Text
	b.gen++
	gen := b.gen
	b.stop = s.cfg.AfterFunc(s.cfg.DoneDelay, func() { s.fireRoom(key, b, gen) })
}

// fireRoom 是房间去抖定时器到期：批次仍是这一代时入队生成。
func (s *Service) fireRoom(key roomKey, b *roomBatch, gen uint64) {
	s.mu.Lock()
	if s.roomBatches[key] != b || b.gen != gen {
		s.mu.Unlock()
		return
	}
	s.queue = append(s.queue, event{kind: evRoomEmit, room: key, batch: b, gen: gen})
	s.mu.Unlock()
	signal(s.wake)
}

// emitRoom 生成一条房间通知：批次在入队后又收到新帖（定时器已重排）时放弃这次；主人正在看、房间不存在或已归档时不发。
func (s *Service) emitRoom(ctx context.Context, key roomKey, b *roomBatch, gen uint64) {
	s.mu.Lock()
	if s.roomBatches[key] != b || b.gen != gen {
		s.mu.Unlock()
		return
	}
	delete(s.roomBatches, key)
	batch := *b
	s.mu.Unlock()
	if s.roomWatched(key.room) {
		return
	}
	room, err := s.st.Q.GetRoom(ctx, key.room)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("notify: 读取房间失败", "room", key.room, "err", err)
		}
		return
	}
	if room.ArchivedAt != nil {
		return
	}
	link := RoomPathPrefix + room.ID
	if !sitePath(link) {
		return
	}
	first := s.roomSpeaker(ctx, batch.firstBot)
	body := first + "：" + plainOneLine(batch.firstText, max(roomBodyRunes-utf8.RuneCountInString(first)-1, 1))
	if batch.count > 1 {
		last := first
		if batch.lastBot != batch.firstBot {
			last = s.roomSpeaker(ctx, batch.lastBot)
		}
		head := fmt.Sprintf("%s 等 %d 条新消息", first, batch.count)
		lead := last + "："
		body = head + "\n" + lead + plainOneLine(batch.lastText, max(roomBodyRunes-utf8.RuneCountInString(head)-1-utf8.RuneCountInString(lead), 1))
	}
	err = s.record(ctx, db.InsertNotificationParams{ID: ids.New("ntf"), Kind: KindDone, Title: room.Name, Body: body, Link: &link,
		BotID: &batch.firstBot, CreatedAt: s.now()})
	if err != nil {
		slog.Warn("notify: 写入房间通知失败", "room", key.room, "err", err)
	}
}

// roomSpeaker 返回 Bot 在房间里的称呼（与房间界面一致）；读不到时为「Bot」。
func (s *Service) roomSpeaker(ctx context.Context, botID string) string {
	b, err := s.st.Q.GetBot(ctx, botID)
	if err != nil {
		return "Bot"
	}
	return rooms.BotName(b)
}
