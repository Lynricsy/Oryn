// Package workitems 是事项（M49 C3）：Bot 声明的承诺与交付物。全库编号（计数表发放、永不复用）、done_means、链接与
// 事件流；只存 Bot 声明的 5 种状态，「在等你」、没动静、线程与 PR 的状态都由 coord 在读取时现算。写入规则在这里强制：
// 版本 CAS、waiting 必须带单行说明、取消与强制关闭必须带理由、只有所属 Bot 与主人能写、关闭守卫检查后又有新链接加入时
// 报 item_changed。关闭守卫本身（要读线程、PR、定时）在 coord/workitem_view.go。
// 包只依赖 store 与 ids，不引用 threads / coord，保持为叶子包（仿 internal/todos）。
package workitems

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/glyph"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 字段上限（rune）。
const (
	MaxTitle       = 200
	MaxDescription = 20000
	MaxDoneMeans   = 2000
	MaxComment     = 8000
	MaxWaitNote    = 200
	MaxReason      = 2000
	MaxLinkRef     = 1000
	// MaxLinks 是一个事项的链接上限。
	MaxLinks = 200
)

// 错误码。
const (
	CodeNotFound  = "not_found"
	CodeInvalid   = "invalid_request"
	CodeForbidden = "forbidden"
	// CodeChanged：expectedVersion 不符、并发写入抢先，或关闭守卫检查之后又有新链接加入。
	CodeChanged = "item_changed"
	// CodeOpenWork：关闭时还有未完成的工作（coord 的关闭守卫报）。
	CodeOpenWork = "item_has_open_work"
)

// 状态（work_items.status）。
const (
	StatusPlanned  = "planned"
	StatusWorking  = "working"
	StatusWaiting  = "waiting"
	StatusDone     = "done"
	StatusCanceled = "canceled"
)

// 写入方（work_item_events.actor_kind）。
const (
	ActorBot   = "bot"
	ActorOwner = "owner"
	ActorOryn  = "oryn"
)

// 事件种类（work_item_events.kind）。
const (
	EventMade      = "made"
	EventEdited    = "edited"
	EventStatus    = "status"
	EventCommented = "commented"
	EventLinked    = "linked"
	EventUnlinked  = "unlinked"
)

// 链接种类（work_item_links.kind）。
const (
	LinkThread   = "thread"
	LinkPR       = "pr"
	LinkURL      = "url"
	LinkFile     = "file"
	LinkTodo     = "todo"
	LinkSchedule = "schedule"
	LinkCard     = "card"
)

// 邮件状态（work_item_events.mail）：主人的写入记 owed，投进 Bot 主线后改 sent。
const (
	MailOwed = "owed"
	MailSent = "sent"
)

// Closed 报告状态是否已关闭（done / canceled）。
func Closed(status string) bool { return status == StatusDone || status == StatusCanceled }

func validStatus(s string) bool {
	switch s {
	case StatusPlanned, StatusWorking, StatusWaiting, StatusDone, StatusCanceled:
		return true
	}
	return false
}

// Error 是事项的业务错误。
type Error struct{ Code, Message string }

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func errf(code, format string, a ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, a...)}
}

// Actor 是一次写入的发起方。
type Actor struct {
	// Kind 是 ActorBot / ActorOwner / ActorOryn。
	Kind string
	// BotID 是写入的 Bot（Kind = bot）；只能写自己的事项。
	BotID string
	// ThreadID 是发起写入的对话（可空）。
	ThreadID string
}

// Link 是一条链接（种类 + 引用）。
type Link struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
}

// Config 是服务的可选配置。
type Config struct {
	// Now 缺省 time.Now。
	Now func() time.Time
	// Changed 在某个 Bot 的事项变了之后调用（提交之后）；nil = 不通知。
	Changed func(botID string)
}

// Service 是事项服务。
type Service struct {
	cfg Config
	st  *store.Store
}

