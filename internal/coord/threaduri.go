package coord

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// thread:// 的读取（见 threads/threaduri.go 与 docs/protocol.md「线程提及」）。读取范围沿用各类对话原有的规则，
// 不因提及而放宽：
// - 工作线程：与 thread.pull 相同（父线程、子线程、同项目、同 Space；全自动 orb 上的只与亲属互通；runner 线程不作目标）；
// - Space 协调者：与 read_thread 相同（任一非 runner 的工作线程）；
// - 全局助手与各 Bot：与 read_thread 相同（任一线程）。

// maxURIList 是 `thread://` 列出的线程上限。
const maxURIList = 50

// ReadThreadURI 实现 threads.Coordinator。
func (s *Service) ReadThreadURI(ctx context.Context, r threads.ThreadURIRequest) threads.ThreadURIResult {
	text, err := s.readThreadURI(ctx, r)
	if err != nil {
		return threads.ThreadURIResult{Content: errCode(err) + ": " + errMessage(err), IsError: true}
	}
	return threads.ThreadURIResult{Content: text}
}

func (s *Service) readThreadURI(ctx context.Context, r threads.ThreadURIRequest) (string, error) {
	u, err := url.Parse(r.URL)
	if err != nil || !strings.EqualFold(u.Scheme, "thread") {
		return "", errf(CodeInvalid, "not a thread:// URL")
	}
	caller, err := s.st.Q.GetThread(ctx, r.ThreadID)
	if err != nil {
		return "", err
	}
	id := strings.Trim(u.Host+u.Path, "/")
	if id == "" {
		return s.listThreadURI(ctx, caller)
	}
	if len(id) > 2 && (id[0] == 't') && id[1] == '-' {
		// URL 的主机部分可能被规范成小写；线程 id 只有前缀是大写
		id = "T" + id[1:]
	}
	t, err := s.uriTarget(ctx, caller, id)
	if err != nil {
		return "", err
	}
	q := u.Query()
	tail, err := uriInt(q, "tail")
	if err != nil {
		return "", err
	}
	n := defaultReadTail
	if tail > 0 {
		n = int(min(tail, maxReadTail))
	}
	before, err := uriSeq(q, "beforeSeq")
	if err != nil {
		return "", err
	}
	around, err := uriSeq(q, "aroundSeq")
	if err != nil {
		return "", err
	}
	if before != nil && around != nil {
		return "", errf(CodeInvalid, "give aroundSeq or beforeSeq, not both")
	}
	msgs, err := s.readMessages(ctx, t, n, around, before)
	if err != nil {
		return "", err
	}
	v := map[string]any{
		"thread":   map[string]any{"id": t.ID, "title": t.Title, "state": t.State, "kind": t.Kind},
		"messages": msgs,
	}
	return uriSendHint(caller, t.ID) + "\n" + wrapUntrusted(t.ID, v), nil
}

// uriSendHint 是读取结果前的一行说明：怎样联系这条线程、怎样往前翻（不含不可信文本）。
func uriSendHint(caller db.Thread, id string) string {
	page := "Older messages: thread://" + id + "?beforeSeq=<seq>; more at once: ?tail=<n> (max " + strconv.Itoa(maxReadTail) + ")."
	if caller.Kind == threads.KindWork {
		return "Thread " + id + ". To message it: `oryn thread send " + id + " \"<message>\"` (allowed when the owner mentioned it in this thread, or it is this thread's parent or child). " + page
	}
	return "Thread " + id + ". To message it: send_message with threadId " + id + ". " + page
}

// uriTarget 按调用方的种类校验读取目标（见文件头）。
func (s *Service) uriTarget(ctx context.Context, caller db.Thread, id string) (db.Thread, error) {
	switch caller.Kind {
	case threads.KindWork:
		t, err := s.st.Q.GetThread(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return db.Thread{}, errPullDenied
		}
		if err != nil {
			return db.Thread{}, err
		}
		if _, err := s.pullRelation(ctx, caller, t); err != nil {
			return db.Thread{}, err
		}
		return t, nil
	case threads.KindAssistant:
		return s.resolveReadTarget(ctx, id)
	default:
		return s.resolveTarget(ctx, id)
	}
}

