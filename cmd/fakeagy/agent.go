package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"

	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// frame 是一帧 JSON-RPC。
type frame struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCErr         `json:"error,omitempty"`
}

// agent 是 acp 模式的状态。
type agent struct {
	s         *Script
	geminiDir string
	stderr    io.Writer
	logFile   string
	record    string
	picker    turnPicker

	wmu sync.Mutex
	out io.Writer

	recMu sync.Mutex

	nextID  atomic.Int64
	pmu     sync.Mutex
	pending map[int64]chan *frame

	mu       sync.Mutex
	sessions map[string]*session
	turns    sync.WaitGroup
	seq      atomic.Int64
}

// session 是一个 ACP 会话。
type session struct {
	id      string
	cwd     string
	model   string
	level   string
	clients []*mcpClient
	used    int64
	history []histEntry
	turn    *turn
}

type histEntry struct{ user, agent string }

// turn 是进行中的回合。
type turn struct {
	ctx    context.Context
	cancel context.CancelFunc
	reqID  json.RawMessage
	steers []string
}

func newAgent(s *Script, o options, out, stderr io.Writer, record string) *agent {
	return &agent{s: s, geminiDir: o.geminiDir, logFile: o.logFile, record: record, out: out, stderr: stderr,
		pending: map[int64]chan *frame{}, sessions: map[string]*session{}}
}

func (a *agent) logf(format string, args ...any) {
	line := fmt.Sprintf("fakeagy: "+format+"\n", args...)
	_, _ = io.WriteString(a.stderr, line)
	if a.logFile != "" {
		if f, err := os.OpenFile(a.logFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			_, _ = f.WriteString(line)
			_ = f.Close()
		}
	}
}

func (a *agent) recordLine(line []byte) {
	if a.record == "" {
		return
	}
	a.recMu.Lock()
	defer a.recMu.Unlock()
	f, err := os.OpenFile(a.record, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		a.logf("记录失败：%v", err)
		return
	}
	_, _ = f.Write(append(bytes.TrimRight(line, "\r\n"), '\n'))
	_ = f.Close()
}

func (a *agent) write(f *frame) {
	f.JSONRPC = "2.0"
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(f); err != nil {
		a.logf("编码失败：%v", err)
		return
	}
	a.wmu.Lock()
	defer a.wmu.Unlock()
	_, _ = a.out.Write(buf.Bytes())
}

func mustJSON(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return raw
}

func (a *agent) respond(id json.RawMessage, result any) {
	a.write(&frame{ID: id, Result: mustJSON(result)})
}

func (a *agent) respondErr(id json.RawMessage, e *RPCErr) {
	a.write(&frame{ID: id, Error: e})
}

func (a *agent) notify(method string, params any) {
	a.write(&frame{Method: method, Params: mustJSON(params)})
}

func (a *agent) update(sessionID string, upd map[string]any) {
	a.notify("session/update", map[string]any{"sessionId": sessionID, "update": upd})
}

