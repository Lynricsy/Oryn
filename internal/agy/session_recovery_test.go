package agy

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agy/acp"
	"github.com/Lynricsy/Oryn/internal/agy/conv"
	"github.com/Lynricsy/Oryn/internal/agy/mcpbridge"
)

// rescript 换掉替身的脚本并重启 agy 父进程（脚本在进程启动时读）。
func (e *env) rescript(script string) {
	e.t.Helper()
	require.NoError(e.t, os.WriteFile(e.script, []byte(script), 0o600))
	e.eng().mu.Lock()
	old := e.eng().conn
	e.eng().mu.Unlock()
	e.eng().restart()
	if old != nil {
		<-old.Done()
	}
}

// opened 是为对话新建的 ACP 会话（父进程重启后网关自己开的名单探测不算）。
func (e *env) opened() []json.RawMessage {
	var out []json.RawMessage
	for _, f := range e.frames("session/new") {
		if !strings.Contains(string(f), "/probe-") {
			out = append(out, f)
		}
	}
	return out
}

// peer 是进程内的 ACP 对端：handle 决定每个请求的结果，记下收到的方法与参数。
type peer struct {
	mu    sync.Mutex
	calls []frame
}

func (p *peer) methods() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for _, c := range p.calls {
		out = append(out, c.Method)
	}
	return out
}

func newPeer(t *testing.T, caps string, handle func(n int, method string) (result string, rpcErr *acp.RPCError)) (*peer, *acp.Conn) {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	p := &peer{}
	go func() {
		sc := bufio.NewScanner(inR)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			var f struct {
				ID json.RawMessage
				frame
			}
			if json.Unmarshal(sc.Bytes(), &f) != nil || len(f.ID) == 0 {
				continue
			}
			if f.Method == "initialize" {
				fmt.Fprintf(outW, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":%s}}`+"\n", f.ID, caps)
				continue
			}
			p.mu.Lock()
			p.calls = append(p.calls, f.frame)
			n := len(p.calls)
			p.mu.Unlock()
			result, rpcErr := handle(n, f.Method)
			if rpcErr != nil {
				raw, _ := json.Marshal(rpcErr)
				fmt.Fprintf(outW, `{"jsonrpc":"2.0","id":%s,"error":%s}`+"\n", f.ID, raw)
			} else {
				fmt.Fprintf(outW, `{"jsonrpc":"2.0","id":%s,"result":%s}`+"\n", f.ID, result)
			}
		}
	}()
	c := acp.NewConn(outR, inW, nil)
	t.Cleanup(func() { _ = c.Close() })
	_, err := c.Initialize(t.Context(), acp.InitializeRequest{})
	require.NoError(t, err)
	return p, c
}

func chatRequest(t *testing.T, m msg) *conv.ChatRequest {
	t.Helper()
	raw, err := json.Marshal(m)
	require.NoError(t, err)
	var req conv.ChatRequest
	require.NoError(t, json.Unmarshal(raw, &req))
	return &req
}

// ---- 恢复 ----

func TestResumeFailureClassification(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		rpc    string
		status int // 0 = 改走重放并成功
	}{
		"额度用完":  {`{"code":-32603,"message":"quota reached. Resets in 2h"}`, http.StatusTooManyRequests},
		"上游忙":   {`{"code":-32603,"message":"experiencing high traffic"}`, http.StatusServiceUnavailable},
		"断网":    {`{"code":-32603,"message":"There was a network issue connecting to the server"}`, http.StatusBadGateway},
		"会话不存在": {`{"code":-32603,"message":"Session x not found"}`, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, "")
			first := []msg{sysMsg(), userMsg("first")}
			r1 := e.chat(chatReq(first...))
			second := chatReq(append(first, asstMsg(r1.content), userMsg("second"))...)
			news := len(e.opened())
			e.rescript(`{"resumeError":` + tc.rpc + `}`)
			r2 := e.chat(second)
			if tc.status == 0 {
				require.Equal(t, http.StatusOK, r2.status)
				require.Len(t, e.opened(), news+1)
				return
			}
			require.Equal(t, tc.status, r2.status)
			require.Len(t, e.opened(), news, "与会话无关的失败不应重放")
			e.rescript("{}")
			r3 := e.chat(second)
			require.Equal(t, "prompt:second\n", r3.content, "恢复正常后只送新输入")
			require.Len(t, e.opened(), news)
		})
	}
}

