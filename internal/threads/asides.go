package threads

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/omprpc"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 旁问：agent 工作时主人发的消息先在旁边回答，不打断主任务；模型判断是要求时，Core 才把它转给主任务。
//
// 对控制面来说它一直是一条带 orynAside 的 steer：受理、落库、认领草稿、登记密钥、重启后续投、没送达时放回输入框都与引导相同
// （outbox.go），只在写给 Core 的那一刻换成 btw_aside。Core 说没法旁问（accepted:false、不认识这个命令）时同一条改按引导再发一次。
//
// 记录（thread_sends）留到有去处为止：答完、没有要转的就结清；转给主任务的等它在会话里出现；主人停下回合的由 Core 交还，放回输入框；
// 收下它的进程没了的对照会话，找不到就放回输入框。Core 内存里排着的几条因此不会随进程一起丢。卡片（thread_asides）只记显示什么。
//
// 走哪一种由发送方决定，不看 Core 的 steeringTarget：只有主人自己从输入框、终端发的才带 orynAside，自动投递一律不带。

const (
	// orynAsideKey 是主人的 steer 帧上「先旁问」的标记；写给 Core 之前去掉。
	orynAsideKey = "orynAside"
	// orynAsideSteerKey 是「改成引导」的消息帧上那条旁问的 id：正文以库里的问题为准，一条旁问只能改一次。
	orynAsideSteerKey = "orynAsideSteer"

	btwAside = "btw_aside"
	// injectType 是 Core 把整理后的要求放进主会话时用的自定义消息类型。
	injectType = "btw-inject"

	// CodeAsideHandled 表示这条旁问已经转给过主任务、退回过输入框，或还没答完，不能再改成引导（409）。
	CodeAsideHandled = "aside_handled"
)

const (
	asideRunning, asideDone, asideFailed = string(apigen.ThreadAsideStatusRunning), string(apigen.ThreadAsideStatusDone), string(apigen.ThreadAsideStatusFailed)

	asideNone     = string(apigen.ThreadAsideHandlingNone)
	asideSending  = string(apigen.ThreadAsideHandlingSending)
	asideSent     = string(apigen.ThreadAsideHandlingSent)
	asideOriginal = string(apigen.ThreadAsideHandlingOriginal)
	asideReturned = string(apigen.ThreadAsideHandlingReturned)
)

// JS 的 \s 和 trim 把 BOM 算作空白，不包括下一行控制符。
func asideSpace(r rune) bool {
	return r == '\ufeff' || r != '\u0085' && unicode.IsSpace(r)
}

// splitAsideInject 与 Core 的 splitBtwInject 一样，只取最后一个完整块；前后提到的标签仍是回答的一部分。
// 空块和自闭合块转发原话，仍走 btw-inject，不是答不出时交还给 agent 的普通消息。
func splitAsideInject(answer, question string) (visible, request string) {
	const open, close = "<inject", "</inject>"
	lastClose := strings.LastIndex(answer, close)
	for end := len(answer); ; {
		start := strings.LastIndex(answer[:end], open)
		if start < 0 {
			return strings.TrimSpace(answer), ""
		}
		tail := answer[start+len(open):]
		if start < lastClose && strings.HasPrefix(tail, ">") {
			text, after, _ := strings.Cut(tail[1:], close)
			if strings.TrimFunc(text, asideSpace) == "" {
				text = question
			}
			return strings.TrimSpace(answer[:start] + after), text
		}
		if after, ok := strings.CutPrefix(strings.TrimLeftFunc(tail, asideSpace), "/>"); ok {
			return strings.TrimSpace(answer[:start] + after), question
		}
		end = start
	}
}

