package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

var (
	doRe   = regexp.MustCompile(`DO\((.*?)\)`)
	doneRe = regexp.MustCompile(`done \d`)
)

// doLLM 照主人或顾问的话里的 DO(<命令>) 跑一次 bash 再结束回合，记下收到的最后一份上下文。
type doLLM struct {
	advice chan string // 顾问的话：收到一条就插一次话；为 nil 时顾问没有意见
	mu     sync.Mutex
	n      int
	last   string
	runs   int
}

func (l *doLLM) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body struct {
		Messages []struct {
			Role    string
			Content json.RawMessage
		}
		Tools []json.RawMessage
	}
	_ = json.Unmarshal(raw, &body)
	if slices.ContainsFunc(body.Tools, func(t json.RawMessage) bool { return strings.Contains(string(t), `"name":"advise"`) }) {
		l.advise(w, r, body.Messages[len(body.Messages)-1].Role == "tool")
		return
	}
	cmd := ""
	var said strings.Builder
	for _, m := range body.Messages {
		var text any
		_ = json.Unmarshal(m.Content, &text)
		if m.Role != "system" {
			fmt.Fprintln(&said, text)
		}
		switch m.Role {
		case "user", "developer":
			if h := doRe.FindStringSubmatch(html.UnescapeString(fmt.Sprint(text))); h != nil {
				cmd = h[1]
			}
		case "tool":
			cmd = ""
		}
	}
	l.mu.Lock()
	l.n++
	n := l.n
	if len(body.Tools) > 0 {
		l.last = said.String()
		if cmd == "" {
			l.runs++
		}
	}
	l.mu.Unlock()
	if cmd != "" && len(body.Tools) > 0 {
		args := map[string]any{"command": cmd, "i": "x"}
		if svc, ok := strings.CutPrefix(cmd, "svc "); ok { // 常驻服务：不算没做完的活，输出里有 WAKE 时叫醒 agent
			args = map[string]any{"command": svc, "name": "svc", "notify": "WAKE", "i": "x"}
		}
		sayOrCall(w, n, "bash", args)
		return
	}
	sayOrCall(w, n, "", nil)
}

// advise 扮演顾问：等到有话要说才应答，说完这一条就结束。
func (l *doLLM) advise(w http.ResponseWriter, r *http.Request, said bool) {
	if l.advice != nil && !said {
		select {
		case note := <-l.advice:
			sayOrCall(w, 0, "advise", map[string]any{"note": note, "severity": "blocker"})
			return
		case <-r.Context().Done():
			return
		}
	}
	sayOrCall(w, 0, "", nil)
}

// sayOrCall 应答一次工具调用；tool 为空时说一句话结束。
func sayOrCall(w http.ResponseWriter, n int, tool string, args map[string]any) {
	w.Header().Set("Content-Type", "text/event-stream")
	chunk := func(delta map[string]any, finish any) {
		b, _ := json.Marshal(map[string]any{"id": "c", "object": "chat.completion.chunk", "created": 0, "model": "m",
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}})
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
	}
	defer func() { _, _ = io.WriteString(w, "data: [DONE]\n\n") }()
	if tool == "" {
		chunk(map[string]any{"role": "assistant", "content": fmt.Sprintf("done %d", n)}, "stop")
		return
	}
	b, _ := json.Marshal(args)
	chunk(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": fmt.Sprintf("call_%s_%d", tool, time.Now().UnixNano()), "type": "function",
		"function": map[string]any{"name": tool, "arguments": string(b)}}}}, nil)
	chunk(map[string]any{}, "tool_calls")
}

