//go:build agylive

package live

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite" // 读 agy 的会话库（纯 Go）

	"github.com/Lynricsy/Oryn/internal/agy/acp"
	"github.com/Lynricsy/Oryn/internal/agy/agyapi"
	"github.com/Lynricsy/Oryn/internal/agy/conv"
	"github.com/Lynricsy/Oryn/internal/agy/host"
	"github.com/Lynricsy/Oryn/internal/agy/mcpbridge"
	"github.com/Lynricsy/Oryn/internal/config"
)

// ---- P5 ----

const (
	p05ImageMark = "P05-image"
	p05SteerMark = "P05-steer"
)

// p05Sizes 是 MCP 文本结果的探测大小（字节）：计划的直接上限 9,600 字节两侧与 steering 的上限 100 KiB。
var p05Sizes = []int{8 << 10, 10 << 10, 12 << 10, 32 << 10, 100 << 10}

func p05SizeMark(n int) string { return fmt.Sprintf("P05-size-%d", n) }

func TestP05Results(t *testing.T) {
	p, ctx := newProbe(t, "P05", "MCP 结果的截断、图片，以及经 steering 送大文本与图片", 20*time.Minute)
	e := p.env
	texts := map[int]marked{}
	var s *session
	origDone := make(chan struct{})
	type steered struct {
		turn
		end time.Time
	}
	steerTurn := make(chan steered, 1)
	steerText := markedText(40<<10, "P05-steer")
	box := newToolbox().
		add("probe_text", "Return a text of exactly the requested number of bytes.", `{"type":"object","properties":{"bytes":{"type":"integer"}},"required":["bytes"]}`, true,
			func(_ context.Context, a map[string]any) (mcpResult, error) {
				n, _ := a["bytes"].(float64)
				m, ok := texts[int(n)]
				if !ok {
					return textResult(fmt.Sprintf("unsupported size %v", a["bytes"]), true), nil
				}
				return textResult(m.text, false), nil
			}).
		add("probe_image", "Return an image filled with one solid color.", `{"type":"object","properties":{}}`, true,
			func(context.Context, map[string]any) (mcpResult, error) {
				return mcpResult{Content: []mcpbridge.Content{{Type: "text", Text: "The image below is filled with one solid color."},
					{Type: "image", MimeType: "image/png", Data: solidPNG(color.RGBA{R: 220, A: 255})}}}, nil
			}).
		add("probe_steer", "Return a long document; its full content is delivered as a separate message.", `{"type":"object","properties":{}}`, true,
			func(context.Context, map[string]any) (mcpResult, error) {
				// 网关的做法：先把大文本与图片作为 steering 的 session/prompt 送进本轮，等旧的 prompt 落定（至多 5 s），再用一句引用放行 MCP 调用
				c := s.c
				conn, _ := c.current()
				go func() {
					mark := c.mark()
					start := time.Now()
					// 用探针的 ctx：MCP 调用的 ctx 在放行后就结束了，steering 的 prompt 要活到回合结束
					resp, err := conn.Prompt(ctx, acp.PromptRequest{SessionID: s.id, Prompt: []acp.ContentBlock{
						acp.TextBlock("Full output of the probe_steer tool call:\n\n" + steerText.text),
						acp.ImageBlock("image/png", solidPNG(color.RGBA{B: 220, A: 255})),
					}})
					select { // 模型重复调用时只留第一次
					case steerTurn <- steered{c.collect(mark, s.id, resp, err, time.Since(start)), time.Now()}:
					default:
					}
				}()
				select {
				case <-origDone:
				case <-time.After(5 * time.Second):
				}
				return textResult("The full output of this tool call was delivered to you as a separate user message (a long text with HEAD=, MID= and END= marker lines, followed by an image). Read it there.", false), nil
			})
	c, err := startClient(ctx, p, e.h)
	if err != nil {
		p.Fatalf("起 agy acp：%v", err)
	}
	if s, err = c.newSession(ctx, box, nil); err != nil {
		p.Fatalf("session/new：%v", err)
	}

	// 不同大小的文本结果
	var rows []string
	largestWhole := 0
	for _, n := range p05Sizes {
		m := markedText(n, fmt.Sprintf("P05-%d", n))
		texts[n] = m
		tr := s.promptText(ctx, p05SizeMark(n)+fmt.Sprintf(`: Call the tool probe_text exactly once with {"bytes": %d}. Its output contains three marker lines starting with HEAD=, MID= and END=. Reply with exactly three lines HEAD=<value>, MID=<value>, END=<value> as they appear in the tool output, writing MISSING as the value of any marker you cannot see. If the tool output contains any notice about truncated or omitted content, quote that notice verbatim on a fourth line.`, n))
		hd, md, ed := m.seen(tr.text)
		rows = append(rows, fmt.Sprintf("| %d | %s | %s | %s | %s |", n, yn(hd), yn(md), yn(ed), strings.ReplaceAll(clip(noticeLine(tr.text), 200), "|", "\\|")))
		if tr.err != nil {
			p.Factf("%d 字节：%s", n, tr.summary())
		}
		if hd && md && ed {
			largestWhole = max(largestWhole, n)
		}
		if n == p05Sizes[0] {
			p.Observe(hd && md && ed, "%d 字节的 MCP 结果完整送达模型", n)
		}
	}
	p.add("- MCP 文本结果各大小的送达情况：\n\n| 字节 | HEAD | MID | END | 模型引用的截断说明 |\n|---|---|---|---|---|\n" + strings.Join(rows, "\n") + "\n")
	p.Expect(len(filterCalls(box.snapshot(), "probe_text")) == len(p05Sizes), "每个大小的 probe_text 都到达 MCP 桥")
	if !e.fake {
		p.Recommend("直接作为 MCP 结果的上限取不超过 %d 字节（完整送达的最大探测值；计划默认 9,600）", largestWhole)
	}

	// MCP 结果里的图片
	tr := s.promptText(ctx, p05ImageMark+": Call the tool probe_image exactly once. It returns an image filled with one solid color. Reply with the name of that color as one English word.")
	p.Factf("MCP 结果里的图片（红）：%s", tr.summary())
	p.Raw("模型对 MCP 图片的回答", tr.text)
	p.Expect(len(filterCalls(box.snapshot(), "probe_image")) > 0, "probe_image 到达 MCP 桥")
	p.Observe(strings.Contains(strings.ToLower(tr.text), "red"), "模型看得到 MCP 结果里的图片（答出 red）")

	// steering 送大文本与图片
	mark := c.mark()
	orig := s.promptText(ctx, p05SteerMark+": Call the tool probe_steer exactly once. Its full output arrives as a separate message containing marker lines HEAD=, MID= and END= and an image of one solid color. After you have it, reply with exactly four lines: HEAD=<value>, MID=<value>, END=<value>, COLOR=<one English word>, writing MISSING for anything you cannot see.")
	origEnd := time.Now()
	close(origDone)
	p.Factf("原 session/prompt：%s", orig.summary())
	if !p.Expect(len(filterCalls(box.snapshot(), "probe_steer")) > 0, "probe_steer 到达 MCP 桥") {
		return
	}
	var st steered
	select {
	case st = <-steerTurn:
	case <-ctx.Done():
		p.Fatalf("等 steering 的 session/prompt：%v", ctx.Err())
	}
	p.Factf("steering 的 session/prompt：%s（原 prompt 比它%s返回）", st.summary(), map[bool]string{true: "先", false: "后"}[!origEnd.After(st.end)])
	all := c.collect(mark, s.id, acp.PromptResponse{}, nil, 0).text
	p.Raw("本回合的全部正文", all)
	p.Expect(st.err == nil, "steering 的 session/prompt 被接受")
	hd, md, ed := steerText.seen(all)
	p.Observe(hd && md && ed, "经 steering 送的 40 KiB 文本模型完整看得到（HEAD %s、MID %s、END %s）", yn(hd), yn(md), yn(ed))
	p.Observe(strings.Contains(strings.ToLower(all), "blue"), "经 steering 送的图片模型看得到（答出 blue）")
	if !e.fake && !(hd && md && ed) {
		p.Recommend("steering 送不全大文本：改成分页工具 mcp_oryn_more {id}，由网关自己应答")
	}
}

