package search

import (
	"context"
	"math"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// outlineTextRunes 是目录里一次提问最多带的字数：只用来预览。
const outlineTextRunes = 240

// ThreadOutline 列出活动分支上主人的每一次提问，按 seq 升序。连着发的几条算一次，取第一条；别的线程、定时任务等
// 自动发来的消息不算提问，也不出现在结果里。线程不存在时返回 sql.ErrNoRows。
func (s *Service) ThreadOutline(ctx context.Context, threadID string) (apigen.ThreadOutline, error) {
	res := apigen.ThreadOutline{Turns: []apigen.ThreadOutlineTurn{}}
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
	branch := map[int64]struct{}{}
	for _, e := range transcript.ActiveBranch(links, head.LeafEntryID) {
		branch[e.Seq] = struct{}{}
	}
	asking := false
	editing := map[string]struct{}{} // 还没看到结果的改文件调用
	for after := int64(0); ; {
		rows, err := rq.ListThreadTalkPayloads(qctx, db.ListThreadTalkPayloadsParams{ThreadID: threadID, AfterSeq: after, Limit: findPage})
		if err != nil {
			return res, s.queryErr(ctx, qctx, err)
		}
		for _, r := range rows {
			// 解析正文也算在期限里；调用方已经走了就停
			if err := qctx.Err(); err != nil {
				return res, s.queryErr(ctx, qctx, err)
			}
			after = r.Seq
			if _, ok := branch[r.Seq]; !ok {
				continue
			}
			m, ok := transcript.TalkOf(transcript.Entry{Seq: r.Seq, EntryID: r.EntryID, Type: "message", Payload: r.Payload})
			if !ok {
				continue
			}
			if m.Role == "toolResult" {
				if _, edits := editing[m.ResultOf]; len(res.Turns) > 0 && (m.Applied || edits && !m.Failed) {
					res.Turns[len(res.Turns)-1].Edited = true
				}
				delete(editing, m.ResultOf)
				continue
			}
			for _, id := range m.EditCalls {
				editing[id] = struct{}{}
			}
			if m.Owner && !asking {
				t := apigen.ThreadOutlineTurn{EntryID: r.EntryID, Seq: r.Seq, Text: clip(collapseSpace(m.Question), outlineTextRunes)}
				if r.Ts > 0 {
					t.At = &r.Ts
				}
				res.Turns = append(res.Turns, t)
			}
			asking = m.Owner
			if len(res.Turns) == 0 {
				continue
			}
			last := &res.Turns[len(res.Turns)-1]
			last.Chars += int64(m.Chars)
			if m.Role == "assistant" {
				// 只看这一轮最后一条回复：中途出错、之后接着做完的不算
				last.Stopped = nil
				if m.StopReason == "error" || m.StopReason == "aborted" {
					stopped := apigen.ThreadOutlineTurnStopped(m.StopReason)
					last.Stopped = &stopped
				}
			}
		}
		if len(rows) < findPage {
			return res, nil
		}
	}
}

func clip(s string, runes int) string {
	if utf8.RuneCountInString(s) <= runes {
		return s
	}
	return string([]rune(s)[:runes])
}
