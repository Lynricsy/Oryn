package agy

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agy/agyapi"
	"github.com/Lynricsy/Oryn/internal/agy/conv"
	"github.com/Lynricsy/Oryn/internal/config"
)

const toolScript = `{"turns":[{"match":"RUN-TOOL","steps":[{"tool":{"name":"read","arguments":{"path":"/a"}}},{"text":"done"}]}]}`

func TestGatewayNegotiatedMedia(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"audio":true,"models":[
		{"value":"gemini-4-carbon","thoughtLevels":["low","high"],"defaultLevel":"high","contextSize":128000},
		{"value":"gemini-helium","thoughtLevels":["medium","xhigh"],"defaultLevel":"medium","contextSize":1048576}
	]}`)
	models := e.svc.roster()
	require.Len(t, models, 2)
	require.Equal(t, []string{"low", "high"}, models[0].Efforts)
	require.Equal(t, 128000, models[0].ContextWindow)
	require.Equal(t, []string{"medium", "xhigh"}, models[1].Efforts)
	require.Equal(t, 440000, models[1].ContextWindow)
	require.Equal(t, []string{"text", "image", "audio", "video"}, models[1].Input)
	require.Empty(t, e.frames("session/prompt"))

	send := func(parts ...msg) *result {
		return e.chat(chatReq(sysMsg(), msg{"role": "user", "content": parts}))
	}
	r := send(msg{"type": "video_url", "video_url": msg{"url": "https://invalid.example/file.mp4"}})
	require.Equal(t, http.StatusBadRequest, r.status)
	require.Empty(t, e.frames("session/prompt"))
	r = send(msg{"type": "text", "text": "describe"},
		msg{"type": "input_audio", "input_audio": msg{"format": "mp3", "data": "SUQzYWJj"}},
		msg{"type": "video_url", "video_url": msg{"url": "data:video/mp4;base64,AAAAGGZ0eXBpc29t"}},
		msg{"type": "file", "file": msg{"file_data": "data:application/pdf;base64,JVBERi0xLjcK"}})
	require.Equal(t, http.StatusOK, r.status)
	frames := e.frames("session/prompt")
	require.Len(t, frames, 1)
	var p struct {
		Prompt []struct {
			Type, Data, MimeType string
			Resource             struct{ Blob, MimeType string }
		}
	}
	require.NoError(t, json.Unmarshal(frames[0], &p))
	require.GreaterOrEqual(t, len(p.Prompt), 4)
	tail := p.Prompt[len(p.Prompt)-3:]
	require.Equal(t, "audio", tail[0].Type)
	require.Equal(t, "SUQzYWJj", tail[0].Data)
	require.Equal(t, "video/mp4", tail[1].Resource.MimeType)
	require.Equal(t, "AAAAGGZ0eXBpc29t", tail[1].Resource.Blob)
	require.Equal(t, "application/pdf", tail[2].Resource.MimeType)
	require.Equal(t, "JVBERi0xLjcK", tail[2].Resource.Blob)
}

func TestStreamTextThoughtAndEffort(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"turns":[{"match":"HELLO","steps":[{"thought":"weighing","chunk":3},{"text":"Hi there","chunk":2}]}]}`)
	req := chatReq(sysMsg(), userMsg("HELLO"))
	req["reasoning_effort"] = "high"
	r := e.chat(req)
	require.Equal(t, http.StatusOK, r.status)
	require.Equal(t, "Hi there", r.content)
	require.Equal(t, "weighing", r.reasoning)
	require.Equal(t, "stop", r.finish)
	require.NotNil(t, r.usage)

	var init struct {
		ClientInfo struct{ Name, Title, Version string } `json:"clientInfo"`
	}
	require.NoError(t, json.Unmarshal(e.frames("initialize")[0], &init))
	require.Equal(t, "oryn", init.ClientInfo.Name)
	require.Equal(t, "Oryn", init.ClientInfo.Title)
	require.Equal(t, "test", init.ClientInfo.Version)

	news := e.frames("session/new")
	var sn struct {
		McpServers []struct {
			Type, Name, URL string
			Headers         []struct{ Name, Value string }
		} `json:"mcpServers"`
		Meta struct {
			Antigravity struct {
				DisabledTools []string `json:"disabledTools"`
			} `json:"antigravity"`
		} `json:"_meta"`
	}
	require.NoError(t, json.Unmarshal(news[len(news)-1], &sn))
	require.Len(t, sn.McpServers, 1)
	require.Equal(t, "oryn", sn.McpServers[0].Name)
	require.Equal(t, "http", sn.McpServers[0].Type)
	require.Equal(t, "Authorization", sn.McpServers[0].Headers[0].Name)
	require.True(t, strings.HasPrefix(sn.McpServers[0].Headers[0].Value, "Bearer "))
	require.Contains(t, sn.Meta.Antigravity.DisabledTools, "run_command")

	found := false
	for _, f := range e.frames("session/set_config_option") {
		var p struct{ ConfigID, Value string }
		require.NoError(t, json.Unmarshal(f, &p))
		found = found || (p.ConfigID == "thought_level" && p.Value == "high")
	}
	require.True(t, found, "思考档位应经 set_config_option 设成 high")
	// 首条 prompt 带系统块
	prompts := e.promptTexts()
	require.Contains(t, prompts[len(prompts)-1], "<external_system_instructions>")
}