// 真实 omp 走通：撤回、恢复都不另起一轮；主人发下一条消息时，按那时所在的分支告诉 agent，一条分支上只说一次。
func TestE2ETurnUndoRealOmp(t *testing.T) {
	llm := &doLLM{}
	r := newRealRig(t, llm)
	r.create()
	orb := r.idle(r.id).OrbID
	dir := filepath.Join(r.drv.HomeDir(orb), "workspace")
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=T", "-c", "user.email=t@example.com", "-C", dir}, args...)...)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
	}
	read := func(p string) string { b, _ := os.ReadFile(filepath.Join(dir, p)); return string(b) }
	require.NoError(t, os.MkdirAll(dir, 0o755))
	git("init", "-q", "-b", "main")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("1\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "b.txt"), []byte("1\n"), 0o644))
	git("add", ".")
	git("commit", "-qm", "base")

	api := func(path string) string { return "/api/v1/orbs/" + orb + "/git/" + path + "?thread=" + r.id }
	leaf := func() string {
		th, err := r.srv.Store.Q.GetThread(context.Background(), r.id)
		require.NoError(t, err)
		require.NotNil(t, th.LeafEntryID)
		return *th.LeafEntryID
	}
	// say 发一条消息，返回它的 entryId 与模型这一轮看到的上下文
	say := func(text string) (turn, saw string) {
		t.Helper()
		r.prompt(r.id, text)
		rows, err := r.srv.Store.Q.ListEntriesAfter(context.Background(), db.ListEntriesAfterParams{ThreadID: r.id, Limit: 1000})
		require.NoError(t, err)
		for _, e := range rows {
			if strings.Contains(string(e.Payload), `"role":"user"`) && strings.Contains(string(e.Payload), text) {
				turn = e.EntryID
			}
		}
		require.NotEmpty(t, turn)
		llm.mu.Lock()
		defer llm.mu.Unlock()
		return turn, llm.last
	}
	jump := func(entry string) {
		t.Helper()
		frame, _ := json.Marshal(map[string]string{"type": "switch_leaf", "entryId": entry})
		ch := make(chan json.RawMessage, 1)
		require.NoError(t, r.srv.Threads.Command(context.Background(), r.id, frame, func(b json.RawMessage) { ch <- b }))
		select {
		case b := <-ch:
			require.Contains(t, string(b), `"success":true`)
		case <-time.After(time.Minute):
			t.Fatal("切换没有应答")
		}
	}
	// sealed 等这几轮收拍：它比回合结束晚一点，之前不给撤回，也不给恢复
	sealed := func(turns ...string) {
		t.Helper()
		require.Eventually(t, func() bool {
			var list apigen.GitTurnList
			r.rest("GET", api("turns"), nil, &list, 200)
			ready := 0
			for _, g := range list.Turns {
				for _, want := range turns {
					if g.Turn == want && g.Repos[0].Reason == nil {
						ready++
					}
				}
			}
			return ready == len(turns)
		}, time.Minute, 20*time.Millisecond)
	}
	undo := func(turns ...string) (rec apigen.TurnUndoRecord) {
		t.Helper()
		sealed(turns...)
		var p apigen.TurnUndoPreview
		r.rest("POST", api("turn-undo/preview"), apigen.TurnUndoPreviewRequest{Turns: turns}, &p, 200)
		req := apigen.TurnUndoRequest{Turns: turns, Token: p.Token, Select: []apigen.TurnUndoSelection{{}}}
		for _, it := range p.Repos[0].Items {
			require.Equal(t, apigen.TurnUndoReady, it.Status, it.File.Path)
			req.Select[0].Paths = append(req.Select[0].Paths, it.File.Path)
		}
		r.rest("POST", api("turn-undo"), req, &rec, 200)
		return rec
	}
	rounds := func() int { llm.mu.Lock(); defer llm.mu.Unlock(); return llm.runs }
	const back = "主人又恢复了"
	const head = "[Oryn] 主人在界面上动过工作区里的文件"

	say("先看看")
	before := leaf()
	one, _ := say("改 a DO(echo 2 > a.txt)")
	two, _ := say("改 b DO(echo 2 > b.txt; echo n > new.txt)")
	after := leaf()
	require.Equal(t, "2\n", read("a.txt"))

	// 先回退，再撤离开的几轮：这条分支上的 agent 不知道那几轮，不提
	jump(before)
	n := rounds()
	rec := undo(one, two)
	assert.Equal(t, "1\n", read("a.txt"))
	assert.Equal(t, "1\n", read("b.txt"))
	assert.NoFileExists(t, filepath.Join(dir, "new.txt"))
	time.Sleep(300 * time.Millisecond)
	assert.Equal(t, n, rounds(), "撤回不另起一轮")
	_, saw := say("换个做法")
	assert.NotContains(t, saw, head)
	aside := leaf()

	// 撤销回退：回到原来的分支，这时才说
	jump(after)
	_, saw = say("接着做")
	assert.Equal(t, 1, strings.Count(saw, head))
	assert.Contains(t, saw, `- "a.txt"`)
	assert.Contains(t, saw, `- "new.txt"（已删除`)
	told := leaf()
	again, saw := say("再接着做")
	assert.Equal(t, 1, strings.Count(saw, head), "同一条分支只说一次")

	// 恢复：说过的分支告诉它放回来了，没说过的不提
	sealed(again)
	var res apigen.TurnUndoRestoreResult
	r.rest("POST", api("turn-undo/restore"), apigen.TurnUndoRestoreRequest{ID: rec.ID}, &res, 200)
	assert.Equal(t, 3, res.Restored)
	assert.Equal(t, "2\n", read("a.txt"))
	_, saw = say("恢复之后")
	assert.Equal(t, 1, strings.Count(saw, back))
	jump(aside)
	_, saw = say("另一条分支")
	assert.NotContains(t, saw, head)

	// 重新生成「再接着做」：那条「放回来了」的说明不在这里，要再说
	jump(told)
	_, saw = say("再接着做一次")
	assert.Equal(t, 1, strings.Count(saw, back))

	// 当前分支上撤回一轮，随后回退到那一轮之前：不提
	three, _ := say("再改 DO(echo 3 > a.txt)")
	undo(three)
	assert.Equal(t, "2\n", read("a.txt"))
	jump(before)
	_, saw = say("从头来")
	assert.NotContains(t, saw, head)

	r.idle(r.id)
}