func TestRestoreFollowsCapabilities(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	missing := &acp.RPCError{Code: acp.CodeMethodNotFound, Message: "Method not found"}
	for name, tc := range map[string]struct {
		caps string
		lack string // 对端不认识的方法
		want []string
	}{
		"宣告 resume":           {`{"loadSession":true,"sessionCapabilities":{"resume":{}}}`, "", []string{"session/resume"}},
		"只宣告 load":            {`{"loadSession":true}`, "", []string{"session/load"}},
		"都没宣告但有 resume":       {`{}`, "", []string{"session/resume"}},
		"都没宣告也没有 resume":      {`{}`, "session/resume", []string{"session/resume", "session/load"}},
		"宣告了 resume 却不认识这个方法": {`{"sessionCapabilities":{"resume":{}}}`, "session/resume", []string{"session/resume", "session/load"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p, c := newPeer(t, tc.caps, func(_ int, method string) (string, *acp.RPCError) {
				if method == tc.lack {
					return "", missing
				}
				return "{}", nil
			})
			s := newSession(e.eng(), "k", "orb-1", false)
			_, err := s.restore(t.Context(), c, chatRequest(t, chatReq(sysMsg(), userMsg("x"))), acp.ResumeSessionRequest{SessionID: "sid"})
			require.NoError(t, err)
			require.Equal(t, tc.want, p.methods())
			for _, f := range p.calls {
				if f.Method == "session/load" || f.Method == "session/resume" {
					require.Contains(t, string(f.Params), `"disabledTools"`)
					require.Contains(t, string(f.Params), `"generate_image"`)
				}
			}
		})
	}
}

func TestParentExitWhileParkedKeepsSession(t *testing.T) {
	t.Parallel()
	e := newEnv(t, toolScript)
	first := []msg{sysMsg(), userMsg("RUN-TOOL")}
	r1 := e.chat(chatReq(first...))
	require.Equal(t, "tool_calls", r1.finish)
	news := len(e.opened())
	e.rescript("{}")
	r2 := e.chat(chatReq(append(first, asstMsg("", r1.calls...), toolMsg(r1.calls[0].ID, "RESULT-P"))...))
	require.Equal(t, http.StatusOK, r2.status)
	require.Contains(t, r2.content, "RESULT-P")
	require.Len(t, e.frames("session/resume"), 1)
	require.Len(t, e.opened(), news, "父进程退出后应恢复会话送迟到结果，不重放")
}

