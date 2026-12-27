package coord

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/crosscheck"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 协调者派线程时的「做完换人查」（crosscheck）：要不要查由 create_thread 的 review 参数与 Space 的 reviewMode 定；开着的线程做完先不
// 回报，查完（或停下来等主人）再一起报。

// Reviews 是换人查（crosscheck.Service）。
type Reviews interface {
	ReviewTx(ctx context.Context, q *db.Queries, threadID string, in apigen.ThreadReviewSettings) error
	Created(ctx context.Context, threadID string)
	// Holding 报告线程做完是不是还要接着查。
	Holding(threadID string) bool
}

// SetReviews 设置换人查；须在服务对外可用之前调用。未设置时 create_thread 的 review 参数报错，回报照旧。
func (s *Service) SetReviews(r Reviews) { s.reviews = r }

// spaceReviewHowTo 接在 Space 协调者的 How to work 段末尾；关着时没有，主人开口要查由工具参数的说明管。
var spaceReviewHowTo = map[apigen.SpaceReviewMode]string{
	apigen.SpaceReviewAuto: "\n- The owner lets you decide when a thread's work gets a check (create_thread's review): pass true for code changes where a mistake would be costly or hard to notice. Leave it out for small changes (a few lines, wording, one setting), research and questions: checking those takes about as long as doing them.",
	apigen.SpaceReviewAll:  "\n- The owner wants the work of every thread you start here checked (create_thread's review); that happens by itself. Pass review: false only when the owner says a piece of work needs no check.",
}

// createReview 定下新线程要不要查、谁来查；不查返回 nil。
func (s *Service) createReview(c toolCtx, a createThreadArgs, p threads.CreateParams) (*apigen.ThreadReviewSettings, error) {
	on := c.space.ReviewMode == string(apigen.SpaceReviewAll)
	asked := a.Review != nil && *a.Review
	if a.Review != nil {
		on = *a.Review
	}
	if !on {
		return nil, nil
	}
	if s.reviews == nil {
		return nil, errf(CodeCoordinatorUnavailable, "checks are not available")
	}
	roles := parseModelRoles(s.globalConfigBytes())
	by := strings.TrimSpace(a.ReviewBy)
	switch {
	case by != "":
		if err := checkModelRole(roles, by); err != nil {
			return nil, err
		}
		if m := roleModel(roles, by); m != "" && bareModel(m) == bareModel(doerModel(roles, p.Role, p.Model)) {
			return nil, errf(CodeInvalid, "model role %q uses the same model as this thread; choose another one for reviewBy, or omit it", by)
		}
	default:
		if by = pickReviewer(roles, p.Role, p.Model); by == "" {
			if !asked { // 每次都查，但配置里只有一个模型：照常派出，不拦
				return nil, nil
			}
			return nil, errf(CodeInvalid, "every configured model role uses the same model as this thread; pass reviewBy or model so that a different model checks the work")
		}
	}
	focus := strings.TrimSpace(a.ReviewFocus)
	return &apigen.ThreadReviewSettings{Enabled: true, Role: &by, Focus: &focus}, nil
}

// roleModel 沿别名找到角色的模型选择器（去掉思考级别与回退链）；没配置返回空。
func roleModel(roles []agentcfg.KnownRole, role string) string {
	for range 4 {
		sel := ""
		for _, r := range roles {
			if r.Role == role {
				sel = r.Selector
			}
		}
		sel, _, _ = strings.Cut(sel, ",")
		sel, _, _ = strings.Cut(strings.TrimSpace(sel), ":")
		next, alias := strings.CutPrefix(sel, "@")
		if !alias {
			next, alias = strings.CutPrefix(sel, "pi/")
		}
		if !alias {
			return sel
		}
		role = next
	}
	return ""
}

// doerModel 是新线程开场用的模型（provider/id）；认不出返回空。
func doerModel(roles []agentcfg.KnownRole, role string, model *apigen.ModelRef) string {
	if model != nil {
		return model.Provider + "/" + model.ID
	}
	return roleModel(roles, role)
}

// bareModel 去掉供应商：同一个模型经不同供应商仍是同一个。
func bareModel(m string) string { return strings.ToLower(m[strings.LastIndex(m, "/")+1:]) }

// pickReviewer 缺省由谁来查：cycleOrder 里的在前，先挑别家的模型，没有就挑同一家的另一个；轻量角色（smol、tiny）最后才用。都是同一个
// 模型时返回空。规则同 web 的 resolveChecker。
func pickReviewer(roles []agentcfg.KnownRole, doerRole string, model *apigen.ModelRef) string {
	doer := doerModel(roles, doerRole, model)
	provider, _, _ := strings.Cut(doer, "/")
	best, bestRank := "", 0
	for _, r := range roles {
		m := roleModel(roles, r.Role)
		if m == "" || r.Role == doerRole || bareModel(m) == bareModel(doer) {
			continue
		}
		rank := 1
		if r.InCycle {
			rank++
		}
		if p, _, _ := strings.Cut(m, "/"); p != provider {
			rank += 2
		}
		if r.Role != "smol" && r.Role != "tiny" {
			rank += 4
		}
		if rank > bestRank {
			best, bestRank = r.Role, rank
		}
	}
	return best
}

// heldTurn 是做完了、等着查完再报的一份：out 是原来那次投递的结局，fixes 是退回去改之后各段的答复。
type heldTurn struct {
	out   threads.TurnEvent
	fixes []string
}

// ReviewMoved 由换人查调用：question 不为空表示停下来等主人，为空表示这件事查完、收下或不查了。
func (s *Service) ReviewMoved(threadID, question string) {
	s.push(repEvent{review: &reviewMoved{threadID: threadID, question: question}})
}