// New 创建服务。
func New(cfg Config, st *store.Store) *Service {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Service{cfg: cfg, st: st}
}

// Notify 广播该 Bot 的事项变了（在调用方自己的事务里写入时，提交后用）。
func (s *Service) Notify(botID string) {
	if s.cfg.Changed != nil && botID != "" {
		s.cfg.Changed(botID)
	}
}

func (s *Service) now() int64 { return s.cfg.Now().UnixMilli() }

// ---- 读 ----

// Get 按 id（wit_…）或编号（可带 #）读一个事项。
func (s *Service) Get(ctx context.Context, ref string) (db.WorkItem, error) {
	return get(ctx, s.st.Q, ref)
}

func get(ctx context.Context, q *db.Queries, ref string) (db.WorkItem, error) {
	ref = strings.TrimSpace(ref)
	var (
		it  db.WorkItem
		err error
	)
	switch {
	case strings.HasPrefix(ref, "wit_"):
		it, err = q.GetWorkItem(ctx, ref)
	default:
		n, perr := strconv.ParseInt(strings.TrimPrefix(ref, "#"), 10, 64)
		if perr != nil || n <= 0 {
			return db.WorkItem{}, errf(CodeNotFound, "item %q not found: pass its number or wit_ id", ref)
		}
		it, err = q.GetWorkItemByNumber(ctx, n)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return db.WorkItem{}, errf(CodeNotFound, "item %s not found", ref)
	}
	return it, err
}

// 状态类（List 的 Class）。
const (
	ClassOpen   = "open"
	ClassClosed = "closed"
	ClassAll    = "all"
)

// ListInput 是列表的条件。
type ListInput struct {
	// BotID 空 = 全部 Bot。
	BotID string
	// Class 是 ClassOpen（缺省）/ ClassClosed / ClassAll。
	Class string
	// Limit 1–100，缺省 50。
	Limit int
	// Before 只要编号小于它的（翻页）；0 = 从最新的开始。
	Before int64
}

// List 按编号从新到旧列出事项；还有更多时 next 为下一页的 Before。
func (s *Service) List(ctx context.Context, in ListInput) (items []db.WorkItem, next int64, err error) {
	class := in.Class
	switch class {
	case "":
		class = ClassOpen
	case ClassOpen, ClassClosed, ClassAll:
	default:
		return nil, 0, errf(CodeInvalid, "status must be open, closed or all")
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 100)
	rows, err := s.st.Q.ListWorkItems(ctx, db.ListWorkItemsParams{BotID: in.BotID, StatusClass: class, Before: in.Before, Lim: int64(limit + 1)})
	if err != nil {
		return nil, 0, err
	}
	if len(rows) > limit {
		rows = rows[:limit]
		next = rows[limit-1].Number
	}
	return rows, next, nil
}

// Links 返回事项的链接（按加入顺序）。
func (s *Service) Links(ctx context.Context, itemID string) ([]db.WorkItemLink, error) {
	return s.st.Q.ListWorkItemLinks(ctx, itemID)
}

// Events 返回事项 id 大于 after 的事件（从旧到新，至多 limit 条，缺省 100、上限 200）。
func (s *Service) Events(ctx context.Context, itemID string, after int64, limit int) ([]db.WorkItemEvent, error) {
	if limit <= 0 {
		limit = 100
	}
	return s.st.Q.ListWorkItemEvents(ctx, db.ListWorkItemEventsParams{ItemID: itemID, After: after, Lim: int64(min(limit, 200))})
}

// Recent 返回事项最近的 limit 条事件（从旧到新）。
func (s *Service) Recent(ctx context.Context, itemID string, limit int) ([]db.WorkItemEvent, error) {
	rows, err := s.st.Q.ListRecentWorkItemEvents(ctx, db.ListRecentWorkItemEventsParams{ItemID: itemID, Lim: int64(limit)})
	if err != nil {
		return nil, err
	}
	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	return rows, nil
}

