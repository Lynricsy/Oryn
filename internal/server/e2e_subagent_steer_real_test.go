package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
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

	"github.com/Lynricsy/Oryn/core/coretest"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
)

// 主人给真实子 agent 发带图的插话、它还没读到时又打了码（threads/withheld_subagent.go）：真实控制面、orbd 与 omp，模型端是假的。
// 只按子 agent 的模型请求里实际出现的图片像素与消息条数判定。没有钉住的 omp 时跳过（CI 没有）。

// steerLLM 让主会话派出子 agent，每个子 agent 停在第一次请求里。
type steerLLM struct {
	mu    sync.Mutex
	gates map[string]chan struct{}
	last  map[string][]steerSeen // 子 agent → 最近一次请求里的用户消息
	side  map[string][]steerSeen // 子 agent → 旁路请求（取标题、预测输入）里的用户消息；它们可能带着更早的上下文、比回合的请求晚到，不算进 last
	n     map[string]int
}

type steerSeen struct {
	text   string
	images []string
}

var (
	assignRe = regexp.MustCompile(`ASSIGN-([A-Za-z0-9]+)`)
	pauseRe  = regexp.MustCompile(`PAUSE[0-9]*`)
)

func (l *steerLLM) gate(name string) chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.gates[name] == nil {
		l.gates[name] = make(chan struct{})
	}
	return l.gates[name]
}

func (l *steerLLM) started(name string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.n[name] > 0
}

func (l *steerLLM) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Messages []struct {
			Role    string
			Content json.RawMessage
		}
		Tools []json.RawMessage
	}
	raw, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(raw, &body)
	var msgs []steerSeen
	name, spawn, toolDone, side := "", "", false, false
	for _, m := range body.Messages {
		if m.Role == "tool" {
			toolDone = true
		}
		if m.Role != "user" {
			continue
		}
		var parts []struct {
			Type, Text string
			ImageURL   struct{ URL string } `json:"image_url"`
		}
		var one steerSeen
		if json.Unmarshal(m.Content, &one.text) != nil {
			_ = json.Unmarshal(m.Content, &parts)
			for _, p := range parts {
				one.text += p.Text
				if p.ImageURL.URL != "" {
					one.images = append(one.images, hueOf(p.ImageURL.URL))
				}
			}
		}
		if h := assignRe.FindStringSubmatch(one.text); h != nil && name == "" {
			name = h[1]
		}
		if i := strings.Index(one.text, "SPAWN "); i >= 0 {
			spawn = strings.Fields(one.text[i:])[1]
		}
		side = side || strings.Contains(one.text, "Ephemeral side-channel turn")
		msgs = append(msgs, one)
	}
	w.Header().Set("Content-Type", "text/event-stream")
	chunk := func(delta map[string]any, finish any) {
		b, _ := json.Marshal(map[string]any{"id": "c", "object": "chat.completion.chunk", "created": 0, "model": "m",
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}})
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		w.(http.Flusher).Flush()
	}
	if spawn != "" && name == "" && !toolDone && len(body.Tools) > 0 {
		var tasks []any
		for _, n := range strings.Split(spawn, ",") {
			tasks = append(tasks, map[string]any{"name": n, "task": "ASSIGN-" + n, "solutionSpace": "one fix"})
		}
		args, _ := json.Marshal(map[string]any{"context": "ctx", "tasks": tasks, "i": "x"})
		chunk(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": "call_1", "type": "function",
			"function": map[string]any{"name": "task", "arguments": string(args)}}}}, nil)
		chunk(map[string]any{}, "tool_calls")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
		return
	}
	chunk(map[string]any{"role": "assistant", "content": "partial "}, nil)
	if name != "" && len(body.Tools) > 0 {
		l.mu.Lock()
		if side {
			l.side[name] = append(l.side[name], msgs...)
		} else {
			l.last[name] = msgs
		}
		l.n[name]++
		l.mu.Unlock()
		hold := l.gate(name)
		for _, m := range msgs { // 读完带 PAUSE 的消息之后再停一次
			if p := pauseRe.FindString(m.text); p != "" {
				hold = l.gate(name + "/" + p)
			}
		}
		select {
		case <-hold:
		case <-r.Context().Done():
			return
		}
	}
	chunk(map[string]any{"content": "done"}, "stop")
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
}

// swatch 是一张纯色 PNG；hueOf 按像素认回来。
func swatch(name string) []byte { return swatchOf(name, 220) }