// uriThread 是 `thread://` 列表的一项。
type uriThread struct {
	URL       string `json:"url"`
	Title     string `json:"title"`
	State     string `json:"state"`
	Relation  string `json:"relation,omitempty"`
	UpdatedAt int64  `json:"updatedAt"`
}

// mentionableThreads 是调用方能提及、也就读得到的线程，与 uriTarget 的读取范围一致：工作线程同 thread.list
// （pullCandidates）；Space 协调者列本 Space 的非 runner 工作线程；全局助手列全部工作线程，其它 Bot 列它派出的。
// 都不含已归档的线程与协调对话。先按 q 过滤标题（不区分大小写，空 = 不过滤）、按最近活动排序（不看置顶），再取前
// maxThreadList 条，所以再旧的线程也能按标题搜到。
func (s *Service) mentionableThreads(ctx context.Context, caller db.Thread, q string) ([]uriThread, error) {
	items := []uriThread{}
	if caller.Kind == threads.KindWork {
		list, err := s.pullCandidates(ctx, caller, q)
		if err != nil {
			return nil, err
		}
		for _, it := range list {
			items = append(items, uriThread{URL: "thread://" + it.ID, Title: it.Title, State: string(it.State),
				Relation: string(it.Relation), UpdatedAt: it.UpdatedAt})
		}
		return items, nil
	}
	f := threads.ListFilter{}
	space := caller.Kind == threads.KindSpace
	switch {
	case space:
		f.Space = derefStr(caller.SpaceID)
		if f.Space == "" {
			return nil, errf(CodeForbidden, "space coordinator has no space")
		}
	case s.threadBotID(ctx, caller.ID) != bots.PrimaryID:
		f.OriginBot = s.threadBotID(ctx, caller.ID)
	}
	list, err := s.th.List(ctx, f)
	if err != nil {
		return nil, err
	}
	for _, t := range list {
		if !titleMatches(t.Title, q) {
			continue
		}
		if space {
			// Space 协调者读不了 runner 线程（resolveTarget）
			runner, err := s.isRunnerThread(ctx, db.Thread{Cwd: t.Cwd, OrbID: t.OrbID})
			if err != nil {
				return nil, err
			}
			if runner {
				continue
			}
		}
		at := t.UpdatedAt
		if t.LastMessageAt != nil {
			at = *t.LastMessageAt
		}
		items = append(items, uriThread{URL: "thread://" + t.ID, Title: t.Title, State: string(t.State), UpdatedAt: at})
	}
	// threads.List 置顶在前；这里只按最近活动（同 pullCandidates 的 SQL 排序）
	slices.SortStableFunc(items, func(a, b uriThread) int {
		if c := cmp.Compare(b.UpdatedAt, a.UpdatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.URL, b.URL)
	})
	return items[:min(len(items), maxThreadList)], nil
}

// titleMatches：标题包含 q（不区分大小写）；q 为空时总是真。
func titleMatches(title, q string) bool {
	return q == "" || strings.Contains(strings.ToLower(title), strings.ToLower(q))
}

// MentionableThreads 对应 `GET threads/{id}/mentionable-threads`：输入框 `@` 线程作用域的候选（只给 id，网页从线程索引取标题），
// 范围同 mentionableThreads，选中后一定读得到。线程不存在 → not_found。
func (s *Service) MentionableThreads(ctx context.Context, threadID, q string) ([]string, error) {
	caller, err := s.getTarget(ctx, threadID)
	if err != nil {
		return nil, err
	}
	items, err := s.mentionableThreads(ctx, caller, strings.TrimSpace(q))
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(items))
	for i, it := range items {
		ids[i] = strings.TrimPrefix(it.URL, "thread://")
	}
	return ids, nil
}