// ByLink 返回链接到 (kind, ref) 的事项（按编号）。
func (s *Service) ByLink(ctx context.Context, kind, ref string) ([]db.WorkItem, error) {
	return s.st.Q.ListWorkItemsByLink(ctx, db.ListWorkItemsByLinkParams{Kind: kind, Ref: ref})
}

// LastStatus 返回事项最近一次状态变化；从没变过时 ok 为假。
func (s *Service) LastStatus(ctx context.Context, itemID string) (ev db.WorkItemEvent, ok bool, err error) {
	ev, err = s.st.Q.LastWorkItemStatusEvent(ctx, itemID)
	if errors.Is(err, sql.ErrNoRows) {
		return ev, false, nil
	}
	return ev, err == nil, err
}

// ---- 写 ----

// AddInput 是新建事项的输入。
type AddInput struct {
	BotID       string
	Title       string
	Description string
	DoneMeans   string
	// Status 是 planned 或 working（缺省 working）。
	Status string
	// Icon 是单个 Nerd Font 字形（必填）。
	Icon  string
	Links []Link
	Actor Actor
}

// Add 新建一个事项：取号、写 made 事件与初始链接。
func (s *Service) Add(ctx context.Context, in AddInput) (db.WorkItem, error) {
	title, err := cleanTitle(in.Title)
	if err != nil {
		return db.WorkItem{}, err
	}
	desc, err := cleanText("description", in.Description, MaxDescription)
	if err != nil {
		return db.WorkItem{}, err
	}
	done, err := cleanText("doneMeans", in.DoneMeans, MaxDoneMeans)
	if err != nil {
		return db.WorkItem{}, err
	}
	status := in.Status
	switch status {
	case "":
		status = StatusWorking
	case StatusPlanned, StatusWorking:
	default:
		return db.WorkItem{}, errf(CodeInvalid, "a new item starts as planned or working")
	}
	icon := strings.TrimSpace(in.Icon)
	if !glyph.Single(icon, glyph.MaxIconBytes) || !glyph.IsNerd(icon) {
		return db.WorkItem{}, errf(CodeInvalid, "icon must be a single Nerd Font glyph")
	}
	links, err := cleanLinks(in.Links)
	if err != nil {
		return db.WorkItem{}, err
	}
	if len(links) > MaxLinks {
		return db.WorkItem{}, errf(CodeInvalid, "an item can have at most %d links", MaxLinks)
	}
	if err := checkActor(in.Actor); err != nil {
		return db.WorkItem{}, err
	}
	if in.Actor.Kind == ActorBot && in.Actor.BotID != in.BotID {
		return db.WorkItem{}, errf(CodeForbidden, "a bot can only add its own items")
	}
	createdBy := ActorBot
	if in.Actor.Kind == ActorOwner {
		createdBy = ActorOwner
	}
	now := s.now()
	id := ids.New("wit")
	var it db.WorkItem
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		b, err := q.GetBot(ctx, in.BotID)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && b.ArchivedAt != nil) {
			return errf(CodeNotFound, "bot %s not found or archived", in.BotID)
		}
		if err != nil {
			return err
		}
		for _, l := range links {
			if err := checkLinkTarget(ctx, q, l); err != nil {
				return err
			}
		}
		n, err := q.NextWorkItemNumber(ctx)
		if err != nil {
			return err
		}
		if err := q.InsertWorkItem(ctx, db.InsertWorkItemParams{
			ID: id, Number: n, BotID: in.BotID, Title: title, Description: desc, DoneMeans: done, Status: status,
			CreatedBy: createdBy, OriginThreadID: optString(in.Actor.ThreadID), CreatedAt: now, UpdatedAt: now, LastActivityAt: now,
			Icon: icon,
		}); err != nil {
			return err
		}
		w := writer{q: q, itemID: id, actor: in.Actor, now: now}
		data := map[string]any{"title": title, "status": status}
		if len(links) > 0 {
			data["links"] = links
		}
		made, err := w.event(ctx, EventMade, data)
		if err != nil {
			return err
		}
		for _, l := range links {
			if _, err := q.InsertWorkItemLink(ctx, db.InsertWorkItemLinkParams{ItemID: id, Kind: l.Kind, Ref: l.Ref, AddedEvent: made}); err != nil {
				return err
			}
		}
		if err := w.finish(ctx); err != nil {
			return err
		}
		others := int64(0)
		if in.Actor.Kind != ActorOwner {
			others = made
		}
		if err := q.SetWorkItemEventIDs(ctx, db.SetWorkItemEventIDsParams{LastEventID: made, OthersLastEventID: others, ID: id}); err != nil {
			return err
		}
		it, err = q.GetWorkItem(ctx, id)
		return err
	})
	if err != nil {
		return db.WorkItem{}, err
	}
	s.Notify(in.BotID)
	return it, nil
}