func TestToolCallParksAndReleases(t *testing.T) {
	t.Parallel()
	e := newEnv(t, toolScript)
	first := []msg{sysMsg(), userMsg("RUN-TOOL now")}
	r1 := e.chat(chatReq(first...))
	require.Equal(t, http.StatusOK, r1.status)
	require.Equal(t, "tool_calls", r1.finish)
	require.Len(t, r1.calls, 1)
	require.Equal(t, "read", r1.calls[0].Function.Name)
	require.JSONEq(t, `{"path":"/a"}`, r1.calls[0].Function.Arguments)
	require.True(t, strings.HasPrefix(r1.calls[0].ID, "call_"))
	newBefore := len(e.frames("session/new"))

	second := append(first, asstMsg("", r1.calls...), toolMsg(r1.calls[0].ID, "file content"))
	r2 := e.chat(chatReq(second...))
	require.Equal(t, http.StatusOK, r2.status)
	require.Equal(t, "tool:read:ok:file content\ndone", r2.content)
	require.Equal(t, "stop", r2.finish)

	third := append(second, asstMsg(r2.content), userMsg("next"))
	r3 := e.chat(chatReq(third...))
	require.Equal(t, http.StatusOK, r3.status)
	require.Equal(t, "prompt:next\n", r3.content)
	require.Len(t, e.frames("session/new"), newBefore, "续接不应新建会话")
	_, err := os.Stat(filepath.Join(e.cfg.Dir, "ledgers"))
	require.NoError(t, err)
}

func TestParallelToolCalls(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"turns":[{"match":"PAR","steps":[{"tools":[{"name":"read","arguments":{"path":"a"}},{"name":"read","arguments":{"path":"b"}}]},{"text":"both"}]}]}`)
	first := []msg{sysMsg(), userMsg("PAR")}
	r1 := e.chat(chatReq(first...))
	require.Equal(t, "tool_calls", r1.finish)
	require.Len(t, r1.calls, 2, "250 ms 内到达的并行调用并进同一条响应")
	next := append(first, asstMsg("", r1.calls...))
	for _, c := range r1.calls {
		var a struct{ Path string }
		require.NoError(t, json.Unmarshal([]byte(c.Function.Arguments), &a))
		next = append(next, toolMsg(c.ID, strings.ToUpper(a.Path)))
	}
	r2 := e.chat(chatReq(next...))
	require.Equal(t, "tool:read:ok:A\ntool:read:ok:B\nboth", r2.content)
}

// mcpCall 像 agy 一样直接向会话的 MCP 租户发一次 tools/call，返回 SSE 正文。
func mcpCall(t *testing.T, s *session, args string) string {
	s.mu.Lock()
	tn, id := s.tenant, s.acpID
	s.mu.Unlock()
	body := `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"read","arguments":` + args + `,"_meta":{"antigravity.google/conversation_id":"` + id + `"}}}`
	req, err := http.NewRequest(http.MethodPost, "http://"+s.e.host.Proxy().Addr()+tn.Path(), strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Authorization", tn.Authorization())
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return string(raw)
}

func TestLateToolCallGoesToNextResponse(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"turns":[{"match":"RUN-TOOL","steps":[{"tool":{"name":"read","arguments":{"path":"a"}}},{"sleepMs":2000},{"text":"after"}]}]}`)
	first := []msg{sysMsg(), userMsg("RUN-TOOL")}
	r1 := e.chat(chatReq(first...))
	require.Len(t, r1.calls, 1)

	s := e.onlySession()
	late := make(chan string, 1)
	go func() { late <- mcpCall(t, s, `{"path":"late"}`) }()
	eventually(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.turn != nil && len(s.turn.events) > 0
	}, "迟到的调用应进回合缓冲")

	second := append(first, asstMsg("", r1.calls...), toolMsg(r1.calls[0].ID, "A"))
	r2 := e.chat(chatReq(second...))
	require.Equal(t, "tool_calls", r2.finish)
	require.Len(t, r2.calls, 1)
	require.JSONEq(t, `{"path":"late"}`, r2.calls[0].Function.Arguments)
	require.Equal(t, "tool:read:ok:A\n", r2.content)

	third := append(second, asstMsg(r2.content, r2.calls...), toolMsg(r2.calls[0].ID, "LATE-RESULT"))
	r3 := e.chat(chatReq(third...))
	require.Equal(t, "after", r3.content)
	require.Equal(t, "stop", r3.finish)
	require.Contains(t, <-late, "LATE-RESULT")
}

