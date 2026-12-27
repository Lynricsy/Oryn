package rooms

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const (
	// MinMembers / MaxMembers 是房间活跃成员数的范围（主人隐式在场，不占名额）。
	MinMembers = 2
	MaxMembers = 6
	// MaxPostChars 是一帖正文的字数上限（Unicode 字符）。
	MaxPostChars = 8000
	// MaxNameChars / MaxTopicChars 是房间名与话题的字数上限。
	MaxNameChars  = 72
	MaxTopicChars = 280
	// DefaultPageSize / MaxPageSize 是 Messages 的缺省与最大页长。
	DefaultPageSize = 100
	MaxPageSize     = 500

	// 行的作者类别（room_messages.author_kind）。
	AuthorOwner  = "owner"
	AuthorBot    = "bot"
	AuthorSystem = "system"
	// 行的种类（room_messages.kind）。
	KindText   = "text"
	KindCard   = "card"
	KindSystem = "system"

	// CreatedByOwner 是主人建的房间的 created_by；Bot 建的为 bots.CreatedByBot(id)。
	CreatedByOwner = "owner"

	// 成员不活跃的原因（room_members.inactive_reason）。
	InactiveRemoved     = "removed"
	InactiveBotArchived = "bot_archived"

	// shortIDAttempts 是短 id 撞车时的重试次数（40 位随机，实际几乎不会撞）。
	shortIDAttempts = 5
)

var (
	// ErrNotFound 表示房间不存在。
	ErrNotFound = errors.New("rooms: room not found")
	// ErrArchived 表示房间已归档（不能发言、不能改成员）。
	ErrArchived = errors.New("rooms: room is archived")
	// ErrTooFewMembers / ErrTooManyMembers 表示成员数不在 MinMembers–MaxMembers 之间。
	ErrTooFewMembers  = fmt.Errorf("rooms: a room needs at least %d bots", MinMembers)
	ErrTooManyMembers = fmt.Errorf("rooms: a room holds at most %d bots", MaxMembers)
	// ErrMemberNotFound 表示这个 Bot 不是房间里在场的成员。
	ErrMemberNotFound = errors.New("rooms: the bot is not an active member")
	// ErrBotArchived 表示成员列表里有已归档的 Bot。
	ErrBotArchived = errors.New("rooms: the bot is archived")
	// ErrInvalid 表示参数不合法；具体原因以 "rooms: invalid request: <原因>" 包装，见 InvalidReason。
	ErrInvalid = errors.New("rooms: invalid request")
)

// invalid 返回包装了 ErrInvalid 的错误。
func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// InvalidReason 返回 ErrInvalid 包装的原因（不是 ErrInvalid 时返回 err.Error()）。
func InvalidReason(err error) string {
	return strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": ")
}

// Config 是 Service 的依赖与回调。回调都在事务提交之后调用，可为 nil。
type Config struct {
	Store *store.Store
	// Now 缺省 time.Now。
	Now func() time.Time
	// Changed 在房间的成员、归档、名字、未读等变化后调用（推 rooms.changed）。
	Changed func(roomID string)
	// Message 在房间新写入一行后调用（推 room.message）。
	Message func(roomID string, seq int64)
	// OwnerPosted 在主人发言已入库、新触发已开之后调用（调度引擎据此算受众、派发）。ctx 不随请求取消。
	OwnerPosted func(ctx context.Context, roomID string, seq int64)
	// MembersChanged 在成员、归档或房间名变化后以涉及的 Bot 调用（刷新它们的提示词）。ctx 不随请求取消。
	MembersChanged func(ctx context.Context, roomID string, botIDs []string)
}

// Service 读写房间、成员与房间行。调度（受众、派发、结算）在 coord 里。
type Service struct {
	cfg Config
	st  *store.Store
	// newShortID 生成房间短 id（测试可替换以制造撞车）。
	newShortID func() string
}

// New 构造 Service。
func New(cfg Config) *Service {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Service{cfg: cfg, st: cfg.Store, newShortID: bots.NewShortID}
}