// 核对历史时要和 Core 的 formatBtwInjectText 一样去掉终端控制序列和控制字符、展开制表符，否则对不上主会话里的正文。
var asideControls = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[@-Z\\-_])|[\x00-\x08\x0b-\x1f\x7f-\x{9f}]`)

func asideInjectText(text string) string {
	if asideControls.MatchString(text) {
		text = asideControls.ReplaceAllString(text, "")
	}
	return strings.TrimFunc(strings.ReplaceAll(text, "\t", "   "), asideSpace)
}

// asideFlags 取出帧上两个与旁问有关的字段。
func asideFlags(frame []byte) (aside bool, steers string) {
	if !strings.Contains(string(frame), `"`+orynAsideKey) {
		return false, ""
	}
	var f struct {
		Aside  bool   `json:"orynAside"`
		Steers string `json:"orynAsideSteer"`
	}
	_ = json.Unmarshal(frame, &f)
	return f.Aside, f.Steers
}

// plainSteer 把旁问换回直接发给主任务的消息：回合还在跑就插进去，已经停了就开始新的一轮。
func plainSteer(frame []byte) []byte {
	return mustSetKeys(frame, map[string]any{orynAsideKey: nil, "type": "prompt", "streamingBehavior": "steer"})
}

// asideOpenLocked 报告现在发来的消息能不能先旁问：主任务正在跑，也没有在等主人回答（那时打的字是回答，要交给它）。调用方持有 t.mu。
func (t *thread) asideOpenLocked() bool {
	l := t.live
	return t.kind == KindWork && t.agentReady() && !t.stopping && l.working && len(l.pendingUI) == 0 && l.PlanProposal == nil && len(l.asks) == 0 &&
		len(t.queue) == 0 && len(t.msgOrder) == 0
}

// admitAside 在受理时去掉不能旁问的消息上的标记：不是主人发的、带附件或图片的、引用了对话密钥的、有改稿要一起交的、主任务没在跑的都直接发给主任务。
func (s *Service) admitAside(ctx context.Context, t *thread, cmdType string, frame []byte, origin cmdOrigin, attached bool) (string, []byte, bool) {
	if aside, _ := asideFlags(frame); !aside {
		return cmdType, frame, false
	}
	var f struct {
		Images []json.RawMessage `json:"images"`
	}
	_ = json.Unmarshal(frame, &f)
	t.mu.Lock()
	open := t.asideOpenLocked()
	t.mu.Unlock()
	// 旁问用不了对话密钥，转给主任务的话又是模型写的、不算主人授权：引用了密钥的直接交给主任务
	secret := bytes.Contains(frame, secrets.ChatMentionPrefix())
	if open && origin == originUser && cmdType == "steer" && !attached && !secret && len(f.Images) == 0 {
		// 主人改过的写作块要随消息交给主任务
		if drafts, err := s.st.Q.ListPendingThreadDrafts(ctx, t.id); err == nil && len(drafts) == 0 {
			return cmdType, frame, true
		}
	}
	if cmdType != "steer" {
		return cmdType, mustSetKeys(frame, map[string]any{orynAsideKey: nil}), false
	}
	return "prompt", plainSteer(frame), false
}

// asideSteer 取出「改成引导」对应的那条旁问的 id，正文换成库里的问题；认领在消息落库的同一事务里（claimAsideTx）。
func (s *Service) asideSteer(ctx context.Context, threadID, key string, frame []byte) (id string, out []byte, err error) {
	if _, id = asideFlags(frame); id == "" {
		return "", frame, nil
	}
	if key == "" {
		return "", nil, errf("invalid", orynAsideSteerKey+" needs a message key")
	}
	row, err := s.st.Q.GetThreadAside(ctx, db.GetThreadAsideParams{ThreadID: threadID, ID: id})
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, errAsideHandled()
	}
	if err != nil {
		return "", nil, err
	}
	return id, mustSetKeys(frame, map[string]any{"message": row.Question}), nil
}

func errAsideHandled() error {
	return errf(CodeAsideHandled, "this side question has already been passed on, put back or is still being answered")
}

// claimAsideTx 认领一条没有转过的旁问，一条只能认领一次；id 为空时什么也不做。
func claimAsideTx(ctx context.Context, q *db.Queries, threadID, id string) error {
	if id == "" {
		return nil
	}
	n, err := q.ClaimThreadAside(ctx, db.ClaimThreadAsideParams{ThreadID: threadID, ID: id})
	if err == nil && n == 0 {
		err = errAsideHandled()
	}
	return err
}

