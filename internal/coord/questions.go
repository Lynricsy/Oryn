package coord

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/redact"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 提问卡（Space 协调者与全局助手、专职 Bot 的对话）：ask_owner 挂卡后立即返回，不占回合，线程回报照常送达；卡片存在库里，orynd 重启不丢。
//
// 结卡只有四条路：主人带着卡片 id 提交答案或点「不用答了」（REST，只收主人本人的客户端）、协调者撤回、过期、对话归档。
// 对话里的消息、线程回报、定时与别的 agent 的消息都不经过这里，所以结不了卡。终态、答案与要送回对话的消息由一条带
// state = 'pending' 条件的更新同时写下：并发提交只有一个成功，进程在投递前退出也会补投。

// 工具名。
const (
	ToolAskOwner         = "ask_owner"
	ToolWithdrawQuestion = "withdraw_question"
	ToolNotifyOwner      = "notify_owner"
)

// 提问卡的状态（owner_questions.state）。
const (
	questionPending   = "pending"
	questionAnswered  = "answered"
	questionDismissed = "dismissed"
	questionWithdrawn = "withdrawn"
	questionExpired   = "expired"
	questionClosed    = "closed"
)

// 已结的卡再被提交或撤回时的错误码。
const (
	CodeQuestionAnswered  = "question_answered"
	CodeQuestionDismissed = "question_dismissed"
	CodeQuestionWithdrawn = "question_withdrawn"
	CodeQuestionExpired   = "question_expired"
	CodeQuestionClosed    = "question_closed"
)

const (
	// questionTTL 是提问卡的有效期。比确认卡（24 小时）长：答案本身不触发任何操作，隔几天再答仍然有用，也要容得下主人
	// 离开一个周末；再久，提问时的前提多半已经变了，应当重新问。
	questionTTL = 7 * 24 * time.Hour
	// maxPendingQuestions 是每个对话同时待答的提问卡上限（与确认卡相同）。
	maxPendingQuestions = 5

	questionTextMax    = 1000
	questionOptionsMin = 2
	questionOptionsMax = 8
	questionLabelMax   = 200
	questionDescMax    = 300
	questionAnswerMax  = 4000
	questionReasonMax  = 500
	// ownerNoticeMax 是主动通知正文的上限：一句话，手机通知上完整显示。
	ownerNoticeMax = 200
)

// questionOption 是一个选项（owner_questions.options 里的 JSON）。
type questionOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// SetQuestionsChanged 设置提问卡变化的通知（广播给全部私有连接）；须在服务对外可用之前调用。
func (s *Service) SetQuestionsChanged(f func(threadID string)) { s.questionsChanged = f }

func (s *Service) noteQuestions(threadID string) {
	if s.questionsChanged != nil {
		s.questionsChanged(threadID)
	}
}

// OwnerNotices 是 Space 协调者触达主人的通知（notify.Service 实现）。
type OwnerNotices interface {
	// QuestionAsked 登记一张待答的提问卡；inTurn 为真表示挂卡的回合还在跑。QuestionSettled 在卡结掉之后调用。
	QuestionAsked(threadID, questionID string, inTurn bool)
	QuestionSettled(threadID, questionID string)
	// SpaceNotice 发出主动通知，返回结局（notify.Notice*）。
	SpaceNotice(ctx context.Context, threadID, text string) (string, error)
}

// SetOwnerNotices 设置通知的去处；须在 Run 之前调用。nil = 不通知。
func (s *Service) SetOwnerNotices(n OwnerNotices) { s.ownerNotices = n }

// restoreQuestionNotices 在启动时重新登记待答的卡：还没发出的通知只在内存里。已经通知过的由通知服务滤掉。
func (s *Service) restoreQuestionNotices(ctx context.Context) {
	if s.ownerNotices == nil {
		return
	}
	rows, err := s.st.Q.ListOpenOwnerQuestions(ctx, s.nowMs())
	if err != nil {
		slog.Warn("coord: 读取待答的提问卡失败", "err", err)
		return
	}
	for _, r := range rows {
		s.ownerNotices.QuestionAsked(r.OwnerQuestion.ThreadID, r.OwnerQuestion.ID, false)
	}
}