func swatchOf(name string, size int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	c := hues[name]
	for y := range size {
		for x := range size {
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

var hues = map[string]color.RGBA{"red": {255, 0, 0, 255}, "green": {0, 255, 0, 255}, "blue": {0, 0, 255, 255}, "cyan": {0, 255, 255, 255}}

func hueOf(url string) string {
	_, data, _ := strings.Cut(url, "base64,")
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return "坏的 base64"
	}
	if strings.Contains(url[:min(len(url), 40)], "image/webp") { // 标准库解不开
		cmd := exec.Command("magick", "webp:-", "png:-")
		cmd.Stdin = bytes.NewReader(raw)
		if raw, err = cmd.Output(); err != nil {
			return "解不开 WebP：" + err.Error()
		}
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return "解不开：" + err.Error()
	}
	r, g, b, _ := img.At(100, 100).RGBA()
	near := func(v uint32, w uint8) bool { return (v>>8 > 128) == (w > 128) }
	for n, c := range hues {
		if near(r, c.R) && near(g, c.G) && near(b, c.B) {
			return n
		}
	}
	return "别的颜色"
}

// redirectModels 是 omp 包装脚本的开头：下发的 models.yml 指向固定的出站端口，把它换成 url 处的假模型端。启动之后还可能
// 再下发一次，所以一直看着。
func redirectModels(url string) string {
	return "f=\"$HOME/.omp/agent/models.yml\"\nfix() { [ -f \"$f\" ] && grep -q 127.0.0.1:7811 \"$f\" && sed -i 's#http://127.0.0.1:7811/llm/fake#" + url + "#' \"$f\"; }\n" +
		"i=0; while [ ! -f \"$f\" ] && [ $i -lt 100 ]; do sleep 0.05; i=$((i+1)); done; fix; sleep 0.5; fix\n(while kill -0 $$ 2>/dev/null; do fix; sleep 0.02; done) >/dev/null 2>&1 &\n"
}

type steerRig struct {
	*stack
	llm *steerLLM
	id  string
	orb string
	att map[string]string
}

// newSteerRig 默认不让 omp 把图片转成 WebP；给了 wrapped 就照真实环境转，用它启动。包装脚本把进程号写进 $ORYN_AGENT_BIN.pid，有 .hold 时等着不启动。
func newSteerRig(t *testing.T, subs string, wrapped ...string) *steerRig {
	t.Helper()
	omp := coretest.PinnedOmp(t, "../..")
	s := newStack(t, config.Idle{AgentIdle: config.Duration(time.Hour), UserIdle: config.Duration(time.Hour), StopAfterFrozen: config.Duration(24 * time.Hour)})
	r := &steerRig{stack: s, llm: &steerLLM{gates: map[string]chan struct{}{}, last: map[string][]steerSeen{}, side: map[string][]steerSeen{}, n: map[string]int{}}, att: map[string]string{}}
	srv := httptest.NewServer(r.llm)
	t.Cleanup(func() { srv.CloseClientConnections(); srv.Close() })
	run, env := omp, "export OMP_NO_WEBP=1\n"
	if len(wrapped) > 0 { // 开着转码，用给出的包装启动
		run, env = wrapped[0], ""
	}
	wrap := filepath.Join(t.TempDir(), "omp")
	require.NoError(t, os.WriteFile(wrap, []byte("#!/bin/sh\nwhile [ -f \"$0.hold\" ]; do sleep 0.02; done\necho $$ > \"$0.pid\"\n"+redirectModels(srv.URL)+env+"exec '"+run+"' \"$@\"\n"), 0o755))
	t.Setenv("ORYN_AGENT_BIN", wrap)
	e := &m16Env{stack: s}
	e.raw(t, "PUT", "/api/v1/agent-config/files/models.yml", "providers:\n  fake:\n    baseUrl: "+srv.URL+
		"/v1\n    apiKey: k\n    api: openai-completions\n    models:\n      - {id: fake-model, name: Fake, input: [text, image], contextWindow: 1000000, maxTokens: 1000}\n", 200)
	e.raw(t, "PUT", "/api/v1/agent-config/files/config.yml", "modelRoles:\n  default: fake/fake-model\n  task: fake/fake-model\n", 200)
	prompt := "SPAWN " + subs
	if subs == "main" { // 不派子 agent，停住主会话
		prompt = "ASSIGN-main"
	}
	var created struct {
		Thread threadView `json:"thread"`
	}
	s.rest("POST", "/api/v1/threads", map[string]any{"prompt": prompt, "executor": map[string]any{"kind": "new_orb", "provider": "local", "type": "small"}}, &created, 201)
	r.id = created.Thread.ID
	r.orb = r.waitThread(r.id, 90*time.Second, func(v threadView) bool { return v.OrbID != "" }).OrbID
	for _, n := range strings.Split(subs, ",") {
		asked := time.Now()
		require.Eventually(t, func() bool {
			if r.llm.started(n) {
				return true
			}
			if time.Since(asked) > 10*time.Second { // 那次请求赶在换地址之前：再说一遍
				asked = time.Now()
				r.cmd(map[string]any{"type": "prompt", "message": prompt})
			}
			return false
		}, 90*time.Second, 10*time.Millisecond, "子 agent %s 没有开始", n)
	}
	for n := range hues {
		r.att[n] = s.upload(n+".png", r.id, swatch(n)).ID
	}
	return r
}

// abortFrame 是此刻点停止发出的命令：带上正在跑的回合。刚受理、还不知道是哪一条时等到知道；没有回合在跑时没有可停的，返回 nil。
func (r *steerRig) abortFrame() map[string]any {
	for end := time.Now().Add(60 * time.Second); ; time.Sleep(time.Millisecond) {
		turn, err := r.srv.Threads.RunningTurn(context.Background(), r.id)
		if err == nil {
			if turn == nil {
				return nil
			}
			return map[string]any{"type": "abort", "orynTurn": turn.ID}
		}
		if time.Now().After(end) {
			r.t.Errorf("一直不知道在跑哪个回合：%v", err)
			return nil
		}
	}
}

func (r *steerRig) cmd(frame map[string]any) map[string]any {
	r.t.Helper()
	b, _ := json.Marshal(frame)
	ch := make(chan json.RawMessage, 1)
	require.NoError(r.t, r.srv.Threads.Command(context.Background(), r.id, b, func(b json.RawMessage) { ch <- b }))
	select {
	case b := <-ch:
		var m map[string]any
		require.NoError(r.t, json.Unmarshal(b, &m))
		return m
	case <-time.After(30 * time.Second):
		r.t.Fatalf("%v 没有应答", frame["type"])
		return nil
	}
}

func (r *steerRig) steer(sub, text string, imgs ...string) {
	r.t.Helper()
	f := map[string]any{"type": "steer_subagent", "subagentId": sub, "message": text}
	if len(imgs) > 0 {
		var list []any
		for _, n := range imgs {
			list = append(list, map[string]any{"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(swatch(n)), "orynRef": r.att[n]})
		}
		f["images"] = list
	}
	got := r.cmd(f)
	require.Equal(r.t, true, got["success"], "%v", got)
}

// read 放行子 agent，返回它的模型最后收到的、含 text 的消息。
func (r *steerRig) read(sub, text, until string) (out []steerSeen) {
	r.t.Helper()
	close(r.llm.gate(sub))
	var got []steerSeen
	require.Eventually(r.t, func() bool {
		r.llm.mu.Lock()
		defer r.llm.mu.Unlock()
		got = r.llm.last[sub]
		return slices.ContainsFunc(got, func(m steerSeen) bool { return strings.Contains(m.text, until) })
	}, 60*time.Second, 5*time.Millisecond, "子 agent 没有读到 %s", until)
	for _, m := range got {
		if strings.Contains(m.text, text) {
			out = append(out, m)
		}
	}
	return out
}

func colours(ms []steerSeen) []string {
	out := []string{}
	for _, m := range ms {
		out = append(out, m.images...)
	}
	return out
}

// 发出之后、读到之前打码：钉住的 Core 收不回来，要如实说出发给了谁，orb 里的副本删掉；读到之前接口列得出这条插话，读到之后转录里的
// 正文与它一致（页面据此不再列为未读）。
func TestE2ESubagentSteerThenRedactRealOmp(t *testing.T) {
	r := newSteerRig(t, "Scout")
	got := r.cmd(map[string]any{"type": "steer_subagent", "subagentId": "Scout", "message": "look [Image #1]", "orynAttachments": []string{r.att["red"]},
		"images": []any{map[string]any{"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(swatch("red")), "orynRef": r.att["red"]}}})
	require.Equal(t, true, got["success"], "%v", got)
	r.steer("Scout", "PAUSE", "green")
	copied := filepath.Join(r.drv.HomeDir(r.orb), ".oryn", "attachments", r.id, r.att["red"])
	require.DirExists(t, copied)

	var out apigen.WithheldAttachments
	r.rest("POST", "/api/v1/threads/"+r.id+"/composer-draft/derivations", map[string]any{"child": "copy-key", "parents": []string{r.att["red"]},
		"redacted": true, "name": "red-annotated.png", "seenRev": 0, "device": "devA"}, &out, 200)
	assert.Equal(t, []string{"Scout"}, out.SentToSubagents)
	assert.Eventually(t, func() bool { _, err := os.Stat(copied); return errors.Is(err, os.ErrNotExist) }, 10*time.Second, 20*time.Millisecond, "orb 里的副本还在")

	var steers apigen.SubagentSteerList
	r.rest("GET", "/api/v1/threads/"+r.id+"/subagents/Scout/steers", nil, &steers, 200)
	require.Len(t, steers.Steers, 2)
	assert.True(t, steers.Steers[0].Redacted)
	assert.False(t, steers.Steers[1].Redacted)

	// 收不回来是真的：模型照样收到了
	seen := r.read("Scout", "look", "PAUSE")
	assert.Equal(t, []string{"red"}, colours(seen))
	assert.Eventually(t, func() bool {
		var page struct {
			Entries []struct {
				File    string
				Payload struct {
					Message struct {
						Role    string
						Content json.RawMessage
					}
				}
			}
		}
		r.rest("GET", "/api/v1/threads/"+r.id+"/entries?limit=500", nil, &page, 200)
		for _, e := range page.Entries {
			var blocks []struct{ Text string }
			if e.Payload.Message.Role == "user" && json.Unmarshal(e.Payload.Message.Content, &blocks) == nil {
				var text string
				for _, b := range blocks {
					text += b.Text
				}
				if strings.TrimSpace(text) == strings.TrimSpace(steers.Steers[0].Message) {
					return true
				}
			}
		}
		return false
	}, 20*time.Second, 200*time.Millisecond, "转录里没有同样的正文：%s", steers.Steers[0].Message)
	close(r.llm.gate("Scout/PAUSE"))
}
