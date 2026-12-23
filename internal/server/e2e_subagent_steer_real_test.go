package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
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
	"github.com/Lynricsy/Oryn/internal/config"
)

// 主人给真实子 agent 发了带图的插话、它还没读到时又打了码（threads/withheld_subagent.go）：真实控制面、orbd 与 omp，模型端是假的。
// 只按子 agent 的模型请求里实际出现的图片像素与消息条数判定。ORYN_NEXT_OMP 指向还没钉住的 Core 时用它。

// steerLLM 让主会话派出子 agent，每个子 agent 停在第一次请求里。
type steerLLM struct {
	mu    sync.Mutex
	gates map[string]chan struct{}
	last  map[string][]steerSeen // 子 agent → 最近一次请求里的用户消息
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
	name, spawn, toolDone := "", "", false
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
	if spawn != "" && name == "" && toolDone && len(body.Tools) > 0 && strings.Contains(string(raw), "BUSY") {
		l.mu.Lock()
		l.n["(main)"]++
		l.mu.Unlock()
		select { // 主会话也停在半途，好让人去停它
		case <-l.gate("(main)"):
		case <-r.Context().Done():
			return
		}
	}
	if name != "" && len(body.Tools) > 0 {
		l.mu.Lock()
		l.last[name] = msgs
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
func swatch(name string) []byte {
	img := image.NewRGBA(image.Rect(0, 0, 220, 220))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	c := hues[name]
	for y := range 220 {
		for x := range 220 {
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

type steerRig struct {
	*stack
	llm *steerLLM
	id  string
	att map[string]string
}

func newSteerRig(t *testing.T, subs, drop string) *steerRig {
	t.Helper()
	omp := os.Getenv("ORYN_NEXT_OMP")
	if omp == "" {
		omp = coretest.PinnedOmp(t, "../..")
	}
	s := newStack(t, config.Idle{AgentIdle: config.Duration(time.Hour), UserIdle: config.Duration(time.Hour), StopAfterFrozen: config.Duration(24 * time.Hour)})
	busy := strings.HasSuffix(subs, " BUSY")
	words := subs
	subs = strings.TrimSuffix(subs, " BUSY")
	r := &steerRig{stack: s, llm: &steerLLM{gates: map[string]chan struct{}{}, last: map[string][]steerSeen{}, n: map[string]int{}}, att: map[string]string{}}
	srv := httptest.NewServer(r.llm)
	t.Cleanup(func() { srv.CloseClientConnections(); srv.Close() })
	wrap := filepath.Join(t.TempDir(), "omp")
	run := "exec '" + omp + "' \"$@\"\n"
	if drop != "" { // 第一次应答丢在半路
		run = "'" + omp + "' \"$@\" | awk -v c='\"command\":\"" + drop + "\"' 'index($0, c) && !n { n = 1; next } { print; fflush() }'\n"
	}
	// 下发的 models.yml 指向固定的出站端口：换成假模型端。启动之后还可能再下发一次，所以一直看着
	fix := "f=\"$HOME/.omp/agent/models.yml\"\nfix() { [ -f \"$f\" ] && grep -q 127.0.0.1:7811 \"$f\" && sed -i 's#http://127.0.0.1:7811/llm/fake#" + srv.URL + "#' \"$f\"; }\n" +
		"i=0; while [ ! -f \"$f\" ] && [ $i -lt 100 ]; do sleep 0.05; i=$((i+1)); done; fix; sleep 0.5; fix\n(while kill -0 $$ 2>/dev/null; do fix; sleep 0.02; done) >/dev/null 2>&1 &\n"
	require.NoError(t, os.WriteFile(wrap, []byte("#!/bin/sh\n"+fix+"export OMP_NO_WEBP=1\n"+run), 0o755))
	t.Setenv("ORYN_AGENT_BIN", wrap)
	e := &m16Env{stack: s}
	e.raw(t, "PUT", "/api/v1/agent-config/files/models.yml", "providers:\n  fake:\n    baseUrl: "+srv.URL+
		"/v1\n    apiKey: k\n    api: openai-completions\n    models:\n      - {id: fake-model, name: Fake, input: [text, image], contextWindow: 1000000, maxTokens: 1000}\n", 200)
	e.raw(t, "PUT", "/api/v1/agent-config/files/config.yml", "modelRoles:\n  default: fake/fake-model\n  task: fake/fake-model\n", 200)
	var created struct {
		Thread threadView `json:"thread"`
	}
	s.rest("POST", "/api/v1/threads", map[string]any{"prompt": "SPAWN " + words, "executor": map[string]any{"kind": "new_orb", "provider": "local", "type": "small"}}, &created, 201)
	r.id = created.Thread.ID
	for _, n := range strings.Split(subs, ",") {
		asked := time.Now()
		require.Eventually(t, func() bool {
			if r.llm.started(n) {
				return true
			}
			if time.Since(asked) > 10*time.Second { // 那次请求赶在换地址之前：再说一遍
				asked = time.Now()
				r.cmd(map[string]any{"type": "prompt", "message": "SPAWN " + words})
			}
			return false
		}, 90*time.Second, 10*time.Millisecond, "子 agent %s 没有开始", n)
	}
	if busy {
		require.Eventually(t, func() bool { return r.llm.started("(main)") }, 60*time.Second, 10*time.Millisecond, "主会话没有停在半途")
	}
	for n := range hues {
		r.att[n] = s.upload(n+".png", r.id, swatch(n)).ID
	}
	return r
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

// open 是还没处理完的插话登记数。
func (r *steerRig) settled(n int) {
	r.t.Helper()
	require.Eventually(r.t, func() bool {
		rows, err := r.srv.Store.Q.ListOpenSubagentSteers(context.Background(), r.id)
		return err == nil && len(rows) == n
	}, 30*time.Second, 10*time.Millisecond, "插话没有处理完")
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

func TestE2ESubagentSteerRecallRealOmp(t *testing.T) {
	t.Run("三条同文异图只撤中间那条", func(t *testing.T) {
		r := newSteerRig(t, "Scout", "")
		r.steer("Scout", "look", "green")
		r.steer("Scout", "look", "red")
		r.steer("Scout", "look", "blue")
		r.withhold(r.id, []string{r.att["red"]}, []string{"m1"})
		r.settled(2)
		r.steer("Scout", "THE-END")
		got := r.read("Scout", "look", "THE-END")
		assert.Len(t, got, 3, "%v", got)
		assert.ElementsMatch(t, []string{"green", "blue"}, colours(got))
	})
	t.Run("两个子 agent 各有一条同文插话", func(t *testing.T) {
		r := newSteerRig(t, "Alpha,Beta", "")
		r.steer("Alpha", "look", "red")
		r.steer("Beta", "look", "green")
		r.withhold(r.id, []string{r.att["red"]}, []string{"m1"})
		r.settled(1)
		r.steer("Alpha", "THE-END")
		r.steer("Beta", "THE-END")
		a, b := r.read("Alpha", "look", "THE-END"), r.read("Beta", "look", "THE-END")
		assert.Len(t, a, 1)
		assert.Empty(t, colours(a))
		assert.Len(t, b, 1)
		assert.Equal(t, []string{"green"}, colours(b))
	})
	// 三种撤不回的情况：如实告诉主人发给了谁，不重发
	told := func(r *steerRig) string {
		var text string
		require.NoError(r.t, r.srv.Store.DB.QueryRow(`SELECT COALESCE(group_concat(settled), '') FROM subagent_steers`).Scan(&text))
		return text
	}
	t.Run("撤回时已经读走", func(t *testing.T) {
		r := newSteerRig(t, "Scout", "")
		r.steer("Scout", "look", "red")
		r.steer("Scout", "PAUSE")
		require.Len(t, r.read("Scout", "look", "PAUSE"), 1)
		r.withhold(r.id, []string{r.att["red"]}, []string{"m1"})
		r.settled(0)
		assert.Equal(t, "1", told(r))
	})
	for _, lost := range []string{"get_subagent_queue", "subagent_queue_remove", "steer_subagent"} {
		t.Run("丢了应答/"+lost, func(t *testing.T) {
			r := newSteerRig(t, "Scout", lost)
			if lost == "steer_subagent" {
				// 发出方等不到应答：消息其实已经在排队
				b, _ := json.Marshal(map[string]any{"type": "steer_subagent", "subagentId": "Scout", "message": "look",
					"images": []any{map[string]any{"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(swatch("red")), "orynRef": r.att["red"]}}})
				require.NoError(t, r.srv.Threads.Command(context.Background(), r.id, b, func(json.RawMessage) {}))
				time.Sleep(time.Second)
			} else {
				r.steer("Scout", "look", "red")
			}
			r.withhold(r.id, []string{r.att["red"]}, []string{"m1"})
			require.Eventually(t, func() bool { return told(r) == "" }, 90*time.Second, 50*time.Millisecond, "没有撤回：%s", told(r))
			r.steer("Scout", "THE-END")
			got := r.read("Scout", "look", "THE-END")
			assert.Len(t, got, 1, "%v", got)
			assert.Empty(t, colours(got))
		})
	}
	t.Run("子 agent 已经结束", func(t *testing.T) {
		r := newSteerRig(t, "Scout", "")
		r.steer("Scout", "look", "red")
		close(r.llm.gate("Scout"))
		require.Eventually(t, func() bool {
			got := r.cmd(map[string]any{"type": "steer_subagent", "subagentId": "Scout", "message": "ping"})
			return got["success"] != true
		}, 60*time.Second, 200*time.Millisecond, "子 agent 没有结束")
		r.withhold(r.id, []string{r.att["red"]}, []string{"m1"})
		r.settled(0)
		assert.Equal(t, "1", told(r))
	})
	t.Run("命令的应答", func(t *testing.T) {
		r := newSteerRig(t, "Scout", "")
		ask := func(typ string, more map[string]any) map[string]any {
			f := map[string]any{"type": typ, "subagentId": "Scout"}
			for k, v := range more {
				f[k] = v
			}
			return r.cmd(f)
		}
		id := func(i int) string {
			q := ask("get_subagent_queue", nil)["data"].(map[string]any)["steering"].([]any)
			assert.NotEmpty(t, q[i].(map[string]any)["orynKey"])
			return q[i].(map[string]any)["id"].(string)
		}
		status := func(id string) any {
			return ask("subagent_queue_remove", map[string]any{"queueId": id})["data"].(map[string]any)["status"]
		}
		r.steer("Scout", "look", "red")
		r.steer("Scout", "look", "blue")
		red, blue := id(0), id(1)
		assert.Equal(t, "removed", status(red))
		assert.Equal(t, "removed", status(red))
		assert.Equal(t, "unknown", status("s99"))
		r.steer("Scout", "PAUSE")
		got := r.read("Scout", "look", "PAUSE")
		assert.Equal(t, []string{"blue"}, colours(got))
		assert.Equal(t, "taken", status(blue))
		assert.Equal(t, "removed", status(red))
		close(r.llm.gate("Scout/PAUSE"))
	})
}

// 撤回与停止交错：不误停、不重复投递，说撤回了的模型一定没收到。
func TestE2ESubagentSteerRecallWhileStoppingRealOmp(t *testing.T) {
	run := func(t *testing.T, stop func(r *steerRig) map[string]any, before bool, delay time.Duration) {
		r := newSteerRig(t, "Scout BUSY", "")
		r.steer("Scout", "look", "red")
		r.steer("Scout", "other", "green")
		done := make(chan map[string]any, 1)
		if before {
			done <- stop(r)
			time.Sleep(delay)
		} else {
			go func() { time.Sleep(delay); done <- stop(r) }()
		}
		r.withhold(r.id, []string{r.att["red"]}, []string{"m1"})
		rows := func(where string) (n int) {
			require.NoError(t, r.srv.Store.DB.QueryRow("SELECT COUNT(*) FROM subagent_steers WHERE instr(refs, ?) > 0 AND "+where, r.att["red"]).Scan(&n))
			return n
		}
		require.Eventually(t, func() bool { return rows("settled = 0") == 0 }, 60*time.Second, 20*time.Millisecond, "没有处理完")
		stopped := <-done
		recalled := rows("1") == 0
		time.Sleep(300 * time.Millisecond)
		alive := r.cmd(map[string]any{"type": "steer_subagent", "subagentId": "Scout", "message": "THE-END"})["success"] == true
		if alive {
			r.read("Scout", "look", "THE-END")
		} else {
			time.Sleep(time.Second)
		}
		r.llm.mu.Lock()
		defer r.llm.mu.Unlock()
		looks, reds, greens := 0, 0, 0
		for _, m := range r.llm.last["Scout"] {
			if strings.Contains(m.text, "look") {
				looks++
			}
			for _, c := range m.images {
				if c == "red" {
					reds++
				} else {
					greens++
				}
			}
		}
		t.Logf("停止应答 success=%v code=%v error=%v；子 agent 还在=%v 撤回=%v；look %d 条，红 %d 绿 %d", stopped["success"], stopped["code"], stopped["error"], alive, recalled, looks, reds, greens)
		assert.LessOrEqual(t, looks, 1, "重复投递")
		if recalled {
			assert.Zero(t, reds, "说撤回了，模型却收到了")
		}
		if alive {
			assert.Equal(t, 1, looks)
			assert.Equal(t, 1, greens)
			assert.True(t, recalled, "子 agent 一直没读，应当撤得回")
		}
	}
	turn := func(r *steerRig) any {
		return r.cmd(map[string]any{"type": "get_state"})["data"].(map[string]any)["orynTurn"]
	}
	abort := func(r *steerRig) map[string]any {
		id := turn(r)
		assert.NotEmpty(r.t, id, "主会话应当在回合里")
		return r.cmd(map[string]any{"type": "abort", "orynTurn": id})
	}
	for _, d := range []time.Duration{0, 2 * time.Millisecond, 5 * time.Millisecond, 10 * time.Millisecond, 20 * time.Millisecond} {
		t.Run("同时停主线程/"+d.String(), func(t *testing.T) { run(t, abort, false, d) })
		t.Run("同时停子 agent/"+d.String(), func(t *testing.T) {
			run(t, func(r *steerRig) map[string]any {
				return r.cmd(map[string]any{"type": "cancel_subagent", "subagentId": "Scout"})
			}, false, d)
		})
	}
	t.Run("先停了主线程", func(t *testing.T) { run(t, abort, true, 500*time.Millisecond) })
	t.Run("停的是已经过去的回合", func(t *testing.T) {
		run(t, func(r *steerRig) map[string]any {
			got := r.cmd(map[string]any{"type": "abort", "orynTurn": "gone"})
			assert.Equal(r.t, false, got["success"], "%v", got)
			assert.NotNil(r.t, turn(r), "主会话被误停")
			return got
		}, false, 0)
	})
}

// 撤回与子 agent 读取同时发生：同文三条，只给中间那张打码。每条恰好收到一次；中间那条要么撤回了（没有图），要么被读走（有图、登记为收不回来）。
func TestE2ESubagentSteerRecallRacesReadRealOmp(t *testing.T) {
	r := newSteerRig(t, "Scout", "")
	gate := "Scout"
	read, recalled := 0, 0
	for i := range 40 {
		look, pause := fmt.Sprintf("look%d.", i), fmt.Sprintf("PAUSE%d", i)
		r.att["red"] = r.upload("red.png", r.id, swatch("red")).ID
		r.steer("Scout", look, "green")
		r.steer("Scout", look, "red")
		r.steer("Scout", look, "blue")
		r.steer("Scout", pause)
		done := make(chan struct{})
		go func() {
			time.Sleep(time.Duration(rand.IntN(12000)) * time.Microsecond)
			close(r.llm.gate(gate))
			close(done)
		}()
		time.Sleep(time.Duration(rand.IntN(15000)) * time.Microsecond)
		r.withhold(r.id, []string{r.att["red"]}, []string{fmt.Sprintf("m%d", i)})
		<-done
		var open int
		require.Eventually(t, func() bool {
			require.NoError(t, r.srv.Store.DB.QueryRow("SELECT COUNT(*) FROM subagent_steers WHERE instr(refs, ?) > 0 AND settled = 0", r.att["red"]).Scan(&open))
			return open == 0
		}, 30*time.Second, 5*time.Millisecond, "没有处理完")
		var told int
		require.NoError(t, r.srv.Store.DB.QueryRow("SELECT COUNT(*) FROM subagent_steers WHERE instr(refs, ?) > 0", r.att["red"]).Scan(&told))
		time.Sleep(200 * time.Millisecond)
		next := pause + "0000"
		r.steer("Scout", next)
		close(r.llm.gate("Scout/" + pause))
		gate = "Scout/" + next
		var seen []steerSeen
		require.Eventually(t, func() bool {
			r.llm.mu.Lock()
			defer r.llm.mu.Unlock()
			seen = nil
			paused := false
			for _, m := range r.llm.last["Scout"] {
				paused = paused || strings.Contains(m.text, next)
				if strings.Contains(m.text, look) {
					seen = append(seen, m)
				}
			}
			return paused
		}, 60*time.Second, 5*time.Millisecond, "第 %d 轮没有读到", i)
		require.Len(t, seen, 3, "第 %d 轮：%v", i, seen)
		if told == 0 {
			recalled++
			assert.ElementsMatch(t, []string{"green", "blue"}, colours(seen), "第 %d 轮说撤回了", i)
		} else {
			read++
			assert.ElementsMatch(t, []string{"green", "red", "blue"}, colours(seen), "第 %d 轮说收不回来", i)
		}
	}
	t.Logf("被读走 %d 次，撤回 %d 次", read, recalled)
	close(r.llm.gate(gate))
}