// notifyOwner 执行 notify_owner：线程回报等自动消息触发的回合结束时缺省不通知主人，重要结果由协调者自己说。
func (s *Service) notifyOwner(ctx context.Context, c toolCtx) (any, string, error) {
	var a struct {
		Text string `json:"text"`
	}
	if err := decodeArgs(c.Args, &a); err != nil {
		return nil, "", err
	}
	a.Text = strings.Join(strings.Fields(a.Text), " ")
	if a.Text == "" || utf8.RuneCountInString(a.Text) > ownerNoticeMax {
		return nil, truncRunes(a.Text, ownerNoticeMax), errf(CodeInvalid, "text is required and must be at most %d characters", ownerNoticeMax)
	}
	if s.ownerNotices == nil {
		return nil, a.Text, errf(CodeInvalid, "notifications are not available")
	}
	if !s.lim.allow(c.ThreadID+"|notify", s.cfg.Now(), notifyOwnerRules) {
		return nil, a.Text, errf(CodeRateLimited, "too many notifications to the owner; say it in your reply instead, the conversation is marked unread")
	}
	status, err := s.ownerNotices.SpaceNotice(ctx, c.ThreadID, a.Text)
	if err != nil {
		return nil, a.Text, err
	}
	return map[string]any{"status": status}, a.Text, nil
}

// QuestionThreadRetired 在线程归档或删除之后调用：归档的对话由 Run 立即结掉待答的卡，删除的已随线程行一起删掉。
func (s *Service) QuestionThreadRetired(threadID string) {
	s.kick()
	s.noteQuestions(threadID)
}

// questionTools 是提问卡的工具定义。
func questionTools() []apigen.OmpFrame {
	return []apigen.OmpFrame{
		tool(ToolAskOwner, "Put a question card in front of the owner and return at once; it does not wait. The answer arrives later as an automatic message beginning with \"[Oryn question <questionId>\". At most 5 cards can wait at a time; an unanswered card expires after 7 days. Nothing is ever chosen on the owner's behalf.", obj{
			"question": str("The question, as Markdown (max 1000 characters). Include what the owner needs to decide, and link every thread, artifact, file, PR or page you mention, written as in your replies, so the owner can open it from the card. Web images show as links."),
			"options": obj{"type": "array", "maxItems": questionOptionsMax, "description": "2 to 8 choices. Omit for a free-text question. The owner can always write their own answer instead.",
				"items": obj{"type": "object", "additionalProperties": false, "required": []string{"label"}, "properties": obj{
					"label":       str("The choice, in one line (max 200 characters). References work; other Markdown does not. When the choice is a picture, end the label with it: ![](<its ~/library/ path>). The owner sees it under the choice; when every choice has one picture they sit side by side, so keep the words short."),
					"description": str("What choosing it means (max 300 characters)."),
				}}},
			"multi":       boolean("Let the owner pick several options (default false)."),
			"recommended": integer("Zero-based index of the option you recommend. It is only marked, never preselected."),
		}, "question"),
		tool(ToolWithdrawQuestion, "Withdraw a question card that is still waiting, because the question no longer matters or the owner already settled it in chat. This does not record an answer.", obj{
			"questionId": str("The id returned by ask_owner (oqs_…)."),
			"reason":     str("Why it is withdrawn (max 500 characters)."),
		}, "questionId", "reason"),
	}
}

// notifyOwnerDef 是主动通知的工具定义（只给 Space 协调者；Bot 用 tell_owner）。
func notifyOwnerDef() apigen.OmpFrame {
	return tool(ToolNotifyOwner, "Send the owner one push notification. Only for a result they would want to know right away, such as a finished release or a failure that needs them; never for progress, routine thread reports or acknowledgements. Turns started by thread reports, schedules or other agents end without notifying the owner, so this is how an important result from such a turn reaches them. Do not use it in a turn the owner started (its end already notifies them), nor for a question (ask_owner notifies on its own). At most 3 per 30 minutes and 12 per day. Returns status sent, owner_is_watching (not sent: they have this conversation open) or notifications_off (the owner turned notifications off for this Space; it is only listed).", obj{
		"text": str("One sentence of plain text that makes sense on its own, in the owner's language (max 200 characters)."),
	}, "text")
}