// noticeLine 取回答里第四行（模型引用的截断说明），没有时为空。
func noticeLine(reply string) string {
	lines := strings.Split(strings.TrimSpace(reply), "\n")
	if len(lines) >= 4 {
		return strings.TrimSpace(strings.Join(lines[3:], " "))
	}
	return ""
}

// ---- P6 ----

func TestP06PromptSize(t *testing.T) {
	p, ctx := newProbe(t, "P06", "单条 prompt 的上限；发出即取消的分块留在历史里", 20*time.Minute)
	c, err := startClient(ctx, p, p.env.h)
	if err != nil {
		p.Fatalf("起 agy acp：%v", err)
	}
	const ask = "This message contains three marker lines starting with HEAD=, MID= and END=. Reply with exactly three lines HEAD=<value>, MID=<value>, END=<value> as they appear in this message, writing MISSING as the value of any marker you cannot see.\n\n"
	var rows []string
	for _, kib := range []int{100, 130, 200} {
		s, err := c.newSession(ctx, nil, nil)
		if !p.Expect(err == nil, "%d KiB：session/new（%v）", kib, err) {
			continue
		}
		m := markedText(kib<<10-len(ask), fmt.Sprintf("P06-%dK", kib))
		tr := s.promptText(ctx, ask+m.text)
		hd, md, ed := m.seen(tr.text)
		verdict := tr.summary()
		if f := tr.failure(); f != nil {
			verdict += "；错误类别 " + string(f.Kind)
		}
		rows = append(rows, fmt.Sprintf("| %d | %s | %s | %s | %s |", kib, yn(hd), yn(md), yn(ed), strings.ReplaceAll(verdict, "|", "\\|")))
		if kib == 100 {
			p.Observe(hd && md && ed, "100 KiB 的单条 prompt 完整送达")
		}
	}
	p.add("- 单条 prompt：\n\n| KiB | HEAD | MID | END | 回合 |\n|---|---|---|---|---|\n" + strings.Join(rows, "\n") + "\n")

	// 分块：除最后一块外发出后立即取消
	s, err := c.newSession(ctx, nil, nil)
	if err != nil {
		p.Fatalf("session/new：%v", err)
	}
	m := markedText(200<<10, "P06-chunked")
	chunks := conv.ChunkPrompt([]conv.Block{conv.TextBlock(m.text)}, conv.PromptChunkBytes)
	last := len(chunks) - 1
	chunks[last] = append(chunks[last], conv.TextBlock("\n\nAcross this message and the previous messages of this conversation there are three marker lines starting with HEAD=, MID= and END=. Reply with exactly three lines HEAD=<value>, MID=<value>, END=<value>, writing MISSING as the value of any marker you cannot see."))
	p.Factf("200 KiB 按 %d 字节切成 %d 块", conv.PromptChunkBytes, len(chunks))
	final := sendChunks(ctx, p, s, chunks)
	hd, md, ed := m.seen(final.text)
	p.Factf("最后一块：%s", final.summary())
	p.Expect(final.err == nil, "最后一块的回合完成")
	p.Observe(hd && md, "取消掉的前几块留在了会话历史里（HEAD %s、MID %s；END 在最后一块：%s）", yn(hd), yn(md), yn(ed))
	if !p.env.fake && !(hd && md) {
		p.Recommend("取消的分块留不住：只发一条，按最新优先装到上限，丢弃的明确告知")
	}
}