// request 向客户端发请求并等响应（ctx 取消时放弃）。
func (a *agent) request(ctx context.Context, method string, params any) (*frame, error) {
	id := a.nextID.Add(1)
	ch := make(chan *frame, 1)
	a.pmu.Lock()
	a.pending[id] = ch
	a.pmu.Unlock()
	defer func() {
		a.pmu.Lock()
		delete(a.pending, id)
		a.pmu.Unlock()
	}()
	a.write(&frame{ID: json.RawMessage(strconv.FormatInt(id, 10)), Method: method, Params: mustJSON(params)})
	select {
	case f := <-ch:
		return f, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// serve 读 stdin 直到 EOF。
func (a *agent) serve(ctx context.Context, stdin io.Reader) int {
	br := bufio.NewReaderSize(stdin, 1<<20)
	lines := make(chan []byte)
	go func() {
		defer close(lines)
		for {
			line, err := br.ReadBytes('\n')
			if len(bytes.TrimSpace(line)) > 0 {
				lines <- line
			}
			if err != nil {
				return
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			a.shutdown()
			return 0
		case line, ok := <-lines:
			if !ok {
				a.shutdown()
				return 0
			}
			a.recordLine(line)
			a.dispatch(line)
		}
	}
}

func (a *agent) shutdown() {
	a.mu.Lock()
	for _, s := range a.sessions {
		if s.turn != nil {
			s.turn.cancel()
		}
	}
	a.mu.Unlock()
	a.turns.Wait()
}

func (a *agent) dispatch(line []byte) {
	var f frame
	if err := json.Unmarshal(line, &f); err != nil {
		a.logf("帧无法解析：%v", err)
		return
	}
	hasID := len(f.ID) > 0 && string(f.ID) != "null"
	if f.Method == "" {
		if !hasID {
			return
		}
		n, err := strconv.ParseInt(string(f.ID), 10, 64)
		if err != nil {
			return
		}
		a.pmu.Lock()
		ch := a.pending[n]
		a.pmu.Unlock()
		if ch != nil {
			ch <- &f
		}
		return
	}
	if !hasID {
		if f.Method == "session/cancel" && !a.s.IgnoreCancel {
			var p struct {
				SessionID string `json:"sessionId"`
			}
			_ = json.Unmarshal(f.Params, &p)
			a.mu.Lock()
			if s := a.sessions[p.SessionID]; s != nil && s.turn != nil {
				s.turn.cancel()
			}
			a.mu.Unlock()
		}
		return
	}
	switch f.Method {
	case "initialize":
		a.initialize(f.ID, f.Params)
	case "session/new":
		go a.newSession(f.ID, f.Params)
	case "session/resume", "session/load":
		go a.resumeSession(f.ID, f.Method, f.Params)
	case "session/close":
		a.closeSession(f.ID, f.Params)
	case "session/set_config_option":
		a.setConfig(f.ID, f.Params)
	case "session/prompt":
		a.prompt(f.ID, f.Params)
	default:
		a.respondErr(f.ID, &RPCErr{Code: -32601, Message: "Method not found: " + f.Method})
	}
}

func (a *agent) initialize(id, params json.RawMessage) {
	a.respond(id, map[string]any{
		"protocolVersion": 1,
		"agentCapabilities": map[string]any{
			"loadSession":         true,
			"promptCapabilities":  map[string]any{"image": true, "audio": a.s.Audio, "embeddedContext": true},
			"mcpCapabilities":     map[string]any{"http": true, "sse": false},
			"sessionCapabilities": map[string]any{"close": map[string]any{}, "resume": map[string]any{}, "list": map[string]any{}},
		},
		"agentInfo": map[string]any{"name": "antigravity", "title": "Antigravity", "version": a.s.version()},
		"authMethods": []map[string]any{
			{"id": "oauth-personal", "name": "Log in with Google"},
			{"id": "terminal-login", "name": "Terminal login"},
		},
	})
}

func (a *agent) loggedIn() bool {
	if a.geminiDir == "" {
		return false
	}
	_, err := os.Stat(tokenPath(a.geminiDir))
	return err == nil
}

var errAuth = &RPCErr{Code: -32000, Message: "Authentication required"}

type sessionParams struct {
	SessionID  string      `json:"sessionId"`
	Cwd        string      `json:"cwd"`
	McpServers []mcpServer `json:"mcpServers"`
}

func (a *agent) newSession(id, params json.RawMessage) {
	if a.s.NewSessionError != nil {
		a.respondErr(id, a.s.NewSessionError)
		return
	}
	if a.s.RequireLogin && !a.loggedIn() {
		a.respondErr(id, errAuth)
		return
	}
	var p sessionParams
	if err := json.Unmarshal(params, &p); err != nil {
		a.respondErr(id, &RPCErr{Code: -32602, Message: err.Error()})
		return
	}
	s := &session{id: newUUID(), cwd: p.Cwd, model: a.s.models()[0].Value}
	_, s.level, _ = a.s.modelConfig(s.model)
	if a.geminiDir != "" {
		if err := createStore(a.geminiDir, s.id); err != nil {
			a.respondErr(id, &RPCErr{Code: -32603, Message: "建会话库失败：" + err.Error()})
			return
		}
	}
	s.clients = a.connectMCP(p.McpServers)
	a.mu.Lock()
	a.sessions[s.id] = s
	a.mu.Unlock()
	resp := a.sessionState(s)
	resp["sessionId"] = s.id
	a.respond(id, resp)
	a.announceCommands(s.id)
}

func (a *agent) resumeSession(id json.RawMessage, method string, params json.RawMessage) {
	if a.s.ResumeError != nil {
		a.respondErr(id, a.s.ResumeError)
		return
	}
	if a.s.RequireLogin && !a.loggedIn() {
		a.respondErr(id, errAuth)
		return
	}
	var p sessionParams
	if err := json.Unmarshal(params, &p); err != nil {
		a.respondErr(id, &RPCErr{Code: -32602, Message: err.Error()})
		return
	}
	a.mu.Lock()
	s := a.sessions[p.SessionID]
	a.mu.Unlock()
	if s == nil {
		if a.geminiDir == "" || !storeExists(a.geminiDir, p.SessionID) {
			a.respondErr(id, &RPCErr{Code: -32603, Message: "Session " + p.SessionID + " not found"})
			return
		}
		s = &session{id: p.SessionID, cwd: p.Cwd, model: a.s.models()[0].Value}
		_, s.level, _ = a.s.modelConfig(s.model)
	}
	clients := a.connectMCP(p.McpServers)
	a.mu.Lock()
	s.clients = clients
	a.sessions[s.id] = s
	history := append([]histEntry(nil), s.history...)
	a.mu.Unlock()
	if method == "session/load" {
		for _, h := range history {
			a.update(s.id, map[string]any{"sessionUpdate": "user_message_chunk", "content": textBlock(h.user)})
			a.update(s.id, map[string]any{"sessionUpdate": "agent_message_chunk", "content": textBlock(h.agent)})
		}
	}
	a.respond(id, a.sessionState(s))
	a.announceCommands(s.id)
}

func (a *agent) closeSession(id, params json.RawMessage) {
	if a.s.CloseError != nil {
		a.respondErr(id, a.s.CloseError)
		return
	}
	var p struct {
		SessionID string `json:"sessionId"`
	}
	_ = json.Unmarshal(params, &p)
	a.mu.Lock()
	s := a.sessions[p.SessionID]
	delete(a.sessions, p.SessionID)
	if s != nil && s.turn != nil {
		s.turn.cancel()
	}
	a.mu.Unlock()
	a.respond(id, map[string]any{})
}

func (a *agent) announceCommands(sessionID string) {
	cmds := []map[string]any{}
	for _, c := range a.s.commands() {
		cmds = append(cmds, map[string]any{"name": c, "description": "/" + c})
	}
	a.update(sessionID, map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": cmds})
}

// sessionState 是 session/new / resume / set_config_option 共用的 configOptions 与 models。
func (a *agent) sessionState(s *session) map[string]any {
	a.mu.Lock()
	model, level := s.model, s.level
	a.mu.Unlock()
	return map[string]any{"configOptions": a.configOptions(model, level), "models": a.modelList(model)}
}

func (a *agent) configOptions(model, level string) []map[string]any {
	var modelOpts any
	if a.s.GroupedModels {
		modelOpts = []map[string]any{{"group": "gemini", "name": "Gemini", "options": a.s.models()}}
	} else {
		modelOpts = a.s.models()
	}
	out := []map[string]any{{"id": "model", "name": "Model", "category": "model", "type": "select", "currentValue": model, "options": modelOpts}}
	if lv, _, _ := a.s.modelConfig(model); len(lv) > 0 {
		opts := make([]map[string]any, len(lv))
		for i, l := range lv {
			opts[i] = map[string]any{"value": l, "name": strings.ToUpper(l[:1]) + l[1:]}
		}
		out = append(out, map[string]any{"id": "thought_level", "name": "Thinking", "category": "thought_level", "type": "select", "currentValue": level, "options": opts})
	}
	return out
}

func (a *agent) modelList(current string) map[string]any {
	var avail []map[string]any
	for _, m := range a.s.models() {
		avail = append(avail, map[string]any{"modelId": m.Value, "name": m.Name})
	}
	return map[string]any{"availableModels": avail, "currentModelId": current}
}

func (a *agent) setConfig(id, params json.RawMessage) {
	var p struct {
		SessionID string `json:"sessionId"`
		ConfigID  string `json:"configId"`
		Value     string `json:"value"`
	}
	_ = json.Unmarshal(params, &p)
	a.mu.Lock()
	s := a.sessions[p.SessionID]
	a.mu.Unlock()
	if s == nil {
		a.respondErr(id, &RPCErr{Code: -32603, Message: "Session " + p.SessionID + " not found"})
		return
	}
	valid := false
	switch p.ConfigID {
	case "model":
		for _, m := range a.s.models() {
			valid = valid || m.Value == p.Value
		}
	case "thought_level":
		a.mu.Lock()
		levels, _, _ := a.s.modelConfig(s.model)
		a.mu.Unlock()
		for _, l := range levels {
			valid = valid || l == p.Value
		}
	}
	if !valid {
		a.respondErr(id, &RPCErr{Code: -32602, Message: fmt.Sprintf("Invalid value %q for config option %q", p.Value, p.ConfigID)})
		return
	}
	var size int64
	a.mu.Lock()
	if p.ConfigID == "model" {
		s.model = p.Value
		_, s.level, size = a.s.modelConfig(s.model)
	} else {
		s.level = p.Value
	}
	a.mu.Unlock()
	if size > 0 {
		a.update(s.id, map[string]any{"sessionUpdate": "usage_update", "used": 0, "size": size})
	}
	a.respond(id, map[string]any{"configOptions": a.sessionState(s)["configOptions"]})
}

func textBlock(s string) map[string]any { return map[string]any{"type": "text", "text": s} }

// promptText 取 prompt 里全部 text 块与 resource 的 text，以换行连接；图片记成 [image <mime> <长度>]。
func promptText(blocks []json.RawMessage) string {
	var parts []string
	for _, raw := range blocks {
		var b struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Data     string `json:"data"`
			MimeType string `json:"mimeType"`
			Resource struct {
				Text string `json:"text"`
			} `json:"resource"`
		}
		if json.Unmarshal(raw, &b) != nil {
			continue
		}
		switch b.Type {
		case "text":
			parts = append(parts, b.Text)
		case "resource":
			parts = append(parts, b.Resource.Text)
		case "image":
			parts = append(parts, fmt.Sprintf("[image %s %d]", b.MimeType, len(b.Data)))
		}
	}
	return strings.Join(parts, "\n")
}

func (a *agent) prompt(id, params json.RawMessage) {
	var p struct {
		SessionID string            `json:"sessionId"`
		Prompt    []json.RawMessage `json:"prompt"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		a.respondErr(id, &RPCErr{Code: -32602, Message: err.Error()})
		return
	}
	text := promptText(p.Prompt)
	a.mu.Lock()
	s := a.sessions[p.SessionID]
	if s == nil {
		a.mu.Unlock()
		a.respondErr(id, &RPCErr{Code: -32603, Message: "Session " + p.SessionID + " not found"})
		return
	}
	if t := s.turn; t != nil { // steering
		old := t.reqID
		t.reqID = id
		t.steers = append(t.steers, text)
		a.mu.Unlock()
		if d := a.s.SteerHoldMs; d > 0 {
			go func() {
				time.Sleep(time.Duration(d) * time.Millisecond)
				a.respond(old, map[string]any{"stopReason": "end_turn"})
			}()
			return
		}
		a.respond(old, map[string]any{"stopReason": "end_turn"})
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	t := &turn{ctx: ctx, cancel: cancel, reqID: id}
	s.turn = t
	a.mu.Unlock()
	script := a.picker.pick(a.s.Turns, text)
	a.turns.Add(1)
	go func() {
		defer a.turns.Done()
		a.runTurn(s, t, script, text)
	}()
}

// turnRun 是一个回合执行中的累计。
type turnRun struct {
	s       *session
	t       *turn
	text    string
	out     strings.Builder
	thought int
}

func (a *agent) runTurn(s *session, t *turn, script Turn, text string) {
	r := &turnRun{s: s, t: t, text: text}
	stop := cmpOr(script.StopReason, "end_turn")
	var rpcErr *RPCErr
	for _, st := range script.Steps {
		if t.ctx.Err() != nil {
			break
		}
		reason, e := a.step(r, st)
		a.flushSteers(r)
		if e != nil {
			rpcErr = e
			break
		}
		if reason != "" {
			stop = reason
			break
		}
	}
	cancelled := t.ctx.Err() != nil
	a.mu.Lock()
	id := t.reqID
	s.turn = nil
	s.used += int64(len(text)/4 + 1)
	s.history = append(s.history, histEntry{user: text, agent: r.out.String()})
	used := s.used
	a.mu.Unlock()
	t.cancel()
	if cancelled {
		a.respond(id, map[string]any{"stopReason": "cancelled", "usage": script.Usage})
		return
	}
	if rpcErr != nil {
		a.respondErr(id, rpcErr)
		return
	}
	a.update(s.id, map[string]any{"sessionUpdate": "usage_update", "used": used, "size": a.s.contextSize()})
	resp := map[string]any{"stopReason": stop}
	switch {
	case script.Usage == nil:
		in, outTok := int64(len(text)/4+1), int64(r.out.Len()/4+1)
		th := int64(r.thought / 4)
		resp["usage"] = map[string]any{"inputTokens": in, "outputTokens": outTok, "thoughtTokens": th, "totalTokens": in + outTok + th}
	case string(script.Usage) != "null":
		resp["usage"] = script.Usage
	}
	a.respond(id, resp)
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (a *agent) flushSteers(r *turnRun) {
	a.mu.Lock()
	steers := r.t.steers
	r.t.steers = nil
	a.mu.Unlock()
	for _, s := range steers {
		a.emit(r, "agent_message_chunk", "steer:"+s+"\n", 0)
	}
}

// emit 发文本或思考，chunk > 0 时按字符切块。
func (a *agent) emit(r *turnRun, kind, text string, chunk int) {
	if kind == "agent_message_chunk" {
		r.out.WriteString(text)
	} else {
		r.thought += len(text)
	}
	pieces := []string{text}
	if chunk > 0 {
		pieces = splitRunes(text, chunk)
	}
	for i, p := range pieces {
		if i > 0 && a.s.DelayMs > 0 && !sleepCtx(r.t.ctx, time.Duration(a.s.DelayMs)*time.Millisecond) {
			return
		}
		a.update(r.s.id, map[string]any{"sessionUpdate": kind, "content": textBlock(p)})
	}
}

func splitRunes(s string, n int) []string {
	var out []string
	for len(s) > 0 {
		i, count := 0, 0
		for i < len(s) && count < n {
			_, size := utf8.DecodeRuneInString(s[i:])
			i += size
			count++
		}
		out = append(out, s[:i])
		s = s[i:]
	}
	return out
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	tm := time.NewTimer(d)
	defer tm.Stop()
	select {
	case <-tm.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// step 执行一步；返回非空 stopReason 表示立即结束，*RPCErr 表示以错误结束。
func (a *agent) step(r *turnRun, st Step) (string, *RPCErr) {
	ctx := r.t.ctx
	switch {
	case st.Text != "":
		a.emit(r, "agent_message_chunk", st.Text, st.Chunk)
	case st.Thought != "":
		a.emit(r, "agent_thought_chunk", st.Thought, st.Chunk)
	case st.Echo:
		a.emit(r, "agent_message_chunk", "prompt:"+r.text+"\n", 0)
	case st.Tool != nil:
		res := a.callTools(r, []ToolStep{*st.Tool})
		if ctx.Err() == nil {
			a.emit(r, "agent_message_chunk", res[0], 0)
		}
	case len(st.Tools) > 0:
		res := a.callTools(r, st.Tools)
		if ctx.Err() == nil {
			a.emit(r, "agent_message_chunk", strings.Join(res, ""), 0)
		}
	case st.ListTools:
		names := "tools:"
		if c := a.client(r.s, ""); c != nil {
			list, err := c.listTools(ctx)
			if err != nil {
				names += "error:" + err.Error()
			} else {
				names += strings.Join(list, ",")
			}
		}
		a.emit(r, "agent_message_chunk", names+"\n", 0)
	case st.Native != nil:
		a.native(r, st.Native)
	case st.Permission != nil:
		outcome, option := a.askPermission(r, "perm-"+strconv.FormatInt(a.seq.Add(1), 10), st.Permission.Title, cmpOr(st.Permission.Kind, "other"), nil)
		if ctx.Err() == nil {
			a.emit(r, "agent_message_chunk", "permission:"+outcome+":"+option+"\n", 0)
		}
	case st.UsageUpdate != nil:
		a.update(r.s.id, map[string]any{"sessionUpdate": "usage_update", "used": st.UsageUpdate.Used, "size": st.UsageUpdate.Size})
	case st.GenMetadata != nil:
		if a.geminiDir == "" {
			a.logf("genMetadata 需要 --gemini-dir")
			break
		}
		if err := appendGenMetadata(a.geminiDir, r.s.id, *st.GenMetadata); err != nil {
			a.logf("写 gen_metadata 失败：%v", err)
		}
	case st.SleepMs > 0:
		sleepCtx(ctx, time.Duration(st.SleepMs)*time.Millisecond)
	case st.WaitCancel:
		<-ctx.Done()
	case st.Error != nil:
		return "", st.Error
	case st.Stop != "":
		return st.Stop, nil
	case st.Exit != nil:
		a.wmu.Lock() // 不再写出任何帧
		os.Exit(*st.Exit)
	}
	return "", nil
}

// askPermission 发 session/request_permission，返回 (outcome, optionId)；allowed 的判据是选中 proceed_*。
func (a *agent) askPermission(r *turnRun, toolCallID, title, kind string, rawInput json.RawMessage) (string, string) {
	tc := map[string]any{"toolCallId": toolCallID, "title": title, "kind": kind}
	if len(rawInput) > 0 {
		tc["rawInput"] = rawInput
	}
	f, err := a.request(r.t.ctx, "session/request_permission", map[string]any{
		"sessionId": r.s.id,
		"toolCall":  tc,
		"options": []map[string]any{
			{"optionId": "proceed_once", "name": "Allow", "kind": "allow_once"},
			{"optionId": "proceed_always", "name": "Always allow", "kind": "allow_always"},
			{"optionId": "cancel", "name": "Deny", "kind": "reject_once"},
		},
	})
	if err != nil {
		return "cancelled", ""
	}
	if f.Error != nil {
		return "error", f.Error.Message
	}
	var resp struct {
		Outcome struct {
			Outcome  string `json:"outcome"`
			OptionID string `json:"optionId"`
		} `json:"outcome"`
	}
	_ = json.Unmarshal(f.Result, &resp)
	return resp.Outcome.Outcome, resp.Outcome.OptionID
}

func allowed(outcome, option string) bool {
	return outcome == "selected" && strings.HasPrefix(option, "proceed_")
}

func (a *agent) native(r *turnRun, n *NativeStep) {
	id := "native-" + strconv.FormatInt(a.seq.Add(1), 10)
	kind := cmpOr(n.Kind, "execute")
	a.update(r.s.id, map[string]any{"sessionUpdate": "tool_call", "toolCallId": id, "title": n.Title, "name": n.Title, "kind": kind, "status": "in_progress"})
	if n.Permission {
		outcome, option := a.askPermission(r, id, n.Title, kind, nil)
		if r.t.ctx.Err() != nil {
			return
		}
		if !allowed(outcome, option) {
			a.update(r.s.id, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": id, "status": "failed"})
			a.emit(r, "agent_message_chunk", "native:"+n.Title+":rejected\n", 0)
			return
		}
	}
	a.update(r.s.id, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": id, "status": "completed"})
	a.emit(r, "agent_message_chunk", "native:"+n.Title+":ran\n", 0)
}

func (a *agent) client(s *session, server string) *mcpClient {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, c := range s.clients {
		if server == "" || c.server.Name == server {
			return c
		}
	}
	return nil
}

// callTools 并行执行工具调用，按输入顺序返回回显行。
func (a *agent) callTools(r *turnRun, steps []ToolStep) []string {
	out := make([]string, len(steps))
	var wg sync.WaitGroup
	for i, ts := range steps {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i] = a.callTool(r, ts)
		}()
	}
	wg.Wait()
	return out
}

func (a *agent) callTool(r *turnRun, ts ToolStep) string {
	ctx := r.t.ctx
	c := a.client(r.s, ts.Server)
	if c == nil {
		return "tool:" + ts.Name + ":error:没有 MCP 服务器\n"
	}
	title := "mcp_" + c.server.Name + "_" + ts.Name
	id := "call-" + strconv.FormatInt(a.seq.Add(1), 10)
	args := ts.Arguments
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	a.update(r.s.id, map[string]any{"sessionUpdate": "tool_call", "toolCallId": id, "title": title, "name": title, "kind": "other", "status": "pending", "rawInput": args,
		"_meta": map[string]any{"mcpServerName": c.server.Name, "mcpToolName": ts.Name}})
	if ts.Permission {
		outcome, option := a.askPermission(r, id, title, "other", args)
		if ctx.Err() != nil {
			return ""
		}
		if !allowed(outcome, option) {
			a.update(r.s.id, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": id, "status": "failed"})
			return "tool:" + ts.Name + ":rejected\n"
		}
	}
	a.update(r.s.id, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": id, "status": "in_progress"})
	conv := cmpOr(ts.ConversationID, r.s.id)
	callCtx := ctx
	if ts.TimeoutMs > 0 { // agy 自己的 MCP 调用期限：到期放弃这次调用，回合照常往下走
		var cancel context.CancelFunc
		callCtx, cancel = context.WithTimeout(ctx, time.Duration(ts.TimeoutMs)*time.Millisecond)
		defer cancel()
	}
	res, rpcErr, err := c.callTool(callCtx, ts.Name, args, conv, a.seq.Add(1))
	status := "completed"
	var line string
	switch {
	case err != nil:
		status, line = "failed", "tool:"+ts.Name+":httperror:"+err.Error()+"\n"
	case rpcErr != nil:
		status, line = "failed", "tool:"+ts.Name+":rpcerror:"+rpcErr.Message+"\n"
	default:
		verdict := "ok"
		if res.IsError {
			status, verdict = "failed", "error"
		}
		line = "tool:" + ts.Name + ":" + verdict + ":" + res.text() + "\n"
	}
	if ctx.Err() != nil {
		return ""
	}
	a.update(r.s.id, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": id, "status": status})
	return line
}

// connectMCP 为会话的 MCP 服务器建客户端，并立即握手、列工具（失败只记日志，同真 agy 的宽容）。
func (a *agent) connectMCP(servers []mcpServer) []*mcpClient {
	var out []*mcpClient
	for _, sv := range servers {
		c := newMCPClient(sv, a.s.version())
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if _, err := c.listTools(ctx); err != nil {
			a.logf("MCP 服务器 %s 握手失败：%v", sv.Name, err)
		}
		cancel()
		out = append(out, c)
	}
	return out
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func tokenPath(geminiDir string) string {
	return filepath.Join(geminiDir, "antigravity-cli", "antigravity-oauth-token")
}
