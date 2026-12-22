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
	seq, err := uriSeq(q, "seq")
	if err != nil {
		return "", err
	}
	offset, err := uriInt(q, "offset")
	if err != nil {
		return "", err
	}
	if err := checkReadArgs(seq, around, before, int(offset)); err != nil {
		return "", err
	}
	red, err := s.readRedactor(ctx, caller, t.ID)
	if err != nil {
		return "", err
	}
	visible, err := s.messageText(ctx, t, red)
	if err != nil {
		return "", err
	}
	var page readPage
	if seq != nil {
		page, err = s.readSegment(ctx, t, *seq, int(offset), visibleMessage, visible)
	} else {
		page, err = s.readMessages(ctx, t, n, around, before, visible)
	}
	if err != nil {
		return "", err
	}
	return uriSendHint(caller, t.ID) + "\n" + readText(t, readTitle(red, t.Title), page, uriRef(t.ID), around != nil), nil
}

// uriSendHint 是读取结果前的一行说明：怎样联系这条线程、怎样往前翻（不含不可信文本）。
func uriSendHint(caller db.Thread, id string) string {
	page := "Older messages: thread://" + id + "?beforeSeq=<seq>; more at once: ?tail=<n> (max " + strconv.Itoa(maxReadTail) + "); the rest of a long message: ?seq=<seq>&offset=<n>."
	if caller.Kind == threads.KindWork {
		return "Thread " + id + ". To message it: `oryn thread send " + id + " \"<message>\"`. " + page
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

// mentionableThreads 是调用方能提及、也就读得到的线程，在 uriTarget 的读取范围之内：工作线程同 thread.list
// （pullCandidates）；Space 协调者列本 Space 与 Space 所属项目的非 runner 工作线程（它读得到任一非 runner 工作线程，
// 候选只取与它相关的这两类）；全局助手列全部工作线程，其它 Bot 列它派出的。
// 都不含已归档的线程与协调对话。先按 q 过滤标题（不区分大小写，空 = 不过滤）、按最近活动排序（不看置顶），再取前
// maxThreadList 条，所以再旧的线程也能按标题搜到。
func (s *Service) mentionableThreads(ctx context.Context, caller db.Thread, q string) ([]uriThread, error) {
	if caller.Kind == threads.KindWork {
		sc, err := s.scopeOf(ctx, caller)
		if err != nil {
			return nil, err
		}
		return s.pullableItems(ctx, sc, q)
	}
	if caller.Kind == threads.KindSpace {
		return s.spaceMentionable(ctx, derefStr(caller.SpaceID), q)
	}
	f := threads.ListFilter{}
	if bot := s.threadBotID(ctx, caller.ID); bot != bots.PrimaryID {
		f.OriginBot = bot
	}
	return s.coordMentionable(ctx, false, q, f)
}

// spaceMentionable 是 Space 协调者的候选：本 Space 的工作线程，加上 Space 所属项目的工作线程（Space 没有项目时只有前者）。
func (s *Service) spaceMentionable(ctx context.Context, spaceID, q string) ([]uriThread, error) {
	if spaceID == "" {
		return nil, errf(CodeForbidden, "space coordinator has no space")
	}
	sp, err := s.st.Q.GetSpace(ctx, spaceID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errf(CodeForbidden, "space %s no longer exists", spaceID)
	}
	if err != nil {
		return nil, err
	}
	filters := []threads.ListFilter{{Space: spaceID}}
	if sp.ProjectID != nil && *sp.ProjectID != "" {
		filters = append(filters, threads.ListFilter{Project: *sp.ProjectID})
	}
	return s.coordMentionable(ctx, true, q, filters...)
}

// pullableItems 是 pullableIn 的结果写成 `thread://` 列表项。
func (s *Service) pullableItems(ctx context.Context, sc pullScope, q string) ([]uriThread, error) {
	list, err := s.pullableIn(ctx, sc, q)
	if err != nil {
		return nil, err
	}
	items := make([]uriThread, 0, len(list))
	for _, r := range list {
		t := r.Thread
		at := t.UpdatedAt
		if t.LastMessageAt != nil {
			at = *t.LastMessageAt
		}
		items = append(items, uriThread{URL: "thread://" + t.ID, Title: t.Title, State: t.State, Relation: r.Relation, UpdatedAt: at})
	}
	return items, nil
}

// coordMentionable 是协调对话（Space 协调者、全局助手、其它 Bot）的候选：filters 各自筛出的工作线程的并集（按 id 去重），
// space 时去掉 runner 线程。
func (s *Service) coordMentionable(ctx context.Context, space bool, q string, filters ...threads.ListFilter) ([]uriThread, error) {
	items := []uriThread{}
	seen := map[string]bool{}
	var list []apigen.Thread
	for _, f := range filters {
		part, err := s.th.List(ctx, f)
		if err != nil {
			return nil, err
		}
		list = append(list, part...)
	}
	for _, t := range list {
		if seen[t.ID] || !titleMatches(t.Title, q) {
			continue
		}
		seen[t.ID] = true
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
	return uriIDs(items), nil
}

// NewThreadMention 是首页输入框将要新建的对话（`GET mentionable-threads`）。
type NewThreadMention struct {
	// Assistant：新建全局助手（主 Bot）的对话；其余字段不看
	Assistant bool
	// ProjectID：工作线程所属项目（空 = 不属于项目）
	ProjectID string
	// LinkedProjectIDs：新 orb 将要挂载的关联项目（M53）；只认 ProjectID 的未归档关联，其余忽略
	LinkedProjectIDs []string
}

// NewThreadMentionable 是首页输入框 `@` 线程作用域的候选：按将要创建的对话算出的 mentionableThreads，所以选中的线程
// 在对话建好后读得到。全局助手同其对话（全部工作线程）；工作线程由主人在首页新建，没有父线程、不在全自动 orb 上、不属于
// Space，可提及同项目与所挂关联项目的线程。复用已有 orb 的执行位置（box、runner）不传挂载，只列同项目的线程（保守子集）。
func (s *Service) NewThreadMentionable(ctx context.Context, p NewThreadMention, q string) ([]string, error) {
	q = strings.TrimSpace(q)
	if p.Assistant {
		items, err := s.coordMentionable(ctx, false, q, threads.ListFilter{})
		if err != nil {
			return nil, err
		}
		return uriIDs(items), nil
	}
	sc := pullScope{c: db.Thread{Kind: threads.KindWork}}
	if p.ProjectID != "" {
		sc.c.ProjectID = &p.ProjectID
		if len(p.LinkedProjectIDs) > 0 {
			links, err := s.st.Q.ListProjectLinks(ctx, p.ProjectID)
			if err != nil {
				return nil, err
			}
			for _, l := range links {
				if l.ArchivedAt == nil && slices.Contains(p.LinkedProjectIDs, l.LinkedProjectID) {
					sc.mounts = append(sc.mounts, l.LinkedProjectID)
				}
			}
		}
	}
	items, err := s.pullableItems(ctx, sc, q)
	if err != nil {
		return nil, err
	}
	return uriIDs(items), nil
}

// uriIDs 取列表项的线程 id。
func uriIDs(items []uriThread) []string {
	ids := make([]string, len(items))
	for i, it := range items {
		ids[i] = strings.TrimPrefix(it.URL, "thread://")
	}
	return ids
}

// listThreadURI 列出调用方可读的线程（mentionableThreads 的前 maxURIList 条）。
func (s *Service) listThreadURI(ctx context.Context, caller db.Thread) (string, error) {
	items, err := s.mentionableThreads(ctx, caller, "")
	if err != nil {
		return "", err
	}
	items = items[:min(len(items), maxURIList)]
	for i, id := range uriIDs(items) {
		red, err := s.readRedactor(ctx, caller, id)
		if err != nil {
			return "", err
		}
		items[i].Title = readTitle(red, items[i].Title)
	}
	return "Threads this conversation can read (read one with its url).\n" + wrapUntrusted("", map[string]any{"threads": items}), nil
}

// contactTarget 是 orb 内 thread.send / thread.get（`oryn thread send / show / wait`）的目标校验，范围同 threadRelation：
// 父线程、子线程、同项目、同 Space 与本 orb 挂载了其仓库的项目的工作线程（全自动 orb 上的线程只与亲属互通）。跑在 runner
// 上的线程只有亲属能联系：平级不向主人机器上的 agent 下指令。
func (s *Service) contactTarget(ctx context.Context, caller db.Thread, targetID string) (db.Thread, error) {
	t, err := s.contactThread(ctx, targetID)
	if err != nil {
		return db.Thread{}, err
	}
	if err := s.checkContact(ctx, caller, t); err != nil {
		return db.Thread{}, err
	}
	return t, nil
}

// contactThread 取联系目标；不存在时同「不可联系」（不泄露 id 是否存在）。
func (s *Service) contactThread(ctx context.Context, targetID string) (db.Thread, error) {
	t, err := s.st.Q.GetThread(ctx, targetID)
	if errors.Is(err, sql.ErrNoRows) {
		return db.Thread{}, errContactDenied
	}
	return t, err
}

// checkContact 是 contactTarget 对已取出的目标的校验。协调对话（全局助手、Bot、Space 协调者）不是工作线程：
// thread.send 只在回话窗口内能发给它（replies.go），这里给出怎样回它消息的说明。
func (s *Service) checkContact(ctx context.Context, caller, t db.Thread) error {
	if t.Kind != threads.KindWork {
		return errConversationContact
	}
	rel, err := s.threadRelation(ctx, caller, t)
	if err != nil {
		return err
	}
	switch rel {
	case "":
		return errContactDenied
	case apigen.ThreadRelationParent, apigen.ThreadRelationChild:
		return nil
	}
	runner, err := s.isRunnerThread(ctx, t)
	if err != nil {
		return err
	}
	if runner {
		return ctlErr(threads.CodeRunnerUnsupported, t.ID+" runs on a runner; only its parent and children can contact it")
	}
	return nil
}

var errContactDenied = ctlErr(CodeForbidden, "only threads of the same project or Space, of projects whose repositories this orb mounts, and this thread's parent and children, can be contacted")

var errConversationContact = ctlErr(CodeForbidden, "this is a Bot or Space conversation, not a work thread: its state cannot be read; "+
	"answer its messages in your reply (the final reply of the turn is delivered back to it automatically), "+
	"or `oryn thread reply` to it while your report to it is pending or within 24 hours after the report was delivered")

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