// questionTool 分派提问卡与主动通知的工具（主动通知只给 Space 协调者）。每次写操作无论成败都记审计。
func (s *Service) questionTool(ctx context.Context, c toolCtx) (v any, err error) {
	if c.Name == ToolNotifyOwner && c.Kind != threads.KindSpace {
		return nil, errf("unknown_tool", "no tool named %q", c.Name)
	}
	var summary string
	defer func() { s.audit(ctx, c.Kind, c.ThreadID, c.OwnerTurn, c.Name, "", "", summary, err) }()
	switch c.Name {
	case ToolWithdrawQuestion:
		v, summary, err = s.withdrawQuestion(ctx, c)
	case ToolNotifyOwner:
		v, summary, err = s.notifyOwner(ctx, c)
	default:
		v, summary, err = s.askOwner(ctx, c)
	}
	return v, err
}

func (s *Service) askOwner(ctx context.Context, c toolCtx) (any, string, error) {
	var a struct {
		Question    string           `json:"question"`
		Options     []questionOption `json:"options"`
		Multi       bool             `json:"multi"`
		Recommended *int64           `json:"recommended"`
	}
	if err := decodeArgs(c.Args, &a); err != nil {
		return nil, "", err
	}
	a.Question = strings.TrimSpace(a.Question)
	summary := truncRunes(a.Question, 200)
	if err := checkQuestion(a.Question, a.Options, a.Multi, a.Recommended); err != nil {
		return nil, summary, err
	}
	if !s.lim.allow(c.ThreadID+"|ask", s.cfg.Now(), askOwnerRules) {
		return nil, summary, errf(CodeRateLimited, "too many questions to the owner")
	}
	if a.Options == nil {
		a.Options = []questionOption{}
	}
	opts, err := json.Marshal(a.Options)
	if err != nil {
		return nil, summary, err
	}
	id, now := ids.New("oqs"), s.nowMs()
	expires := now + questionTTL.Milliseconds()
	// 计数与写入在同一个写事务里：并发的两次提问不会都看到还有空位
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		n, err := q.CountPendingOwnerQuestions(ctx, c.ThreadID)
		if err != nil {
			return err
		}
		if n >= maxPendingQuestions {
			return errf(CodeRateLimited, "%d questions are already waiting for the owner in this conversation; wait for the answers or withdraw one you no longer need", n)
		}
		return q.InsertOwnerQuestion(ctx, db.InsertOwnerQuestionParams{
			ID: id, ThreadID: c.ThreadID, Question: a.Question, Options: string(opts), Multi: a.Multi, Recommended: a.Recommended,
			CreatedAt: now, ExpiresAt: expires,
		})
	})
	if err != nil {
		if errCode(err) == CodeRateLimited {
			err = s.withPending(ctx, c, err)
		}
		return nil, summary, err
	}
	s.noteQuestions(c.ThreadID)
	if s.ownerNotices != nil {
		s.ownerNotices.QuestionAsked(c.ThreadID, id, true)
	}
	return map[string]any{
		"status": "awaiting_owner", "questionId": id, "expiresAt": time.UnixMilli(expires).UTC().Format(time.RFC3339),
		"note": "The card is in front of the owner. Go on with work that does not depend on it, or end your turn; the answer will arrive as an automatic message. Do not ask again.",
	}, summary, nil
}

// checkQuestion 校验 ask_owner 的参数，并就地去掉选项两端的空白。
func checkQuestion(question string, options []questionOption, multi bool, recommended *int64) error {
	switch {
	case question == "":
		return errf(CodeInvalid, "question is required")
	case utf8.RuneCountInString(question) > questionTextMax:
		return errf(CodeInvalid, "question must be at most %d characters", questionTextMax)
	case len(options) == 0 && (multi || recommended != nil):
		return errf(CodeInvalid, "multi and recommended need options")
	case len(options) == 0:
		return nil
	case len(options) < questionOptionsMin || len(options) > questionOptionsMax:
		return errf(CodeInvalid, "give %d to %d options, or none for a free-text question", questionOptionsMin, questionOptionsMax)
	case recommended != nil && (*recommended < 0 || *recommended >= int64(len(options))):
		return errf(CodeInvalid, "recommended must be the zero-based index of an option")
	}
	for i := range options {
		o := &options[i]
		o.Label, o.Description = strings.TrimSpace(o.Label), strings.TrimSpace(o.Description)
		switch {
		case o.Label == "":
			return errf(CodeInvalid, "option %d has no label", i)
		case utf8.RuneCountInString(o.Label) > questionLabelMax:
			return errf(CodeInvalid, "option labels must be at most %d characters", questionLabelMax)
		case utf8.RuneCountInString(o.Description) > questionDescMax:
			return errf(CodeInvalid, "option descriptions must be at most %d characters", questionDescMax)
		case slices.ContainsFunc(options[:i], func(p questionOption) bool { return p.Label == o.Label }):
			return errf(CodeInvalid, "option %d repeats an earlier label", i)
		}
	}
	return nil
}

