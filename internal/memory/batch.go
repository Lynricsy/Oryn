package memory

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode"
)

// 升级前留下的多条写入任务。Hindsight 并发处理一个任务里的多份 document：其中一份的请求被推迟，任务就改回排队，其余几份却还在
// 陆续发请求，而这时按「正在跑哪些任务」已经认不出它们。所以：
//   - 网关从此每份 document 提交一个任务（见 gateway.go 的 retain）；
//   - 旧的多条任务从第一个请求起就拦住，长期推迟，永远走不到抽取之后的嵌入与整理；停下之后由后台循环清掉，内容不再写入；
//   - 还有这样的任务、或有内容不能外发时，抽取请求必须能对上某个正在跑的单份任务的会话、上下文与原文，或带着 orynd
//     正在写的那条全局记忆的记号才放行，对不上的一律推迟。不靠等待多久来判断。

const (
	// writeMark 是全局写入在 metadata 里的一次性记号，Hindsight 把它原样写进这次写入的每个抽取请求。
	writeMark = "oryn_write"
	// batchHoldSeconds 是旧的多条任务每次推迟的时长。
	batchHoldSeconds = 365 * 24 * 3600
	// extractHead、extractBody 是 Hindsight 抽取请求的开头与原文前的标记（fact_extraction.py `_build_user_message`）。
	extractHead = "Extract facts from the following chunk."
	extractBody = "\n\nContent:\n"
	// extractAfter 是原文之后、下一块片段的开头。
	extractAfter = "\n\nAFTER THIS CHUNK ("
)

// extractTails 是原文之后可能出现的固定段落的开头。
var extractTails = []string{"Extract facts ONLY from what the Content says.", "Extract only what the extraction instructions above ask for.", "Write each fact in ", "Return valid json only."}

// errBatchHeld 表示内容还在一个扣住、还没清掉的旧任务里。
var errBatchHeld = errors.New("还在旧版本留下的任务里：不会发出，那个任务清掉后会接着删除")

// eachBatch 对处于 statuses 的每个旧的多条任务调用 fn。
func (s *Service) eachBatch(ctx context.Context, c adminClient, statuses []string, fn func(o hsOp, status string, f opFacts)) error {
	for _, status := range statuses {
		ops, err := c.listOps(ctx, status)
		if statusOf(err) == http.StatusNotFound { // 还没有 bank
			return nil
		}
		if err != nil {
			return err
		}
		for _, o := range ops {
			if o.Type != "retain" {
				continue
			}
			f, err := s.facts(ctx, c, o)
			if errors.Is(err, errNoPayload) {
				continue
			}
			if err != nil {
				return err
			}
			if f.batch {
				fn(o, status, f)
			}
		}
	}
	return nil
}

// countBatches 数还有多少旧的多条任务；确认没有之后不再数，出口也不再为它们查 Hindsight。
func (s *Service) countBatches(ctx context.Context, c adminClient) error {
	if s.noBatches.Load() {
		return nil
	}
	found := map[string]bool{}
	// 排队的看两遍：任务会在两种状态之间来回，只看一遍可能两边都看不到。已放弃的也算：主人可以手动重试
	if err := s.eachBatch(ctx, c, []string{"pending", "processing", "pending", "failed", "cancelled"}, func(o hsOp, _ string, _ opFacts) {
		found[o.ID] = true
	}); err != nil {
		return err
	}
	s.batches.Store(int64(len(found)))
	s.noBatches.Store(len(found) == 0)
	return nil
}

// dropBatches 清掉旧的多条任务：主人决定放弃里面的内容。还在跑的等出口把它推迟之后再清；没清掉的由后台循环下一轮再试，
// 都清掉之后不再看。日志只写条数，不写内容。
func (s *Service) dropBatches(ctx context.Context, c adminClient) error {
	if s.noBatches.Load() {
		return nil
	}
	dropped, failed := 0, 0
	err := s.eachBatch(ctx, c, []string{"pending", "failed", "cancelled"}, func(o hsOp, status string, f opFacts) {
		switch err := s.dropWrite(ctx, c, o, status, f); {
		case err == nil:
			dropped++
		case !errors.Is(err, errQueued):
			failed++
		}
	})
	if dropped > 0 || failed > 0 {
		slog.Info("清掉旧版本留下的批量写入", "dropped", dropped, "failed", failed)
	}
	return err
}

// extracts 报告请求是不是一次抽取。
func extracts(body []byte) bool {
	return strings.Contains(userText(body), extractHead)
}

