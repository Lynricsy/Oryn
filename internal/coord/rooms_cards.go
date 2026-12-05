package coord

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/rooms"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M46 S5：房间回合里出的确认卡与守门人卡。卡仍只挂在成员与主人的 1:1 主线上（只有那里能作答）；房间里另写一条只读的
// 卡片帖（kind = card，卡面摘要 action / what / reason 与状态，不含参数原文、没有作答能力）。卡片帖不占触发的帖数预算，
// 也不唤醒任何人。作答、过期或执行失败时同步卡片帖的状态并推 rooms.changed，结果投回 1:1 时附一句房间上下文。

const (
	// roomCardWhatMax / roomCardReasonMax 是卡片帖 what / reason 的字数上限。
	roomCardWhatMax   = 300
	roomCardReasonMax = 500
)

// roomTurnRef 是一个房间回合：房间、投递标签与波次（标签为空时波次为 0）。
type roomTurnRef struct {
	roomID, tag string
	wave        int64
}

// roomTurnOf 返回对话 threadID 当前在跑的房间回合（没有时 roomID 为空）。房间回合只在 Bot 的主线里、不是主人回合时跑；
// threads 不报告当前回合的投递标签，所以按「该 Bot 在哪个活跃房间有 running_tag」认：同时有几个时取最早开始的那个
// （主线的 followUp 队列按投递顺序串行，最早认领的最可能正在跑）。
func (s *Service) roomTurnOf(ctx context.Context, threadID string, ownerTurn bool) roomTurnRef {
	if ownerTurn || s.room.svc == nil {
		return roomTurnRef{}
	}
	botID := s.threadBotID(ctx, threadID)
	if s.mainIDOf(botID) != threadID {
		return roomTurnRef{}
	}
	list, err := s.st.Q.ListActiveRoomsForBot(ctx, botID)
	if err != nil {
		slog.Warn("coord: 列出 Bot 的房间失败", "bot", botID, "err", err)
		return roomTurnRef{}
	}
	var best roomTurnRef
	var since int64
	for _, r := range list {
		m, err := s.st.Q.GetRoomMember(ctx, db.GetRoomMemberParams{RoomID: r.ID, BotID: botID})
		if err != nil || m.RunningTag == nil || m.RunningSince == nil {
			continue
		}
		if best.roomID == "" || *m.RunningSince < since {
			wave, _, _, _ := parseRoomTag(*m.RunningTag)
			best, since = roomTurnRef{roomID: r.ID, tag: *m.RunningTag, wave: wave}, *m.RunningSince
		}
	}
	return best
}

// postRoomCard 在房间里写一条待答的卡片帖（作者 = 出卡的 Bot）。写不进（房间已归档、读库失败）只记日志：卡本身已挂在 1:1。
// 不取触发的帖数预算、不算受众、不唤醒。
func (s *Service) postRoomCard(ctx context.Context, turn roomTurnRef, botID, confirmationID, action, what, reason string) {
	if turn.roomID == "" || s.room.svc == nil {
		return
	}
	if what == "" {
		what = action
	}
	card := apigen.RoomCard{ConfirmationID: confirmationID, Action: action, What: truncRunes(oneLineText(what), roomCardWhatMax), State: confirmPending}
	if r := truncRunes(oneLineText(reason), roomCardReasonMax); r != "" {
		card.Reason = &r
	}
	name := botID
	if b, err := s.st.Q.GetBot(ctx, botID); err == nil {
		name = rooms.BotName(b)
	}
	text := fmt.Sprintf("Waiting for the owner's approval in %s's 1:1 chat (it can only be approved there, not in this room): %s",
		oneLineText(name), card.What)
	cj := jsonText(card)
	p := rooms.AppendParams{RoomID: turn.roomID, AuthorKind: rooms.AuthorBot, Kind: rooms.KindCard, Text: text, BotID: &botID,
		Depth: turn.wave, Card: &cj, ConfirmationID: &confirmationID}
	if turn.tag != "" {
		p.TurnKey = &turn.tag
	}
	row, fresh, err := s.room.svc.Append(context.WithoutCancel(ctx), p)
	if err != nil {
		slog.Warn("coord: 写房间卡片帖失败", "room", turn.roomID, "confirmation", confirmationID, "err", err)
		return
	}
	if fresh {
		if _, err := s.st.Q.AdvanceRoomMemberSeen(ctx, db.AdvanceRoomMemberSeenParams{Seq: row.Seq, RoomID: row.RoomID, BotID: botID}); err != nil {
			slog.Warn("coord: 推进房间游标失败", "room", row.RoomID, "bot", botID, "err", err)
		}
	}
}

// roomCardSettled 把确认卡的当前状态同步到它在房间里的卡片帖，并推 rooms.changed（前端据此重拉该房间的行；room.message 只
// 补拉缺的 seq，不会刷新已加载的行）。返回投回 1:1 的结果消息末尾要附的房间上下文；不是房间卡时为空。
func (s *Service) roomCardSettled(ctx context.Context, confirmationID string) string {
	if s.room.svc == nil || confirmationID == "" {
		return ""
	}
	ctx = context.WithoutCancel(ctx)
	cfm, err := s.st.Q.GetAssistantConfirmation(ctx, confirmationID)
	if err != nil {
		slog.Warn("coord: 读取确认卡失败", "confirmation", confirmationID, "err", err)
		return ""
	}
	at, err := s.st.Q.SetRoomCardState(ctx, db.SetRoomCardStateParams{State: cfm.State, ConfirmationID: confirmationID})
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("coord: 同步房间卡片帖失败", "confirmation", confirmationID, "err", err)
		}
		return ""
	}
	s.room.svc.NotifyChanged(at.RoomID)
	room, err := s.st.Q.GetRoom(ctx, at.RoomID)
	if err != nil {
		slog.Warn("coord: 读取房间失败", "room", at.RoomID, "err", err)
		return ""
	}
	if room.ArchivedAt != nil {
		return fmt.Sprintf("This card came from room %s (%s), which has since been archived.", oneLineText(room.Name), room.ShortID)
	}
	return fmt.Sprintf("This card came from room %s (%s); you can tell the room the outcome with say_in_room.", oneLineText(room.Name), room.ShortID)
}

// parseRoomCard 解析卡片帖的卡面；不是卡片帖或解析不了时 ok 为假。
func parseRoomCard(r db.RoomMessage) (apigen.RoomCard, bool) {
	var c apigen.RoomCard
	if r.Card == nil || json.Unmarshal([]byte(*r.Card), &c) != nil {
		return apigen.RoomCard{}, false
	}
	return c, true
}