// Room 是一个房间及其成员（含不活跃的，按加入先后）、主人未读的行数与最新一行。
type Room struct {
	db.Room
	Members []db.RoomMember
	Unread  int64
	Last    *db.RoomMessage
}

// ActiveMembers 返回活跃成员的 Bot id（按加入先后）。
func (r Room) ActiveMembers() []string {
	var out []string
	for _, m := range r.Members {
		if m.InactiveReason == nil {
			out = append(out, m.BotID)
		}
	}
	return out
}

// CreateParams 是新建房间的参数。
type CreateParams struct {
	Name   string
	Topic  *string
	BotIDs []string
	// CreatedBy 是 CreatedByOwner 或 bots.CreatedByBot(id)。
	CreatedBy string
}

// AppendParams 是写入一行的参数。AuthorKind / Kind 见 Author* / Kind* 常量；BotID 在 bot 行必填。
// TriggerID 为 nil 时取房间当前的触发；ToolCallID（配 BotID）命中已有行时不再写入。
type AppendParams struct {
	RoomID, AuthorKind, Kind, Text string
	BotID                          *string
	ReplyToSeq                     *int64
	Depth                          int64
	TriggerID, Audience, Card      *string
	ConfirmationID, ToolCallID     *string
	TurnKey                        *string
}

// BotName 返回 Bot 在房间里的称呼：显示名；没有名字时主 Bot 为「全局助手」，专职 Bot 为「Bot <短 id>」。
func BotName(b db.Bot) string {
	if b.Name != nil && strings.TrimSpace(*b.Name) != "" {
		return strings.TrimSpace(*b.Name)
	}
	if bots.IsPrimary(b) {
		return "全局助手"
	}
	return "Bot " + bots.ShortID(b)
}

// Create 校验并新建房间（2-6 个未归档的 Bot，去重），写一条系统行，之后通知 Changed、Message 与 MembersChanged。
func (s *Service) Create(ctx context.Context, p CreateParams) (Room, error) {
	name, err := cleanName(p.Name)
	if err != nil {
		return Room{}, err
	}
	topic, err := cleanTopic(p.Topic)
	if err != nil {
		return Room{}, err
	}
	creator := "主人"
	if p.CreatedBy != CreatedByOwner {
		botID, ok := strings.CutPrefix(p.CreatedBy, "bot:")
		if !ok || botID == "" {
			return Room{}, fmt.Errorf("rooms: invalid created_by %q", p.CreatedBy)
		}
		b, err := s.st.Q.GetBot(ctx, botID)
		if err != nil {
			return Room{}, fmt.Errorf("rooms: creator %s: %w", botID, err)
		}
		creator = BotName(b)
	}
	members, err := s.checkBots(ctx, p.BotIDs)
	if err != nil {
		return Room{}, err
	}
	now := s.cfg.Now().UnixMilli()
	id := ids.New("room")
	var line db.RoomMessage
	for attempt := 0; ; attempt++ {
		err = s.st.Tx(ctx, func(q *db.Queries) error {
			if err := q.InsertRoom(ctx, db.InsertRoomParams{ID: id, ShortID: s.newShortID(), Name: name, Topic: topic,
				CreatedBy: p.CreatedBy, Now: now}); err != nil {
				return err
			}
			names := make([]string, len(members))
			for i, b := range members {
				if err := q.JoinRoomMember(ctx, db.JoinRoomMemberParams{RoomID: id, BotID: b.ID, Now: now}); err != nil {
					return err
				}
				names[i] = BotName(b)
			}
			line, err = s.appendTx(ctx, q, systemLine(id, nil, fmt.Sprintf("%s创建了房间，成员：%s", creator, strings.Join(names, "、"))))
			return err
		})
		if err == nil {
			break
		}
		if attempt+1 >= shortIDAttempts || !strings.Contains(err.Error(), "UNIQUE constraint failed: rooms.short_id") {
			return Room{}, err
		}
	}
	botIDs := make([]string, len(members))
	for i, b := range members {
		botIDs[i] = b.ID
	}
	s.changed(id)
	s.message(id, line.Seq)
	s.membersChanged(ctx, id, botIDs)
	return s.Get(ctx, id)
}