// UpdateInput 是一次写入：字段、状态、评论与链接合并成一次写入（同一个 action、版本只加一）。
type UpdateInput struct {
	// ID 是事项 id（wit_…）。
	ID string
	// ExpectedVersion 非 nil 且与当前版本不符 → item_changed。
	ExpectedVersion *int64
	Title           *string
	Description     *string
	DoneMeans       *string
	// Status 空 = 不改。
	Status string
	// Note 是 waiting 的说明：单行、200 字以内；状态为 waiting 时必填，已在 waiting 时可单独改。
	Note string
	// Reason 是关闭说明：canceled 与 Force 必填。
	Reason string
	// Force 有未完成的工作也关闭（守卫在 coord；这里只校验必须带 Reason、只用于关闭）。
	Force       bool
	Comment     string
	AddLinks    []Link
	RemoveLinks []Link
	Actor       Actor
	// CheckedLinks 非 nil 时是关闭守卫检查时看到的链接：写入事务里事项又多出别的链接（检查后才加入，守卫没看过）→
	// item_changed（照 Orca 的 checkedLinks）。
	CheckedLinks []Link
}

// Update 在一个事务里做一次写入（updateTx），提交后通知。
func (s *Service) Update(ctx context.Context, in UpdateInput) (db.WorkItem, []db.WorkItemEvent, error) {
	var (
		it  db.WorkItem
		evs []db.WorkItemEvent
	)
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		var err error
		it, evs, err = s.UpdateTx(ctx, q, in)
		return err
	})
	if err != nil {
		return db.WorkItem{}, nil, err
	}
	if len(evs) > 0 {
		s.Notify(it.BotID)
	}
	return it, evs, nil
}

// Comment 在事项上写一条评论。
func (s *Service) Comment(ctx context.Context, id, text string, actor Actor) (db.WorkItem, []db.WorkItemEvent, error) {
	if strings.TrimSpace(text) == "" {
		return db.WorkItem{}, nil, errf(CodeInvalid, "text is required")
	}
	return s.Update(ctx, UpdateInput{ID: id, Comment: text, Actor: actor})
}