// withPending 在错误说明后面附上本对话待答的卡：/clear 之后协调者手里没有 id，靠它找回。问题可能转述了线程内容，所以先
// 脱敏再截断（先截断会留下跨在边界上的半个凭据，错误出口的脱敏认不出来），并加不可信包裹。
func (s *Service) withPending(ctx context.Context, c toolCtx, err error) error {
	rows, e := s.st.Q.ListPendingOwnerQuestions(ctx, c.ThreadID)
	if e != nil || len(rows) == 0 {
		return err
	}
	var red *redact.Redactor // 全局助手读线程本就不脱敏
	if c.inSpace() {
		// 看不出问题转述的是哪条线程，所以遮住协调者现在读得到的每条线程的密钥
		if red, e = s.spaceRedactor(ctx, c); e != nil {
			return errf(errCode(err), "%s. The waiting questions are withheld: %s", errMessage(err), errMessage(e))
		}
	}
	waiting := make([]map[string]string, len(rows))
	for i, r := range rows {
		waiting[i] = map[string]string{"questionId": r.ID, "question": truncRunes(red.Text(r.Question), 120)}
	}
	return errf(errCode(err), "%s. Waiting now:\n%s", errMessage(err), wrapUntrusted("", waiting))
}

func (s *Service) withdrawQuestion(ctx context.Context, c toolCtx) (any, string, error) {
	var a struct {
		QuestionID string `json:"questionId"`
		Reason     string `json:"reason"`
	}
	if err := decodeArgs(c.Args, &a); err != nil {
		return nil, "", err
	}
	a.Reason = strings.TrimSpace(a.Reason)
	summary := truncRunes(a.QuestionID+" · "+a.Reason, 200)
	if a.Reason == "" || utf8.RuneCountInString(a.Reason) > questionReasonMax {
		return nil, summary, errf(CodeInvalid, "reason is required and must be at most %d characters", questionReasonMax)
	}
	row, err := s.openQuestion(ctx, a.QuestionID, c.ThreadID)
	if errCode(err) == CodeNotFound {
		err = s.withPending(ctx, c, err)
	}
	if err != nil {
		return nil, summary, err
	}
	if err := s.settleQuestion(ctx, row, questionWithdrawn, questionAnswer{}, a.Reason, ""); err != nil {
		return nil, summary, err
	}
	return map[string]any{"status": questionWithdrawn, "questionId": row.ID}, summary, nil
}

// OwnerQuestions 列出全部待答的提问卡，先问的在前。
func (s *Service) OwnerQuestions(ctx context.Context) ([]apigen.OwnerQuestion, error) {
	rows, err := s.st.Reader().ListOpenOwnerQuestions(ctx, s.nowMs())
	if err != nil {
		return nil, err
	}
	out := make([]apigen.OwnerQuestion, 0, len(rows))
	for _, r := range rows {
		q := r.OwnerQuestion
		v := apigen.OwnerQuestion{ID: q.ID, ThreadID: q.ThreadID, SpaceID: r.SpaceID, Question: q.Question, Options: []apigen.OwnerQuestionOption{},
			Multi: q.Multi, CreatedAt: q.CreatedAt, ExpiresAt: q.ExpiresAt}
		if err := json.Unmarshal([]byte(q.Options), &v.Options); err != nil {
			return nil, err
		}
		if q.Recommended != nil {
			v.Recommended = new(int(*q.Recommended))
		}
		out = append(out, v)
	}
	return out, nil
}

type questionAnswer struct {
	Selected []int  `json:"selected"`
	Text     string `json:"text"`
}

func (a *questionAnswer) normalize(row db.OwnerQuestion) error {
	a.Text = strings.TrimSpace(a.Text)
	if len(a.Selected) > 1 {
		a.Selected = slices.Compact(slices.Sorted(slices.Values(a.Selected)))
	}
	switch {
	case len(a.Selected) == 0 && a.Text == "":
		return errf(CodeInvalid, "选一项，或写下回答")
	case utf8.RuneCountInString(a.Text) > questionAnswerMax:
		return errf(CodeInvalid, "回答最多 %d 个字符", questionAnswerMax)
	case len(a.Selected) > 1 && !row.Multi:
		return errf(CodeInvalid, "这个问题只能选一项")
	case len(a.Selected) == 0:
		a.Selected = []int{}
		return nil
	}
	var opts []questionOption
	if err := json.Unmarshal([]byte(row.Options), &opts); err != nil {
		return err
	}
	if a.Selected[0] < 0 || a.Selected[len(a.Selected)-1] >= len(opts) {
		return errf(CodeInvalid, "没有这个选项")
	}
	return nil
}