func TestImageInput(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	r := e.chat(chatReq(sysMsg(), msg{"role": "user", "content": []msg{
		{"type": "text", "text": "LOOK"},
		{"type": "image_url", "image_url": msg{"url": "data:image/png;base64,iVBORw0KGgo="}},
	}}))
	require.Equal(t, http.StatusOK, r.status)
	require.Contains(t, r.content, "LOOK")
	require.Contains(t, r.content, "[image image/png 12]")
}

func TestLargeToolResultSteers(t *testing.T) {
	t.Parallel()
	e := newEnv(t, toolScript)
	first := []msg{sysMsg(), userMsg("RUN-TOOL")}
	r1 := e.chat(chatReq(first...))
	big := strings.Repeat("0123456789", 2000)
	r2 := e.chat(chatReq(append(first, asstMsg("", r1.calls...), toolMsg(r1.calls[0].ID, big))...))
	require.Equal(t, http.StatusOK, r2.status)
	require.Contains(t, r2.content, "tool:read:ok:[Full output delivered in the matching <tool_result")
	require.Contains(t, r2.content, "steer:<tool_result id=\""+r1.calls[0].ID+"\" name=\"read\">")
	require.Contains(t, r2.content, big)
	require.True(t, strings.HasSuffix(r2.content, "done") || strings.Contains(r2.content, "done"))
}

func TestHoldTimeoutThenLateResult(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"turns":[
		{"match":"RUN-TOOL","usage":{"inputTokens":101,"outputTokens":23},"steps":[{"tool":{"name":"read","arguments":{}}}]},
		{"match":"RESULT-X","usage":{"inputTokens":7,"outputTokens":5},"steps":[{"text":"received"}]},
		{"match":"NEXT","usage":{"inputTokens":2,"outputTokens":3},"steps":[{"text":"done"}]}
	]}`, withConfig(func(c *config.Antigravity) { c.HoldLimit = config.Duration(300 * time.Millisecond) }))
	first := []msg{sysMsg(), userMsg("RUN-TOOL")}
	r1 := e.chat(chatReq(first...))
	require.Len(t, r1.calls, 1)
	s := e.onlySession()
	eventually(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.stateLocked() == conv.StateDetached
	}, "挂起超时后应脱钩")
	require.NotEmpty(t, e.frames("session/cancel"))

	second := append(first, asstMsg("", r1.calls...), toolMsg(r1.calls[0].ID, "RESULT-X"))
	r2 := e.chat(chatReq(second...))
	require.Equal(t, http.StatusOK, r2.status)
	prompts := e.frames("session/prompt")
	require.Contains(t, string(prompts[len(prompts)-1]), "The previous turn was cancelled")
	require.Contains(t, string(prompts[len(prompts)-1]), "RESULT-X")
	require.Equal(t, "stop", r2.finish)
	require.NotNil(t, r2.usage)
	require.Equal(t, 108, r2.usage.PromptTokens)
	require.Equal(t, 28, r2.usage.CompletionTokens)
	r3 := e.chat(chatReq(append(second, asstMsg(r2.content), userMsg("NEXT"))...))
	require.NotNil(t, r3.usage)
	require.Equal(t, 5, r3.usage.TotalTokens, "只补报一次")
}

func TestHistoryChangeReplays(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	r1 := e.chat(chatReq(sysMsg(), userMsg("first")))
	require.Equal(t, "stop", r1.finish)
	before := len(e.frames("session/new"))
	// 压缩之后历史变了
	r2 := e.chat(chatReq(sysMsg(), userMsg("SUMMARY of earlier work"), asstMsg("ok"), userMsg("continue")))
	require.Equal(t, http.StatusOK, r2.status)
	require.Len(t, e.frames("session/new"), before+1, "历史变了应新建会话重放")
	prompts := e.promptTexts()
	last := prompts[len(prompts)-1]
	require.Contains(t, last, "<conversation-checkpoint>")
	require.Contains(t, last, "SUMMARY of earlier work")
	require.Contains(t, last, "continue")
	require.NotEmpty(t, e.frames("session/close"))
}

func TestDisconnectReplaysNextTime(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"turns":[{"match":"SLOW","times":1,"steps":[{"text":"partial\n"},{"waitCancel":true}]}]}`)
	msgs := []msg{sysMsg(), userMsg("SLOW please")}
	closes := len(e.frames("session/close"))
	ctx, cancel := context.WithCancel(context.Background())
	resp := e.post(ctx, "orb-1", "conv-1", chatReq(msgs...))
	buf := make([]byte, 64)
	_, err := resp.Body.Read(buf)
	require.NoError(t, err)
	cancel()
	_ = resp.Body.Close()
	eventually(t, func() bool { return len(e.frames("session/cancel")) > 0 && len(e.frames("session/close")) > closes }, "断开后应取消并关会话")
	before := len(e.frames("session/new"))
	r := e.chat(chatReq(msgs...))
	require.Equal(t, http.StatusOK, r.status)
	require.Len(t, e.frames("session/new"), before+1)
}