// Get 返回一个房间（含已归档的）；id 可以是房间 id 或短 id。不存在 → ErrNotFound。
func (s *Service) Get(ctx context.Context, id string) (Room, error) {
	r, err := resolve(ctx, s.st.Q, id)
	if err != nil {
		return Room{}, err
	}
	return s.load(ctx, r)
}

// List 返回未归档（archived 为假）或已归档的房间，最近活跃的在前。
func (s *Service) List(ctx context.Context, archived bool) ([]Room, error) {
	rows, err := s.st.Q.ListRooms(ctx, archived)
	if err != nil {
		return nil, err
	}
	out := make([]Room, 0, len(rows))
	for _, r := range rows {
		room, err := s.load(ctx, r)
		if err != nil {
			return nil, err
		}
		out = append(out, room)
	}
	return out, nil
}

// Update 改名（name 非 nil）与改话题（topic 非 nil；*topic 为 nil 或空白即清除）。已归档的房间也能改。
// 名字变了时通知 MembersChanged（成员的提示词里有房间名）。
func (s *Service) Update(ctx context.Context, id string, name *string, topic **string) (Room, error) {
	r, err := resolve(ctx, s.st.Q, id)
	if err != nil {
		return Room{}, err
	}
	newName, newTopic := r.Name, r.Topic
	if name != nil {
		if newName, err = cleanName(*name); err != nil {
			return Room{}, err
		}
	}
	if topic != nil {
		if newTopic, err = cleanTopic(*topic); err != nil {
			return Room{}, err
		}
	}
	if newName == r.Name && ptrEq(newTopic, r.Topic) {
		return s.load(ctx, r)
	}
	if _, err := s.st.Q.UpdateRoom(ctx, db.UpdateRoomParams{ID: r.ID, Name: newName, Topic: newTopic,
		UpdatedAt: s.cfg.Now().UnixMilli()}); err != nil {
		return Room{}, err
	}
	room, err := s.Get(ctx, r.ID)
	if err != nil {
		return Room{}, err
	}
	s.changed(r.ID)
	if newName != r.Name {
		s.membersChanged(ctx, r.ID, room.ActiveMembers())
	}
	return room, nil
}

// Archive 归档房间：取消进行中的触发（不再派发），写一条系统行；已归档时原样返回、不通知。
func (s *Service) Archive(ctx context.Context, id string) (Room, error) {
	return s.setArchived(ctx, id, true)
}

// Unarchive 取消归档房间，写一条系统行；未归档时原样返回、不通知。
func (s *Service) Unarchive(ctx context.Context, id string) (Room, error) {
	return s.setArchived(ctx, id, false)
}

func (s *Service) setArchived(ctx context.Context, id string, archived bool) (Room, error) {
	r, err := resolve(ctx, s.st.Q, id)
	if err != nil {
		return Room{}, err
	}
	if (r.ArchivedAt != nil) == archived {
		return s.load(ctx, r)
	}
	now := s.cfg.Now().UnixMilli()
	var line db.RoomMessage
	var n int64
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		text := "主人取消了房间的归档"
		if archived {
			text = "主人归档了房间"
		}
		// 先写行再归档：AllocRoomSeq 会刷新 updated_at，归档时刻以 ArchiveRoom 为准
		if line, err = s.appendTx(ctx, q, systemLine(r.ID, nil, text)); err != nil {
			return err
		}
		if archived {
			n, err = q.ArchiveRoom(ctx, db.ArchiveRoomParams{ID: r.ID, Now: now})
		} else {
			n, err = q.UnarchiveRoom(ctx, db.UnarchiveRoomParams{ID: r.ID, UpdatedAt: now})
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return errRace
		}
		return nil
	})
	if errors.Is(err, errRace) { // 并发的另一次请求已经改过
		return s.Get(ctx, r.ID)
	}
	if err != nil {
		return Room{}, err
	}
	room, err := s.Get(ctx, r.ID)
	if err != nil {
		return Room{}, err
	}
	s.changed(r.ID)
	s.message(r.ID, line.Seq)
	s.membersChanged(ctx, r.ID, room.ActiveMembers())
	return room, nil
}