// setAside 改一张已经不在内存里的卡片的去向并推送。
func (s *Service) setAside(threadID, id, handling string) {
	ctx := context.Background()
	if err := s.st.Q.SetThreadAsideHandling(ctx, db.SetThreadAsideHandlingParams{Handling: handling, ID: id}); err != nil {
		slog.Warn("threads: 记录旁问的去向失败", "thread", threadID, "err", err)
		return
	}
	s.pushAside(ctx, threadID, id)
}

func (s *Service) pushAside(ctx context.Context, threadID, id string) {
	row, err := s.st.Q.GetThreadAside(ctx, db.GetThreadAsideParams{ThreadID: threadID, ID: id})
	if err != nil {
		slog.Warn("threads: 读取旁问失败", "thread", threadID, "err", err)
		return
	}
	s.sendAsideFrame(row)
}

func (s *Service) sendAsideFrame(row db.ThreadAside) {
	frame, _ := json.Marshal(map[string]any{"type": "oryn_aside", "aside": asideAPI(row)})
	s.out().Frame(row.ThreadID, frame)
}

func asideAPI(r db.ThreadAside) apigen.ThreadAside {
	return apigen.ThreadAside{ID: r.ID, AfterSeq: r.AfterSeq, Question: r.Question, Answer: r.Answer, Request: r.Request,
		Status: apigen.ThreadAsideStatus(r.Status), Handling: apigen.ThreadAsideHandling(r.Handling), CreatedAt: r.CreatedAt}
}

// asidesLocked 是快照里的旁问：库里的，加上还在答的那几条眼下的回答。调用方持有 t.mu。
func (t *thread) asidesLocked(rows []db.ThreadAside) []apigen.ThreadAside {
	var out []apigen.ThreadAside
	for _, row := range rows {
		for _, r := range t.sends {
			if r.aside != nil && r.aside.ID == row.ID {
				row = *r.aside
			}
		}
		out = append(out, asideAPI(row))
	}
	return out
}

// ---- 写给 Core ----

// asWritten 是带 orynAside 的帧实际写给 Core 的样子。
func asWritten(frame []byte) []byte {
	return mustSetKeys(frame, map[string]any{"type": btwAside, "question": frameText(frame), "message": nil, orynAsideKey: nil})
}

// asUnwritten 还原 asWritten：没写出的帧放回去之后重新走一遍写出。
func asUnwritten(frame []byte) []byte {
	var f struct {
		Question string `json:"question"`
	}
	_ = json.Unmarshal(frame, &f)
	return mustSetKeys(frame, map[string]any{"type": "steer", "message": f.Question, "question": nil, orynAsideKey: true})
}

// asideClosedLocked 把一条旁问改成直接发给主任务，库里的帧也改掉，重启后不会再当成旁问。调用方持有 t.mu。
func (s *Service) asideClosedLocked(t *thread, r *outSend) {
	r.asking = false
	ctx := context.Background()
	row, err := s.st.Q.GetOpenThreadSend(ctx, db.GetOpenThreadSendParams{ThreadID: t.id, Key: r.key})
	if err == nil {
		err = s.st.Q.EditThreadSend(ctx, db.EditThreadSendParams{Frame: plainSteer(row.Frame), Sha: row.Sha, ThreadID: t.id, Key: r.key})
	}
	if err != nil {
		slog.Warn("threads: 记录旁问改成引导失败", "thread", t.id, "err", err)
	}
}