func TestUsageFromGenMetadata(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"turns":[{"match":"GEN","steps":[{"genMetadata":{"input":100,"output":20,"cacheRead":30,"cacheWrite":5,"thought":7}},{"text":"x"}]}]}`)
	r := e.chat(chatReq(sysMsg(), userMsg("GEN")))
	require.NotNil(t, r.usage)
	require.Equal(t, 135, r.usage.PromptTokens)
	require.Equal(t, 27, r.usage.CompletionTokens)
	require.Equal(t, 30, r.usage.PromptTokensDetails.CachedTokens)
	require.Equal(t, 5, r.usage.PromptTokensDetails.CacheWriteTokens)
	require.Equal(t, 7, r.usage.CompletionTokensDetails.ReasoningTokens)
}

func TestUsageFallback(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"turns":[{"match":"FB","usage":{"inputTokens":50,"outputTokens":9,"thoughtTokens":3},"steps":[{"text":"x"}]}]}`)
	r := e.chat(chatReq(sysMsg(), userMsg("FB")))
	require.NotNil(t, r.usage)
	require.Equal(t, 50, r.usage.PromptTokens)
	require.Equal(t, 12, r.usage.CompletionTokens)
	require.False(t, e.eng().genOff.Load(), "空表不算不合预期")
}

func TestNonStream(t *testing.T) {
	t.Parallel()
	e := newEnv(t, toolScript)
	req := chatReq(sysMsg(), userMsg("plain"))
	req["stream"] = false
	r := e.chat(req)
	require.Equal(t, http.StatusOK, r.status)
	require.Contains(t, r.header.Get("Content-Type"), "application/json")
	require.True(t, strings.HasSuffix(r.content, "\nplain\n"), r.content)
	require.Equal(t, "stop", r.finish)
	require.NotNil(t, r.usage)

	req = chatReq(sysMsg(), userMsg("RUN-TOOL"))
	req["stream"] = false
	r = e.chatAs("orb-1", "conv-2", req)
	require.Equal(t, "tool_calls", r.finish)
	require.Len(t, r.calls, 1)
}

func TestTripwire(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"turns":[{"match":"NATIVE","steps":[{"native":{"title":"run_command","kind":"execute"}},{"text":"should not run"}]}]}`)
	closes := len(e.frames("session/close"))
	r := e.chat(chatReq(sysMsg(), userMsg("NATIVE")))
	require.Equal(t, http.StatusBadGateway, r.status)
	require.NotNil(t, r.errBody)
	require.Equal(t, "upstream_unavailable", r.errBody.Code)
	require.Contains(t, r.errBody.Message, "原生工具")
	require.NotContains(t, r.content, "should not run")
	eventually(t, func() bool { return len(e.frames("session/close")) > closes }, "绊线应关会话")
}

func TestPermissions(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"turns":[{"match":"PERM","steps":[{"permission":{"title":"run_command","kind":"execute"}},{"tool":{"name":"read","arguments":{},"permission":true}},{"text":"end"}]}]}`)
	first := []msg{sysMsg(), userMsg("PERM")}
	r1 := e.chat(chatReq(first...))
	require.Equal(t, "permission:selected:cancel\n", r1.content, "非本会话 MCP 工具的权限请求一律拒绝")
	require.Len(t, r1.calls, 1, "已公布的 MCP 工具放行")
	r2 := e.chat(chatReq(append(first, asstMsg(r1.content, r1.calls...), toolMsg(r1.calls[0].ID, "R"))...))
	require.Equal(t, "tool:read:ok:R\nend", r2.content)
}

func TestToolChoiceNone(t *testing.T) {
	t.Parallel()
	e := newEnv(t, toolScript)
	req := chatReq(sysMsg(), userMsg("RUN-TOOL"))
	req["tool_choice"] = "none"
	r := e.chat(req)
	require.Equal(t, http.StatusOK, r.status)
	require.Empty(t, r.calls)
	require.Contains(t, r.content, "tool:read:error:"+conv.NoToolsResult)
	require.Equal(t, "stop", r.finish)
}