// fromWrites 报告抽取请求里的原文是否完整来自 ops 里某个任务的内容；认不出格式、读不到任务时都算不是。
func (s *Service) fromWrites(ctx context.Context, c adminClient, ops []string, body []byte) bool {
	text := userText(body)
	parts := extracted(text)
	if len(parts) == 0 {
		return false
	}
	for _, id := range ops {
		var op struct {
			Payload struct {
				Contents []struct {
					Content  string `json:"content"`
					Context  string `json:"context"`
					Metadata struct {
						Session string `json:"session_id"`
					} `json:"metadata"`
				} `json:"contents"`
			} `json:"task_payload"`
		}
		if c.plain().call(ctx, http.MethodGet, c.root()+"/operations/"+url.PathEscape(id)+"?include_payload=true", nil, &op) != nil {
			continue
		}
		for _, it := range op.Payload.Contents {
			if marked(text, it.Context, "session_id", it.Metadata.Session) && contains(it.Content, parts) {
				return true
			}
		}
	}
	return false
}

// fromGlobal 报告抽取请求是否来自 orynd 正在写的一条全局记忆：只认这次写入的一次性记号，不看正文。
func (s *Service) fromGlobal(body []byte) (found bool) {
	text := userText(body)
	s.globals.Range(func(k, about any) bool {
		found = marked(text, about.(string), writeMark, k.(string))
		return !found
	})
	return found
}

// marked 报告抽取请求的开头是不是「上下文 about，紧接着 metadata 里的 key: val」。只认这个固定位置：正文、相邻块或别的上下文里
// 写着同样的字不算。格式照 Hindsight 1.3.2 的 `_build_user_message`；对不上时一律推迟，所以升级 Hindsight 要重新核对（见 batch_test.go）。
func marked(text, about, key, val string) bool {
	_, text, _ = strings.Cut(text, extractHead)
	_, text, _ = strings.Cut(text, "\nContext: ")
	if about == "" {
		about = "none"
	}
	return val != "" && strings.HasPrefix(text, about+"\nMetadata:\n  "+key+": "+val+"\n")
}

// contains 报告 content 里有没有全部 parts（见 extracted）。
func contains(content string, parts []string) bool {
	text := letters(content)
	return !slices.ContainsFunc(parts, func(p string) bool { return !strings.Contains(text, p) })
}

// extracted 取出抽取请求里来自 document 的各段文字：这一块，以及前后相邻块的片段。格式不符时返回 nil。
func extracted(msg string) []string {
	_, msg, ok := strings.Cut(msg, extractHead)
	if !ok {
		return nil
	}
	head, chunk, ok := strings.Cut(msg, extractBody)
	if !ok {
		return nil
	}
	var parts []string
	near := func(s string) {
		for {
			_, rest, ok := strings.Cut(s, "\n<<<\n")
			if !ok {
				return
			}
			var in string
			if in, s, ok = strings.Cut(rest, "\n>>>"); !ok {
				in = rest
			}
			if in = letters(in); in != "" {
				parts = append(parts, in)
			}
		}
	}
	near(head)
	// 从后往前去掉固定段落；去不掉的留在原文里，对不上就不放行
	for fixed := true; fixed; {
		fixed = false
		i := strings.LastIndex(chunk, "\n\n")
		for _, t := range extractTails {
			if i >= 0 && strings.HasPrefix(chunk[i+2:], t) {
				chunk, fixed = chunk[:i], true
				break
			}
		}
	}
	if i := strings.LastIndex(chunk, extractAfter); i >= 0 && strings.HasSuffix(chunk, "\n>>>") {
		near(chunk[i:])
		chunk = chunk[:i]
	}
	return append(parts, letters(chunk))
}

// letters 只留字母与数字：换行、缩进、引号这类变化不影响比对。
func letters(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, s)
}

// userText 取对话请求里 user 消息的文字。
func userText(body []byte) string {
	var req struct {
		Messages []struct {
			Role    string `json:"role"`
			Content any    `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal(body, &req) != nil {
		return ""
	}
	var b strings.Builder
	for _, m := range req.Messages {
		if m.Role != "user" {
			continue
		}
		switch c := m.Content.(type) {
		case string:
			b.WriteString(c)
		case []any:
			for _, p := range c {
				if o, ok := p.(map[string]any); ok {
					if t, ok := o["text"].(string); ok {
						b.WriteString(t)
					}
				}
			}
		}
	}
	return b.String()
}