// asideRefusedLocked 处理 Core 对旁问的应答：收下的登记卡片，返回假、照常往下走；没法旁问的同一条改按引导再发，返回真。
// 按应答的命令名认：应答丢了、用同一个键再写时，Core 重放的是当时那次的应答。调用方持有 t.mu。
func (s *Service) asideRefusedLocked(t *thread, p *pendingCmd, command string, r responseHead) bool {
	if p.send == nil || !p.aside && command != btwAside {
		return false
	}
	var d struct {
		Accepted bool   `json:"accepted"`
		AsideID  string `json:"asideId"`
	}
	if r.Success && json.Unmarshal(r.Data, &d) == nil && d.Accepted {
		if p.send.aside == nil { // Core 先推送这条旁问的帧再应答：没见过就是丢了，它可能早已答完
			s.openAsideLocked(t, p.send, d.AsideID)
			p.send.asideLost = p.send.aside != nil
		}
		if p.send.asideLost {
			s.checkAsidesLocked(t, false)
		}
		return false
	}
	if !p.send.openIn(t) {
		return false
	}
	ctx, send := context.Background(), p.send
	row, err := s.st.Q.GetOpenThreadSend(ctx, db.GetOpenThreadSendParams{ThreadID: t.id, Key: send.key})
	if err == nil {
		// 换一个去重键：原来那个键在 Core 里对应的是这次没成的旁问
		frame := mustSetKeys(plainSteer(row.Frame), map[string]any{orynAttemptKey: newSendKey()})
		err = s.st.Tx(ctx, func(q *db.Queries) error {
			if err := q.EditThreadSend(ctx, db.EditThreadSendParams{Frame: frame, Sha: row.Sha, ThreadID: t.id, Key: send.key}); err != nil {
				return err
			}
			return q.SetThreadSendState(ctx, db.SetThreadSendStateParams{State: sendQueued, ThreadID: t.id, Key: send.key})
		})
	}
	if err != nil {
		slog.Warn("threads: 旁问改成引导失败，放回输入框", "thread", t.id, "err", err)
		s.giveBackLocked(t, send, returnFailed)
		return true
	}
	send.state, send.cmdType, send.asking = sendQueued, "prompt", false
	s.resumeSendLocked(ctx, t, send, false)
	return true
}

// openAsideLocked 给一条 Core 收下的旁问登记卡片（应答与第一帧谁先到都行）。调用方持有 t.mu。
func (s *Service) openAsideLocked(t *thread, r *outSend, coreID string) {
	if r.aside != nil || !r.openIn(t) || coreID == "" {
		return
	}
	ctx := context.Background()
	send, err := s.st.Q.GetOpenThreadSend(ctx, db.GetOpenThreadSendParams{ThreadID: t.id, Key: r.key})
	if err != nil {
		slog.Warn("threads: 登记旁问失败", "thread", t.id, "err", err)
		return
	}
	after := r.anchor
	if len(t.live.openMessage) > 0 && after == t.lastSeq {
		after++ // 正在写出的那条还没入库，它在旁问前面
	}
	row := db.ThreadAside{ID: ids.New("asd"), ThreadID: t.id, SendKey: r.key, CoreID: coreID, AfterSeq: after, Question: frameText(send.Frame),
		Status: asideRunning, Handling: asideNone, CreatedAt: s.now()}
	if err := s.st.Q.InsertThreadAside(ctx, db.InsertThreadAsideParams{ID: row.ID, ThreadID: row.ThreadID, SendKey: row.SendKey, CoreID: row.CoreID,
		AfterSeq: row.AfterSeq, Question: row.Question, CreatedAt: row.CreatedAt}); err != nil {
		slog.Warn("threads: 登记旁问失败", "thread", t.id, "err", err)
		return
	}
	r.aside = &row
	s.sendAsideFrame(row)
}

// ---- Core 的进展 ----

// coreAside 是 btw_aside 帧里的状态。
type coreAside struct {
	ID           string `json:"id"`
	Question     string `json:"question"`
	Answer       string `json:"answer"`
	Status       string `json:"status"`
	Delivery     string `json:"delivery"`
	HandBack     string `json:"handBack"`
	InjectedText string `json:"injectedText"`
	Verbatim     bool   `json:"verbatim"`
}