// UpdateTx 在调用方的事务里做一次写入（建线程时把线程挂上事项用：threads.CreateParams.InitTx）。调用方提交后自己 Notify。
// 依次：读当前行 → 权限 → 版本 → 字段、状态与链接规则 → 关闭守卫的链接复核 → 写事件 → CAS 写回。没有任何变化时
// 不写（返回空事件），只有一条也没给时报 invalid_request。
func (s *Service) UpdateTx(ctx context.Context, q *db.Queries, in UpdateInput) (db.WorkItem, []db.WorkItemEvent, error) {
	if err := checkActor(in.Actor); err != nil {
		return db.WorkItem{}, nil, err
	}
	cur, err := q.GetWorkItem(ctx, in.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return db.WorkItem{}, nil, errf(CodeNotFound, "item %s not found", in.ID)
	}
	if err != nil {
		return db.WorkItem{}, nil, err
	}
	if in.Actor.Kind == ActorBot && in.Actor.BotID != cur.BotID {
		return db.WorkItem{}, nil, errf(CodeForbidden, "item #%d belongs to another bot", cur.Number)
	}
	if in.ExpectedVersion != nil && *in.ExpectedVersion != cur.Version {
		return db.WorkItem{}, nil, errf(CodeChanged, "item #%d changed (now version %d); read it again before writing", cur.Number, cur.Version)
	}
	if in.Title == nil && in.Description == nil && in.DoneMeans == nil && in.Status == "" && in.Note == "" && in.Reason == "" &&
		!in.Force && strings.TrimSpace(in.Comment) == "" && len(in.AddLinks) == 0 && len(in.RemoveLinks) == 0 {
		return db.WorkItem{}, nil, errf(CodeInvalid, "nothing to change")
	}

	next := cur
	var fields []string
	if in.Title != nil {
		t, err := cleanTitle(*in.Title)
		if err != nil {
			return db.WorkItem{}, nil, err
		}
		if t != cur.Title {
			next.Title, fields = t, append(fields, "title")
		}
	}
	if in.Description != nil {
		d, err := cleanText("description", *in.Description, MaxDescription)
		if err != nil {
			return db.WorkItem{}, nil, err
		}
		if d != cur.Description {
			next.Description, fields = d, append(fields, "description")
		}
	}
	if in.DoneMeans != nil {
		d, err := cleanText("doneMeans", *in.DoneMeans, MaxDoneMeans)
		if err != nil {
			return db.WorkItem{}, nil, err
		}
		if d != cur.DoneMeans {
			next.DoneMeans, fields = d, append(fields, "doneMeans")
		}
	}
	comment := strings.TrimSpace(in.Comment)
	if utf8.RuneCountInString(comment) > MaxComment {
		return db.WorkItem{}, nil, errf(CodeInvalid, "comment must be at most %d characters", MaxComment)
	}
	status, statusData, err := nextStatus(cur, in)
	if err != nil {
		return db.WorkItem{}, nil, err
	}
	now := s.now()
	if statusData != nil {
		next.Status = status
		switch {
		case status == StatusWaiting:
			note := statusData["note"].(string)
			next.WaitNote = &note
		default:
			next.WaitNote = nil
		}
		switch {
		case Closed(status) && !Closed(cur.Status):
			next.ClosedAt = &now
			next.CloseNote = optString(strings.TrimSpace(in.Reason))
		case Closed(status):
			next.CloseNote = optString(strings.TrimSpace(in.Reason))
		default:
			next.ClosedAt, next.CloseNote = nil, nil
		}
	}

	add, err := cleanLinks(in.AddLinks)
	if err != nil {
		return db.WorkItem{}, nil, err
	}
	remove, err := cleanLinkRefs(in.RemoveLinks)
	if err != nil {
		return db.WorkItem{}, nil, err
	}
	links, err := q.ListWorkItemLinks(ctx, cur.ID)
	if err != nil {
		return db.WorkItem{}, nil, err
	}
	if in.CheckedLinks != nil {
		checked := map[Link]bool{}
		for _, l := range in.CheckedLinks {
			checked[l] = true
		}
		for _, l := range links {
			if !checked[Link{Kind: l.Kind, Ref: l.Ref}] {
				return db.WorkItem{}, nil, errf(CodeChanged, "item #%d got a new link (%s %s) while it was being checked; check it again", cur.Number, l.Kind, l.Ref)
			}
		}
	}

	w := writer{q: q, itemID: cur.ID, actor: in.Actor, now: now}
	if len(fields) > 0 {
		data := map[string]any{"fields": fields}
		if next.Title != cur.Title {
			data["title"] = next.Title
		}
		if _, err := w.event(ctx, EventEdited, data); err != nil {
			return db.WorkItem{}, nil, err
		}
	}
	if statusData != nil {
		if _, err := w.event(ctx, EventStatus, statusData); err != nil {
			return db.WorkItem{}, nil, err
		}
	}
	for _, l := range remove {
		n, err := q.DeleteWorkItemLink(ctx, db.DeleteWorkItemLinkParams{ItemID: cur.ID, Kind: l.Kind, Ref: l.Ref})
		if err != nil {
			return db.WorkItem{}, nil, err
		}
		if n > 0 {
			if _, err := w.event(ctx, EventUnlinked, map[string]any{"kind": l.Kind, "ref": l.Ref}); err != nil {
				return db.WorkItem{}, nil, err
			}
		}
	}
	have := map[Link]bool{}
	for _, l := range links {
		have[Link{Kind: l.Kind, Ref: l.Ref}] = true
	}
	for _, l := range remove {
		delete(have, l)
	}
	for _, l := range add {
		if have[l] {
			continue // 已经链接过
		}
		if err := checkLinkTarget(ctx, q, l); err != nil {
			return db.WorkItem{}, nil, err
		}
		id, err := w.event(ctx, EventLinked, map[string]any{"kind": l.Kind, "ref": l.Ref})
		if err != nil {
			return db.WorkItem{}, nil, err
		}
		if _, err := q.InsertWorkItemLink(ctx, db.InsertWorkItemLinkParams{ItemID: cur.ID, Kind: l.Kind, Ref: l.Ref, AddedEvent: id}); err != nil {
			return db.WorkItem{}, nil, err
		}
	}
	if len(add) > 0 {
		n, err := q.CountWorkItemLinks(ctx, cur.ID)
		if err != nil {
			return db.WorkItem{}, nil, err
		}
		if n > MaxLinks {
			return db.WorkItem{}, nil, errf(CodeInvalid, "an item can have at most %d links", MaxLinks)
		}
	}
	if comment != "" {
		if _, err := w.event(ctx, EventCommented, map[string]any{"text": comment}); err != nil {
			return db.WorkItem{}, nil, err
		}
	}
	if len(w.ids) == 0 {
		return cur, nil, nil
	}
	if err := w.finish(ctx); err != nil {
		return db.WorkItem{}, nil, err
	}
	last := w.ids[len(w.ids)-1]
	others := cur.OthersLastEventID
	if in.Actor.Kind != ActorOwner {
		others = last
	}
	n, err := q.UpdateWorkItemCAS(ctx, db.UpdateWorkItemCASParams{
		Title: next.Title, Description: next.Description, DoneMeans: next.DoneMeans, Status: next.Status,
		WaitNote: next.WaitNote, CloseNote: next.CloseNote, LastEventID: last, OthersLastEventID: others, UpdatedAt: now,
		LastActivityAt: now, ClosedAt: next.ClosedAt, ID: cur.ID, Version: cur.Version,
	})
	if err != nil {
		return db.WorkItem{}, nil, err
	}
	if n == 0 {
		return db.WorkItem{}, nil, errf(CodeChanged, "item #%d changed while writing; read it again", cur.Number)
	}
	it, err := q.GetWorkItem(ctx, cur.ID)
	if err != nil {
		return db.WorkItem{}, nil, err
	}
	evs, err := q.ListWorkItemEvents(ctx, db.ListWorkItemEventsParams{ItemID: cur.ID, After: w.ids[0] - 1, Lim: int64(len(w.ids))})
	return it, evs, err
}