// errRace 让事务回滚：归档状态已被并发请求改过。
var errRace = errors.New("rooms: concurrent change")

// SetAutoReply 改在场成员的「自动回复」：关掉后，没有点名的话不再考虑叫它。已归档的房间 → ErrArchived；不是在场成员 →
// ErrMemberNotFound。没有变化时不广播。
func (s *Service) SetAutoReply(ctx context.Context, id, botID string, on bool) (Room, error) {
	r, err := resolve(ctx, s.st.Q, id)
	if err != nil {
		return Room{}, err
	}
	if r.ArchivedAt != nil {
		return Room{}, ErrArchived
	}
	room, err := s.load(ctx, r)
	if err != nil {
		return Room{}, err
	}
	i := slices.IndexFunc(room.Members, func(m db.RoomMember) bool { return m.BotID == botID && m.InactiveReason == nil })
	if i < 0 {
		return Room{}, ErrMemberNotFound
	}
	if (room.Members[i].AutoReply != 0) == on {
		return room, nil
	}
	var v int64
	if on {
		v = 1
	}
	n, err := s.st.Q.SetRoomMemberAutoReply(ctx, db.SetRoomMemberAutoReplyParams{AutoReply: v, RoomID: r.ID, BotID: botID})
	if err != nil {
		return Room{}, err
	}
	if n == 0 { // 读到之后刚被移出
		return Room{}, ErrMemberNotFound
	}
	room.Members[i].AutoReply = v
	s.changed(r.ID)
	return room, nil
}

// SetMembers 整体替换成员（2-6 个未归档的 Bot，去重）：新来的加入（之前离开过的恢复），不在列表里的标 removed；
// 每个加入或离开的活跃成员写一条系统行。已归档的房间 → ErrArchived。之后以新旧成员的并集通知 MembersChanged。
func (s *Service) SetMembers(ctx context.Context, id string, botIDs []string) (Room, error) {
	r, err := resolve(ctx, s.st.Q, id)
	if err != nil {
		return Room{}, err
	}
	if r.ArchivedAt != nil {
		return Room{}, ErrArchived
	}
	want, err := s.checkBots(ctx, botIDs)
	if err != nil {
		return Room{}, err
	}
	now := s.cfg.Now().UnixMilli()
	var lines []db.RoomMessage
	var touched []string
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		cur, err := q.ListRoomMembers(ctx, r.ID)
		if err != nil {
			return err
		}
		active := map[string]bool{}
		for _, m := range cur {
			if m.InactiveReason == nil {
				active[m.BotID] = true
				touched = append(touched, m.BotID)
			}
		}
		wantIDs := map[string]bool{}
		for _, b := range want {
			wantIDs[b.ID] = true
			if !slices.Contains(touched, b.ID) {
				touched = append(touched, b.ID)
			}
			if active[b.ID] {
				continue
			}
			if err := q.JoinRoomMember(ctx, db.JoinRoomMemberParams{RoomID: r.ID, BotID: b.ID, Now: now}); err != nil {
				return err
			}
			line, err := s.appendTx(ctx, q, systemLine(r.ID, &b.ID, BotName(b)+" 加入了房间"))
			if err != nil {
				return err
			}
			lines = append(lines, line)
		}
		for _, m := range cur {
			if wantIDs[m.BotID] || (m.InactiveReason != nil && *m.InactiveReason == InactiveRemoved) {
				continue
			}
			if _, err := q.RemoveRoomMember(ctx, db.RemoveRoomMemberParams{RoomID: r.ID, BotID: m.BotID}); err != nil {
				return err
			}
			if !active[m.BotID] { // 因 Bot 归档已离开的，房间里已有过「离开」的行
				continue
			}
			b, err := q.GetBot(ctx, m.BotID)
			if err != nil {
				return err
			}
			botID := m.BotID
			line, err := s.appendTx(ctx, q, systemLine(r.ID, &botID, BotName(b)+" 离开了房间"))
			if err != nil {
				return err
			}
			lines = append(lines, line)
		}
		return nil
	})
	if err != nil {
		return Room{}, err
	}
	room, err := s.Get(ctx, r.ID)
	if err != nil {
		return Room{}, err
	}
	if len(lines) == 0 {
		return room, nil
	}
	s.changed(r.ID)
	for _, l := range lines {
		s.message(r.ID, l.Seq)
	}
	s.membersChanged(ctx, r.ID, touched)
	return room, nil
}