func TestFailedPromptCannotLeaveHiddenHistory(t *testing.T) {
	t.Parallel()
	for name, steps := range map[string]string{
		"上游忙":   `{"text":"⚠ Our servers are experiencing high traffic right now, please try again in a minute.\n"}`,
		"额度用完":  `{"error":{"code":-32603,"message":"quota reached"}}`,
		"已经有产出": `{"thought":"hm"},{"error":{"code":-32603,"message":"quota reached"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, `{"turns":[{"match":"SECOND","times":1,"steps":[`+steps+`]}]}`)
			first := []msg{sysMsg(), userMsg("first")}
			r1 := e.chat(chatReq(first...))
			news := len(e.opened())
			second := chatReq(append(first, asstMsg(r1.content), userMsg("SECOND"))...)
			require.NotNil(t, e.chat(second).errBody)
			r3 := e.chat(second)
			require.Equal(t, http.StatusOK, r3.status)
			require.Contains(t, r3.content, "SECOND")
			require.Len(t, e.opened(), news+1, "失败的输入已进入 agy 历史，重试不能重复追加")
		})
	}
}

func TestCancelledBeforePromptKeepsSession(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	first := []msg{sysMsg(), userMsg("first")}
	r1 := e.chat(chatReq(first...))
	s := e.onlySession()
	require.NoError(t, s.lock(t.Context()))
	defer s.unlock()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	req := chatRequest(t, chatReq(append(first, asstMsg(r1.content), userMsg("second"))...))
	prompts := len(e.frames("session/prompt"))
	var quota func()
	_, err := s.proceed(ctx, req, conv.Plan{Mode: conv.ModePrompt, Input: req.Messages[3:]}, "", &quota)
	require.ErrorAs(t, err, new(preserved))
	require.ErrorIs(t, err, context.Canceled)
	require.Len(t, e.frames("session/prompt"), prompts)
}

// ---- 模型没有进展 ----

func TestStallCancelsOnlyItsOwnTurn(t *testing.T) {
	t.Parallel()
	const wait = 300 * time.Millisecond
	e := newEnv(t, `{"turns":[{"match":"HANG","steps":[{"waitCancel":true}]},{"match":"RUN-TOOL","steps":[{"tool":{"name":"read","arguments":{}}},{"text":"done"}]}]}`)
	for _, c := range []string{"hang", "tool"} {
		s, err := e.eng().session(t.Context(), conv.SessionKey("orb-1", c, nil), "orb-1")
		require.NoError(t, err)
		s.stallWait = wait
	}
	first := []msg{sysMsg(), userMsg("RUN-TOOL")}
	tool := e.chatAs("orb-1", "tool", chatReq(first...))
	require.Equal(t, "tool_calls", tool.finish)
	e.eng().mu.Lock()
	conn := e.eng().conn
	e.eng().mu.Unlock()
	hang := e.chatAs("orb-1", "hang", chatReq(sysMsg(), userMsg("HANG")))
	require.Equal(t, http.StatusBadGateway, hang.status)
	require.Contains(t, hang.errBody.Message, "没有任何进展")
	require.False(t, connDone(conn), "不能动共享的父进程")
	// 工具已经跑得比期限久：回合照旧挂着，结果放行后继续
	r := e.chatAs("orb-1", "tool", chatReq(append(first, asstMsg("", tool.calls...), toolMsg(tool.calls[0].ID, "SLOW-RESULT"))...))
	require.Contains(t, r.content, "tool:read:ok:SLOW-RESULT")
	require.Equal(t, "stop", r.finish)
}

// ---- 临时请求与 steering ----

func TestAsideLeavesParkedTurnAlone(t *testing.T) {
	t.Parallel()
	e := newEnv(t, toolScript)
	first := []msg{sysMsg(), userMsg("RUN-TOOL")}
	r1 := e.chat(chatReq(first...))
	require.Equal(t, "tool_calls", r1.finish)
	s := e.sessionOf("orb-1", "conv-1")
	held := turnOf(s)
	aside := chatReq(sysMsg(), userMsg("old"), asstMsg("answer"), userMsg("Summarize"))
	delete(aside, "tools")
	ra := e.chat(aside)
	require.Equal(t, http.StatusOK, ra.status)
	require.Contains(t, ra.content, "Summarize")
	require.Same(t, held, turnOf(s))
	r2 := e.chat(chatReq(append(first, asstMsg("", r1.calls...), toolMsg(r1.calls[0].ID, "R"))...))
	require.Equal(t, "tool:read:ok:R\ndone", r2.content)
}

func TestLargeParallelResultsSteerInParts(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"turns":[{"match":"TWO","steps":[{"tools":[{"name":"read","arguments":{"path":"a"}},{"name":"read","arguments":{"path":"b"}}]},{"text":"done"}]}]}`)
	first := []msg{sysMsg(), userMsg("TWO")}
	r1 := e.chat(chatReq(first...))
	require.Len(t, r1.calls, 2)
	news := len(e.opened())
	a, b := strings.Repeat("A", 90<<10), strings.Repeat("B", 90<<10)
	r2 := e.chat(chatReq(append(first, asstMsg("", r1.calls...), toolMsg(r1.calls[0].ID, a), toolMsg(r1.calls[1].ID, b))...))
	require.Equal(t, "stop", r2.finish)
	// 调用 id 里也可能有这两个字母
	require.GreaterOrEqual(t, strings.Count(r2.content, "A"), 90<<10)
	require.GreaterOrEqual(t, strings.Count(r2.content, "B"), 90<<10)
	require.Len(t, e.opened(), news, "合起来超过单条上限的结果应分几条送，不重放")
}