type reviewMoved struct{ threadID, question string }

// holdForReview 在线程还要换人查时扣下这份终态。只扣做完的：出错、被停下的照常马上报。
func (s *Service) holdForReview(r db.ThreadReport, ev threads.TurnEvent) bool {
	if s.reviews == nil || ev.Status != threads.TurnCompleted || ev.Local || !s.reviews.Holding(r.ThreadID) {
		return false
	}
	s.mu.Lock()
	s.held[r.Gen] = &heldTurn{out: ev}
	s.mu.Unlock()
	return true
}

// fixEnded 处理退回去改的那一轮结束：改完了并进扣下的那份，改到一半出错就把出错报出去。
func (s *Service) fixEnded(ctx context.Context, r db.ThreadReport, ev threads.TurnEvent) (waiting bool) {
	s.mu.Lock()
	held := s.held[r.Gen] != nil
	s.mu.Unlock()
	switch {
	case !held:
	case ev.Status == threads.TurnError:
		s.finalFromTurn(ctx, r, ev)
	default:
		s.addFix(r.Gen, ev.Text)
	}
	return false
}

// addFix 把退回去改的那段答复并进扣下的那份。
func (s *Service) addFix(gen, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h := s.held[gen]; h != nil && strings.TrimSpace(text) != "" {
		h.fixes = append(h.fixes, text)
	}
}

// releaseHeld 查完了：把扣下的那份报出去。调用方持 repMu。
func (s *Service) releaseHeld(ctx context.Context, r db.ThreadReport) (waiting bool) {
	s.mu.Lock()
	h := s.held[r.Gen]
	_, tagged := s.armed[r.Gen]
	s.mu.Unlock()
	if h == nil {
		if tagged {
			return false // 这份登记的那一轮还没结束
		}
		return s.recheckUntagged(ctx, r)
	}
	out := h.out
	if len(h.fixes) > 0 {
		parts := out.Replies
		if len(parts) == 0 {
			parts = []string{out.Text}
		}
		out.Replies = append(append([]string(nil), parts...), h.fixes...)
		out.Text = strings.Join(out.Replies, "\n\n")
	}
	s.finalFromTurn(ctx, r, out)
	return false
}

// reviewOf 返回线程的换人查；没开过返回 nil。
func (s *Service) reviewOf(ctx context.Context, threadID string) *db.ThreadReview {
	r, err := s.st.Q.GetThreadReview(ctx, threadID)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("coord: 读取换人查失败", "thread", threadID, "err", err)
		}
		return nil
	}
	return &r
}

// reviewPending 报告这件事还在查、在改或在等主人定。
func (s *Service) reviewPending(ctx context.Context, threadID string) bool {
	if s.reviews == nil {
		return false
	}
	r := s.reviewOf(ctx, threadID)
	if r == nil {
		return false
	}
	switch r.State {
	case crosscheck.ReviewWorking, crosscheck.ReviewChecking, crosscheck.ReviewFixing, crosscheck.ReviewAsking:
		return true
	}
	return false
}

// reviewResult 是回报里 review 一项：谁查的、结果、退回去改过几次、还有几处没改。
type reviewResult struct {
	// By 是主人看到的名字，协调者照它说；Role / Model 是网页取头像用的。
	By     string `json:"by"`
	Role   string `json:"role,omitempty"`
	Model  string `json:"model,omitempty"`
	Result string `json:"result"` // passed / accepted（主人收下了没改的）/ skipped、stopped（主人不查了）/ unfinished（退回去改到一半断了）
	Backs  int64  `json:"sentBack,omitempty"`
	Open   int64  `json:"open,omitempty"`
}

// reviewResultOf 是线程这件事查得怎样；没查过、还没查完返回 nil。
func (s *Service) reviewResultOf(ctx context.Context, threadID string) *reviewResult {
	if s.reviews == nil {
		return nil
	}
	r := s.reviewOf(ctx, threadID)
	if r == nil {
		return nil
	}
	switch r.State {
	case crosscheck.ReviewPassed, crosscheck.ReviewAccepted, crosscheck.ReviewSkipped, crosscheck.ReviewStopped:
		return &reviewResult{By: s.checkerName(r.Role, r.RoleAlias, r.Model), Role: r.Role, Model: r.Model, Result: r.State, Backs: r.Backs, Open: r.Items}
	}
	return nil
}

// reviewUnfinished 是退回去改到一半出错时查到哪一步：每退回一次就是查过一遍。还没查过就断了的返回 nil。
func (s *Service) reviewUnfinished(ctx context.Context, threadID string) *reviewResult {
	if s.reviews == nil {
		return nil
	}
	r := s.reviewOf(ctx, threadID)
	if r == nil || r.Backs == 0 {
		return nil
	}
	switch r.State {
	case crosscheck.ReviewFixing, crosscheck.ReviewAsking: // 审查可能还没得知这一轮断了
		return &reviewResult{By: s.checkerName(r.Role, r.RoleAlias, r.Model), Role: r.Role, Model: r.Model, Result: "unfinished", Backs: r.Backs, Open: r.Items}
	}
	return nil
}

// checkerName 是主人看到的检查者名字：角色在 modelTags 里的名字，其次它别名的；都没起名时用角色 id，直接选模型的用模型名。
func (s *Service) checkerName(role, alias, model string) string {
	if role == "" {
		return model[strings.LastIndex(model, "/")+1:]
	}
	for _, key := range []string{role, alias} {
		for _, r := range parseModelRoles(s.globalConfigBytes()) {
			if r.Role == key && r.Name != "" {
				return r.Name
			}
		}
	}
	return role
}
