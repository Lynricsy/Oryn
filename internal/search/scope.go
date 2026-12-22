package search

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"regexp"
	"strings"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 给 Space 协调者的搜索（M56）：只在一个范围内搜，正文先脱敏再截片段，并且不能靠「有没有命中」试探被遮住的内容。
// 与全局搜索（Search）分开写：范围进每一条查询，命中逐条核对，游标不带内部的时间与行 id。

const (
	ScopeDefaultLimit = 10
	ScopeMaxLimit     = 20
	// scopeCandidates 是一次搜索最多逐条核对的命中数。全短词查询另外只检查范围内最新的 shortScanBudget 条消息。
	scopeCandidates = 400
)

// Scope 是搜索范围：Space 的线程，加上它所属项目的线程（ProjectID 为 nil 时只有前者）；ThreadID 非空时只搜范围内的这一条。
type Scope struct {
	SpaceID   string
	ProjectID *string
	ThreadID  string
}

// Position 是一条已经返回过的命中，也是续接的游标：只用调用方本来就看得到的 id 与 seq。
type Position struct {
	ThreadID string
	Seq      int64
}

// ScopeParams 是一次范围内搜索的参数。AfterTS / BeforeTS 是 [after, before) 的毫秒时间（0 = 不限）；Next 非 nil 时从它之后续接。
type ScopeParams struct {
	Q        string
	Scope    Scope
	AfterTS  int64
	BeforeTS int64
	Next     *Position
	Limit    int
	// Mask 返回脱敏函数。取完候选之后总会调用恰好一次，有没有命中都一样：失败不透露命中情况，候选里引用的密钥也都已登记。
	Mask func(context.Context) (func(string) string, error)
	// Readable 返回线程当前活动分支上的条目 seq：回退后舍弃的消息仍在索引里，但打不开，不返回。
	Readable func(ctx context.Context, threadID string) (map[int64]struct{}, error)
}

// ScopeHit 是一条命中；Snippet 截自脱敏后的正文。
type ScopeHit struct {
	Position
	Role    string
	TS      int64
	Snippet string
}

// ScopeResults 是一页命中，从新到旧。More：本页已满，之后可能还有（不表示一定有）。Incomplete：没查完（候选太多或超过时限，
// 不区分原因），没有命中也不代表没有。Indexing：旧消息还在建索引。
type ScopeResults struct {
	Hits       []ScopeHit
	More       bool
	Incomplete bool
	Indexing   bool
}

type scopeRow struct {
	ID       int64
	ThreadID string
	Seq      int64
	EntryID  string
	Ts       int64
	Role     string
}

// SearchScope 在范围内搜索。
func (s *Service) SearchScope(ctx context.Context, p ScopeParams) (ScopeResults, error) {
	qq, err := parseQuery(p.Q)
	if err != nil {
		return ScopeResults{}, err
	}
	limit := p.Limit
	if limit <= 0 {
		limit = ScopeDefaultLimit
	}
	limit = min(limit, ScopeMaxLimit)
	qctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	rows, cut, err := s.scopeRows(qctx, p, qq)
	var res ScopeResults
	if res.Incomplete = cut; s.expired(ctx, qctx, err) {
		rows, res.Incomplete, err = nil, true, nil
	}
	if err != nil {
		return ScopeResults{}, err
	}
	mask, err := p.Mask(ctx)
	if err != nil {
		return ScopeResults{}, err
	}
	if res.Indexing, err = s.Indexing(ctx); err != nil {
		return ScopeResults{}, err
	}
	branches := map[string]map[int64]struct{}{}
	readable := func(threadID string, seq int64) (bool, error) {
		seqs, ok := branches[threadID]
		if !ok {
			var err error
			if seqs, err = p.Readable(qctx, threadID); err != nil {
				return false, err
			}
			branches[threadID] = seqs
		}
		_, ok = seqs[seq]
		return ok, nil
	}
	for _, r := range rows {
		snippet, ok, err := s.scopeSnippet(qctx, p.Scope, r, qq.terms, mask, readable)
		if s.expired(ctx, qctx, err) {
			res.Incomplete = true
			break
		}
		if err != nil {
			return ScopeResults{}, err
		}
		if !ok {
			continue
		}
		res.Hits = append(res.Hits, ScopeHit{Position: Position{r.ThreadID, r.Seq}, Role: r.Role, TS: r.Ts, Snippet: snippet})
		if len(res.Hits) == limit {
			// 满页一律说「可能还有」：若剩下的全被遮住或打不开就说没有了，等于告诉调用方它们存在
			res.More, res.Incomplete = true, false
			break
		}
	}
	return res, nil
}

// expired 报告 err 是不是本次搜索的时限到了（而不是调用方取消）。
func (s *Service) expired(ctx, qctx context.Context, err error) bool {
	if err == nil || ctx.Err() != nil || !errors.Is(qctx.Err(), context.DeadlineExceeded) {
		return false
	}
	slog.Warn("search: 范围内搜索超过期限，只返回已查到的", "timeout", s.timeout)
	return true
}