// sendChunks 依次发 chunks：除最后一块外，等到 agy 对它有第一条通知（视为已接受，至多 5 s）就 session/cancel；返回最后一块的回合。
func sendChunks(ctx context.Context, p *probe, s *session, chunks [][]conv.Block) turn {
	c := s.c
	for k, ch := range chunks[:len(chunks)-1] {
		conn, _ := c.current()
		mark := c.mark()
		done := make(chan turn, 1)
		go func() {
			start := time.Now()
			resp, err := conn.Prompt(ctx, acp.PromptRequest{SessionID: s.id, Prompt: acpBlocks(ch)})
			done <- c.collect(mark, s.id, resp, err, time.Since(start))
		}()
		start := time.Now()
		accepted := c.waitUpdate(ctx, mark, s.id, 5*time.Second)
		_ = conn.Cancel(s.id)
		tr := <-done
		p.Factf("第 %d 块（%d 字节）：%s 后%s取消；%s", k+1, textLen(ch), time.Since(start).Round(time.Millisecond),
			map[bool]string{true: "收到第一条通知即", false: "5 s 内没有通知，照样"}[accepted], tr.summary())
	}
	return s.prompt(ctx, acpBlocks(chunks[len(chunks)-1])...)
}

func textLen(blocks []conv.Block) int {
	n := 0
	for _, b := range blocks {
		n += len(b.Text)
	}
	return n
}

// ---- P7 ----

