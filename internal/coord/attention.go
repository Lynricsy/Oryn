package coord

// M48 现场：跨 Bot 的「等你的」与「接下来」（`GET assistant/attention`）。只读聚合已有事实源、不新增状态：卡片的状态与作答
// 仍归卡片自己（确认卡、守门人卡、ask），这里只列出、补深链与一触作答所需的字段。变化时经 OnAttentionChanged 的回调
// 通知（realtime 广播 attention.changed，节流在 Hub 里）。

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/notify"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/patrol"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/uiprompt"
)

// attentionState 是变化通知的回调与电脑屏上待答 desktop_ask_user 的上次快照（orb id → 请求 id 串），
// 用来只在 ask 真的变了时通知（桌面镜像的上报很频繁）。
type attentionState struct {
	mu      sync.Mutex
	changed func()
	asks    map[string]string
}

// OnAttentionChanged 登记「等你的」可能变了时的回调（server 接 realtime 的 attention.changed）；须在服务对外可用之前调用。
// 回调可能在持线程锁时同步调用，实现方只可入队 / 起定时器。
func (s *Service) OnAttentionChanged(fn func()) {
	s.attn.mu.Lock()
	s.attn.changed = fn
	s.attn.mu.Unlock()
}

func (s *Service) attentionChanged() {
	s.attn.mu.Lock()
	fn := s.attn.changed
	s.attn.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// attentionClass 把线程状态归到 attention 关心的两类：waiting（等你 / 出错）、running（在跑 / 准备中）；其余为空。
func attentionClass(state string) string {
	switch state {
	case threads.StateAwaitingInput, threads.StateError:
		return "waiting"
	case threads.StateWorking, threads.StateProvisioning:
		return "running"
	}
	return ""
}

// attentionStateChanged 在 Bot 派出的工作线程进出 waiting / running 时通知（StateChanged 调用，持线程锁，只调回调）。
func (s *Service) attentionStateChanged(ev threads.StateEvent) {
	if ev.OriginBot != "" && attentionClass(ev.Prev) != attentionClass(ev.State) {
		s.attentionChanged()
	}
}

// OrbEvent 接 orbs.Service.Subscribe：电脑（computer = 1）的桌面镜像或状态变化时，比较各屏待答的 desktop_ask_user，
// 变了才通知。只读库，不唤醒。
func (s *Service) OrbEvent(ev orbs.Event) {
	if ev.Orb.Computer == 0 {
		return
	}
	sig := ""
	if ev.Orb.State == orbs.StateReady && ev.Orb.DeletedAt == nil {
		rows, err := s.st.Q.ListOrbDesktops(context.Background(), ev.OrbID)
		if err != nil {
			return
		}
		var ids []string
		for _, d := range rows {
			if c := parseControl(d.Control); c != nil && c.State == apigen.OrbDesktopControlStateAsk && c.Ask != nil {
				ids = append(ids, d.Screen+":"+c.Ask.RequestID)
			}
		}
		slices.Sort(ids)
		sig = strings.Join(ids, ",")
	}
	s.attn.mu.Lock()
	if s.attn.asks == nil {
		s.attn.asks = map[string]string{}
	}
	prev := s.attn.asks[ev.OrbID]
	if sig == "" {
		delete(s.attn.asks, ev.OrbID)
	} else {
		s.attn.asks[ev.OrbID] = sig
	}
	s.attn.mu.Unlock()
	if prev != sig {
		s.attentionChanged()
	}
}

func parseControl(raw *string) *apigen.OrbDesktopControl {
	if raw == nil {
		return nil
	}
	var c apigen.OrbDesktopControl
	if json.Unmarshal([]byte(*raw), &c) != nil {
		return nil
	}
	return &c
}

// Attention 汇总「等你的」与「接下来」。botID 为空 = 全部 Bot；不存在 → not_found（已归档的 Bot 照常返回空结果）。
func (s *Service) Attention(ctx context.Context, botID string) (apigen.AssistantAttention, error) {
	if botID != "" {
		if _, err := s.st.Q.GetBot(ctx, botID); errors.Is(err, sql.ErrNoRows) {
			return apigen.AssistantAttention{}, errf(CodeNotFound, "no bot %q", botID)
		} else if err != nil {
			return apigen.AssistantAttention{}, err
		}
	}
	a := attentionBuild{s: s, ctx: ctx, botID: botID, notes: map[string][]db.Notification{}, mem: s.th.PendingRequests()}
	out := apigen.AssistantAttention{Waiting: []apigen.AttentionWaiting{}, Running: map[string]int{}, Upcoming: []apigen.AttentionUpcoming{}}
	var err error
	if out.Waiting, err = a.waiting(); err != nil {
		return apigen.AssistantAttention{}, err
	}
	if out.Running, err = a.workers(&out.Waiting); err != nil {
		return apigen.AssistantAttention{}, err
	}
	slices.SortStableFunc(out.Waiting, func(x, y apigen.AttentionWaiting) int {
		return cmp.Or(cmp.Compare(x.CreatedAt, y.CreatedAt), cmp.Compare(x.ThreadID, y.ThreadID))
	})
	if out.Upcoming, err = a.upcoming(); err != nil {
		return apigen.AssistantAttention{}, err
	}
	return out, nil
}

// attentionBuild 是一次聚合的上下文：notes 按线程缓存开着的 input 通知，mem 是线程服务内存里的待答请求。
type attentionBuild struct {
	s     *Service
	ctx   context.Context
	botID string
	notes map[string][]db.Notification
	mem   map[string][]json.RawMessage
}

// note 返回线程 threadID 上开着的 input 通知里 request_id 等于 requestID 的那条；requestID 为空时取最新的一条。
func (a *attentionBuild) note(threadID, requestID string) (*db.Notification, error) {
	ns, ok := a.notes[threadID]
	if !ok {
		var err error
		if ns, err = a.s.st.Reader().ListAttentionNotifications(a.ctx, &threadID); err != nil {
			return nil, err
		}
		a.notes[threadID] = ns
	}
	for i := len(ns) - 1; i >= 0; i-- {
		if requestID == "" || derefStr(ns[i].RequestID) == requestID {
			return &ns[i], nil
		}
	}
	return nil, nil
}

// withNote 给 w 补开着的通知 id 与一触作答。
func (a *attentionBuild) withNote(w *apigen.AttentionWaiting, requestID string) error {
	n, err := a.note(w.ThreadID, requestID)
	if err != nil || n == nil {
		return err
	}
	w.NotificationID = &n.ID
	w.QuickAnswer = notify.QuickAnswer(*n)
	return nil
}

// frame 返回内存里线程 threadID 上 id 为 requestID 的待答请求帧。
func (a *attentionBuild) frame(threadID, requestID string) json.RawMessage {
	for _, f := range a.mem[threadID] {
		if frameID(f) == requestID {
			return f
		}
	}
	return nil
}

func frameID(f json.RawMessage) string {
	var h struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(f, &h)
	return h.ID
}

func ompFrame(f json.RawMessage) *apigen.OmpFrame {
	if f == nil {
		return nil
	}
	var m apigen.OmpFrame
	if json.Unmarshal(f, &m) != nil {
		return nil
	}
	return &m
}

// waiting 收集卡片：确认卡与守门人卡（含排队的）、电脑屏上的 desktop_ask_user、助手对话里 agent 自己的待答请求。
func (a *attentionBuild) waiting() ([]apigen.AttentionWaiting, error) {
	s := a.s
	out := []apigen.AttentionWaiting{}
	cards, err := s.st.Reader().ListAttentionConfirmations(a.ctx, db.ListAttentionConfirmationsParams{
		Since: s.cfg.Now().Add(-confirmTTL).UnixMilli(), BotID: a.botID,
	})
	if err != nil {
		return nil, err
	}
	carded := map[string]bool{}
	for _, c := range cards {
		carded[c.ThreadID] = true
		w := apigen.AttentionWaiting{
			Kind: apigen.AttentionConfirm, BotID: c.BotID, ThreadID: c.ThreadID, RequestID: &c.ID, ConfirmationID: &c.ID,
			Summary: c.Summary, CreatedAt: c.CreatedAt,
		}
		f := a.frame(c.ThreadID, c.ID)
		w.Request = ompFrame(f)
		if c.Action == actionGateReview {
			w.Kind, w.ReviewID = apigen.AttentionGate, c.ReviewID
			var card gateCardData
			if c.ReviewCard != nil {
				_ = json.Unmarshal([]byte(*c.ReviewCard), &card)
			}
			w.Title = cmp.Or(card.Title, "The bot wants to run "+c.Target)
			w.Summary = cmp.Or(derefStr(c.ReviewReason), c.Summary)
		} else {
			var p confirmParams
			_ = json.Unmarshal([]byte(c.Params), &p)
			w.Title = cmp.Or(p.Title, c.Action+" "+cmp.Or(p.TargetLabel, c.Target)+"?")
			w.Remaining = s.remainingTodos(a.ctx, p)
		}
		if err := a.withNote(&w, c.ID); err != nil {
			return nil, err
		}
		out = append(out, w)
	}

	queued, err := s.st.Reader().ListAttentionGateQueue(a.ctx, a.botID)
	if err != nil {
		return nil, err
	}
	for _, q := range queued {
		var card gateCardData
		_ = json.Unmarshal([]byte(q.Card), &card)
		out = append(out, apigen.AttentionWaiting{
			Kind: apigen.AttentionGateQueued, BotID: q.BotID, ThreadID: q.ThreadID, ReviewID: &q.ID,
			Title: cmp.Or(card.Title, "The bot wants to run "+q.Target), Summary: q.Reason, CreatedAt: q.CreatedAt,
		})
	}

	desk, err := a.desktopAsks()
	if err != nil {
		return nil, err
	}
	deskIDs := map[string]bool{}
	for _, d := range desk {
		deskIDs[*d.RequestID] = true
	}
	out = append(out, desk...)

	asks, err := a.asks(carded, deskIDs)
	if err != nil {
		return nil, err
	}
	return append(out, asks...), nil
}

// asks 收集助手对话里 agent 自己的待答请求（控制面卡片之外的 pendingUi，含视图的阻塞作答）。帧只在线程服务内存里：
// 控制面重启后、orbd 重放之前拿不到原文，这时处于 awaiting_input、又没有确认卡的对话给一项只有深链的 ask。
// carded 是有确认卡的对话（它们的 awaiting_input 可能只因卡片）；deskIDs 是已作为 desktop_ask 列出的请求。
func (a *attentionBuild) asks(carded, deskIDs map[string]bool) ([]apigen.AttentionWaiting, error) {
	s := a.s
	out := []apigen.AttentionWaiting{}
	seen := map[string]bool{}
	ids := make([]string, 0, len(a.mem))
	for id := range a.mem {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		var frames []json.RawMessage
		for _, f := range a.mem[id] {
			rid := frameID(f)
			if rid == "" || strings.HasPrefix(rid, "cfm_") || deskIDs[rid] {
				continue
			}
			frames = append(frames, f)
		}
		if len(frames) == 0 {
			continue
		}
		row, err := s.st.Reader().GetAttentionConversation(a.ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if a.botID != "" && row.BotID != a.botID {
			continue
		}
		seen[id] = true
		for _, f := range frames {
			rid := frameID(f)
			p := uiprompt.Describe(f, uiprompt.Labels{})
			if p.Markdown {
				p.Title = strings.ReplaceAll(notify.Plain(p.Title), "\n", " ")
			}
			w := apigen.AttentionWaiting{
				Kind: apigen.AttentionAsk, BotID: row.BotID, ThreadID: row.ID, RequestID: &rid, Request: ompFrame(f),
				Title: cmp.Or(p.Title, store.DisplayTitle(row.Title)), Summary: p.Body, CreatedAt: row.StateChangedAt,
			}
			if err := a.withNote(&w, rid); err != nil {
				return nil, err
			}
			out = append(out, w)
		}
	}
	rows, err := s.st.Reader().ListAttentionAwaitingConversations(a.ctx, a.botID)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if seen[row.ID] || carded[row.ID] || len(a.mem[row.ID]) > 0 {
			continue
		}
		w := apigen.AttentionWaiting{Kind: apigen.AttentionAsk, BotID: row.BotID, ThreadID: row.ID, Title: store.DisplayTitle(row.Title), CreatedAt: row.StateChangedAt}
		if err := a.withNote(&w, ""); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, nil
}

// desktopAsks 收集各 Bot 电脑屏上待答的 desktop_ask_user：按绑定解析电脑与屏（只读库与 link 的已知特性，不唤醒）；
// 共享电脑的 orbd 不支持多屏时所有 Bot 共用 main，这块屏上的请求只算给主 Bot（不随 botId 过滤变化、不重复计）。
func (a *attentionBuild) desktopAsks() ([]apigen.AttentionWaiting, error) {
	s := a.s
	out := []apigen.AttentionWaiting{}
	if s.machines == nil {
		return out, nil
	}
	list, err := s.st.Reader().ListBots(a.ctx, false)
	if err != nil {
		return nil, err
	}
	type comp struct {
		o  apigen.Orb
		ok bool
	}
	comps := map[string]comp{}
	for _, b := range list {
		if a.botID != "" && b.ID != a.botID {
			continue
		}
		t := targetOf(b)
		if t.none() {
			continue
		}
		c, cached := comps[t.owner()]
		if !cached {
			o, ok, err := s.machines.Computer(a.ctx, t.owner())
			if err != nil {
				return nil, err
			}
			c = comp{o: o, ok: ok}
			comps[t.owner()] = c
		}
		if !c.ok || !t.shared() && c.o.ID != t.key {
			continue
		}
		st, err := t.withScreen(c.o)
		if err != nil || t.shared() && !st.multi && !bots.IsPrimary(b) {
			continue
		}
		ask := screenAsk(c.o, st.screen)
		if ask == nil {
			continue
		}
		w := apigen.AttentionWaiting{
			Kind: apigen.AttentionDesktopAsk, BotID: b.ID, ThreadID: ask.ThreadID, RequestID: &ask.RequestID, AskKind: &ask.Kind,
			Title: ask.Reason, CreatedAt: s.nowMs(),
		}
		if th, err := s.st.Reader().GetThread(a.ctx, ask.ThreadID); err == nil {
			w.CreatedAt = th.StateChangedAt
		}
		if err := a.withNote(&w, ask.RequestID); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, nil
}

// screenAsk 返回电脑 o 上 screen 这块屏待答的 desktop_ask_user（orb 不在 ready 时视图已去掉控制状态）。
func screenAsk(o apigen.Orb, screen string) *apigen.OrbDesktopAsk {
	d := o.Desktop
	if screen != orbs.MainScreen {
		d = nil
		for _, sc := range o.Screens {
			if sc.ID == screen {
				d = sc.Desktop
			}
		}
	}
	if d == nil || d.Control == nil || d.Control.State != apigen.OrbDesktopControlStateAsk {
		return nil
	}
	return d.Control.Ask
}

// workers 把 Bot 派出、等你或出错的工作线程追加进 waiting，返回在跑（working / provisioning）的按 Bot 计数。
func (a *attentionBuild) workers(waiting *[]apigen.AttentionWaiting) (map[string]int, error) {
	rows, err := a.s.st.Reader().ListAttentionWorkers(a.ctx, a.botID)
	if err != nil {
		return nil, err
	}
	running := map[string]int{}
	for _, r := range rows {
		if attentionClass(r.State) == "running" {
			running[r.BotID]++
			continue
		}
		state := apigen.ThreadState(r.State)
		w := apigen.AttentionWaiting{
			Kind: apigen.AttentionWorker, BotID: r.BotID, ThreadID: r.ID, State: &state, Title: store.DisplayTitle(r.Title), CreatedAt: r.StateChangedAt,
		}
		if r.State == threads.StateAwaitingInput {
			n, err := a.note(r.ID, "")
			if err != nil {
				return nil, err
			}
			if n != nil {
				w.NotificationID, w.QuickAnswer = &n.ID, notify.QuickAnswer(*n)
				w.Summary = n.Body
			}
		}
		*waiting = append(*waiting, w)
	}
	return running, nil
}

// upcoming 是「接下来」：定时（按下次运行）→ GitHub 触发（等待的事件）→ 研究话题（只属于主 Bot）→ 巡视建议（M49，
// open 且未满 patrol.OpenTTL，按创建时间）。
func (a *attentionBuild) upcoming() ([]apigen.AttentionUpcoming, error) {
	s := a.s
	out := []apigen.AttentionUpcoming{}
	scheds, err := s.st.Q.ListAttentionSchedules(a.ctx, a.botID)
	if err != nil {
		return nil, err
	}
	for _, r := range scheds {
		u := apigen.AttentionUpcoming{Kind: apigen.AttentionSchedule, BotID: r.BotID, ID: r.ID, Name: r.Name, NextRunAt: r.NextRunAt}
		if r.Mode == "thread" {
			u.ThreadID = r.ThreadID
		}
		out = append(out, u)
	}
	trigs, err := s.st.Q.ListAttentionTriggers(a.ctx, a.botID)
	if err != nil {
		return nil, err
	}
	for _, r := range trigs {
		ev := apigen.GitHubTriggerEvent(r.Event)
		runs := int(r.RunCount)
		u := apigen.AttentionUpcoming{
			Kind: apigen.AttentionTrigger, BotID: r.BotID, ID: r.ID, Name: r.Name, Event: &ev, Label: r.Label,
			ProjectID: &r.ProjectID, LastRunAt: r.LastRunAt, RunCount: &runs,
		}
		if r.RepoUrl != nil {
			if host, path, ok := orbs.HTTPSRepo(*r.RepoUrl); ok && host == "github.com" && strings.Count(path, "/") == 1 {
				u.Repo = &path
			}
		}
		out = append(out, u)
	}
	if a.botID == "" || a.botID == bots.PrimaryID {
		topics, err := s.st.Q.ListAttentionTopics(a.ctx)
		if err != nil {
			return nil, err
		}
		for _, r := range topics {
			out = append(out, apigen.AttentionUpcoming{Kind: apigen.AttentionTopic, BotID: bots.PrimaryID, ID: r.ID, Name: r.Title, NextRunAt: r.NextRunAt})
		}
	}
	sugs, err := s.st.Q.ListAttentionSuggestions(a.ctx, db.ListAttentionSuggestionsParams{
		Since: s.cfg.Now().Add(-patrol.OpenTTL).UnixMilli(), BotID: a.botID,
	})
	if err != nil {
		return nil, err
	}
	for _, r := range sugs {
		kind, exp, created := apigen.BotSuggestionKind(r.Kind), patrol.ExpiresAt(r.CreatedAt), r.CreatedAt
		out = append(out, apigen.AttentionUpcoming{
			Kind: apigen.AttentionSuggestion, BotID: r.BotID, ID: r.ID, Name: r.Title, Title: &r.Title, Why: &r.Why, Ask: &r.Ask,
			Link: r.Link, ThreadID: r.RefThreadID, ProjectID: r.RefProjectID, CreatedAt: &created, ExpiresAt: &exp, KindDetail: &kind,
		})
	}
	return out, nil
}
