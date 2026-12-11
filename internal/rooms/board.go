package rooms

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 房间白板：每个房间一份共享的 Markdown 白板，主人在网页上、成员 Bot 用 update_room_board 整体改写，记下结论、分工与
// 待办。每次改写是一个新版本（房间内从 1 递增），room_board_versions 留最近 BoardKeep 版（当前版本总在其中）；改写带上
// 看到的版本（乐观并发），不一致即冲突。改写在房间里写一条系统行，不唤醒任何人。

const (
	// MaxBoardChars 是白板正文的字数上限（Unicode 字符，去首尾空白后）。
	MaxBoardChars = 4000
	// BoardKeep 是每个房间保留的白板版本数。
	BoardKeep = 20

	// 白板版本的作者类别（room_board_versions.author_kind）。
	BoardByOwner = "owner"
	BoardByBot   = "bot"
)

var (
	// ErrBoardConflict 表示白板在调用方看到之后已被改过；具体错误是 *BoardConflictError（带当前版本）。
	ErrBoardConflict = errors.New("rooms: the board changed")
	// ErrBoardVersionNotFound 表示要恢复的白板版本不存在或已不保留。
	ErrBoardVersionNotFound = errors.New("rooms: board version not found")
)

// BoardConflictError 是白板冲突：Current 是当前版本。errors.Is(err, ErrBoardConflict) 成立。
type BoardConflictError struct {
	Current int64
}

func (e *BoardConflictError) Error() string {
	return fmt.Sprintf("rooms: the board changed (now version %d)", e.Current)
}

// Is 让 errors.Is(err, ErrBoardConflict) 成立。
func (e *BoardConflictError) Is(target error) bool { return target == ErrBoardConflict }

// SetBoardParams 是改写白板的参数。
type SetBoardParams struct {
	// RoomID 是房间 id 或短 id。
	RoomID string
	// Text 是新的正文（去首尾空白后至多 MaxBoardChars 字；空即清空）。
	Text string
	// BaseVersion 是改之前看到的版本；与当前版本不一致 → *BoardConflictError。
	BaseVersion int64
	// BotID 为 nil 时是主人写的；否则是这个成员 Bot 写的（它看过的白板版本随之推进）。
	BotID *string
	// TurnKey 是 Bot 改写所在的回合（数每回合的改写次数），主人写的为 nil。
	TurnKey *string
}

// Board 返回房间的当前白板；从没写过时 Version 为 0、正文为空。已归档的房间也能读。房间不存在 → ErrNotFound。
func (s *Service) Board(ctx context.Context, roomID string) (db.RoomBoardVersion, error) {
	r, err := resolve(ctx, s.st.Q, roomID)
	if err != nil {
		return db.RoomBoardVersion{}, err
	}
	return currentBoard(ctx, s.st.Q, r)
}

// BoardVersions 返回房间保留的白板版本，从新到旧（至多 BoardKeep 版，含当前版本）。房间不存在 → ErrNotFound。
func (s *Service) BoardVersions(ctx context.Context, roomID string) ([]db.RoomBoardVersion, error) {
	r, err := resolve(ctx, s.st.Q, roomID)
	if err != nil {
		return nil, err
	}
	return s.st.Q.ListRoomBoardVersions(ctx, db.ListRoomBoardVersionsParams{RoomID: r.ID, Limit: BoardKeep})
}

// SetBoard 整体改写白板，返回改后的白板与是否产生了新版本。正文与当前相同时原样返回（不产生新版本，同一次调用重放
// 也不会冲突）。已归档 → ErrArchived；当前版本不是 BaseVersion → *BoardConflictError；超长 → ErrInvalid。
// 产生新版本时写一条系统行、清掉 BoardKeep 版之前的旧版本，Bot 写的同时推进它看过的版本；之后通知 Changed 与 Message。
func (s *Service) SetBoard(ctx context.Context, p SetBoardParams) (db.RoomBoardVersion, bool, error) {
	return s.setBoard(ctx, p, nil)
}

// RestoreBoard 由主人把白板恢复为 version 那一版的正文（作为新的一版，记下恢复自哪一版）。version 不存在或已不保留 →
// ErrBoardVersionNotFound；其余同 SetBoard。
func (s *Service) RestoreBoard(ctx context.Context, roomID string, version, baseVersion int64) (db.RoomBoardVersion, bool, error) {
	r, err := resolve(ctx, s.st.Q, roomID)
	if err != nil {
		return db.RoomBoardVersion{}, false, err
	}
	old, err := s.st.Q.GetRoomBoardVersion(ctx, db.GetRoomBoardVersionParams{RoomID: r.ID, Version: version})
	if errors.Is(err, sql.ErrNoRows) {
		return db.RoomBoardVersion{}, false, ErrBoardVersionNotFound
	}
	if err != nil {
		return db.RoomBoardVersion{}, false, err
	}
	return s.setBoard(ctx, SetBoardParams{RoomID: r.ID, Text: old.Text, BaseVersion: baseVersion}, &version)
}

