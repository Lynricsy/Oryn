package coord

import (
	"context"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/redact"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// 工作线程的状态详情（M56）：list_threads 的 detail 与 get_thread_status。只查控制面的库，不唤醒 orb；来自线程的文本
// 都先脱敏再截断。

const (
	// maxDetailThreads 是带 detail 时一次列出的线程上限。
	maxDetailThreads = 30
	// maxListReplyRunes 是 list_threads detail 里最后回复的上限；get_thread_status 用 maxReportRunes。
	maxListReplyRunes = 200
)

type threadDetail struct {
	Pulls       []pullItem       `json:"pulls,omitempty"`
	WorkState   *workStateItem   `json:"workState,omitempty"`
	LinkedRepos []linkedRepoItem `json:"linkedRepos,omitempty"`
	Error       string           `json:"error,omitempty"`
	LastReply   *lastReplyItem   `json:"lastReply,omitempty"`
	// EarlierReplies 是同一轮里在 LastReply 之前说完的答复：LastReply 可能只是对它们的一句补充。
	EarlierReplies []lastReplyItem `json:"earlierReplies,omitempty"`
	CostUSD        float64         `json:"costUsd"`
	ToolErrors     int64           `json:"toolErrors"`
}

type pullItem struct {
	Repo    string `json:"repo"`
	Number  int64  `json:"number"`
	Title   string `json:"title"`
	State   string `json:"state"`
	Draft   bool   `json:"draft"`
	Checks  string `json:"checks,omitempty"`
	URL     string `json:"url"`
	HeadRef string `json:"headRef,omitempty"`
	BaseRef string `json:"baseRef,omitempty"`
}

// workStateItem 是采样时的推送状态；Unpushed 只在能精确算出时有。
type workStateItem struct {
	State                string `json:"state"`
	Pushed               bool   `json:"pushed"`
	Uncommitted          int    `json:"uncommittedFiles"`
	UncommittedTruncated bool   `json:"uncommittedTruncated,omitempty"`
	Unpushed             *int   `json:"unpushedCommits,omitempty"`
	SampledAt            int64  `json:"sampledAt"`
}

type linkedRepoItem struct {
	Name      string         `json:"name"`
	WorkState *workStateItem `json:"workState,omitempty"`
}

// lastReplyItem 是最后一条 assistant 正文的开头；Chars 是全文长度，比 Text 长时用 read_thread 的 seq + offset + check 续读。
type lastReplyItem struct {
	Seq   int64  `json:"seq"`
	Text  string `json:"text"`
	Chars int    `json:"chars"`
	Check string `json:"check"`
}

func toWorkState(w *apigen.ThreadWorkState) *workStateItem {
	if w == nil {
		return nil
	}
	return &workStateItem{State: string(w.State), Pushed: w.State == apigen.ThreadWorkStateStatePushed, Uncommitted: w.Uncommitted,
		UncommittedTruncated: w.UncommittedTruncated != nil && *w.UncommittedTruncated, Unpushed: w.Unpushed, SampledAt: w.SampledAt}
}

// threadDetail 取线程 t 的详情；row 是同一条线程的库行。最后回复至多 replyRunes 字符。
func (s *Service) threadDetail(ctx context.Context, t apigen.Thread, row db.Thread, red *redact.Redactor, replyRunes int) (*threadDetail, error) {
	d := &threadDetail{WorkState: toWorkState(t.WorkState)}
	for _, p := range t.Pulls {
		it := pullItem{Repo: red.Text(p.Repo), Number: p.Number, Title: red.Text(p.Title), State: string(p.State), Draft: p.Draft}
		// 先去用户信息再脱敏：反过来占位符会让地址解析不了
		if u := withoutUserinfo(&p.URL); u != nil {
			it.URL = red.Text(*u)
		}
		if p.Checks != nil {
			it.Checks = string(*p.Checks)
		}
		d.Pulls = append(d.Pulls, it)
	}
	for _, r := range t.LinkedRepos {
		d.LinkedRepos = append(d.LinkedRepos, linkedRepoItem{Name: red.Text(r.MountName), WorkState: toWorkState(r.WorkState)})
	}
	if e := t.Error; e != nil {
		text := e.Reason
		if e.Detail != nil && *e.Detail != "" {
			text += ": " + *e.Detail
		}
		d.Error = truncRunes(red.Text(text), maxReportRunes)
	}
	u, err := s.st.Reader().ThreadUsageTotals(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	d.CostUSD, d.ToolErrors = u.CostUsd, u.ToolErrors
	d.EarlierReplies, d.LastReply, err = s.lastReplies(ctx, row, red, replyRunes)
	return d, err
}

// maxEarlierReplies 是一轮里另外列出的较早答复的条数上限。
const maxEarlierReplies = 3

// lastReplies 取最近一轮说完的答复：最后一段，与它之前的几段；没有时为空。
func (s *Service) lastReplies(ctx context.Context, t db.Thread, red *redact.Redactor, n int) (earlier []lastReplyItem, last *lastReplyItem, err error) {
	branch, err := s.th.MessageBranch(ctx, t.ID)
	if err != nil {
		return nil, nil, err
	}
	answers, err := branch.LastAnswers(ctx, transcript.LastTurn{})
	if err != nil || len(answers) == 0 {
		return nil, nil, err
	}
	items := make([]lastReplyItem, 0, len(answers))
	for _, a := range answers {
		text := red.Text(a.Text)
		items = append(items, lastReplyItem{Seq: a.Seq, Text: truncRunes(text, n), Chars: utf8.RuneCountInString(text), Check: readCheck(text)})
	}
	k := len(items) - 1
	return items[max(0, k-maxEarlierReplies):k], &items[k], nil
}

type threadStatus struct {
	threadItem
	Kind      string   `json:"kind"`
	Model     string   `json:"model,omitempty"`
	Labels    []string `json:"labels,omitempty"`
	CreatedAt int64    `json:"createdAt"`
	URL       string   `json:"url"`
}

func (s *Service) toolGetThreadStatus(ctx context.Context, c toolCtx) (any, error) {
	var a struct {
		ThreadID string `json:"threadId"`
	}
	if err := decodeArgs(c.Args, &a); err != nil {
		return nil, err
	}
	row, err := s.resolveTarget(ctx, c.space, a.ThreadID)
	if err != nil {
		return nil, err
	}
	t, err := s.th.Get(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	red, err := s.readRedactor(ctx, c.reader(), t.ID)
	if err != nil {
		return nil, err
	}
	names, err := s.projectNames(ctx)
	if err != nil {
		return nil, err
	}
	schedIDs, err := s.scheduleIDs(ctx)
	if err != nil {
		return nil, err
	}
	unconfirmed, err := s.unconfirmedReports(ctx, c.ThreadID)
	if err != nil {
		return nil, err
	}
	st := threadStatus{threadItem: newThreadItem(t, red, names, schedIDs), Kind: threads.KindWork, CreatedAt: t.CreatedAt, URL: s.threadURL(t.ID)}
	st.UnconfirmedReport = unconfirmed[t.ID]
	if t.Model != nil {
		st.Model = red.Text(t.Model.Provider + "/" + t.Model.ID)
	}
	for _, l := range t.Labels {
		st.Labels = append(st.Labels, red.Text(l))
	}
	if st.Detail, err = s.threadDetail(ctx, t, row, red, maxReportRunes); err != nil {
		return nil, err
	}
	refs, err := s.st.Reader().ListThreadPullRefs(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	for i, p := range t.Pulls { // 与 st.Detail.Pulls 一一对应；那边的仓库名已脱敏，不能用来匹配
		for _, r := range refs {
			if r.RepoFullName == p.Repo && r.Number == p.Number {
				st.Detail.Pulls[i].HeadRef, st.Detail.Pulls[i].BaseRef = red.Text(r.HeadRef), red.Text(r.BaseRef)
			}
		}
	}
	return st, nil
}