func TestToolSetChangeCallToolAndSlash(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"turns":[{"match":"CALL-WRITE","steps":[{"tool":{"name":"call_tool","arguments":{"name":"write","arguments":{"text":"/\u2060goal hi"}}}},{"text":"ok"}]}]}`)
	first := []msg{sysMsg(), userMsg("first")}
	r1 := e.chat(chatReq(first...))
	require.Equal(t, "stop", r1.finish)
	writeTool := msg{"type": "function", "function": msg{"name": "write", "parameters": msg{"type": "object", "properties": msg{"text": msg{"type": "string"}}}}}
	req := chatReq(append(first, asstMsg(r1.content), userMsg("CALL-WRITE /goal now"))...)
	req["tools"] = []msg{readTool, writeTool}
	r2 := e.chat(req)
	require.Equal(t, "tool_calls", r2.finish)
	require.Len(t, r2.calls, 1)
	require.Equal(t, "write", r2.calls[0].Function.Name)
	require.JSONEq(t, `{"text":"/goal hi"}`, r2.calls[0].Function.Arguments, "模型写出的参数里斜杠命令应还原")
	prompts := e.promptTexts()
	last := prompts[len(prompts)-1]
	require.Contains(t, last, "<host_tool_update>")
	require.Contains(t, last, "/\u2060goal now", "提示词里的斜杠命令应消解")
}

func TestOneShot(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	req := chatReq(sysMsg(), userMsg("title please"))
	delete(req, "tools")
	closes := len(e.frames("session/close"))
	r := e.chatAs("orb-1", "", req)
	require.Equal(t, http.StatusOK, r.status)
	require.Contains(t, r.content, "title please")
	g := e.eng()
	// 响应写完之后服务端才收尾
	eventually(t, func() bool {
		g.mu.Lock()
		n := len(g.sessions)
		g.mu.Unlock()
		dbs, _ := filepath.Glob(filepath.Join(g.host.GeminiDir(), "antigravity-cli", "conversations", "*.db"))
		return n == 0 && len(e.frames("session/close")) == closes+1 && len(dbs) == 0
	}, "一次性请求答完应关会话、删会话库")
	ents, _ := os.ReadDir(g.ledgerDir)
	require.Empty(t, ents, "一次性请求不留账本")
}

func TestRestartResumesFromLedger(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	first := []msg{sysMsg(), userMsg("first")}
	r1 := e.chat(chatReq(first...))
	require.Equal(t, "stop", r1.finish)
	news := len(e.frames("session/new"))
	e.restart()
	r2 := e.chat(chatReq(append(first, asstMsg(r1.content), userMsg("second"))...))
	require.Equal(t, http.StatusOK, r2.status)
	require.Equal(t, "prompt:second\n", r2.content)
	require.Len(t, e.frames("session/resume"), 1)
	require.Len(t, e.frames("session/new"), news, "重启后应 resume 而不是重放")
}

func TestRestartWhileParkedResumesAsLate(t *testing.T) {
	t.Parallel()
	e := newEnv(t, toolScript)
	first := []msg{sysMsg(), userMsg("RUN-TOOL")}
	r1 := e.chat(chatReq(first...))
	require.Len(t, r1.calls, 1)
	e.restart()
	r2 := e.chat(chatReq(append(first, asstMsg("", r1.calls...), toolMsg(r1.calls[0].ID, "LATE"))...))
	require.Equal(t, http.StatusOK, r2.status)
	require.Contains(t, r2.content, "The previous turn was cancelled")
	require.Contains(t, r2.content, "LATE")
	require.Len(t, e.frames("session/resume"), 1)
}

func TestSweepReclaimsAndExpires(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	first := []msg{sysMsg(), userMsg("first")}
	r1 := e.chat(chatReq(first...))
	g := e.eng()
	require.Equal(t, 1, g.liveSessions())
	eventually(t, func() bool {
		g.sweep(time.Now().Add(6 * time.Minute))
		return g.liveSessions() == 0
	}, "空闲超时应回收 worker")
	r2 := e.chat(chatReq(append(first, asstMsg(r1.content), userMsg("again"))...))
	require.Equal(t, "prompt:again\n", r2.content)
	require.Len(t, e.frames("session/resume"), 1)

	eventually(t, func() bool {
		g.sweep(time.Now().Add(400 * time.Hour))
		ents, _ := os.ReadDir(g.ledgerDir)
		return len(ents) == 0 && g.liveSessions() == 0
	}, "过期的账本应清掉")
}

func TestConcurrencyLimitAndReclaim(t *testing.T) {
	t.Parallel()
	e := newEnv(t, toolScript,
		withConfig(func(c *config.Antigravity) { c.MaxSessions = 1 }),
		withEngine(func(g *engine) { g.queueWait = 300 * time.Millisecond }))
	a := []msg{sysMsg(), userMsg("RUN-TOOL")}
	ra := e.chatAs("orb-1", "A", chatReq(a...))
	require.Len(t, ra.calls, 1)
	rb := e.chatAs("orb-1", "B", chatReq(sysMsg(), userMsg("hello")))
	require.Equal(t, http.StatusTooManyRequests, rb.status)
	require.Equal(t, "concurrent_limit", rb.errBody.Code)
	require.Equal(t, "5", rb.header.Get("Retry-After"))

	ra2 := e.chatAs("orb-1", "A", chatReq(append(a, asstMsg("", ra.calls...), toolMsg(ra.calls[0].ID, "x"))...))
	require.Equal(t, "stop", ra2.finish)
	closes := len(e.frames("session/close"))
	rb2 := e.chatAs("orb-1", "B", chatReq(sysMsg(), userMsg("hello")))
	require.Equal(t, http.StatusOK, rb2.status)
	require.Len(t, e.frames("session/close"), closes+1, "满了应回收最久没用的空闲会话")
}

func TestPerOrbTurnLimit(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"turns":[{"match":"SLOW","steps":[{"text":"x"},{"sleepMs":1500},{"text":"y"}]}]}`,
		withEngine(func(g *engine) { g.queueWait, g.perOrb = 300*time.Millisecond, 1 }))
	done := make(chan *result, 1)
	go func() { done <- e.chatAs("orb-1", "A", chatReq(sysMsg(), userMsg("SLOW"))) }()
	g := e.eng()
	eventually(t, func() bool {
		g.mu.Lock()
		defer g.mu.Unlock()
		return g.orbTurns["orb-1"] == 1
	}, "第一个回合应在进行")
	rb := e.chatAs("orb-1", "B", chatReq(sysMsg(), userMsg("hi")))
	require.Equal(t, http.StatusTooManyRequests, rb.status)
	require.Equal(t, "concurrent_limit", rb.errBody.Code)
	rc := e.chatAs("orb-2", "C", chatReq(sysMsg(), userMsg("hi")))
	require.Equal(t, http.StatusOK, rc.status, "别的 orb 不受影响")
	require.Equal(t, "xy", (<-done).content)
}