// nextStatus 校验状态变化：返回新状态与状态事件的数据（nil = 状态不变、没有状态事件）。
func nextStatus(cur db.WorkItem, in UpdateInput) (string, map[string]any, error) {
	note := strings.TrimSpace(in.Note)
	reason := strings.TrimSpace(in.Reason)
	to := in.Status
	if to == "" {
		switch {
		case note != "" && cur.Status == StatusWaiting:
			// 已在 waiting：只改等待说明
			to = StatusWaiting
		case note != "":
			return "", nil, errf(CodeInvalid, "note is only for status waiting")
		case reason != "" || in.Force:
			return "", nil, errf(CodeInvalid, "reason and force only go with a status change")
		default:
			return cur.Status, nil, nil
		}
	}
	if !validStatus(to) {
		return "", nil, errf(CodeInvalid, "status must be planned, working, waiting, done or canceled")
	}
	if utf8.RuneCountInString(reason) > MaxReason {
		return "", nil, errf(CodeInvalid, "reason must be at most %d characters", MaxReason)
	}
	if note != "" && to != StatusWaiting {
		return "", nil, errf(CodeInvalid, "note is only for status waiting")
	}
	if in.Force && !Closed(to) {
		return "", nil, errf(CodeInvalid, "force only applies when closing (done or canceled)")
	}
	if in.Force && reason == "" {
		return "", nil, errf(CodeInvalid, "force needs a reason: say why the open work does not matter")
	}
	switch to {
	case StatusWaiting:
		if note == "" {
			return "", nil, errf(CodeInvalid, "waiting needs a note saying what you are waiting for (one line)")
		}
		if strings.ContainsAny(note, "\r\n") {
			return "", nil, errf(CodeInvalid, "the waiting note must be a single line")
		}
		if utf8.RuneCountInString(note) > MaxWaitNote {
			return "", nil, errf(CodeInvalid, "the waiting note must be at most %d characters", MaxWaitNote)
		}
	case StatusCanceled:
		if reason == "" {
			return "", nil, errf(CodeInvalid, "canceling needs a reason")
		}
	}
	if to == cur.Status && (to != StatusWaiting || cur.WaitNote != nil && *cur.WaitNote == note) && reason == "" {
		return cur.Status, nil, nil
	}
	data := map[string]any{"from": cur.Status, "to": to}
	if note != "" {
		data["note"] = note
	}
	if reason != "" {
		data["reason"] = reason
	}
	if in.Force {
		data["force"] = true
	}
	return to, data, nil
}