func TestRejectedAttachmentIsResentOnceAsText(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	p, c := newPeer(t, `{}`, func(n int, _ string) (string, *acp.RPCError) {
		if n == 1 {
			return "", &acp.RPCError{Code: acp.CodeInvalidParams, Message: "prompt too large"}
		}
		return `{"stopReason":"end_turn"}`, nil
	})
	s := newSession(e.eng(), "k", "orb-1", false)
	tn := &turn{s: s, conn: c, ctx: t.Context(), acpID: "sid", prompt: 1, wake: make(chan struct{}, 1), endCh: make(chan struct{})}
	tn.runPrompt(1, []acp.ContentBlock{acp.TextBlock("listen"), acp.AudioBlock("audio/wav", "QUJD")}, make(chan struct{}))
	require.Len(t, tn.events, 1)
	require.NoError(t, tn.events[0].err)
	require.Len(t, p.calls, 2)
	require.Contains(t, string(p.calls[0].Params), "QUJD")
	require.NotContains(t, string(p.calls[1].Params), "QUJD")
	require.Contains(t, string(p.calls[1].Params), "listen")
}

// ---- 用量 ----

func TestContextOccupancyIsNotBilled(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"turns":[{"match":"OCC","usage":{"inputTokens":150,"outputTokens":30},`+
		`"steps":[{"usageUpdate":{"used":90000,"size":200000}},{"tool":{"name":"read","arguments":{}}},{"text":"done"}]}]}`)
	first := []msg{sysMsg(), userMsg("OCC")}
	r1 := e.chat(chatReq(first...))
	require.Equal(t, "tool_calls", r1.finish)
	require.Nil(t, r1.usage, "中途用量未知就不报，不拿上下文占用顶替")
	r2 := e.chat(chatReq(append(first, asstMsg("", r1.calls...), toolMsg(r1.calls[0].ID, "x"))...))
	require.NotNil(t, r2.usage)
	require.Equal(t, 150, r2.usage.PromptTokens)
	require.Equal(t, 30, r2.usage.CompletionTokens)
}

func TestLateGenRowIsNotBilledTwice(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"turns":[{"match":"GEN","steps":[{"genMetadata":{"input":100,"output":20}},{"text":"x"}]},`+
		`{"match":"PLAIN","usage":{"inputTokens":50,"outputTokens":9},"steps":[{"text":"y"}]}]}`)
	msgs := []msg{sysMsg(), userMsg("GEN one")}
	r := e.chat(chatReq(msgs...))
	require.Equal(t, 100, r.usage.PromptTokens)
	msgs = append(msgs, asstMsg(r.content), userMsg("PLAIN"))
	r = e.chat(chatReq(msgs...))
	require.Equal(t, 50, r.usage.PromptTokens)
	// 上一轮那次生成的行这时才落进会话库
	db, err := sql.Open("sqlite", "file:"+e.eng().findStore(e.onlySession().agyID())+"?_pragma=busy_timeout(2000)")
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO gen_metadata (idx, data) SELECT MAX(idx)+1, data FROM gen_metadata`)
	require.NoError(t, err)
	require.NoError(t, db.Close())
	r = e.chat(chatReq(append(msgs, asstMsg(r.content), userMsg("GEN two"))...))
	require.Equal(t, 100, r.usage.PromptTokens)
}

// ---- 模型与档位 ----

func TestSetOptionVerifiesReportedValue(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	opts := func() []acp.ConfigOption {
		return []acp.ConfigOption{
			{ID: acp.ConfigModel, CurrentValue: "old", Options: []acp.ConfigOptionValue{{Value: "old"}, {Value: "new"}}},
			{ID: acp.ConfigThoughtLevel, CurrentValue: "high", Options: []acp.ConfigOptionValue{{Value: "low"}, {Value: "high"}}},
		}
	}
	run := func(result string) (*session, error) {
		_, c := newPeer(t, `{}`, func(int, string) (string, *acp.RPCError) { return result, nil })
		s := newSession(e.eng(), "k", "orb-1", false)
		s.conn, s.acpID, s.opts = c, "sid", opts()
		return s, s.setOption(t.Context(), acp.ConfigModel, "new")
	}

	_, err := run(`{"configOptions":[{"id":"model","currentValue":"old","options":[{"value":"old"},{"value":"new"}]}]}`)
	var c conv.Classified
	require.ErrorAs(t, err, &c)
	require.Equal(t, "model_config_mismatch", c.Code)

	s, err := run(`{"configOptions":[{"id":"model","currentValue":"new"}]}`)
	require.NoError(t, err)
	require.Nil(t, acp.FindOption(s.opts, acp.ConfigThoughtLevel), "新模型没有档位，旧的不能留着")

	s, err = run(`{}`)
	require.NoError(t, err, "不报配置项的旧 agy 按已接受处理")
	require.Equal(t, "new", acp.FindOption(s.opts, acp.ConfigModel).CurrentValue)
	require.Empty(t, acp.FindOption(s.opts, acp.ConfigThoughtLevel).CurrentValue, "旧模型的档位不作数，要重新设")
}

func TestEffortUsesLiveCandidates(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	s := newSession(e.eng(), "k", "orb-1", false)
	req := chatRequest(t, chatReq(userMsg("x")))
	req.ReasoningEffort = "high"
	s.opts = []acp.ConfigOption{
		{ID: acp.ConfigModel, Options: []acp.ConfigOptionValue{{Value: req.Model}}},
		{ID: acp.ConfigThoughtLevel, Options: []acp.ConfigOptionValue{{Value: "low"}, {Value: "medium"}}},
	}
	_, level := s.desiredConfig(req)
	require.Contains(t, []string{"low", "medium"}, level, "只能从 agy 此刻给出的候选里选")
	s.opts[0].Options = []acp.ConfigOptionValue{{Value: req.Model + "-low"}, {Value: req.Model + "-high"}}
	value, level := s.desiredConfig(req)
	require.Equal(t, req.Model+"-high", value)
	require.Empty(t, level)
}

// ---- 工具参数诊断 ----

func TestResolveCallDiagnostics(t *testing.T) {
	t.Parallel()
	direct := conv.Tool{}
	direct.Function.Name = "read"
	later := conv.Tool{}
	later.Function.Name = "write_file"
	tools := conv.NewToolSet([]conv.Tool{direct, later}, []string{"write_file"})
	for name, tc := range map[string]struct {
		tool, raw string
		args      string
		msg       []string
	}{
		"对象照常":     {"read", `{"path":"/a"}`, `{"path":"/a"}`, nil},
		"没有参数":     {"read", ``, `{}`, nil},
		"参数是编码后的串": {"read", `"{\"path\":\"/SECRET\"}"`, "", []string{"must be a JSON object", "a string"}},
		"内层是数组":    {"call_tool", `{"name":"read","arguments":[1]}`, "", []string{`"read"`, "an array"}},
		"参数写在外层":   {"call_tool", `{"name":"read","path":"/SECRET"}`, "", []string{`"path"`, `into "arguments"`}},
		"缺名字":      {"call_tool", `{"arguments":{}}`, "", []string{`"name" is missing`}},
		"大小写不对":    {"call_tool", `{"name":"Write-File","arguments":{}}`, "", []string{`"write_file"`}},
		"不认识":      {"nope", `{}`, "", []string{"not available", `"read", "write_file"`}},
		"只能经分发":    {"write_file", `{}`, "", []string{"mcp_oryn_call_tool"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, args, msg := resolveCall(tools, mcpbridge.Call{Name: tc.tool, Arguments: json.RawMessage(tc.raw)}, conv.NewSlash(nil))
			require.Equal(t, tc.args, args)
			if tc.msg == nil {
				require.Empty(t, msg)
				return
			}
			for _, want := range append(tc.msg, "was not executed") {
				require.Contains(t, msg, want)
			}
			require.NotContains(t, msg, "SECRET", "诊断不回显参数的值")
		})
	}
}