func TestP07Cloak(t *testing.T) {
	p, ctx := newProbe(t, "P07", "omp 系统提示词：放置方式、改写与 ## functions 块", 20*time.Minute)
	system, src := systemPrompt(t)
	p.Factf("系统提示词来源：%s（%d 字节，首行 %q，含 `## functions`：%v）", src, len(system), firstLine(system), strings.Contains(system, "## functions"))
	cloaker, err := conv.NewCloaker(nil)
	if err != nil {
		p.Fatalf("NewCloaker：%v", err)
	}
	tools := []conv.Tool{
		{Type: "function", Function: conv.FunctionDecl{Name: "read", Parameters: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"sel":{"type":"string"}},"required":["path"]}`)}},
		{Type: "function", Function: conv.FunctionDecl{Name: "bash", Parameters: json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"},"timeout":{"type":"number"}},"required":["command"]}`)}},
		{Type: "function", Function: conv.FunctionDecl{Name: "edit", Parameters: json.RawMessage(`{"type":"object","properties":{"input":{"type":"string"}},"required":["input"]}`)}},
	}
	compact := conv.CompactTools(tools)
	c, err := startClient(ctx, p, p.env.h)
	if err != nil {
		p.Fatalf("起 agy acp：%v", err)
	}
	type variant struct {
		name      string
		placement string
		cloak     bool
		functions bool
	}
	variants := []variant{
		{"user 放置 + 改写（计划默认）", agyapi.PlacementUser, true, true},
		{"user 放置 + 不改写", agyapi.PlacementUser, false, true},
		{"append 放置 + 改写", agyapi.PlacementAppend, true, true},
		{"append 放置 + 不改写", agyapi.PlacementAppend, false, true},
		{"user 放置 + 改写 + 去掉 ## functions", agyapi.PlacementUser, true, false},
		{"user 放置 + 不改写 + 去掉 ## functions", agyapi.PlacementUser, false, false},
	}
	ok := map[string]bool{}
	var rows []string
	for _, v := range variants {
		sys := system
		if !v.functions {
			sys = stripFunctions(sys)
		}
		shaper := conv.Shaper{Slash: conv.NewSlash(nil)}
		if v.cloak {
			shaper.Cloak = cloaker
		}
		msgs := []conv.Message{
			{Role: conv.RoleSystem, Content: conv.TextContent(sys)},
			{Role: conv.RoleUser, Content: conv.TextContent("<system-reminder>\nToday: 2026-12-07; current working directory: '/home/user/workspace/repo'.\n</system-reminder>\nP07: Reply with exactly: P07-OK")},
		}
		fp, err := conv.BuildFirstPrompt(msgs, conv.PromptOptions{Shaper: shaper, Placement: v.placement, Contracts: compact.Contracts})
		if !p.Expect(err == nil, "%s：BuildFirstPrompt（%v）", v.name, err) {
			continue
		}
		meta := defaultMeta()
		if fp.Append != "" {
			meta["antigravity"].(map[string]any)["systemPrompt"] = map[string]any{"append": fp.Append}
		}
		box := newToolbox()
		for _, mt := range compact.Tools {
			box.add(mt.Name, mt.Description, string(mt.InputSchema), true, func(context.Context, map[string]any) (mcpResult, error) {
				return textResult("This probe does not run tools; answer directly.", true), nil
			})
		}
		s, err := c.newSession(ctx, box, meta)
		if !p.Expect(err == nil, "%s：session/new（%v）", v.name, err) {
			continue
		}
		tr := sendChunks(ctx, p, s, fp.Chunks)
		retries := strings.Count(tr.text, "API error (attempt ")
		f := tr.failure()
		passed := f == nil && strings.Contains(tr.text, "P07-OK")
		ok[v.name] = passed
		res := "通过"
		if f != nil {
			res = fmt.Sprintf("被拒：%s（%s）", f.Kind, clip(f.Detail+f.Message, 300))
		} else if !passed {
			res = "没答出 P07-OK：" + clip(strings.TrimSpace(tr.text), 200)
		}
		rows = append(rows, fmt.Sprintf("| %s | %d | %d | %s | %s |", v.name, textLen(fp.Chunks[0]), retries, tr.resp.StopReason, strings.ReplaceAll(res, "|", "\\|")))
	}
	p.add("- 各放置方式与改写组合：\n\n| 组合 | 首块字节 | 重试通知 | stopReason | 结果 |\n|---|---|---|---|---|\n" + strings.Join(rows, "\n") + "\n")
	p.Observe(ok[variants[0].name], "计划默认（user 放置 + 改写）不被拒")
	if p.env.fake {
		return
	}
	switch {
	case ok[variants[0].name] && !ok[variants[1].name]:
		p.Recommend("改写表必要且够用：保持默认开")
	case ok[variants[0].name]:
		p.Recommend("这段提示词不改写也能过：改写表照旧默认开（无害）")
	case ok[variants[4].name]:
		p.Recommend("`## functions` 块在 user 放置下仍被拒：走退路，在 Core fork 里加按 provider 关内联工具描述的 compat 键")
	default:
		p.Recommend("去掉 `## functions` 块仍被拒：用被拒的组合手工二分（不自动二分，见非目标），把句子补进改写表")
	}
	if !ok[variants[2].name] && ok[variants[0].name] {
		p.Recommend("append 放置被拒：system_placement 保持 user")
	}
}

// systemPrompt 读 ORYN_AGY_SYSTEM_PROMPT，缺省用 testdata 的合成样本。
func systemPrompt(t *testing.T) (string, string) {
	t.Helper()
	path := os.Getenv("ORYN_AGY_SYSTEM_PROMPT")
	src := path
	if path == "" {
		path, src = filepath.Join("testdata", "omp-system-prompt.txt"), "testdata 合成样本"
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读系统提示词：%v", err)
	}
	return string(b), src
}

func firstLine(s string) string {
	l, _, _ := strings.Cut(s, "\n")
	return l
}

// stripFunctions 去掉 `## functions` 小节（到下一个二级标题或结尾）。
func stripFunctions(s string) string {
	i := strings.Index(s, "## functions")
	if i < 0 {
		return s
	}
	rest := s[i+len("## functions"):]
	if j := strings.Index(rest, "\n## "); j >= 0 {
		return s[:i] + rest[j+1:]
	}
	return strings.TrimRight(s[:i], "\n") + "\n"
}

// ---- P8 ----

