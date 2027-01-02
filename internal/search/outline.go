package search

import (
	"context"
	"maps"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// outlineTextRunes 是目录里一次提问最多带的字数：只用来预览。
const outlineTextRunes = 240

// outlineFiles 是一次提问最多列出的改过的文件：只用来画图标、写名字。
const outlineFiles = 3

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
	editing := map[string]string{}   // 还没看到结果的改文件调用 → 参数里的路径
	touched := map[string]struct{}{} // 这一轮改过的文件
	var busy busyTime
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
				path, edits := editing[m.ResultOf]
				delete(editing, m.ResultOf)
				if len(res.Turns) == 0 || !edits && !m.Applied {
					continue
				}
				var files []string
				if edits { // 别的工具的结果也可能带 path
					files = m.LandedFiles()
				}
				if !m.Applied && m.Failed && len(files) == 0 {
					continue
				}
				if len(files) == 0 && path != "" {
					files = []string{path}
				}
				last := &res.Turns[len(res.Turns)-1]
				last.Edited = true
				for _, f := range files {
					touch(touched, last, f)
				}
				continue
			}
			maps.Copy(editing, m.EditCalls)
			if m.Owner && !asking {
				t := apigen.ThreadOutlineTurn{EntryID: r.EntryID, Seq: r.Seq, Text: clip(collapseSpace(m.Question), outlineTextRunes)}
				if r.Ts > 0 {
					t.At = &r.Ts
				}
				res.Turns = append(res.Turns, t)
				clear(touched)
			}
			asking = m.Owner
			if len(res.Turns) == 0 {
				continue
			}
			last := &res.Turns[len(res.Turns)-1]
			if ms := busy.step(m, r.Ts); ms > 0 {
				last.TookMs = new(ms + deref(last.TookMs))
			}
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

// touch 记下这一轮改过的一个文件。结果里多是绝对路径，偶尔只有参数里的相对路径：对得上的算同一个。
func touch(seen map[string]struct{}, t *apigen.ThreadOutlineTurn, path string) {
	if _, ok := seen[path]; ok {
		return
	}
	for p := range seen {
		if strings.HasSuffix(p, "/"+path) || strings.HasSuffix(path, "/"+p) {
			return
		}
	}
	seen[path] = struct{}{}
	t.Files = new(len(seen))
	if len(t.Paths) < outlineFiles {
		t.Paths = append(t.Paths, path)
	}
}

// busyTime 数 agent 干活的时间：每条回复离上一条消息多久。停下来等下一句话的空档不算；回复还要接着调工具时来的插话，
// 前面那段仍算。
type busyTime struct {
	at      int64
	working bool
}

func (b *busyTime) step(m transcript.Talk, ts int64) (ms int64) {
	if b.at > 0 && ts > b.at && (m.Role == "assistant" || b.working) {
		ms = ts - b.at
	}
	if ts > 0 {
		b.at = ts
	}
	b.working = m.Role == "assistant" && m.StopReason == "toolUse"
	return ms
}

func deref(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

func clip(s string, runes int) string {
	if utf8.RuneCountInString(s) <= runes {
		return s
	}
	return string([]rune(s)[:runes])
}