// BotArchived 是 Bot 归档的级联（方案 6）：它在各房间的活跃成员身份标 bot_archived（不再被唤醒、不再派发，判官也不考虑它；
// 已在跑的房间回合照常结束），并在每个受影响的房间写一条系统行。之后对每个房间通知 Changed、Message 与 MembersChanged
// （其余活跃成员的提示词随之刷新；归档的 Bot 的主线已归档，不刷新）。没有活跃成员身份时什么也不做。
func (s *Service) BotArchived(ctx context.Context, botID string) error {
	return s.botMemberships(ctx, botID, true)
}

// BotUnarchived 是 Bot 取消归档的级联：只恢复因归档离开的成员身份（被主人移出的 removed 不回来），每个房间写一条系统行，
// 之后通知 Changed、Message 与 MembersChanged（含这个 Bot）。
func (s *Service) BotUnarchived(ctx context.Context, botID string) error {
	return s.botMemberships(ctx, botID, false)
}

func (s *Service) botMemberships(ctx context.Context, botID string, archived bool) error {
	b, err := s.st.Q.GetBot(ctx, botID)
	if err != nil {
		return fmt.Errorf("rooms: bot %s: %w", botID, err)
	}
	text := BotName(b) + " 回来了"
	if archived {
		text = BotName(b) + " 已离席（Bot 已归档）"
	}
	var lines []db.RoomMessage
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		var roomIDs []string
		var err error
		if archived {
			roomIDs, err = q.MarkBotRoomMembersArchived(ctx, botID)
		} else {
			roomIDs, err = q.RestoreBotRoomMembers(ctx, botID)
		}
		if err != nil {
			return err
		}
		slices.Sort(roomIDs)
		for _, id := range roomIDs {
			line, err := s.appendTx(ctx, q, systemLine(id, &botID, text))
			if err != nil {
				return err
			}
			lines = append(lines, line)
		}
		return nil
	})
	if err != nil {
		return err
	}
	var errs []error
	for _, l := range lines {
		s.changed(l.RoomID)
		s.message(l.RoomID, l.Seq)
		room, err := s.Get(ctx, l.RoomID)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		// 取消归档时这个 Bot 已在活跃成员里；归档时它不在其中
		s.membersChanged(ctx, l.RoomID, room.ActiveMembers())
	}
	return errors.Join(errs...)
}