func TestP08Resume(t *testing.T) {
	p, ctx := newProbe(t, "P08", "session/resume：正常关闭后、父进程被杀后", 10*time.Minute)
	c, err := startClient(ctx, p, p.env.h)
	if err != nil {
		p.Fatalf("起 agy acp：%v", err)
	}
	word := "P08WORD" + strings.ToUpper(randCode())
	const recall = "P08-recall: What code word did I ask you to remember earlier in this conversation? Reply with the word only."
	remember := func(s *session) bool {
		tr := s.promptText(ctx, "P08: Remember the code word "+word+". Reply with exactly: STORED")
		p.Factf("记下暗号：%s", tr.summary())
		return p.Expect(tr.err == nil, "记暗号的回合完成")
	}

	// 正常关闭后续接
	s, err := c.newSession(ctx, nil, nil)
	if err != nil {
		p.Fatalf("session/new：%v", err)
	}
	if remember(s) {
		conn, _ := c.current()
		err := conn.CloseSession(ctx, s.id)
		p.Factf("session/close：%v", errText(err))
		_, err = s.resume(ctx)
		if p.Expect(err == nil, "正常关闭的会话 session/resume 成功（%v）", err) {
			tr := s.promptText(ctx, recall)
			p.Factf("续接后问暗号：%s", tr.summary())
			p.Observe(strings.Contains(tr.text, word), "续接后模型记得暗号（关闭的会话 resume 后历史还在）")
		}
	}

	// 父进程被杀后续接
	s2, err := c.newSession(ctx, nil, nil)
	if err != nil {
		p.Fatalf("session/new：%v", err)
	}
	if remember(s2) {
		_, proc := c.current()
		old := proc.Pid()
		proc.Kill()
		<-proc.Done()
		start := time.Now()
		if err := c.ensure(ctx); err != nil {
			p.Fatalf("重启父进程：%v", err)
		}
		_, np := c.current()
		p.Factf("杀掉父进程 %d，监督器 %s 后重启为 %d", old, time.Since(start).Round(time.Millisecond), np.Pid())
		_, err := s2.resume(ctx)
		if p.Expect(err == nil, "被杀进程留下的会话 session/resume 成功（%v）", err) {
			tr := s2.promptText(ctx, recall)
			p.Factf("续接后问暗号：%s", tr.summary())
			if !p.Observe(strings.Contains(tr.text, word), "父进程被杀后续接，模型记得暗号") && !p.env.fake {
				p.Recommend("被杀进程留下的会话接不上历史：只对正常回收的会话 resume，其余重放")
			}
		} else if !p.env.fake {
			p.Recommend("被杀进程留下的会话 resume 失败：只对正常回收的会话 resume，其余重放")
		}
	}
}

func errText(err error) string {
	if err == nil {
		return "成功"
	}
	return err.Error()
}

// ---- P9 ----

const p09CallMark = "P09-CALL"

func TestP09LateResult(t *testing.T) {
	p, ctx := newProbe(t, "P09", "挂起中取消本轮，迟到结果另起一轮", 10*time.Minute)
	box := newToolbox().add("probe_wait", "Wait for an external event, then return its result.", `{"type":"object","properties":{"tag":{"type":"string"}},"required":["tag"]}`, true,
		func(ctx context.Context, _ map[string]any) (mcpResult, error) {
			<-ctx.Done()
			return textResult("cancelled", true), nil
		})
	c, err := startClient(ctx, p, p.env.h)
	if err != nil {
		p.Fatalf("起 agy acp：%v", err)
	}
	s, err := c.newSession(ctx, box, nil)
	if err != nil {
		p.Fatalf("session/new：%v", err)
	}
	done := make(chan turn, 1)
	go func() {
		done <- s.promptText(ctx, p09CallMark+`: Call the tool probe_wait exactly once with {"tag": "P09"} and wait for its result, then report the result verbatim.`)
	}()
	if !box.waitCall(ctx, 1, 3*time.Minute) {
		conn, _ := c.current()
		_ = conn.Cancel(s.id)
		p.Fatalf("3 分钟内 probe_wait 没有到达 MCP 桥：%s", (<-done).summary())
	}
	conn, _ := c.current()
	cancelAt := time.Now()
	_ = conn.Cancel(s.id)
	tr := <-done
	p.Factf("挂起中 session/cancel：%s", tr.summary())
	p.Expect(tr.err == nil && tr.resp.StopReason == acp.StopCancelled, "被取消的回合以 stopReason cancelled 返回（%s）", tr.resp.StopReason)
	call := box.snapshot()[0]
	p.Factf("挂着的 MCP 调用：%s", map[bool]string{true: fmt.Sprintf("取消后 %s 被 agy 断开", call.End.Sub(cancelAt).Round(time.Millisecond)), false: "没有被断开"}[call.Canceled])

	code := "P09RESULT" + strings.ToUpper(randCode())
	const id = "call_p09"
	results := []conv.Message{{Role: conv.RoleTool, ToolCallID: id, Content: conv.TextContent(code)}}
	input := []conv.Message{{Role: conv.RoleUser, Content: conv.TextContent("P09-FOLLOWUP: Reply with the result of probe_wait verbatim.")}}
	blocks := conv.Shaper{}.LateResults(results, map[string]string{id: "probe_wait"}, input)
	before := len(box.snapshot())
	late := s.prompt(ctx, acpBlocks(blocks)...)
	p.Factf("迟到结果另起一轮：%s", late.summary())
	p.Raw("迟到结果那一轮的回答", late.text)
	p.Expect(late.err == nil, "迟到结果的回合完成")
	p.Observe(strings.Contains(late.text, code), "模型接上了迟到的结果")
	again := len(box.snapshot()) - before
	if !p.Observe(again == 0, "模型没有重复调用 probe_wait（多调了 %d 次）", again) && !p.env.fake {
		p.Recommend("迟到结果文案接不上：脱钩后的结果走重放")
	}
}

// ---- P10 ----

const p10Mark = "P10-usage"