func TestForgetOrb(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	e.chatAs("orb-1", "c1", chatReq(sysMsg(), userMsg("one")))
	e.chatAs("orb-2", "c2", chatReq(sysMsg(), userMsg("two")))
	g := e.eng()
	ledgers := func() []string {
		ents, _ := os.ReadDir(g.ledgerDir)
		var out []string
		for _, de := range ents {
			out = append(out, de.Name())
		}
		return out
	}
	stores := func() int {
		dbs, _ := filepath.Glob(filepath.Join(g.host.GeminiDir(), "antigravity-cli", "conversations", "*.db"))
		return len(dbs)
	}
	eventually(t, func() bool { return len(ledgers()) == 2 && stores() == 2 }, "两台 orb 各有账本与会话库")
	e.svc.ForgetOrb("orb-1")
	require.Len(t, ledgers(), 1)
	require.Equal(t, 1, stores())
	// 只在盘上的账本（重启后）也清
	e.restart()
	g = e.eng()
	e.svc.ForgetOrb("orb-2")
	require.Empty(t, ledgers())
	require.Zero(t, stores())
}

func TestGatewayBasics(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	r := e.chatAs("none", "", chatReq(sysMsg(), userMsg("x")))
	require.Equal(t, http.StatusForbidden, r.status)

	get := func(path string) (int, string) {
		req, _ := http.NewRequest(http.MethodGet, e.srv.URL+path, nil)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}
	code, body := get("/v1/models")
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, body, "gemini-4-carbon")
	require.Contains(t, body, "gemini-4-hydrogen")
	code, body = get("/version")
	require.Equal(t, http.StatusNotFound, code)
	require.Contains(t, body, `"error"`)

	resp, err := http.Post(e.srv.URL+"/v1/chat/completions", "application/json", strings.NewReader("{"))
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)

	req := chatReq(sysMsg(), userMsg("x"))
	req["model"] = "no-such-model"
	r = e.chat(req)
	require.Equal(t, http.StatusNotFound, r.status)
	require.Equal(t, "model_not_found", r.errBody.Code)
}