// scopeRows 取原文匹配的候选，至多 candidates 条；cut 表示还有没取到或没检查的。
func (s *Service) scopeRows(ctx context.Context, p ScopeParams, qq query) (rows []scopeRow, cut bool, err error) {
	rq := s.st.Reader()
	cur := cursor{ts: math.MaxInt64, id: math.MaxInt64}
	if p.BeforeTS > 0 {
		cur.ts = p.BeforeTS - 1
	}
	if p.Next != nil {
		at, err := rq.SearchScopePosition(ctx, db.SearchScopePositionParams{
			HitThread: p.Next.ThreadID, HitSeq: p.Next.Seq, Thread: p.Scope.ThreadID, Space: &p.Scope.SpaceID, Project: p.Scope.ProjectID,
		})
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, invalid("cursor is no longer valid; search again without it")
		}
		if err != nil {
			return nil, false, err
		}
		if at.Ts <= cur.ts {
			cur = cursor{at.Ts, at.ID}
		}
	}
	short, err := json.Marshal(append([]string{}, qq.short...))
	if err != nil {
		return nil, false, err
	}
	limit := int64(s.candidates + 1)
	if len(qq.long) > 0 {
		rs, err := rq.SearchScopeMatches(ctx, db.SearchScopeMatchesParams{
			Match: strings.Join(qq.long, " AND "), Short: string(short), BeforeTs: cur.ts, BeforeID: cur.id, AfterTs: p.AfterTS,
			Thread: p.Scope.ThreadID, Space: &p.Scope.SpaceID, Project: p.Scope.ProjectID, Limit: limit,
		})
		if err != nil {
			return nil, false, err
		}
		for _, r := range rs {
			rows = append(rows, scopeRow(r))
		}
	} else {
		rs, err := rq.SearchScopeShortMatches(ctx, db.SearchScopeShortMatchesParams{
			Short: string(short), BeforeTs: cur.ts, BeforeID: cur.id, AfterTs: p.AfterTS, Scan: int64(s.shortScan),
			Thread: p.Scope.ThreadID, Space: &p.Scope.SpaceID, Project: p.Scope.ProjectID, Limit: limit,
		})
		if err != nil {
			return nil, false, err
		}
		for _, r := range rs {
			rows = append(rows, scopeRow(r))
		}
		beyond, err := rq.SearchScopeBeyondScan(ctx, db.SearchScopeBeyondScanParams{
			BeforeTs: cur.ts, BeforeID: cur.id, AfterTs: p.AfterTS, Scan: int64(s.shortScan),
			Thread: p.Scope.ThreadID, Space: &p.Scope.SpaceID, Project: p.Scope.ProjectID,
		})
		if err != nil {
			return nil, false, err
		}
		cut = beyond > 0
	}
	if len(rows) > s.candidates {
		rows, cut = rows[:s.candidates], true
	}
	return rows, cut, nil
}

// scopeSnippet 核对一条候选并给出片段；ok 为假时不返回它。
func (s *Service) scopeSnippet(ctx context.Context, sc Scope, r scopeRow, terms [][]rune, mask func(string) string,
	readable func(string, int64) (bool, error)) (snippet string, ok bool, err error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	if ok, err := readable(r.ThreadID, r.Seq); err != nil || !ok {
		return "", false, err
	}
	rq := s.st.Reader()
	if r.Ts > 0 {
		// fork 带过来的同一条消息只留范围内最早、且打得开的那份
		copies, err := rq.SearchScopeCopies(ctx, db.SearchScopeCopiesParams{
			EntryID: r.EntryID, Ts: r.Ts, Thread: sc.ThreadID, Space: &sc.SpaceID, Project: sc.ProjectID,
		})
		if err != nil {
			return "", false, err
		}
		for _, c := range copies {
			if c.ID == r.ID {
				break
			}
			if ok, err := readable(c.ThreadID, c.Seq); err != nil || ok {
				return "", false, err
			}
		}
	}
	body, err := rq.SearchScopeBody(ctx, db.SearchScopeBodyParams{
		ID: r.ID, HitThread: r.ThreadID, HitSeq: r.Seq, EntryID: r.EntryID, Ts: r.Ts,
		Thread: sc.ThreadID, Space: &sc.SpaceID, Project: sc.ProjectID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	snippet, ok = maskedSnippet(mask(body), terms)
	return snippet, ok, nil
}

// placeholderRe 是脱敏占位符（internal/redact）。
var placeholderRe = regexp.MustCompile(`\[REDACTED:[^\]]*\]`)

// maskedSnippet 从脱敏后的正文里截片段。每个词都必须仍出现在占位符以外的地方，否则 ok 为假：只落在被遮内容上的命中不能返回。
func maskedSnippet(masked string, terms [][]rune) (string, bool) {
	src := collapseSpace(masked)
	// 占位符换成等长的 NUL 再匹配，下标不变
	hay := foldRunes([]rune(placeholderRe.ReplaceAllStringFunc(src, func(p string) string {
		return strings.Repeat("\x00", len([]rune(p)))
	})))
	first := len(hay)
	for _, term := range terms {
		at := firstMatch(hay, [][]rune{term})
		if at < 0 {
			return "", false
		}
		first = min(first, at)
	}
	return cutSnippet([]rune(src), first), true
}