// asideFrameLocked 处理 Core 推送的旁问帧；页面只收 oryn_aside 与 oryn_aside_delta。btw_aside_restore 说的那几条已由前一帧的
// handBack 放回输入框。调用方持有 t.mu。
func (s *Service) asideFrameLocked(t *thread, typ string, line []byte) {
	var f struct {
		Aside   *coreAside `json:"aside"`
		AsideID string     `json:"asideId"`
		Delta   string     `json:"delta"`
	}
	if json.Unmarshal(line, &f) != nil {
		return
	}
	switch {
	case typ == btwAside && f.Aside != nil:
		s.asideMovedLocked(t, f.Aside)
	case typ == "btw_aside_delta":
		if r := t.asideOf(f.AsideID); r != nil && r.aside.Status == asideRunning {
			r.aside.Answer += f.Delta
			frame, _ := json.Marshal(map[string]any{"type": "oryn_aside_delta", "id": r.aside.ID, "delta": f.Delta})
			s.out().Frame(t.id, frame)
		}
	}
}

func (t *thread) asideOf(coreID string) *outSend {
	for _, r := range t.sends {
		if r.aside != nil && r.aside.CoreID == coreID && r.proc == t.rxProc {
			return r
		}
	}
	return nil
}

func (s *Service) asideMovedLocked(t *thread, f *coreAside) {
	r := t.asideOf(f.ID)
	if r == nil {
		sha := textSha(strings.TrimSpace(f.Question))
		for _, o := range t.sends {
			if o.asking && o.aside == nil && o.state == sendWritten && o.proc == t.rxProc && o.sha == sha {
				s.openAsideLocked(t, o, f.ID)
				r = o
				break
			}
		}
	}
	if r == nil || r.aside == nil {
		return
	}
	if f.Status != "running" {
		f.Answer, _ = splitAsideInject(f.Answer, r.aside.Question)
	}
	if f.Verbatim && f.InjectedText == "" {
		f.InjectedText = asideInjectText(r.aside.Question)
	}
	s.applyAsideLocked(t, r, f)
}

func (s *Service) applyAsideLocked(t *thread, r *outSend, f *coreAside) {
	r.asideLost, r.adrift = false, false
	a := r.aside
	was := *a
	if f.Status != "running" || f.Answer != "" { // 在答时只有历史快照带回答，实时帧不能清掉已有增量
		a.Answer = f.Answer
	}
	switch f.Status {
	case "running":
	case "complete":
		a.Status = asideDone
	default:
		a.Status = asideFailed
	}
	if f.Delivery == "failed" {
		a.Handling, a.Request = asideNone, ""
	}
	switch {
	case f.HandBack == "editor":
		s.giveBackLocked(t, r, returnStopped)
		return
	case f.HandBack == "agent":
		a.Handling = asideOriginal // 原话随后作为主人的消息进主会话，与引导一样等它出现
	case f.Delivery == "sending" && a.Handling == asideSent: // 主任务先读到了
	case f.Delivery == "sending" || f.Delivery == "sent":
		a.Handling, a.Request = f.Delivery, f.InjectedText
		s.expectInjectLocked(t, r)
	}
	if *a == was {
		return
	}
	s.saveAsideLocked(t, r)
	if a.Status == asideDone && a.Handling == asideNone || a.Status != asideRunning && r.asideRead {
		s.closeSendLocked(t, r, sendDone)
		if !r.inFlight { // 应答丢在重启里了：由它答复等着的重发
			t.keys.finish(r.key, sendOK(r.cmdType), true)
		}
	}
}

// ---- 丢帧之后的核对 ----

// asideClockSlack 是比较环境与控制面两边时刻时留的余量。
const asideClockSlack = 10 * time.Second

// loseAsidesLocked 在重新同步（丢帧、控制面重启）后的第一份快照到达时调用：留着的帧都已补发，此时还没有去处的旁问，
// 说明去处的那一帧可能丢了。之前没等到应答的核对作废，重新问。调用方持有 t.mu。
func (s *Service) loseAsidesLocked(t *thread) {
	for _, r := range t.sends {
		if r.aside != nil && r.proc == t.rxProc {
			r.asideLost = true
		}
	}
	t.asideCheck = nil
	s.checkAsidesLocked(t, false)
}