// PrepareHeldQuestion 只校验并归一回答。卡片还剩不到 5 秒时不留撤回窗口。
func (s *Service) PrepareHeldQuestion(ctx context.Context, threadID, id string, selected []int, text string) (body []byte, immediate bool, err error) {
	row, err := s.openQuestion(ctx, id, threadID)
	if err != nil {
		return nil, false, err
	}
	a := questionAnswer{Selected: selected, Text: text}
	if err := a.normalize(row); err != nil {
		return nil, false, err
	}
	body, err = json.Marshal(a)
	return body, row.ExpiresAt-s.nowMs() < (5 * time.Second).Milliseconds(), err
}

// DeliverHeldQuestion 交付已经认领的回答，不等自己的暂存。失败时由暂存服务按返回的原因结算。
func (s *Service) DeliverHeldQuestion(ctx context.Context, threadID, id, heldID string, body []byte) (reason apigen.HeldAnswerReason, err error) {
	defer func() { s.auditOwnerQuestion(ctx, threadID, id, apigen.ActionAnswerQuestion, err) }()
	row, err := s.openQuestion(ctx, id, threadID)
	if err == nil {
		var a questionAnswer
		if heldID == "" || json.Unmarshal(body, &a) != nil {
			return apigen.HeldAnswerUndelivered, errf(CodeInvalid, "invalid held question answer")
		}
		err = s.settleQuestion(ctx, row, questionAnswered, a, "", heldID)
	}
	if err == nil {
		return "", nil
	}
	switch errCode(err) {
	case CodeQuestionAnswered, CodeQuestionDismissed:
		return apigen.HeldAnswerAnswered, err
	case CodeQuestionWithdrawn:
		return apigen.HeldAnswerWithdrawn, err
	case CodeQuestionExpired, CodeNotFound:
		return apigen.HeldAnswerExpired, err
	case CodeQuestionClosed:
		return apigen.HeldAnswerStopped, err
	}
	return apigen.HeldAnswerUndelivered, err
}

// AnswerQuestion 记下主人对一张卡的回答并把它送回协调对话。调用方必须已经核对过是主人本人的客户端。
func (s *Service) AnswerQuestion(ctx context.Context, threadID, id string, selected []int, text string) (err error) {
	defer func() { s.auditOwnerQuestion(ctx, threadID, id, apigen.ActionAnswerQuestion, err) }()
	return s.directQuestion(ctx, threadID, id, questionAnswered, questionAnswer{Selected: selected, Text: text})
}

// DismissQuestion 记下主人不回答这张卡。调用方必须已经核对过是主人本人的客户端。
func (s *Service) DismissQuestion(ctx context.Context, threadID, id string) (err error) {
	defer func() { s.auditOwnerQuestion(ctx, threadID, id, apigen.ActionDismissQuestion, err) }()
	return s.directQuestion(ctx, threadID, id, questionDismissed, questionAnswer{})
}

var errQuestionHeld = errors.New("question has a held answer")

func (s *Service) directQuestion(ctx context.Context, threadID, id, state string, a questionAnswer) error {
	for {
		if err := s.th.AwaitHeld(ctx, threadID, id); err != nil {
			return err
		}
		row, err := s.openQuestion(ctx, id, threadID)
		if err != nil {
			return err
		}
		// 从 AwaitHeld 到结卡之间又有人暂存：先退出写事务，等它有结局后重新核对卡片。
		err = s.settleQuestion(ctx, row, state, a, "", "")
		if !errors.Is(err, errQuestionHeld) {
			return err
		}
	}
}

// auditOwnerQuestion 记一次主人的作答（origin = owner）；答案内容不进操作记录。对话或卡片不存在时没有可记的对象。
func (s *Service) auditOwnerQuestion(ctx context.Context, threadID, id string, action apigen.AutomationActionAction, err error) {
	if errCode(err) == CodeNotFound {
		return
	}
	t, e := s.st.Q.GetThread(ctx, threadID)
	if e != nil {
		slog.Warn("coord: 记录主人的作答失败", "thread", threadID, "question", id, "err", e)
		return
	}
	s.audit(ctx, t.Kind, threadID, true, string(action), "", "", id, err)
}