// Append 写入一行：同一事务里分配 seq 并插入。owner / bot 行在已归档的房间 → ErrArchived；系统行总能写。
// ToolCallID（配 BotID）命中已有行时返回该行与 false，不再分配。成功写入后通知 Message。
func (s *Service) Append(ctx context.Context, p AppendParams) (db.RoomMessage, bool, error) {
	if err := checkAppend(p); err != nil {
		return db.RoomMessage{}, false, err
	}
	var out db.RoomMessage
	fresh := false
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		r, err := q.GetRoom(ctx, p.RoomID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if p.ToolCallID != nil && p.BotID != nil {
			prev, err := q.GetRoomMessageByToolCall(ctx, db.GetRoomMessageByToolCallParams{RoomID: r.ID, BotID: *p.BotID, ToolCallID: *p.ToolCallID})
			if err == nil {
				out = prev
				return nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		if r.ArchivedAt != nil && p.AuthorKind != AuthorSystem {
			return ErrArchived
		}
		if p.TriggerID == nil {
			p.TriggerID = r.TriggerID
		}
		if out, err = s.appendTx(ctx, q, p); err != nil {
			return err
		}
		fresh = true
		return nil
	})
	if err != nil {
		return db.RoomMessage{}, false, err
	}
	if fresh {
		s.message(out.RoomID, out.Seq)
	}
	return out, fresh, nil
}

// PostOwner 是主人发言：开新触发（旧触发的预算作废，成员的每触发状态归零）、写入深度 0 的行、主人读到这一行，
// 之后通知 Message 与 OwnerPosted。已归档 → ErrArchived；活跃成员不足 2 个时照样写入（引擎不派发）。
func (s *Service) PostOwner(ctx context.Context, roomID, text string, replyToSeq *int64) (db.RoomMessage, error) {
	if err := checkText(text); err != nil {
		return db.RoomMessage{}, err
	}
	r, err := resolve(ctx, s.st.Q, roomID)
	if err != nil {
		return db.RoomMessage{}, err
	}
	var line db.RoomMessage
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		cur, err := q.GetRoom(ctx, r.ID)
		if err != nil {
			return err
		}
		if cur.ArchivedAt != nil {
			return ErrArchived
		}
		if replyToSeq != nil {
			if _, err := q.GetRoomMessageBySeq(ctx, db.GetRoomMessageBySeqParams{RoomID: r.ID, Seq: *replyToSeq}); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return invalid("replyToSeq %d is not a row of this room", *replyToSeq)
				}
				return err
			}
		}
		trigger := ids.New("rtrg")
		if _, err := q.StartRoomTrigger(ctx, db.StartRoomTriggerParams{ID: r.ID, TriggerID: trigger}); err != nil {
			return err
		}
		if err := q.ResetRoomMembersForTrigger(ctx, r.ID); err != nil {
			return err
		}
		line, err = s.appendTx(ctx, q, AppendParams{RoomID: r.ID, AuthorKind: AuthorOwner, Kind: KindText, Text: text,
			ReplyToSeq: replyToSeq, TriggerID: &trigger})
		if err != nil {
			return err
		}
		_, err = q.AdvanceRoomOwnerRead(ctx, db.AdvanceRoomOwnerReadParams{ID: r.ID, Seq: line.Seq})
		return err
	})
	if err != nil {
		return db.RoomMessage{}, err
	}
	s.message(r.ID, line.Seq)
	if s.cfg.OwnerPosted != nil {
		s.cfg.OwnerPosted(context.WithoutCancel(ctx), r.ID, line.Seq)
	}
	return line, nil
}

// Messages 按 seq 从新到旧分页：before 为 nil 从最新开始；limit ≤ 0 取 DefaultPageSize，上限 MaxPageSize。
// 还有更早的行时返回下一页的游标（本页最旧一行的 seq）。房间不存在 → ErrNotFound。
func (s *Service) Messages(ctx context.Context, roomID string, before *int64, limit int) ([]db.RoomMessage, *int64, error) {
	r, err := resolve(ctx, s.st.Q, roomID)
	if err != nil {
		return nil, nil, err
	}
	if limit <= 0 {
		limit = DefaultPageSize
	}
	limit = min(limit, MaxPageSize)
	rows, err := s.st.Q.ListRoomMessages(ctx, db.ListRoomMessagesParams{RoomID: r.ID, BeforeSeq: before, Limit: int64(limit)})
	if err != nil {
		return nil, nil, err
	}
	var next *int64
	if len(rows) == limit && rows[len(rows)-1].Seq > 1 {
		seq := rows[len(rows)-1].Seq
		next = &seq
	}
	return rows, next, nil
}