// checkAsidesLocked 向 Core 要旁路提问的记录，核对丢过帧的旁问：答完的补上回答，还在答的继续等它的帧。会话静止时 Core 已经把
// 没答完的都交还了，剩下的对照会话记录：原话或整理后的要求在里面就是送达，不在就放回输入框。会话还在跑、记录里又没有的，
// 可能排在另一条旁问后面，等静止时再核对。
//
// Core 报静止之后可能还在交还刚要开始答的那条，所以隔一会儿（sendCheck）仍然静止、再问一遍（again）才下结论。调用方持有 t.mu。
func (s *Service) checkAsidesLocked(t *thread, again bool) {
	if t.asideCheck != nil || t.agent == nil || !slices.ContainsFunc(t.sends, func(r *outSend) bool { return r.asideLost && !r.adrift && r.proc == t.rxProc }) {
		return
	}
	p := &pendingCmd{cmdType: "get_btw_history"}
	over := func(t *thread) bool {
		if t.asideCheck != p {
			return false
		}
		t.asideCheck = nil
		return true
	}
	p.onDrop = func(t *thread) { over(t) }
	p.onSendFailure = func(t *thread, _ string) { over(t) }
	p.after = func(t *thread, env omprpc.Envelope, data json.RawMessage) {
		if !over(t) || t.unsynced { // 又断过：重新同步后再问
			return
		}
		var d struct {
			Records []btwRecord `json:"records"`
		}
		known := env.OK() && json.Unmarshal(data, &d) == nil // 没问到不等于没有记录
		if known {
			s.asidesFoundLocked(t, d.Records)
		}
		switch {
		case !t.settled:
		case !again:
			s.checkAsidesSoon(t, t.rxProc)
		case known:
			s.asidesOverLocked(t)
		}
	}
	t.asideCheck = p
	if err := s.enqueueLocked(t, []byte(`{"type":"get_btw_history"}`), p); err != nil {
		over(t)
	}
}

func (s *Service) checkAsidesSoon(t *thread, proc string) {
	s.go_(func(ctx context.Context) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(s.sendCheck):
		}
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.settled && !t.unsynced && t.rxProc == proc {
			s.checkAsidesLocked(t, true)
		}
	})
}

type btwTurn struct {
	Question  string `json:"question"`
	Answer    string `json:"answer"`
	Status    string `json:"status"`
	CreatedAt int64  `json:"createdAt"`
	inject    string
}

type btwRecord struct {
	btwTurn
	FollowUps []btwTurn `json:"followUps"`
	Inject    string    `json:"inject"`
}

// 丢帧时，流式回答先闭合的块可能已送达，不一定是最终答案里的最后一块。
// 仅在有歧义时核对落库的 btw-inject。旧 Core 不转发空块，不能凭它推断原话在投递中。
func (s *Service) recoveredInject(t *thread, r *outSend, turn btwTurn, visible, request string) string {
	if request == "" || r.aside.Request != "" {
		return r.aside.Request
	}
	_, previous := splitAsideInject(visible, turn.Question)
	_, explicit := splitAsideInject(turn.Answer, "")
	ambiguous := explicit == "" && turn.inject == ""
	if previous == "" && !ambiguous {
		return asideInjectText(request)
	}
	var candidates []*outSend
	for _, raw := range []string{previous, request} {
		if text := asideInjectText(raw); text != "" {
			candidates = append(candidates, &outSend{anchor: r.anchor, sha: textSha(text),
				aside: &db.ThreadAside{Handling: asideSending, Request: text}})
		}
	}
	taken, err := s.matchSends(context.Background(), t.id, candidates)
	for _, c := range candidates {
		if taken[c] {
			return c.aside.Request
		}
	}
	if ambiguous && err == nil {
		return ""
	}
	return asideInjectText(request)
}