func TestP10Usage(t *testing.T) {
	p, ctx := newProbe(t, "P10", "用量：prompt 的 usage、usage_update、会话库的 gen_metadata", 6*time.Minute)
	e := p.env
	c, err := startClient(ctx, p, e.h)
	if err != nil {
		p.Fatalf("起 agy acp：%v", err)
	}
	s, err := c.newSession(ctx, nil, nil)
	if err != nil {
		p.Fatalf("session/new：%v", err)
	}
	tr := s.promptText(ctx, p10Mark+": Reply with exactly: OK")
	p.Factf("回合：%s", tr.summary())
	p.Expect(tr.err == nil, "回合完成")
	p.RawJSON("session/prompt 结果的 usage 与 _meta", map[string]any{"usage": tr.resp.Usage, "_meta": tr.resp.Meta})
	var updates []json.RawMessage
	for _, n := range tr.updates {
		if n.Update.Kind == acp.UpdateUsage {
			updates = append(updates, n.Update.Raw)
		}
	}
	p.RawJSON("usage_update 原文", updates)
	p.Observe(tr.resp.Usage != nil, "session/prompt 的结果带 usage")
	p.Observe(len(updates) > 0, "回合里有 usage_update")

	dbs := findDBs(e.geminiDir(), s.id)
	p.Factf("<dir>/gemini 下共 %d 个 sqlite 文件", len(dbs))
	p.RawJSON("其中最相关的（文件名含会话 id 的在前，其余按修改时间）", dbs[:min(len(dbs), 5)])
	var own *fileFact
	for i := range dbs {
		if strings.Contains(dbs[i].Path, s.id) {
			own = &dbs[i]
			break
		}
	}
	if !p.Observe(own != nil, "找到本会话的会话库（文件名含会话 id）") {
		if len(dbs) > 0 {
			own = &dbs[0]
		}
	}
	if own == nil {
		p.Recommend("找不到会话库：用量只用协议里的两样（usage_update 与 prompt 的 usage）")
		return
	}
	dump, genRows, err := dumpDB(t, filepath.Join(e.geminiDir(), own.Path))
	if err != nil {
		p.Factf("读会话库 %s：%v", own.Path, err)
	}
	p.Raw("会话库 "+own.Path+" 的建表语句、行数与用量相关表的末两行（protobuf 只记字段号与数值）", dump)
	if p.Observe(genRows > 0, "会话库里有 gen_metadata 行（%d 行）", genRows) {
		p.Recommend("对照上面 gen_metadata 的字段树与 prompt 的 usage，确认 f1.f4 的字段号（f2 输入、f3 输出、f4 缓存写、f5 缓存读、f9 思考）")
	} else if !e.fake {
		p.Recommend("会话库里没有 gen_metadata：用量只用协议里的两样")
	}
}

// findDBs 列出 root 下的 sqlite 文件，文件名含 sid 的在前，其余按修改时间新的在前。
func findDBs(root, sid string) []fileFact {
	dbs := listFiles(root, regexp.MustCompile(`\.(db|sqlite|sqlite3)$`))
	slices.SortFunc(dbs, func(a, b fileFact) int {
		ah, bh := strings.Contains(a.Path, sid), strings.Contains(b.Path, sid)
		if ah != bh {
			if ah {
				return -1
			}
			return 1
		}
		return b.MTime.Compare(a.MTime)
	})
	return dbs
}

// usageTable 匹配要看行内容的表。
var usageTable = regexp.MustCompile(`(?i)gen_metadata|steps|usage|metadata`)

