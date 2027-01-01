package threads

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/uiprompt"
	"golang.org/x/net/html"
)

type HeldQuestions interface {
	PrepareHeldQuestion(context.Context, string, string, []int, string) ([]byte, bool, error)
	DeliverHeldQuestion(context.Context, string, string, string, []byte) (apigen.HeldAnswerReason, error)
}
type HeldNotifications interface {
	PrepareHeldNotification(context.Context, string, *int, *string) (string, json.RawMessage, error)
}

type heldKey struct{ thread, request string }
type heldReceipt struct {
	id         string
	done       chan struct{}
	registered chan struct{} // 提交后的 held 广播须先于定时器的 sending 广播。
}

func (r *heldReceipt) wait(ctx context.Context) error {
	select {
	case <-r.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// open 只保存等待信号，仲裁和重启恢复以库为准。mu 不跨数据库操作、送达或等待。
type heldQueue struct {
	s             *Service
	box           *secrets.Box
	questions     HeldQuestions
	notifications HeldNotifications
	changed       func(apigen.HeldAnswer)
	mu            sync.Mutex
	open          map[heldKey]*heldReceipt
	commands      map[string]*ownerCommands
	wake          chan struct{}
}

func (s *Service) StartHeldAnswers(box *secrets.Box, questions HeldQuestions, notifications HeldNotifications, changed func(apigen.HeldAnswer)) error {
	h := &heldQueue{s: s, box: box, questions: questions, notifications: notifications, changed: changed, open: map[heldKey]*heldReceipt{}, wake: make(chan struct{}, 1)}
	h.commands = make(map[string]*ownerCommands)
	rows, err := s.st.Reader().ActiveHeldAnswers(s.ctx)
	if err != nil {
		return err
	}
	for _, r := range rows {
		h.open[heldKey{r.ThreadID, r.RequestID}] = &heldReceipt{id: r.ID, done: make(chan struct{})}
	}
	s.heldAnswers.Store(h)
	for _, r := range rows {
		if r.State == "sending" {
			h.send(r.ID, true)
		}
	}
	s.go_(h.run)
	return nil
}
func (h *heldQueue) signal() {
	select {
	case h.wake <- struct{}{}:
	default:
	}
}
func (h *heldQueue) pending(thread, id string) *heldReceipt {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.open[heldKey{thread, id}]
}
func (s *Service) AwaitHeld(ctx context.Context, thread, id string) error {
	if h := s.heldAnswers.Load(); h != nil {
		if r := h.pending(thread, id); r != nil {
			return r.wait(ctx)
		}
	}
	return nil
}
func (h *heldQueue) receipts(thread string) []*heldReceipt {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []*heldReceipt
	for k, r := range h.open {
		if k.thread == thread {
			out = append(out, r)
		}
	}
	return out
}

type ownerCommands struct {
	pending   []func()
	interrupt chan struct{} // 一次停止只打断排在它前面的消息等待，不打断命令受理。
}

// DispatchOwnerCommand 只有确实需要等的线程才排队。回答送达后，前一条命令仍可能尚未交给 agent；
// 因而队列为空且最后一条已受理才能恢复同步路径。多台设备共享同一条队列。
func (s *Service) DispatchOwnerCommand(ctx context.Context, thread string, frame json.RawMessage, run func(context.Context)) {
	h := s.heldAnswers.Load()
	if h == nil {
		run(ctx)
		return
	}
	typ, _, ok := frameHeader(frame)
	if !ok || !messageCommands[typ] && !abortCommands[typ] {
		run(ctx)
		return
	}
	h.mu.Lock()
	q := h.commands[thread]
	if q == nil {
		for k := range h.open {
			if k.thread == thread {
				q = &ownerCommands{}
				h.commands[thread] = q
				break
			}
		}
	}
	if q == nil {
		h.mu.Unlock()
		// 已确认无等待项；不能让稍后新来的暂存卡住连接读循环。
		run(context.WithValue(ctx, heldBeforeCommand{}, (<-chan struct{})(nil)))
		return
	}
	if abortCommands[typ] {
		if q.interrupt != nil {
			close(q.interrupt)
			q.interrupt = nil
		}
	} else if q.interrupt == nil {
		q.interrupt = make(chan struct{})
	}
	// 已经读入的命令由服务负责，关页只丢弃应答；连接身份仍由 WS 入口逐条绑定。
	runCtx := context.WithValue(s.ctx, heldBeforeCommand{}, (<-chan struct{})(q.interrupt))
	q.pending = append(q.pending, func() { run(runCtx) })
	start := len(q.pending) == 1
	h.mu.Unlock()
	if !start {
		return
	}
	s.go_(func(worker context.Context) {
		h.mu.Lock()
		defer h.mu.Unlock()
		for worker.Err() == nil {
			first := q.pending[0]
			h.mu.Unlock()
			first()
			h.mu.Lock()
			q.pending[0] = nil
			q.pending = q.pending[1:]
			if len(q.pending) == 0 {
				break
			}
		}
		delete(h.commands, thread)
	})
}

type heldBeforeCommand struct{}

func (h *heldQueue) flush(ctx context.Context, thread string) error {
	interrupt, prepared := ctx.Value(heldBeforeCommand{}).(<-chan struct{})
	if prepared && interrupt == nil {
		return nil
	}
	select {
	case <-interrupt:
		return nil
	default:
	}
	pending := h.receipts(thread)
	if len(pending) == 0 {
		return nil
	}
	if err := h.s.st.Q.SendHeldNow(ctx, db.SendHeldNowParams{ThreadID: thread, SendAt: h.s.now()}); err != nil {
		return err
	}
	h.signal()
	for _, r := range pending {
		select {
		case <-interrupt:
			return nil
		case <-r.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}
func (h *heldQueue) stop(ctx context.Context, thread string) error {
	if len(h.receipts(thread)) == 0 {
		return nil
	}
	if _, err := h.s.st.Q.StopHeldAnswers(ctx, db.StopHeldAnswersParams{ThreadID: thread, SettledAt: new(h.s.now())}); err != nil {
		return err
	}
	h.reconcile(thread)
	return nil
}
func (h *heldQueue) reconcile(thread string) {
	for _, r := range h.receipts(thread) {
		h.finish(r.id)
	}
}
func (h *heldQueue) finish(id string) {
	var row db.HeldAnswer
	err := retryStore(h.s.ctx, 0, func() error {
		var err error
		row, err = h.s.st.Reader().GetHeldAnswer(h.s.ctx, id)
		return err
	})
	h.mu.Lock()
	defer h.mu.Unlock()
	if errors.Is(err, sql.ErrNoRows) {
		for k, r := range h.open {
			if r.id == id {
				delete(h.open, k)
				close(r.done)
				break
			}
		}
		return
	}
	if err != nil || row.SettledAt == nil {
		return
	}
	k := heldKey{row.ThreadID, row.RequestID}
	if r := h.open[k]; r != nil && r.id == id {
		delete(h.open, k)
		close(r.done)
		h.publish(row)
	}
}
func (h *heldQueue) publish(row db.HeldAnswer) {
	if h.changed != nil {
		h.changed(heldView(row, h.s.now()))
	}
}
func heldView(r db.HeldAnswer, now int64) apigen.HeldAnswer {
	a := apigen.HeldAnswer{ID: r.ID, Key: r.Key, ThreadID: r.ThreadID, RequestID: r.RequestID, NotificationID: r.NotificationID, State: apigen.HeldAnswerState(r.State), HeldAt: r.HeldAt, SendAt: r.SendAt, SettledAt: r.SettledAt}
	if r.Reason != nil {
		a.Reason = new(apigen.HeldAnswerReason(*r.Reason))
	}
	if r.State == "held" {
		a.RemainingMs = int(max(0, r.SendAt-now))
	}
	return a
}
func (s *Service) ListHeldAnswers(ctx context.Context) ([]apigen.HeldAnswer, error) {
	now := s.now()
	rows, err := s.st.ReadDB.QueryContext(ctx, `SELECT id,thread_id,request_id,notification_id,key,state,reason,held_at,send_at,settled_at FROM held_answers WHERE settled_at IS NULL OR settled_at>=? ORDER BY settled_at IS NOT NULL,held_at DESC,id DESC LIMIT 200`, now-86400000)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []apigen.HeldAnswer{}
	for rows.Next() {
		var r db.HeldAnswer
		if err := rows.Scan(&r.ID, &r.ThreadID, &r.RequestID, &r.NotificationID, &r.Key, &r.State, &r.Reason, &r.HeldAt, &r.SendAt, &r.SettledAt); err != nil {
			return nil, err
		}
		out = append(out, heldView(r, now))
	}
	return out, rows.Err()
}
func (s *Service) UndoHeldAnswer(ctx context.Context, id string) (apigen.HeldAnswer, error) {
	n, err := s.st.Q.UndoHeldAnswer(ctx, db.UndoHeldAnswerParams{ID: id, SettledAt: new(s.now())})
	if err != nil {
		return apigen.HeldAnswer{}, err
	}
	if n > 0 {
		h := s.heldAnswers.Load()
		h.finish(id)
		h.signal()
	}
	return s.heldStatus(ctx, id)
}
func (s *Service) heldStatus(ctx context.Context, id string) (apigen.HeldAnswer, error) {
	row, err := s.st.Reader().GetHeldAnswer(ctx, id)
	if errors.Is(err, sql.ErrNoRows) || err == nil && row.SettledAt != nil && *row.SettledAt < s.now()-86400000 {
		err = errf("not_found", "没有这条暂存回答")
	}
	return heldView(row, s.now()), err
}

func cannotHold() error  { return errf("not_undoable", "这次回答不能暂存") }
func invalidHeld() error { return errf("invalid_request", "回答格式不正确") }
func passwordPrompt(raw []byte) bool {
	var p struct {
		Password, Secret bool
		HTML, InputType  string
	}
	if json.Unmarshal(raw, &p) != nil || p.Password || p.Secret || p.InputType == "password" {
		return true
	}
	if p.HTML == "" {
		return false
	}
	z := html.NewTokenizer(strings.NewReader(p.HTML))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return false
		case html.StartTagToken, html.SelfClosingTagToken:
			for _, a := range z.Token().Attr {
				if a.Key == "type" && strings.EqualFold(a.Val, "password") {
					return true
				}
			}
		}
	}
}
func (s *Service) HoldAnswer(ctx context.Context, req apigen.HoldAnswerRequest) (apigen.HeldAnswer, error) {
	var empty apigen.HeldAnswer
	if !keyPattern.MatchString(req.Key) {
		return empty, invalidHeld()
	}
	if r, err := s.st.Reader().HeldAnswerByKey(ctx, req.Key); err == nil {
		if r.SettledAt != nil && *r.SettledAt < s.now()-86400000 {
			if err := s.st.Q.ExpireHeldAnswers(ctx, new(s.now()-86400000)); err != nil {
				return empty, err
			}
		} else {
			return heldView(r, s.now()), nil
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return empty, err
	}
	h := s.heldAnswers.Load()
	if h == nil || h.box == nil {
		return empty, cannotHold()
	}
	p := db.InsertHeldAnswerParams{ID: ids.New("hla"), Key: req.Key, Kind: "ui"}
	var body json.RawMessage
	var immediate bool
	var err error
	switch {
	case req.Notification != nil && req.UI == nil && req.Question == nil:
		n := req.Notification
		if n.ID == "" || (n.Text == nil) == (n.Option == nil) {
			return empty, invalidHeld()
		}
		if h.notifications == nil {
			return empty, cannotHold()
		}
		p.NotificationID = &n.ID
		p.ThreadID, body, err = h.notifications.PrepareHeldNotification(ctx, n.ID, n.Option, n.Text)
	case req.UI != nil && req.Notification == nil && req.Question == nil:
		p.ThreadID = req.UI.ThreadID
		body, err = json.Marshal(req.UI.Response)
	case req.Question != nil && req.Notification == nil && req.UI == nil:
		q := req.Question
		if q.ID == "" || q.ThreadID == "" || len(q.Selected) > 8 {
			return empty, invalidHeld()
		}
		if h.questions == nil {
			return empty, cannotHold()
		}
		p.Kind, p.ThreadID, p.RequestID = "question", q.ThreadID, q.ID
		body, immediate, err = h.questions.PrepareHeldQuestion(ctx, q.ThreadID, q.ID, q.Selected, derefStr(q.Text))
	default:
		return empty, invalidHeld()
	}
	if err != nil {
		return empty, err
	}
	if bytes.Contains(body, []byte("@s:")) {
		return empty, cannotHold()
	}
	if p.Kind == "ui" {
		typ, id, ok := RouteSideChannel(body)
		if !ok || typ != "extension_ui_response" || p.ThreadID == "" || len(body) > 64<<10 {
			return empty, invalidHeld()
		}
		p.RequestID = id
	}
	p.BodyEnc, err = h.box.Seal("held_answer/"+p.ID+"/"+p.RequestID, body)
	if err != nil {
		return empty, cannotHold()
	}
	receipt, err := h.insert(ctx, &p, &immediate)
	if err != nil {
		if prev, e := s.st.Reader().HeldAnswerByKey(ctx, p.Key); e == nil {
			return heldView(prev, s.now()), nil
		}
		return empty, err
	}
	h.signal()
	if immediate {
		if err := receipt.wait(ctx); err != nil {
			return empty, err
		}
	}
	return s.heldStatus(ctx, receipt.id)
}

func (h *heldQueue) insert(ctx context.Context, p *db.InsertHeldAnswerParams, immediate *bool) (*heldReceipt, error) {
	if p.Kind == "ui" {
		t, err := h.s.get(ctx, p.ThreadID)
		if err != nil {
			return nil, err
		}
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.deleting {
			return nil, ErrNotFound
		}
		slot, ok := t.live.pendingUI[p.RequestID]
		if !ok {
			if t.answered.ended(p.RequestID) {
				return nil, errf("input_expired", "提问已过期")
			}
			if _, known := t.answered.by(p.RequestID); known {
				return nil, errf("input_resolved", "已在其他地方回答")
			}
			return nil, errf("not_found", "没有这个提问")
		}
		if t.answering[p.RequestID] != nil {
			return nil, errf("input_resolved", "正在作答")
		}
		var req struct {
			Method  string
			Timeout json.RawMessage
		}
		if json.Unmarshal(slot.frame, &req) != nil {
			return nil, cannotHold()
		}
		frame := slot.frame
		if req.Method == "form" {
			if !t.live.fromAsk(frame) {
				return nil, cannotHold()
			}
			frame = uiprompt.MarkAskTool(frame)
		}
		if _, host := t.hostUI[p.RequestID]; host || !uiprompt.IsQuestion(frame) || passwordPrompt(frame) {
			return nil, cannotHold()
		}
		*immediate = len(req.Timeout) > 0
	}
	k := heldKey{p.ThreadID, p.RequestID}
	r := &heldReceipt{id: p.ID, done: make(chan struct{}), registered: make(chan struct{})}
	defer close(r.registered)
	registered := false
	err := h.s.st.Tx(ctx, func(q *db.Queries) error {
		th, err := q.GetThread(ctx, p.ThreadID)
		if err != nil {
			return err
		}
		if th.ArchivedAt != nil {
			return errf("input_expired", "线程已归档")
		}
		p.HeldAt = h.s.now()
		if p.Kind == "question" {
			r, err := q.GetOwnerQuestion(ctx, p.RequestID)
			if err != nil {
				return err
			}
			if r.ThreadID != p.ThreadID {
				return errf("not_found", "没有这个问题")
			}
			if r.State != "pending" || r.ExpiresAt <= p.HeldAt {
				return errf("input_resolved", "提问已结束")
			}
			*immediate = r.ExpiresAt-p.HeldAt < 5000
		}
		p.SendAt = p.HeldAt
		if !*immediate {
			p.SendAt += 3000
		}
		n, err := q.InsertHeldAnswer(ctx, *p)
		if err != nil {
			return err
		}
		if n == 0 {
			return errf("answer_held", "这个问题已经有一份等待送出的回答")
		}
		// 写入成功后、提交可见前登记。不能在等唯一写连接时拿住所有线程的锁。
		h.mu.Lock()
		if prev := h.open[k]; prev != nil {
			close(prev.done)
		}
		h.open[k] = r
		registered = true
		h.mu.Unlock()
		return nil
	})
	if !registered {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if err != nil {
		if h.open[k] == r {
			delete(h.open, k)
			close(r.done)
		}
		return nil, err
	}
	if h.open[k] == r {
		h.publish(db.HeldAnswer{ID: p.ID, ThreadID: p.ThreadID, RequestID: p.RequestID, NotificationID: p.NotificationID, Key: p.Key, State: "held", HeldAt: p.HeldAt, SendAt: p.SendAt})
	}
	return r, nil
}

func (h *heldQueue) run(ctx context.Context) {
	clean := time.NewTicker(time.Hour)
	defer clean.Stop()
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for ctx.Err() == nil {
		next, err := h.s.st.Reader().NextHeldAnswer(ctx)
		delay := time.Hour
		if err == nil {
			delay = time.Until(time.UnixMilli(next.SendAt))
			if delay <= 0 {
				n, e := h.s.st.Q.ClaimHeldAnswer(ctx, db.ClaimHeldAnswerParams{ID: next.ID, Now: h.s.now()})
				if e == nil {
					if n == 1 {
						h.send(next.ID, false)
					}
					continue
				}
				err = e
			}
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			delay = time.Second
			slog.Warn("暂存作答排期失败")
		}
		timer.Reset(delay)
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-h.wake:
		case <-clean.C:
			if err := h.s.st.Q.ExpireHeldAnswers(ctx, new(h.s.now()-86400000)); err != nil {
				slog.Warn("清理暂存作答回执失败")
			}
		}
	}
}
func (h *heldQueue) send(id string, replay bool) {
	h.s.go_(func(ctx context.Context) {
		var r db.HeldAnswer
		err := retryStore(ctx, 0, func() error {
			var err error
			r, err = h.s.st.Reader().GetHeldAnswer(ctx, id)
			return err
		})
		if err != nil || r.State != "sending" {
			h.finish(id)
			return
		}
		if receipt := h.pending(r.ThreadID, r.RequestID); receipt != nil && receipt.registered != nil {
			select {
			case <-receipt.registered:
			case <-ctx.Done():
				return
			}
		}
		h.publish(r)
		reason := h.deliver(ctx, r, replay)
		if ctx.Err() != nil {
			return
		}
		// 送达只执行一次；数据库忙只重写回执。提问卡已在结卡事务里写过 sent。
		now := h.s.now()
		if err := retryStore(ctx, 0, func() error {
			var err error
			if reason != "" {
				_, err = h.s.st.Q.FailHeldAnswer(ctx, db.FailHeldAnswerParams{ID: id, Reason: new(string(reason)), SettledAt: &now})
			} else if r.Kind == "ui" {
				_, err = h.s.st.Q.MarkHeldAnswerSent(ctx, db.MarkHeldAnswerSentParams{ID: id, SettledAt: &now})
			}
			return err
		}); err != nil {
			return
		}
		h.finish(id)
	})
}

func (h *heldQueue) deliver(ctx context.Context, r db.HeldAnswer, replay bool) apigen.HeldAnswerReason {
	if r.Kind == "ui" && replay {
		var ok bool
		err := retryStore(ctx, 0, func() error {
			var err error
			ok, err = h.s.st.Reader().HeldUIReceipt(ctx, db.HeldUIReceiptParams{ThreadID: r.ThreadID, Key: answerKeyPrefix + r.Key, Tag: r.RequestID})
			return err
		})
		if err != nil {
			return apigen.HeldAnswerUnconfirmed
		}
		if ok {
			return ""
		}
		if r.Attempted {
			return apigen.HeldAnswerUnconfirmed
		}
	}
	if h.box == nil {
		return apigen.HeldAnswerUndelivered
	}
	body, err := h.box.Open("held_answer/"+r.ID+"/"+r.RequestID, r.BodyEnc)
	if err != nil {
		return apigen.HeldAnswerUndelivered
	}
	if r.Kind == "question" {
		if h.questions == nil {
			return apigen.HeldAnswerUndelivered
		}
		reason, err := h.questions.DeliverHeldQuestion(ctx, r.ThreadID, r.RequestID, r.ID, body)
		if err != nil && reason == "" {
			return apigen.HeldAnswerUndelivered
		}
		return reason
	}
	wait, err := h.s.uiResponse(ctx, r.ThreadID, r.Key, body, r.ID, replay)
	submitted := err == nil
	if submitted {
		err = wait(ctx)
	}
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrUIExpired):
		return apigen.HeldAnswerExpired
	case errors.Is(err, ErrUIResolved):
		return apigen.HeldAnswerAnswered
	}
	if e, ok := errors.AsType[*Error](err); ok && e.Code == CodeAnswerUnconfirmed {
		if replay || submitted {
			return apigen.HeldAnswerUnconfirmed
		}
		return apigen.HeldAnswerExpired
	}
	return apigen.HeldAnswerUndelivered
}