func (s *Service) setBoard(ctx context.Context, p SetBoardParams, restoredFrom *int64) (db.RoomBoardVersion, bool, error) {
	text := strings.TrimSpace(p.Text)
	if n := utf8.RuneCountInString(text); n > MaxBoardChars {
		return db.RoomBoardVersion{}, false, invalid("the board has %d characters; the limit is %d", n, MaxBoardChars)
	}
	r, err := resolve(ctx, s.st.Q, p.RoomID)
	if err != nil {
		return db.RoomBoardVersion{}, false, err
	}
	var out db.RoomBoardVersion
	var line db.RoomMessage
	changed := false
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		room, err := q.GetRoom(ctx, r.ID)
		if err != nil {
			return err
		}
		if room.ArchivedAt != nil {
			return ErrArchived
		}
		cur, err := currentBoard(ctx, q, room)
		if err != nil {
			return err
		}
		if cur.Text == text {
			out = cur
			return nil
		}
		if room.BoardVersion != p.BaseVersion {
			return &BoardConflictError{Current: room.BoardVersion}
		}
		author, actor := BoardByOwner, "主人"
		if p.BotID != nil {
			b, err := q.GetBot(ctx, *p.BotID)
			if err != nil {
				return err
			}
			author, actor = BoardByBot, BotName(b)
		}
		out = db.RoomBoardVersion{RoomID: room.ID, Version: room.BoardVersion + 1, Text: text, AuthorKind: author,
			BotID: p.BotID, TurnKey: p.TurnKey, RestoredFrom: restoredFrom, CreatedAt: s.cfg.Now().UnixMilli()}
		if err := q.InsertRoomBoardVersion(ctx, db.InsertRoomBoardVersionParams(out)); err != nil {
			return err
		}
		n, err := q.SetRoomBoardVersion(ctx, db.SetRoomBoardVersionParams{Version: out.Version, ID: room.ID, Base: room.BoardVersion})
		if err != nil {
			return err
		}
		if n == 0 {
			return errRace
		}
		var note string
		switch {
		case restoredFrom != nil:
			note = fmt.Sprintf("%s把白板恢复为 v%d 的内容（v%d）", actor, *restoredFrom, out.Version)
		case text == "":
			note = fmt.Sprintf("%s清空了白板（v%d）", actor, out.Version)
		default:
			note = fmt.Sprintf("%s更新了白板（v%d）", actor, out.Version)
		}
		if line, err = s.appendTx(ctx, q, systemLine(room.ID, p.BotID, note)); err != nil {
			return err
		}
		if err := q.PruneRoomBoardVersions(ctx, db.PruneRoomBoardVersionsParams{RoomID: room.ID, Through: out.Version - BoardKeep}); err != nil {
			return err
		}
		if p.BotID != nil {
			if _, err := q.AdvanceRoomMemberBoardShown(ctx, db.AdvanceRoomMemberBoardShownParams{Version: out.Version, RoomID: room.ID, BotID: *p.BotID}); err != nil {
				return err
			}
		}
		changed = true
		return nil
	})
	if errors.Is(err, errRace) { // 事务内读到的版本已被并发写入改过
		cur, gerr := s.st.Q.GetRoom(ctx, r.ID)
		if gerr != nil {
			return db.RoomBoardVersion{}, false, gerr
		}
		err = &BoardConflictError{Current: cur.BoardVersion}
	}
	if err != nil {
		return db.RoomBoardVersion{}, false, err
	}
	if changed {
		s.changed(r.ID)
		s.message(r.ID, line.Seq)
	}
	return out, changed, nil
}

// currentBoard 读房间的当前白板；从没写过时返回 Version 0 的空白板。当前版本总在保留的版本里。
func currentBoard(ctx context.Context, q *db.Queries, r db.Room) (db.RoomBoardVersion, error) {
	if r.BoardVersion == 0 {
		return db.RoomBoardVersion{RoomID: r.ID}, nil
	}
	return q.GetRoomBoardVersion(ctx, db.GetRoomBoardVersionParams{RoomID: r.ID, Version: r.BoardVersion})
}