// openQuestion 取一张属于 threadID、仍可作答的卡。不存在与属于别的对话同样是 not_found；已过期或对话已归档而清扫还没
// 轮到的，当场结掉。
func (s *Service) openQuestion(ctx context.Context, id, threadID string) (db.OwnerQuestion, error) {
	row, err := s.st.Q.GetOwnerQuestion(ctx, id)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && row.ThreadID != threadID) {
		return db.OwnerQuestion{}, errf(CodeNotFound, "no such question in this conversation")
	}
	if err != nil {
		return db.OwnerQuestion{}, err
	}
	if row.State != questionPending {
		return db.OwnerQuestion{}, settledQuestion(row.State)
	}
	t, err := s.st.Q.GetThread(ctx, threadID)
	if err != nil {
		return db.OwnerQuestion{}, err
	}
	end := ""
	switch {
	case t.ArchivedAt != nil:
		end = questionClosed
	case row.ExpiresAt <= s.nowMs():
		end = questionExpired
	default:
		return row, nil
	}
	if err := s.settleQuestion(ctx, row, end, questionAnswer{}, "", ""); err != nil {
		return db.OwnerQuestion{}, err
	}
	return db.OwnerQuestion{}, settledQuestion(end)
}

// settledQuestion 是对已结的卡再操作时的错误。
func settledQuestion(state string) error {
	switch state {
	case questionAnswered:
		return errf(CodeQuestionAnswered, "this question was already answered")
	case questionDismissed:
		return errf(CodeQuestionDismissed, "the owner already dismissed this question")
	case questionWithdrawn:
		return errf(CodeQuestionWithdrawn, "this question was already withdrawn")
	case questionExpired:
		return errf(CodeQuestionExpired, "this question has expired")
	}
	return errf(CodeQuestionClosed, "this question was closed because its conversation was archived")
}