// 有线程在跑时不能撤；跑完就能。
func TestE2ETurnUndoWhileWorkingRealOmp(t *testing.T) {
	r := newResendRig(t)
	r.create()
	orb := r.idle(r.id).OrbID
	_, ch := r.send("prompt", "undo-busy", "RUN-x")
	r.ranAndHeld("x")
	var out struct{ Code string }
	body := map[string]any{"turns": []string{"t"}, "token": "x", "select": []any{}}
	r.rest("POST", "/api/v1/orbs/"+orb+"/git/turn-undo?thread="+r.id, body, &out, http.StatusConflict)
	assert.Equal(t, "agent_working", out.Code)
	r.rest("POST", "/api/v1/orbs/"+orb+"/git/turn-undo/restore?thread="+r.id, map[string]any{"id": "x"}, &out, http.StatusConflict)
	assert.Equal(t, "agent_working", out.Code)
	close(r.llm.gate("x"))
	r.reply(ch)
	r.idle(r.id)
}

// adviseLLM 另扮演顾问：主 agent 说完结论之后，把备好的意见作为 blocker 提出来，主 agent 因此接着干。
type adviseLLM struct {
	doLLM
	noteMu sync.Mutex
	note   string
}

func (l *adviseLLM) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(raw))
	var body struct{ Model string }
	_ = json.Unmarshal(raw, &body)
	if body.Model != "fake-advisor" {
		l.doLLM.ServeHTTP(w, r)
		return
	}
	note := ""
	if doneRe.Match(raw) { // 主 agent 的结论
		l.noteMu.Lock()
		note, l.note = l.note, ""
		l.noteMu.Unlock()
	}
	delta, finish := map[string]any{"role": "assistant", "content": "ok"}, "stop"
	if note != "" {
		time.Sleep(700 * time.Millisecond) // 等主 agent 的回合真正收尾
		args, _ := json.Marshal(map[string]any{"note": note, "severity": "blocker"})
		delta, finish = map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": "adv", "type": "function",
			"function": map[string]any{"name": "advise", "arguments": string(args)}}}}, "tool_calls"
	}
	w.Header().Set("Content-Type", "text/event-stream")
	b, _ := json.Marshal(map[string]any{"id": "c", "object": "chat.completion.chunk", "created": 0, "model": "m",
		"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}})
	_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", b)
}

// 真实 omp 与真实顾问：结论之后顾问插话，agent 又改了文件，那一轮的清单里都有；一轮紧接一轮，每一轮都能撤。
func TestE2ETurnUndoAdvisorRealOmp(t *testing.T) {
	llm := &adviseLLM{}
	r := newRealRig(t, llm)
	(&m16Env{stack: r.stack}).raw(t, "PUT", "/api/v1/agent-config/files/config.yml",
		"modelRoles:\n  default: fake/fake-model\n  advisor: fake/fake-advisor\nadvisor: { enabled: true }\n", 200)
	r.create()
	orb := r.idle(r.id).OrbID
	dir := filepath.Join(r.drv.HomeDir(orb), "workspace")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("1\n"), 0o644))
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "."}, {"commit", "-qm", "base"}} {
		out, err := exec.Command("git", append([]string{"-c", "user.name=T", "-c", "user.email=t@example.com", "-C", dir}, args...)...).CombinedOutput()
		require.NoError(t, err, "%s", out)
	}
	heard := func() bool {
		llm.mu.Lock()
		defer llm.mu.Unlock()
		return strings.Contains(llm.last, "说清楚一点")
	}
	late := func() bool { _, err := os.Stat(filepath.Join(dir, "late.txt")); return err == nil }
	again := func() bool { b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); return string(b) == "5\n" }
	// 顾问自己的回复也在条目里，不能用 r.prompt 按最后一条回复来等
	say := func(text string, acted func() bool) {
		t.Helper()
		frame, _ := json.Marshal(map[string]string{"type": "prompt", "message": text})
		require.NoError(t, r.srv.Threads.Command(context.Background(), r.id, frame, func(json.RawMessage) {}))
		require.Eventually(t, acted, time.Minute, 20*time.Millisecond, text)
		r.idle(r.id)
	}
	for _, tc := range []struct {
		text, note string // 意见进上下文时会转义 < 与 >
		acted      func() bool
		files      int
	}{
		{"只补一句 DO(echo 2 > a.txt)", "说清楚一点", heard, 1},
		{"又改了新文件 DO(echo 3 > a.txt)", "漏了 DO(touch late.txt)", late, 2},
		{"又改了同一个文件 DO(echo 4 > a.txt)", "不对 DO(sed -i s/4/5/ a.txt)", again, 1},
	} {
		llm.noteMu.Lock()
		llm.note = tc.note
		llm.noteMu.Unlock()
		say(tc.text, tc.acted)
		var turn string
		rows, err := r.srv.Store.Q.ListEntriesAfter(context.Background(), db.ListEntriesAfterParams{ThreadID: r.id, Limit: 1000})
		require.NoError(t, err)
		for _, e := range rows {
			if !strings.Contains(e.File, "__advisor") && strings.Contains(string(e.Payload), `"role":"user"`) && strings.Contains(string(e.Payload), tc.text[:12]) {
				turn = e.EntryID
			}
		}
		require.NotEmpty(t, turn)
		var p apigen.TurnUndoPreview
		require.Eventually(t, func() bool { // 收拍比回合结束晚一点
			r.rest("POST", "/api/v1/orbs/"+orb+"/git/turn-undo/preview?thread="+r.id, apigen.TurnUndoPreviewRequest{Turns: []string{turn}}, &p, 200)
			return len(p.Repos[0].Unavailable) == 0 && len(p.Repos[0].Items) == tc.files
		}, time.Minute, 50*time.Millisecond, "%s %+v", tc.text, &p)
	}
}