// writer 写一次写入的事件：主人的写入记 mail = owed；结束时把这些事件的 action 定为首事件 id。
type writer struct {
	q      *db.Queries
	itemID string
	actor  Actor
	now    int64
	ids    []int64
}

func (w *writer) event(ctx context.Context, kind string, data map[string]any) (int64, error) {
	b, err := json.Marshal(data)
	if err != nil {
		return 0, err
	}
	p := db.InsertWorkItemEventParams{ItemID: w.itemID, Kind: kind, ActorKind: w.actor.Kind, ActorThreadID: optString(w.actor.ThreadID),
		Data: string(b), CreatedAt: w.now}
	if w.actor.Kind == ActorBot {
		p.ActorBotID = optString(w.actor.BotID)
	}
	if w.actor.Kind == ActorOwner {
		mail := MailOwed
		p.Mail = &mail
	}
	id, err := w.q.InsertWorkItemEvent(ctx, p)
	if err != nil {
		return 0, err
	}
	w.ids = append(w.ids, id)
	return id, nil
}

func (w *writer) finish(ctx context.Context) error {
	if len(w.ids) == 0 {
		return nil
	}
	return w.q.SetWorkItemEventAction(ctx, db.SetWorkItemEventActionParams{Action: w.ids[0], ItemID: w.itemID})
}

// ---- 校验 ----

func checkActor(a Actor) error {
	switch a.Kind {
	case ActorOwner, ActorOryn:
		return nil
	case ActorBot:
		if a.BotID == "" {
			return errf(CodeForbidden, "bot writes need the bot")
		}
		return nil
	}
	return errf(CodeForbidden, "unknown writer")
}

func cleanTitle(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", errf(CodeInvalid, "title is required")
	}
	if strings.ContainsAny(s, "\r\n") {
		return "", errf(CodeInvalid, "title must be a single line")
	}
	if utf8.RuneCountInString(s) > MaxTitle {
		return "", errf(CodeInvalid, "title must be at most %d characters", MaxTitle)
	}
	return s, nil
}