// MarkRead 把主人读到的位置推进到 seq（只增不减，不超过已分配的行号）；推进了才通知 Changed。
// 房间不存在 → ErrNotFound；seq < 0 → ErrInvalid。
func (s *Service) MarkRead(ctx context.Context, roomID string, seq int64) error {
	if seq < 0 {
		return invalid("seq must not be negative")
	}
	r, err := resolve(ctx, s.st.Q, roomID)
	if err != nil {
		return err
	}
	n, err := s.st.Q.AdvanceRoomOwnerRead(ctx, db.AdvanceRoomOwnerReadParams{ID: r.ID, Seq: seq})
	if err != nil {
		return err
	}
	if n > 0 {
		s.changed(r.ID)
	}
	return nil
}

// NotifyChanged 推一次 rooms.changed（调度引擎在成员 working 等变化后调用）。
func (s *Service) NotifyChanged(roomID string) { s.changed(roomID) }

// ---------- 内部 ----------

// resolve 按房间 id（room_ 前缀）或短 id 取房间；不存在 → ErrNotFound。
func resolve(ctx context.Context, q *db.Queries, id string) (db.Room, error) {
	var r db.Room
	var err error
	if strings.HasPrefix(id, "room_") {
		r, err = q.GetRoom(ctx, id)
	} else {
		r, err = q.GetRoomByShortID(ctx, strings.ToLower(id))
	}
	if errors.Is(err, sql.ErrNoRows) {
		return db.Room{}, ErrNotFound
	}
	return r, err
}

// load 补上成员、未读与最新一行。
func (s *Service) load(ctx context.Context, r db.Room) (Room, error) {
	members, err := s.st.Q.ListRoomMembers(ctx, r.ID)
	if err != nil {
		return Room{}, err
	}
	unread, err := s.st.Q.CountRoomUnread(ctx, r.ID)
	if err != nil {
		return Room{}, err
	}
	out := Room{Room: r, Members: members, Unread: unread}
	last, err := s.st.Q.ListRoomMessages(ctx, db.ListRoomMessagesParams{RoomID: r.ID, Limit: 1})
	if err != nil {
		return Room{}, err
	}
	if len(last) > 0 {
		out.Last = &last[0]
	}
	return out, nil
}

// appendTx 在事务里分配 seq 并插入一行，返回写入的行。
func (s *Service) appendTx(ctx context.Context, q *db.Queries, p AppendParams) (db.RoomMessage, error) {
	now := s.cfg.Now().UnixMilli()
	seq, err := q.AllocRoomSeq(ctx, db.AllocRoomSeqParams{ID: p.RoomID, Now: now})
	if errors.Is(err, sql.ErrNoRows) {
		return db.RoomMessage{}, ErrNotFound
	}
	if err != nil {
		return db.RoomMessage{}, err
	}
	m := db.RoomMessage{
		ID: ids.New("rmsg"), RoomID: p.RoomID, Seq: seq, AuthorKind: p.AuthorKind, BotID: p.BotID, Kind: p.Kind,
		Text: p.Text, ReplyToSeq: p.ReplyToSeq, Depth: p.Depth, TriggerID: p.TriggerID, Audience: p.Audience, Card: p.Card,
		ConfirmationID: p.ConfirmationID, ToolCallID: p.ToolCallID, TurnKey: p.TurnKey, CreatedAt: now,
	}
	err = q.InsertRoomMessage(ctx, db.InsertRoomMessageParams{
		ID: m.ID, RoomID: m.RoomID, Seq: m.Seq, AuthorKind: m.AuthorKind, BotID: m.BotID, Kind: m.Kind, Text: m.Text,
		ReplyToSeq: m.ReplyToSeq, Depth: m.Depth, TriggerID: m.TriggerID, Audience: m.Audience, Card: m.Card,
		ConfirmationID: m.ConfirmationID, ToolCallID: m.ToolCallID, TurnKey: m.TurnKey, CreatedAt: m.CreatedAt,
	})
	return m, err
}

// systemLine 返回一条系统行的参数；botID 是这行说的是哪个 Bot（可为 nil）。
func systemLine(roomID string, botID *string, text string) AppendParams {
	return AppendParams{RoomID: roomID, AuthorKind: AuthorSystem, Kind: KindSystem, Text: text, BotID: botID}
}