func TestLoginFlowAndBuiltins(t *testing.T) {
	t.Parallel()
	e := newBareEnv(t, "")
	ctx := context.Background()
	require.Nil(t, e.svc.Builtins())
	require.False(t, e.svc.Active())

	_, err := e.svc.UpdateSettings(ctx, agyapi.SettingsPatch{Enabled: new(true)})
	require.ErrorIs(t, err, agyapi.ErrRiskAckRequired)
	_, err = e.svc.UpdateSettings(ctx, agyapi.SettingsPatch{CloakRules: &[]agyapi.CloakRule{{ID: "x", Pattern: "", Scope: "all"}}})
	ae, ok := agyapi.AsError(err)
	require.True(t, ok)
	require.Equal(t, "invalid_rule", ae.Code)
	e.enable()
	require.False(t, e.svc.Active(), "没登录不注入")
	r := e.chat(chatReq(sysMsg(), userMsg("x")))
	require.Equal(t, http.StatusUnauthorized, r.status)
	require.Equal(t, "antigravity_login_required", r.errBody.Code)

	ls, err := e.svc.BeginLogin(ctx)
	require.NoError(t, err)
	_, err = e.svc.BeginLogin(ctx)
	require.ErrorIs(t, err, agyapi.ErrLoginBusy)
	_, err = e.svc.FinishLogin(ctx, "nope", "good-code")
	require.ErrorIs(t, err, agyapi.ErrLoginNotFound)
	st, err := e.svc.Status(ctx)
	require.NoError(t, err)
	require.Equal(t, ls.LoginID, st.LoginID)
	_, err = e.svc.FinishLogin(ctx, ls.LoginID, "bad-code")
	ae, ok = agyapi.AsError(err)
	require.True(t, ok, "%v", err)
	require.Equal(t, "invalid_code", ae.Code)
	require.False(t, e.svc.Active())

	var ls2 agyapi.LoginStart
	eventually(t, func() bool {
		ls2, err = e.svc.BeginLogin(ctx)
		return err == nil
	}, "上一次登录结束后应能再登录")
	applies := e.applies.Load()
	st, err = e.svc.FinishLogin(ctx, ls2.LoginID, "good-code")
	require.NoError(t, err)
	require.Equal(t, agyapi.AccountOK, st.Account.State)
	require.Equal(t, "owner@example.com", st.Account.Email)
	require.Len(t, st.Models, 2)
	require.Equal(t, "gemini-4-carbon", st.Models[0].ID)
	require.Greater(t, e.applies.Load(), applies)
	require.True(t, st.Available)

	b := e.svc.Builtins()
	require.Len(t, b, 1)
	require.Equal(t, "antigravity", b[0].Key)
	node := b[0].Node
	require.Equal(t, "openai-completions", node["api"])
	require.Equal(t, "none", node["auth"])
	compat := node["compat"].(map[string]any)
	require.Equal(t, sessionHeader, compat["sessionHeader"])
	models := node["models"].([]any)
	require.Len(t, models, 2)
	m0 := models[0].(map[string]any)
	require.Equal(t, "gemini-4-carbon", m0["id"])
	require.Equal(t, conv.DeclaredContextWindow, m0["contextWindow"])
	require.Equal(t, map[string]any{"mode": "effort", "efforts": []string{"low", "medium", "high"}, "defaultLevel": "medium"}, m0["thinking"])
	require.Equal(t, map[string]any{"input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0}, m0["cost"])

	// 停用即不注入
	_, err = e.svc.UpdateSettings(ctx, agyapi.SettingsPatch{Enabled: new(false)})
	require.NoError(t, err)
	require.Nil(t, e.svc.Builtins())
	e.enable()
	require.True(t, e.svc.Active())

	e.chat(chatReq(sysMsg(), userMsg("x")))
	applies = e.applies.Load()
	st, err = e.svc.SignOut(ctx)
	require.NoError(t, err)
	require.Equal(t, agyapi.AccountSignedOut, st.Account.State)
	require.Empty(t, st.Models)
	require.False(t, e.svc.Active())
	require.Greater(t, e.applies.Load(), applies)
	ents, _ := os.ReadDir(e.eng().ledgerDir)
	require.Empty(t, ents)
}

func TestInstallBusyWithAgyPath(t *testing.T) {
	t.Parallel()
	e := newBareEnv(t, "")
	_, err := e.svc.InstallBinary(context.Background())
	require.NoError(t, err)
	eventually(t, func() bool {
		st, _ := e.svc.Status(context.Background())
		return st.Binary.Install != nil && st.Binary.Install.State == "failed"
	}, "配了 agy_path 时安装应失败并如实报告")
}

// ---- 错误映射 ----

func TestErrorMapping(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		steps      string
		status     int
		code       string
		retryAfter string
		account    agyapi.AccountState
	}{
		{"quota", `[{"text":"⚠ Individual quota reached. Your quota Resets in 4h12m3s.\n"}]`, 429, "insufficient_quota", "15123", ""},
		{"rate", `[{"text":"⚠ Error: RESOURCE_EXHAUSTED\n"}]`, 429, "rate_limit_exceeded", "", ""},
		{"overloaded", `[{"text":"⚠ Our servers are experiencing high traffic right now, please try again in a minute.\n"}]`, 503, "overloaded", "60", ""},
		{"crash", `[{"exit":3}]`, 502, "upstream_unavailable", "", ""},
		{"login", `[{"error":{"code":-32000,"message":"Authentication required"}}]`, 401, "antigravity_login_required", "", agyapi.AccountReauth},
		{"verification", `[{"text":"⚠ VALIDATION_REQUIRED: Verification Required https://accounts.google.com/signin/continue?x=1\n"}]`, 403, "antigravity_verification_required", "", agyapi.AccountVerification},
		{"suspended", `[{"text":"⚠ 403 PERMISSION_DENIED, reason: TOS_VIOLATION\n"}]`, 403, "antigravity_suspended", "", agyapi.AccountSuspended},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			extra := ""
			if tc.account == agyapi.AccountSuspended {
				// 停用要独立确认：额度查询同样报停用
				extra = `"usage":{"status":"FAILED","error":"403 PERMISSION_DENIED, reason: TOS_VIOLATION"},`
			}
			e := newEnv(t, `{`+extra+`"turns":[{"match":"BOOM","steps":`+tc.steps+`}]}`)
			r := e.chat(chatReq(sysMsg(), userMsg("BOOM")))
			require.Equal(t, tc.status, r.status, "首个事件之前的错误用真实状态码")
			require.NotNil(t, r.errBody)
			require.Equal(t, tc.code, r.errBody.Code)
			require.Equal(t, tc.retryAfter, r.header.Get("Retry-After"))
			st, err := e.svc.Status(context.Background())
			require.NoError(t, err)
			if tc.account == "" {
				require.Equal(t, agyapi.AccountOK, st.Account.State)
				return
			}
			require.Equal(t, tc.account, st.Account.State)
			require.False(t, e.svc.Active())
			if tc.account == agyapi.AccountVerification {
				require.Equal(t, "https://accounts.google.com/signin/continue?x=1", st.Account.Detail)
			}
			// 熔断：之后不再起会话，直到重新登录
			news := len(e.frames("session/new"))
			r = e.chat(chatReq(sysMsg(), userMsg("again")))
			require.Equal(t, tc.status, r.status)
			require.Equal(t, tc.code, r.errBody.Code)
			require.Len(t, e.frames("session/new"), news)
			e.signIn()
			r = e.chat(chatReq(sysMsg(), userMsg("again")))
			require.Equal(t, http.StatusOK, r.status)
		})
	}
}