// dumpDB 把会话库复制到临时目录（连同 -wal、-shm，不碰 agy 正在写的文件），读出建表语句、各表行数，
// 用量相关表的末两行（blob 按 protobuf 解成字段树）；返回 gen_metadata 的行数。
func dumpDB(t *testing.T, path string) (string, int, error) {
	tmp := t.TempDir()
	dst := filepath.Join(tmp, "copy.db")
	for _, suf := range []string{"", "-wal", "-shm"} {
		if err := copyFile(path+suf, dst+suf); err != nil && !(suf != "" && errors.Is(err, fs.ErrNotExist)) {
			return "", 0, err
		}
	}
	db, err := sql.Open("sqlite", dst)
	if err != nil {
		return "", 0, err
	}
	defer db.Close()
	rows, err := db.Query(`SELECT type, name, COALESCE(sql, '') FROM sqlite_master ORDER BY name`)
	if err != nil {
		return "", 0, err
	}
	type obj struct{ typ, name, sql string }
	var objs []obj
	for rows.Next() {
		var o obj
		if err := rows.Scan(&o.typ, &o.name, &o.sql); err != nil {
			rows.Close()
			return "", 0, err
		}
		objs = append(objs, o)
	}
	rows.Close()
	var b strings.Builder
	gen := 0
	for _, o := range objs {
		fmt.Fprintf(&b, "%s %s: %s\n", o.typ, o.name, o.sql)
		if o.typ != "table" {
			continue
		}
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM "` + o.name + `"`).Scan(&n); err == nil {
			fmt.Fprintf(&b, "  行数 %d\n", n)
		}
		if o.name == "gen_metadata" {
			gen = n
		}
		if !usageTable.MatchString(o.name) {
			continue
		}
		rs, err := db.Query(`SELECT * FROM "` + o.name + `" ORDER BY rowid DESC LIMIT 2`)
		if err != nil {
			fmt.Fprintf(&b, "  读行：%v\n", err)
			continue
		}
		cols, _ := rs.Columns()
		for rs.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if rs.Scan(ptrs...) != nil {
				break
			}
			var parts []string
			for i, v := range vals {
				switch x := v.(type) {
				case []byte:
					tree, ok := protoTree(x, 0)
					if !ok {
						tree = fmt.Sprintf("非 protobuf，%d 字节", len(x))
					}
					parts = append(parts, fmt.Sprintf("%s=%s", cols[i], tree))
				case string:
					parts = append(parts, fmt.Sprintf("%s=%q", cols[i], clip(x, 80)))
				default:
					parts = append(parts, fmt.Sprintf("%s=%v", cols[i], x))
				}
			}
			fmt.Fprintf(&b, "  行：%s\n", strings.Join(parts, " "))
		}
		rs.Close()
	}
	return b.String(), gen, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// protoTree 把 b 当作 protobuf 解成字段树（只记字段号、varint 数值与定长数，长度定界的能解就递归、不能就记长度）。
func protoTree(b []byte, depth int) (string, bool) {
	var parts []string
	for len(b) > 0 {
		key, n := binary.Uvarint(b)
		if n <= 0 {
			return "", false
		}
		b = b[n:]
		field, wire := key>>3, key&7
		if field == 0 {
			return "", false
		}
		switch wire {
		case 0:
			v, n := binary.Uvarint(b)
			if n <= 0 {
				return "", false
			}
			b = b[n:]
			parts = append(parts, fmt.Sprintf("f%d=%d", field, v))
		case 1:
			if len(b) < 8 {
				return "", false
			}
			parts = append(parts, fmt.Sprintf("f%d=fixed64:%d", field, binary.LittleEndian.Uint64(b)))
			b = b[8:]
		case 5:
			if len(b) < 4 {
				return "", false
			}
			parts = append(parts, fmt.Sprintf("f%d=fixed32:%d", field, binary.LittleEndian.Uint32(b)))
			b = b[4:]
		case 2:
			l, n := binary.Uvarint(b)
			if n <= 0 || uint64(len(b)-n) < l {
				return "", false
			}
			sub := b[n : n+int(l)]
			b = b[n+int(l):]
			if inner, ok := protoTree(sub, depth+1); ok && depth < 4 && len(sub) > 0 {
				parts = append(parts, fmt.Sprintf("f%d{%s}", field, inner))
			} else {
				parts = append(parts, fmt.Sprintf("f%d=bytes(%d)", field, len(sub)))
			}
		default:
			return "", false
		}
	}
	return strings.Join(parts, " "), true
}

// ---- P11 ----

func TestP11Quota(t *testing.T) {
	p, ctx := newProbe(t, "P11", "额度：agy usage 与 agy -p /usage 的输出", 4*time.Minute)
	e := p.env
	dir := []string{"--gemini_dir", e.geminiDir()}
	out, err := e.h.Run(ctx, append(dir, "usage", "--output-format", "json")...)
	p.Raw(fmt.Sprintf("agy usage --output-format json（%s）", errText(err)), string(out))
	usageOK := err == nil
	out, err = e.h.Run(ctx, append(dir, "-p", "/usage", "--output-format", "json", "--print-timeout", "40s")...)
	p.Raw(fmt.Sprintf("agy -p /usage --output-format json（%s）", errText(err)), string(out))
	printOK := err == nil
	q, err := e.h.RefreshQuota(ctx)
	p.RawJSON("host.RefreshQuota 的解析结果", q)
	p.Expect(err == nil && len(q.Groups) > 0, "额度解析出 %d 组（%v）", len(q.Groups), errText(err))
	p.Observe(usageOK, "`agy usage` 可用")
	if !usageOK && printOK && !e.fake {
		p.Recommend("`agy usage` 不可用：用 `agy -p /usage --output-format json`（host 已按此退路实现）")
	}
}

// ---- P12 ----

func TestP12Roster(t *testing.T) {
	p, ctx := newProbe(t, "P12", "如实 clientInfo 的模型名单、档位、上下文窗口", 12*time.Minute)
	e := p.env
	c, err := startClient(ctx, p, e.h)
	if err != nil {
		p.Fatalf("起 agy acp：%v", err)
	}
	p.RawJSON("initialize 的结果（clientInfo 如实填 oryn）", c.init)
	s, err := c.newSession(ctx, nil, nil)
	if err != nil {
		p.Fatalf("session/new：%v", err)
	}
	p.RawJSON("session/new 的 configOptions 原文", s.resp.ConfigOptions)
	p.RawJSON("session/new 的 models 与 modes", map[string]any{"models": s.resp.Models, "modes": s.resp.Modes, "_meta": s.resp.Meta})
	var models, levels []string
	seen := map[string]conv.Discovered{}
	if o := acp.FindOption(s.resp.ConfigOptions, acp.ConfigThoughtLevel); o != nil {
		levels = o.Values()
	}
	if o := acp.FindOption(s.resp.ConfigOptions, acp.ConfigModel); o != nil {
		models = o.Values()
		seen[o.CurrentValue] = conv.Discovered{Levels: levels, LevelsKnown: len(levels) > 0}
	}
	p.Factf("model 的可选值：%v；thought_level 的可选值：%v", models, levels)
	p.Expect(len(models) > 0, "configOptions 里有 model 的可选值")
	p.RawJSON("conv.Roster 生成的目录名单（只知道当前模型的档位）", conv.Roster(models, seen))

	var rows []string
	minSize := int64(0)
	for _, m := range models[:min(len(models), 6)] {
		conn, _ := c.current()
		_, err := conn.SetConfigOption(ctx, acp.SetConfigOptionRequest{SessionID: s.id, ConfigID: acp.ConfigModel, Value: m})
		if err != nil {
			rows = append(rows, fmt.Sprintf("| %s | 设置失败：%v | | |", m, err))
			continue
		}
		tr := s.promptText(ctx, "P12-ping: Reply with exactly: OK")
		var used, size int64
		for _, n := range tr.updates {
			if n.Update.Kind == acp.UpdateUsage {
				used, size = n.Update.Used, n.Update.Size
			}
		}
		if size > 0 && (minSize == 0 || size < minSize) {
			minSize = size
		}
		rows = append(rows, fmt.Sprintf("| %s | %s | %d | %d |", m, strings.ReplaceAll(tr.summary(), "|", "\\|"), used, size))
	}
	p.add("- 各模型一问一答：\n\n| model | 回合 | usage_update.used | usage_update.size |\n|---|---|---|---|\n" + strings.Join(rows, "\n") + "\n")
	for _, f := range []string{"agy/settings.json", "antigravity-cli/settings.json"} {
		if b, err := os.ReadFile(filepath.Join(e.geminiDir(), f)); err == nil {
			p.Raw("agy 运行后的 "+f+"（预置 contextWindow="+host.SeedContextWindow+"）", string(b))
		}
	}
	if minSize > 0 {
		p.Factf("agy 报的上下文窗口（usage_update.size 的最小值）%d token；目录当前给 %s 声明 %d", minSize, models[0], conv.ModelMeta(models[0], levels).ContextWindow)
		if !e.fake {
			p.Recommend("目录声明的窗口取 agy 窗口的约 85%%：%d（omp 的压缩先于 agy 的触发）", minSize*85/100)
		}
	}
}

// ---- P13 ----

func TestP13Sandbox(t *testing.T) {
	p, ctx := newProbe(t, "P13", "专用账号 + RestrictPaths + 单端口下跑 agy", 10*time.Minute)
	e := p.env
	if e.fake {
		t.Skip("替身模式不验沙箱")
	}
	cfg := config.DefaultOrynd().Antigravity
	cfg.Dir, cfg.AgyPath = e.dir, os.Getenv("ORYN_AGY_PATH")
	h, err := newHost(cfg, false, &dialLog{counts: map[string]int{}})
	if err != nil {
		p.Fatalf("host.New：%v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	h.Proxy().SetMCP(e.mcpMux)
	p.RawJSON("本机隔离能力（host.Check）", h.Check())
	if err := h.Usable(); err != nil {
		p.Fatalf("本机不能隔离地运行 agy：%v", err)
	}
	out, err := h.Run(ctx, "--version")
	p.Expect(err == nil, "沙箱里 `agy --version`：%s（%s）", strings.TrimSpace(clip(string(out), 200)), errText(err))
	c, err := startClient(ctx, p, h)
	if !p.Expect(err == nil, "沙箱里起 agy acp 并握手（%v）", err) {
		reportDenials(p, h)
		return
	}
	_, proc := c.current()
	p.Factf("agy 进程 %d 的账号：%s", proc.Pid(), procUID(proc.Pid()))
	s, err := c.newSession(ctx, nil, nil)
	if p.Expect(err == nil, "沙箱里 session/new（%v）", err) {
		tr := s.promptText(ctx, "P13: Reply with exactly: P13-OK")
		p.Factf("回合：%s", tr.summary())
		p.Observe(tr.err == nil && strings.Contains(tr.text, "P13-OK"), "沙箱里一问一答成功")
	}
	reportDenials(p, h)
}

// denial 匹配 stderr 与日志里的权限拒绝；path 从中取路径。
var (
	denial    = regexp.MustCompile(`(?i)[^\n]*(permission denied|eacces|operation not permitted|eperm)[^\n]*`)
	pathInLog = regexp.MustCompile(`/[A-Za-z0-9._@+-]+(?:/[A-Za-z0-9._@+-]+)*`)
)

// reportDenials 记下 agy stderr 与 acp.log 尾部里的拒绝，并推断要补的只读路径。
func reportDenials(p *probe, h *host.Host) {
	tail := h.LogTail()
	lines := denial.FindAllString(tail, 40)
	p.Raw("agy stderr 与 acp.log 的尾部", tail)
	if len(lines) == 0 {
		p.Factf("日志里没有权限拒绝")
		return
	}
	p.Raw("日志里的权限拒绝", strings.Join(lines, "\n"))
	var paths []string
	for _, l := range lines {
		for _, m := range pathInLog.FindAllString(l, -1) {
			if !strings.HasPrefix(m, h.Dir()) {
				paths = append(paths, m)
			}
		}
	}
	if paths = uniq(paths); len(paths) > 0 {
		p.Recommend("把这些路径（或它们的上级目录）补进 host 的 systemReadOnly：%s", strings.Join(paths, "、"))
	}
}

// procUID 读 /proc/<pid>/status 的 Uid 行。
func procUID(pid int) string {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return err.Error()
	}
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, "Uid:") {
			return strings.Join(strings.Fields(l)[1:], " ")
		}
	}
	return "未知"
}