// asidesFoundLocked 按 Core 的记录补上丢了的结果。调用方持有 t.mu。
func (s *Service) asidesFoundLocked(t *thread, records []btwRecord) {
	var turns []btwTurn
	for _, r := range records {
		turns = append(append(turns, r.btwTurn), r.FollowUps...)
		turns[len(turns)-1].inject = r.Inject // 记录顶层的 inject 只表示最后一轮的投递状态
	}
	// 记录里没有旁问的 id，只能按问题认：只看这次写出之后的，同样的问题问过几次时，后问的对后面的
	slices.SortStableFunc(turns, func(a, b btwTurn) int { return cmp.Compare(b.CreatedAt, a.CreatedAt) })
	for _, r := range slices.Backward(slices.Clone(t.sends)) {
		if !r.asideLost || r.proc != t.rxProc {
			continue
		}
		question := strings.TrimSpace(r.aside.Question)
		since := r.writtenAt - asideClockSlack.Milliseconds()
		i := slices.IndexFunc(turns, func(b btwTurn) bool { return b.CreatedAt >= since && strings.TrimSpace(b.Question) == question })
		if i < 0 {
			continue
		}
		turn := turns[i]
		turns = slices.Delete(turns, i, i+1)
		if r.aside.Status != asideRunning && (turn.inject == "" || turn.Status == "running") {
			continue // 答完还可能收到投递结果，但不能回到回答中
		}
		answer, request := splitAsideInject(turn.Answer, turn.Question)
		f := &coreAside{Answer: answer, Status: turn.Status}
		if turn.Status == "running" {
			f.Answer = turn.Answer // 后续增量还要接着拼
		}
		switch {
		case turn.inject == "ready": // 旁问自动转交失败，Core 允许手动重试
			f.Delivery = "failed"
		case r.aside.Request != "" || request != "":
			f.InjectedText = s.recoveredInject(t, r, turn, answer, request)
			if f.InjectedText != "" {
				f.Delivery = cmp.Or(turn.inject, asideSending)
			}
		case turn.Status == "error":
			f.HandBack = "agent"
		}
		s.applyAsideLocked(t, r, f)
		r.asideLost = turn.Status != "running"
	}
}

// asidesOverLocked 给会话静止后仍没有去处的旁问下结论：交给会话记录的核对（judgeSendsLocked）。调用方持有 t.mu。
func (s *Service) asidesOverLocked(t *thread) {
	for _, r := range t.sends {
		if !r.asideLost || r.proc != t.rxProc || r.state != sendAccepted {
			continue
		}
		if r.aside.Status == asideRunning {
			r.aside.Status = asideFailed
			s.saveAsideLocked(t, r)
		}
		r.adrift, r.queueID = true, "" // 静止时 Core 的排队区是空的
	}
	s.watchSendsLocked(t)
}

// expectInjectLocked 让这条消息改为等整理后的要求在会话里出现；正文仍是主人的原话，放回输入框时用它。调用方持有 t.mu。
func (s *Service) expectInjectLocked(t *thread, r *outSend) {
	sha := textSha(strings.TrimSpace(r.aside.Request))
	if r.sha == sha {
		return
	}
	ctx := context.Background()
	row, err := s.st.Q.GetOpenThreadSend(ctx, db.GetOpenThreadSendParams{ThreadID: t.id, Key: r.key})
	if err == nil {
		err = s.st.Q.EditThreadSend(ctx, db.EditThreadSendParams{Frame: row.Frame, Sha: sha, ThreadID: t.id, Key: r.key})
	}
	if err != nil {
		slog.Warn("threads: 记录旁问转出的要求失败", "thread", t.id, "err", err)
	}
	r.sha = sha
}

func (s *Service) saveAsideLocked(t *thread, r *outSend) {
	a := r.aside
	if err := s.st.Q.UpdateThreadAside(context.Background(), db.UpdateThreadAsideParams{Answer: a.Answer, Request: a.Request, Status: a.Status, Handling: a.Handling, ID: a.ID}); err != nil {
		slog.Warn("threads: 记录旁问失败", "thread", t.id, "err", err)
	}
	s.sendAsideFrame(*a)
}