// listThreadURI 列出调用方可读的线程（mentionableThreads 的前 maxURIList 条）。
func (s *Service) listThreadURI(ctx context.Context, caller db.Thread) (string, error) {
	items, err := s.mentionableThreads(ctx, caller, "")
	if err != nil {
		return "", err
	}
	items = items[:min(len(items), maxURIList)]
	return "Threads this conversation can read (read one with its url).\n" + wrapUntrusted("", map[string]any{"threads": items}), nil
}

// pullCandidates 是调用方可以 thread.pull（也是可以读）的线程，新的在前，至多 maxThreadList 条：SQL 在 LIMIT 之前就按 pull
// 规则排除 runner 与全自动 orb 上的平级线程（否则较新的禁入线程会把可取的挤出前 100 条），再逐个按 pullRelation 复核。
// q 非空时只留标题包含它的（不区分大小写）；为了在上限之前过滤，这时 SQL 不设上限，由这里数够为止。
func (s *Service) pullCandidates(ctx context.Context, c db.Thread, q string) ([]apigen.LinkCtlThreadListItem, error) {
	auto, err := s.automationThread(ctx, c)
	if err != nil {
		return nil, err
	}
	lim := int64(maxThreadList)
	if q != "" {
		lim = -1 // SQLite：LIMIT -1 = 不设上限
	}
	rows, err := s.st.Q.ListThreadPullCandidates(ctx, db.ListThreadPullCandidatesParams{ID: c.ID, ParentID: derefStr(c.ParentThreadID),
		Siblings: !auto, ProjectID: derefStr(c.ProjectID), SpaceID: derefStr(c.SpaceID), Lim: lim})
	if err != nil {
		return nil, err
	}
	out := []apigen.LinkCtlThreadListItem{}
	for _, t := range rows {
		if len(out) >= maxThreadList {
			break
		}
		if !titleMatches(t.Title, q) {
			continue
		}
		rel, err := s.pullRelation(ctx, c, t)
		var ce *link.CtlError
		if errors.As(err, &ce) {
			continue
		}
		if err != nil {
			return nil, err
		}
		at := t.UpdatedAt
		if t.LastMessageAt != nil {
			at = *t.LastMessageAt
		}
		out = append(out, apigen.LinkCtlThreadListItem{ID: t.ID, Title: t.Title, State: apigen.ThreadState(t.State),
			Relation: rel, UpdatedAt: at, URL: s.threadURL(t.ID)})
	}
	return out, nil
}

// contactTarget 是 orb 内 thread.send / thread.get 的目标校验：父线程、直接子线程，或主人在调用方线程里提及过、且在读取
// 范围内（pullRelation）的线程。
func (s *Service) contactTarget(ctx context.Context, caller db.Thread, targetID string) (db.Thread, error) {
	t, rerr := s.relative(ctx, caller, targetID)
	if rerr == nil {
		return t, nil
	}
	mentioned, err := s.st.Q.HasThreadMention(ctx, db.HasThreadMentionParams{ThreadID: caller.ID, TargetID: targetID})
	if err != nil {
		return db.Thread{}, err
	}
	if !mentioned {
		return db.Thread{}, errContactDenied
	}
	t, err = s.st.Q.GetThread(ctx, targetID)
	if errors.Is(err, sql.ErrNoRows) {
		return db.Thread{}, errContactDenied
	}
	if err != nil {
		return db.Thread{}, err
	}
	if _, err := s.pullRelation(ctx, caller, t); err != nil {
		return db.Thread{}, err
	}
	return t, nil
}

var errContactDenied = ctlErr(CodeForbidden, "only the thread's parent, the threads it started, and threads the owner mentioned in this thread can be contacted")

// uriInt 读一个可选的非负整数查询参数（缺省 0）。
func uriInt(q url.Values, key string) (int64, error) {
	v := q.Get(key)
	if v == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return 0, errf(CodeInvalid, "%s must be a non-negative integer", key)
	}
	return n, nil
}

// uriSeq 读一个可选的 seq 查询参数（没给时为 nil）。
func uriSeq(q url.Values, key string) (*int64, error) {
	if q.Get(key) == "" {
		return nil, nil
	}
	n, err := uriInt(q, key)
	if err != nil {
		return nil, err
	}
	return &n, nil
}