// settleQuestion 把 row 从 pending 结到 state：终态、答案与要送回的消息在一条更新里写下。已被别人先结掉时返回对应的错误。
func (s *Service) settleQuestion(ctx context.Context, row db.OwnerQuestion, state string, a questionAnswer, reason, heldID string) error {
	p := db.SettleOwnerQuestionParams{ID: row.ID, State: state, Reason: reason, Selected: "[]"}
	if state == questionAnswered {
		if err := a.normalize(row); err != nil {
			return err
		}
		sel, err := json.Marshal(a.Selected)
		if err != nil {
			return err
		}
		p.Selected, p.Answer = string(sel), a.Text
	}
	// 协调者自己撤回的，工具结果已经告诉它了。
	if state != questionWithdrawn {
		m, err := questionMessage(row, state, a.Selected, a.Text)
		if err != nil {
			return err
		}
		p.Message = &m
	}
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		now := s.nowMs()
		p.SettledAt = &now
		// 只有主人的操作和暂存互斥；撤回、过期、归档都可以先结卡。
		if state == questionAnswered || state == questionDismissed {
			active, err := q.OpenHeldAnswer(ctx, db.OpenHeldAnswerParams{ThreadID: row.ThreadID, RequestID: row.ID})
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if active != heldID {
				return errQuestionHeld
			}
			// 等写连接时也可能刚好到期，不能把过期的答案写进消息。
			if row.ExpiresAt <= now {
				msg, err := questionMessage(row, questionExpired, nil, "")
				if err != nil {
					return err
				}
				p.State, p.Message, p.Selected, p.Answer = questionExpired, &msg, "[]", ""
			}
		}
		n, err := q.SettleOwnerQuestion(ctx, p)
		if err != nil {
			return err
		}
		if n == 0 {
			cur, err := q.GetOwnerQuestion(ctx, row.ID)
			if errors.Is(err, sql.ErrNoRows) {
				return errf(CodeNotFound, "no such question in this conversation")
			}
			if err != nil {
				return err
			}
			return settledQuestion(cur.State)
		}
		if heldID != "" && p.State == questionAnswered {
			n, err := q.MarkHeldAnswerSent(ctx, db.MarkHeldAnswerSentParams{ID: heldID, SettledAt: &now})
			if err != nil {
				return err
			}
			if n == 0 {
				return errors.New("held answer is not sending")
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.noteQuestions(row.ThreadID)
	if s.ownerNotices != nil {
		s.ownerNotices.QuestionSettled(row.ThreadID, row.ID)
	}
	s.kick()
	if p.State != state {
		return settledQuestion(p.State)
	}
	return nil
}

// questionHeader 是 Web 识别送回消息的首行开头，不是送达凭据。
func questionHeader(id string) string { return "[Oryn question " + id }

// questionAnswerRe 认出主人回答了的卡送回对话的首行（questionMessage）。
var questionAnswerRe = regexp.MustCompile(`^\[Oryn question oqs_[0-9A-Z]+ · automatic\] answered by the owner(\n|$)`)

func isQuestionAnswer(text string) bool { return questionAnswerRe.MatchString(text) }

// questionMessage 组出送回协调对话的消息：首行是结果，第二行说明，第三行是一行 JSON（原问题与答案）。
func questionMessage(row db.OwnerQuestion, state string, selected []int, text string) (string, error) {
	var opts []questionOption
	if err := json.Unmarshal([]byte(row.Options), &opts); err != nil {
		return "", err
	}
	body := struct {
		Question json.RawMessage   `json:"question"`
		Selected []json.RawMessage `json:"selected,omitempty"`
		// Descriptions 与 Selected 逐项对应：答案可能隔几天才到，那时提问的那次调用已经不在上下文里。
		Descriptions []json.RawMessage `json:"descriptions,omitempty"`
		Text         string            `json:"text,omitempty"`
	}{Question: quoteInert(row.Question), Text: text}
	described := false
	for _, i := range selected {
		body.Selected = append(body.Selected, quoteInert(opts[i].Label))
		described = described || opts[i].Description != ""
	}
	if described {
		for _, i := range selected {
			body.Descriptions = append(body.Descriptions, quoteInert(opts[i].Description))
		}
	}
	b, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	var outcome, note string
	switch state {
	case questionAnswered:
		outcome = "answered by the owner"
		note = "The owner submitted this answer on the question card. It answers this question only and approves nothing else."
	case questionDismissed:
		outcome = "dismissed by the owner"
		note = "The owner chose not to answer. Nothing was chosen; do not assume an answer."
	case questionExpired:
		outcome = "expired without an answer"
		note = "Nothing was chosen; do not assume an answer. Ask again only if it still matters."
	default:
		outcome = "closed without an answer"
		note = "This conversation was archived while the question was waiting. Nothing was chosen; ask again only if it still matters."
	}
	return questionHeader(row.ID) + " · automatic] " + outcome + "\n" + note + "\n" + string(b), nil
}

// quoteInert 把协调者写的文字编成 JSON 字符串，并让其中的 @s: 不再是密钥引用：线程服务会把消息里的引用绑定到对话，
// 协调者（或它读到的注入内容）不能借自己的问题让一把密钥进来。解码后的文字不变。
func quoteInert(text string) json.RawMessage {
	b, _ := json.Marshal(text) // 字符串总能编码
	return json.RawMessage(strings.ReplaceAll(string(b), "@s:", `\u0040s:`))
}

// questionTick 结掉过期与已归档对话里的卡，再投递还没送到的结果。
func (s *Service) questionTick(ctx context.Context) {
	stale, err := s.st.Q.ListStaleOwnerQuestions(ctx, s.nowMs())
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("coord: 读取过期的提问卡失败", "err", err)
		}
		return
	}
	for _, r := range stale {
		// openQuestion 对这两种卡当场结掉并返回对应的错误
		if _, err := s.openQuestion(ctx, r.ID, r.ThreadID); err != nil && !isQuestionSettled(err) {
			slog.Warn("coord: 结掉过期的提问卡失败", "question", r.ID, "err", err)
		}
	}
	now := s.nowMs()
	due, err := s.st.Q.ListDueOwnerQuestionMessages(ctx, db.ListDueOwnerQuestionMessagesParams{Now: &now, BootedAt: &s.bootedAt})
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("coord: 读取待送回的提问结果失败", "err", err)
		}
		return
	}
	for _, id := range due {
		s.sendQuestionResult(ctx, id)
	}
}