// asideEndedLocked 在消息有了去处时更新它的卡片：旁问自己的，或「改成引导」的那条。调用方持有 t.mu。
func (s *Service) asideEndedLocked(t *thread, r *outSend, handling string) {
	if r.asideSteer != "" && handling != asideSent {
		s.setAside(t.id, r.asideSteer, handling)
	}
	a := r.aside
	if a == nil {
		return
	}
	was := *a
	switch {
	case handling != asideSent:
		a.Handling = handling
	case a.Handling == asideNone: // 没收到交还的那一帧，但会话里有它的原话
		a.Handling = asideOriginal
	case a.Handling == asideSending:
		a.Handling = asideSent
	}
	if a.Status == asideRunning {
		a.Status = asideFailed
	}
	if *a != was {
		s.saveAsideLocked(t, r)
	}
}

// asideReadLocked 处理主任务读到了旁问转来的要求、旁边的回答却还在写：去处定了，回答写完再结清。不是这样的返回假。调用方持有 t.mu。
func (s *Service) asideReadLocked(t *thread, r *outSend) bool {
	if r.aside == nil || r.aside.Status != asideRunning {
		return false
	}
	r.asideRead = true
	if r.aside.Handling != asideSent {
		r.aside.Handling = asideSent
		s.saveAsideLocked(t, r)
	}
	return true
}

// inMain 报告这条消息会不会原样或整理后出现在主会话里、排进它的队列；inject 为真时问的是整理后的要求。还在旁边答的不会，
// 别把同样文字的另一条认成它。
func (r *outSend) inMain(inject bool) bool {
	if r.aside == nil {
		return !inject && !r.asking
	}
	if inject {
		return r.aside.Handling == asideSending || r.aside.Handling == asideSent
	}
	return r.aside.Handling == asideOriginal
}

// waitsAside 报告会话静止时还不能给它下结论：Core 还没说它的去处，回答还没写完，或原话还没进会话。
func (r *outSend) waitsAside() bool {
	return r.aside != nil && (r.aside.Handling != asideSent || r.aside.Status == asideRunning)
}

// asideDropped 报告旁问被取消了、Core 没有交还：交还的那一帧紧跟在「已取消」后面，所以会话静止时还没有才算。
func (r *outSend) asideDropped() bool {
	return r.aside != nil && r.aside.Status == asideFailed && r.aside.Handling == asideNone
}

// loadAside 在线程加载时把卡片接回还没有去处的旁问；卡片已经写好、只差结清的返回真。
func (s *Service) loadAside(ctx context.Context, threadID string, r *outSend, frame []byte) (over bool) {
	if r.asking, r.asideSteer = asideFlags(frame); !r.asking {
		return false
	}
	row, err := s.st.Q.GetThreadAsideBySend(ctx, db.GetThreadAsideBySendParams{ThreadID: threadID, SendKey: r.key})
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("threads: 读取旁问失败", "thread", threadID, "err", err)
		}
		return false
	}
	r.aside = &row
	return row.Status == asideDone && row.Handling == asideNone
}

// injectSha 是 Core 放进主会话的那条整理后的要求的摘要；别的消息为空。payload 是带 message 的帧，或 custom_message 条目。
func injectSha(payload []byte) string {
	if !strings.Contains(string(payload), injectType) {
		return ""
	}
	type custom struct {
		CustomType string          `json:"customType"`
		Content    json.RawMessage `json:"content"`
	}
	var p struct {
		custom
		Message *custom `json:"message"`
	}
	if json.Unmarshal(payload, &p) != nil {
		return ""
	}
	m := p.custom
	if p.Message != nil {
		m = *p.Message
	}
	if m.CustomType != injectType {
		return ""
	}
	var text string
	if json.Unmarshal(m.Content, &text) != nil {
		var blocks []struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(m.Content, &blocks)
		for _, b := range blocks {
			text += b.Text
		}
	}
	return textSha(strings.TrimSpace(text))
}
