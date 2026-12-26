package search

import (
	"context"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// findPage 是对话内查找一次读进内存的正文条数。
const findPage = 200

// markers 去掉行内 Markdown 记号：网页上看到的「foo bar」在正文里可能是「foo **bar**」。
var markers = strings.NewReplacer("*", "", "`", "")

// FindInThread 在一个线程里逐字查找：返回活动分支上正文含有 q 的全部消息，按 seq 升序。
// 线程不存在时返回 sql.ErrNoRows。
func (s *Service) FindInThread(ctx context.Context, threadID, q string) (apigen.ThreadFindResults, error) {
	res := apigen.ThreadFindResults{Hits: []apigen.ThreadFindHit{}}
	q = collapseSpace(q)
	if q == "" {
		return res, invalid("q 不能为空")
	}
	if utf8.RuneCountInString(q) > MaxQueryRunes {
		return res, invalid("q 不能超过 200 个字符")
	}
	needle := foldRunes([]rune(q))
	qctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	rq := s.st.Reader()
	head, err := rq.GetThreadEntryCursor(qctx, threadID)
	if err != nil {
		return res, s.queryErr(ctx, qctx, err)
	}
	links, err := s.st.MainBranchLinks(qctx, threadID, math.MaxInt64)
	if err != nil {
		return res, s.queryErr(ctx, qctx, err)
	}
	// 回退后舍弃的消息仍在索引里，但对话里看不到
	branch := map[int64]struct{}{}
	for _, e := range transcript.ActiveBranch(links, head.LeafEntryID) {
		branch[e.Seq] = struct{}{}
	}
	for after := int64(0); ; {
		rows, err := rq.ListThreadSearchBodies(qctx, db.ListThreadSearchBodiesParams{ThreadID: threadID, AfterSeq: after, Limit: findPage})
		if err != nil {
			return res, s.queryErr(ctx, qctx, err)
		}
		for _, r := range rows {
			after = r.Seq
			if _, ok := branch[r.Seq]; ok && containsText(r.Body, needle) {
				res.Hits = append(res.Hits, apigen.ThreadFindHit{EntryID: r.EntryID, Seq: r.Seq})
			}
		}
		if len(rows) < findPage {
			break
		}
	}
	if res.Indexing, err = s.Indexing(qctx); err != nil {
		return res, s.queryErr(ctx, qctx, err)
	}
	return res, nil
}

// containsText 报告正文（原样，或去掉行内记号后）是否含有 needle（已折叠）。
func containsText(body string, needle []rune) bool {
	has := func(s string) bool {
		return firstMatch(foldRunes([]rune(collapseSpace(s))), [][]rune{needle}) >= 0
	}
	if has(body) {
		return true
	}
	plain := markers.Replace(body)
	return len(plain) != len(body) && has(plain)
}