func TestContextTooLarge(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	r := e.chat(chatReq(sysMsg(), userMsg(strings.Repeat("a", 1_300_000))))
	require.Equal(t, http.StatusBadRequest, r.status)
	require.Equal(t, "context_length_exceeded", r.errBody.Code)
}

func TestErrorAfterStreamStarted(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"turns":[{"match":"BOOM","steps":[{"text":"hello\n"},{"error":{"code":-32603,"message":"internal failure"}}]}]}`)
	r := e.chat(chatReq(sysMsg(), userMsg("BOOM")))
	require.Equal(t, http.StatusOK, r.status)
	require.Equal(t, "hello\n", r.content)
	require.NotNil(t, r.errBody)
	require.Equal(t, "upstream_unavailable", r.errBody.Code)
}

func TestPromptRejected(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"turns":[{"match":"BOOM","steps":[{"text":"⚠ Error: RESOURCE_EXHAUSTED\n"}]}]}`)
	req := chatReq(sysMsg(), userMsg("BOOM"))
	r := e.chat(req)
	require.Equal(t, http.StatusTooManyRequests, r.status)
	require.Equal(t, "rate_limit_exceeded", r.errBody.Code)
	r = e.chat(req)
	require.Equal(t, http.StatusBadRequest, r.status)
	require.Equal(t, "antigravity_prompt_rejected", r.errBody.Code)
	st, err := e.svc.Status(context.Background())
	require.NoError(t, err)
	require.NotZero(t, st.Diagnostics.LastPromptRejectedAt)
	require.NotEmpty(t, st.Diagnostics.LastError)
}

func TestNoticeLinesFiltered(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"turns":[{"match":"RETRY","steps":[{"text":"⚠ API error (attempt 1): RESOURCE_EXHAUSTED (code 429): busy\n"},{"text":"real answer"}]}]}`)
	r := e.chat(chatReq(sysMsg(), userMsg("RETRY")))
	require.Equal(t, http.StatusOK, r.status)
	require.Equal(t, "real answer", r.content)
}

func TestProviderNodeIsYAMLFriendly(t *testing.T) {
	t.Parallel()
	node := providerNode([]agyapi.Model{conv.ModelMeta("gemini-4-carbon", nil), conv.ModelMeta("gpt-oss-120b-medium", nil)})
	raw, err := json.Marshal(node)
	require.NoError(t, err)
	require.True(t, bytes.Contains(raw, []byte(`"reasoning":false`)), "没有档位的模型不声明思考")
	m1 := node["models"].([]any)[1].(map[string]any)
	_, has := m1["thinking"]
	require.False(t, has)
}