func isQuestionSettled(err error) bool {
	switch errCode(err) {
	case CodeQuestionAnswered, CodeQuestionDismissed, CodeQuestionWithdrawn, CodeQuestionExpired, CodeQuestionClosed, CodeNotFound:
		return true
	}
	return false
}

// sendQuestionResult 投递一张已结的卡的结果。失败退避重投，不设次数上限。重启后仍用原卡号交给发送队列：
// 在途的接着等应答，已送达的重放收据。别的消息能照抄整条回答，不能靠转录里的文字决定是否重投。
func (s *Service) sendQuestionResult(ctx context.Context, id string) {
	row, err := s.st.Q.GetOwnerQuestion(ctx, id)
	if err != nil || row.Message == nil {
		return
	}
	bm, ok := s.beginOwnerDelivery(ctx, row.ThreadID)
	if !ok {
		return // 受限的一段办不了主人选的事：等它结束，下一轮再投
	}
	defer bm.endOwnerDelivery()
	now := s.nowMs()
	n, err := s.st.Q.ClaimOwnerQuestionMessage(ctx, db.ClaimOwnerQuestionMessageParams{ID: id, Now: &now, BootedAt: &s.bootedAt})
	if err != nil || n == 0 {
		return
	}
	bg := context.WithoutCancel(ctx)
	owner := row.State == questionAnswered || row.State == questionDismissed
	if _, err := s.autoDeliverFn(ctx, row.ThreadID, threads.AutoMessage{Text: *row.Message, Key: id, Kept: questionCopy(row, s.st.OwnerEnglish(ctx)), OwnerReply: owner}, func(err error) {
		go s.questionAcked(bg, row, handedOver(err))
	}); err != nil {
		s.questionAcked(bg, row, handedOver(err))
	}
}

// handedOver 是 AutoMessage.Kept 的一次投递对发起方的结果：已经把副本留给主人的（threads.CodeSendReturned）也算交出去了，不再投。
func handedOver(err error) error {
	if err != nil && errCode(err) == threads.CodeSendReturned {
		return nil
	}
	return err
}

// questionCopy 是提问结果没法确认送达时留给主人的副本：写明问的是什么、当时答了什么，可以直接重发。问题与选项是协调者写的，其中的 @s: 不能在
// 重发时变成密钥引用（见 quoteInert）。
func questionCopy(row db.OwnerQuestion, en bool) string {
	inert := func(text string) string { return strings.ReplaceAll(text, "@s:", "@s：") }
	var opts []questionOption
	var picked []int
	_ = json.Unmarshal([]byte(row.Options), &opts)
	_ = json.Unmarshal([]byte(row.Selected), &picked)
	var parts []string
	for _, i := range picked {
		if i >= 0 && i < len(opts) {
			parts = append(parts, inert(opts[i].Label))
		}
	}
	if row.Answer != "" {
		parts = append(parts, row.Answer)
	}
	q := inert(row.Question)
	switch {
	case row.State == questionAnswered && en:
		return "My answer to \"" + q + "\": " + strings.Join(parts, "; ")
	case row.State == questionAnswered:
		return "对「" + q + "」的回答：" + strings.Join(parts, "；")
	case row.State == questionDismissed && en:
		return "I chose not to answer \"" + q + "\"."
	case row.State == questionDismissed:
		return "「" + q + "」我不回答了。"
	case en:
		return "The question \"" + q + "\" closed without an answer."
	}
	return "「" + q + "」没有等到回答就结束了。"
}

// questionAcked 记下一次投递的结果：送达，或按次数退避到下次。
func (s *Service) questionAcked(ctx context.Context, row db.OwnerQuestion, cause error) {
	now := s.nowMs()
	var err error
	if cause == nil {
		err = s.st.Q.MarkOwnerQuestionDelivered(ctx, db.MarkOwnerQuestionDeliveredParams{ID: row.ID, DeliveredAt: &now})
	} else {
		slog.Warn("coord: 送回提问结果失败，稍后重投", "question", row.ID, "thread", row.ThreadID, "attempts", row.Attempts+1, "err", cause)
		next := now + min(reportBackoffMax, reportBackoffBase<<min(row.Attempts, 10)).Milliseconds()
		err = s.st.Q.DeferOwnerQuestionMessage(ctx, db.DeferOwnerQuestionMessageParams{ID: row.ID, NextAt: &next})
	}
	if err != nil && ctx.Err() == nil {
		slog.Warn("coord: 记录提问结果的投递状态失败", "question", row.ID, "err", err)
	}
}