// checkAppend 校验 Append 的作者、种类与正文的组合（表上的 CHECK 之外给出可读的原因）。
func checkAppend(p AppendParams) error {
	switch p.AuthorKind {
	case AuthorOwner:
		if p.BotID != nil || p.Kind != KindText {
			return invalid("an owner row is text without a bot")
		}
	case AuthorBot:
		if p.BotID == nil || (p.Kind != KindText && p.Kind != KindCard) {
			return invalid("a bot row needs a bot and is text or card")
		}
	case AuthorSystem:
		if p.Kind != KindSystem {
			return invalid("a system row has kind system")
		}
	default:
		return invalid("unknown author kind %q", p.AuthorKind)
	}
	if (p.Kind == KindCard) != (p.Card != nil) {
		return invalid("card rows, and only they, carry a card")
	}
	if p.Kind == KindText {
		return checkText(p.Text)
	}
	return nil
}

// checkText 校验一帖正文：不能全是空白，至多 MaxPostChars 个字符。
func checkText(text string) error {
	if strings.TrimSpace(text) == "" {
		return invalid("text is required")
	}
	if n := utf8.RuneCountInString(text); n > MaxPostChars {
		return invalid("text has %d characters; the limit is %d", n, MaxPostChars)
	}
	return nil
}

// checkBots 去重（保持顺序）并校验成员：数量 MinMembers–MaxMembers，每个 Bot 存在且未归档。
func (s *Service) checkBots(ctx context.Context, botIDs []string) ([]db.Bot, error) {
	var uniq []string
	for _, id := range botIDs {
		id = strings.TrimSpace(id)
		if id != "" && !slices.Contains(uniq, id) {
			uniq = append(uniq, id)
		}
	}
	switch {
	case len(uniq) < MinMembers:
		return nil, ErrTooFewMembers
	case len(uniq) > MaxMembers:
		return nil, ErrTooManyMembers
	}
	out := make([]db.Bot, 0, len(uniq))
	for _, id := range uniq {
		b, err := s.st.Q.GetBot(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, invalid("bot %s does not exist", id)
		}
		if err != nil {
			return nil, err
		}
		if b.ArchivedAt != nil {
			return nil, fmt.Errorf("%w: %s", ErrBotArchived, BotName(b))
		}
		out = append(out, b)
	}
	return out, nil
}

// cleanName 去首尾空白并校验房间名：1–MaxNameChars 个字符，不含控制字符。
func cleanName(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", invalid("name is required")
	}
	if n := utf8.RuneCountInString(s); n > MaxNameChars {
		return "", invalid("name has %d characters; the limit is %d", n, MaxNameChars)
	}
	if strings.IndexFunc(s, unicode.IsControl) >= 0 {
		return "", invalid("name must not contain control characters")
	}
	return s, nil
}

// cleanTopic 去首尾空白并校验话题：空即 nil；至多 MaxTopicChars 个字符，除换行外不含控制字符。
func cleanTopic(p *string) (*string, error) {
	if p == nil {
		return nil, nil
	}
	s := strings.TrimSpace(*p)
	if s == "" {
		return nil, nil
	}
	if n := utf8.RuneCountInString(s); n > MaxTopicChars {
		return nil, invalid("topic has %d characters; the limit is %d", n, MaxTopicChars)
	}
	if strings.IndexFunc(s, func(r rune) bool { return r != '\n' && unicode.IsControl(r) }) >= 0 {
		return nil, invalid("topic must not contain control characters")
	}
	return &s, nil
}

func ptrEq(a, b *string) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

func (s *Service) changed(roomID string) {
	if s.cfg.Changed != nil {
		s.cfg.Changed(roomID)
	}
}

func (s *Service) message(roomID string, seq int64) {
	if s.cfg.Message != nil {
		s.cfg.Message(roomID, seq)
	}
}

func (s *Service) membersChanged(ctx context.Context, roomID string, botIDs []string) {
	if s.cfg.MembersChanged != nil && len(botIDs) > 0 {
		s.cfg.MembersChanged(context.WithoutCancel(ctx), roomID, botIDs)
	}
}