func cleanText(field, s string, limit int) (string, error) {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > limit {
		return "", errf(CodeInvalid, "%s must be at most %d characters", field, limit)
	}
	return s, nil
}

var (
	prRef       = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+#[1-9][0-9]{0,9}$`)
	urlRef      = regexp.MustCompile(`^https?://\S+$`)
	todoRef     = regexp.MustCompile(`^ptd_[0-9A-Za-z]{1,40}$`)
	scheduleRef = regexp.MustCompile(`^sch_[0-9A-Za-z]{1,40}$`)
	cardRef     = regexp.MustCompile(`^cfm_[0-9A-Za-z]{1,40}$`)
)

// ParsePR 拆开 pr 链接的引用 owner/repo#n。
func ParsePR(ref string) (repo string, number int64, ok bool) {
	if !prRef.MatchString(ref) {
		return "", 0, false
	}
	i := strings.LastIndexByte(ref, '#')
	n, err := strconv.ParseInt(ref[i+1:], 10, 64)
	return ref[:i], n, err == nil
}

// cleanLink 校验一条链接的格式（去掉首尾空白）。
func cleanLink(l Link) (Link, error) {
	l.Ref = strings.TrimSpace(l.Ref)
	if l.Ref == "" {
		return l, errf(CodeInvalid, "link ref is required")
	}
	if utf8.RuneCountInString(l.Ref) > MaxLinkRef || strings.ContainsAny(l.Ref, "\r\n") {
		return l, errf(CodeInvalid, "link ref must be one line of at most %d characters", MaxLinkRef)
	}
	ok := true
	switch l.Kind {
	case LinkThread:
		ok = !strings.ContainsAny(l.Ref, " \t") && len(l.Ref) <= 100
	case LinkPR:
		ok = prRef.MatchString(l.Ref)
	case LinkURL:
		ok = urlRef.MatchString(l.Ref)
	case LinkFile:
	case LinkTodo:
		ok = todoRef.MatchString(l.Ref)
	case LinkSchedule:
		ok = scheduleRef.MatchString(l.Ref)
	case LinkCard:
		ok = cardRef.MatchString(l.Ref)
	default:
		return l, errf(CodeInvalid, "link kind must be thread, pr, url, file, todo, schedule or card")
	}
	if !ok {
		return l, errf(CodeInvalid, "%q is not a valid %s link (pr: owner/repo#123, url: http(s)://…, todo: ptd_…, schedule: sch_…, card: cfm_…)", l.Ref, l.Kind)
	}
	return l, nil
}

// cleanLinks 校验并去重。
func cleanLinks(in []Link) ([]Link, error) {
	out := make([]Link, 0, len(in))
	seen := map[Link]bool{}
	for _, l := range in {
		c, err := cleanLink(l)
		if err != nil {
			return nil, err
		}
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	return out, nil
}

// cleanLinkRefs 只校验种类、去掉空白（移除时不必再查格式：库里没有的不会删到）。
func cleanLinkRefs(in []Link) ([]Link, error) {
	out := make([]Link, 0, len(in))
	for _, l := range in {
		l.Ref = strings.TrimSpace(l.Ref)
		switch l.Kind {
		case LinkThread, LinkPR, LinkURL, LinkFile, LinkTodo, LinkSchedule, LinkCard:
		default:
			return nil, errf(CodeInvalid, "link kind must be thread, pr, url, file, todo, schedule or card")
		}
		out = append(out, l)
	}
	return out, nil
}

// checkLinkTarget 核对线程链接指向的线程存在（其余种类的对象在读取时现查，没找到显示为 missing）。
func checkLinkTarget(ctx context.Context, q *db.Queries, l Link) error {
	if l.Kind != LinkThread {
		return nil
	}
	if _, err := q.GetThread(ctx, l.Ref); errors.Is(err, sql.ErrNoRows) {
		return errf(CodeInvalid, "thread %s not found", l.Ref)
	} else if err != nil {
		return err
	}
	return nil
}

func optString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
