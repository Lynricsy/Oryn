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
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/core/coretest"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 主人给真实子 agent 发了带图的插话、它还没读到时又打了码（threads/withheld_subagent.go）：真实控制面、orbd 与 omp，模型端是假的。
// 只按子 agent 的模型请求里实际出现的图片像素与消息条数判定。

// steerLLM 让主会话派出子 agent，每个子 agent 停在第一次请求里。
type steerLLM struct {
	mu      sync.Mutex
	gates   map[string]chan struct{}
	last    map[string][]steerSeen // 子 agent → 最近一次请求里的用户消息
	n       map[string]int
	hues    map[string]int         // 每种颜色的图在全部请求（含旁路）里出现过几次
	usage   int                    // 这次起的回答报告这么多输入 token
	compact bool                   // 停住压缩用的请求
	btw     []steerSeen            // 旁路提问的请求里收到的
	side    map[string][]steerSeen // 子 agent → 旁路请求（取标题、预测输入）里的用户消息；它们可能带着更早的上下文、比回合的请求晚到，不算进 last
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

func (l *steerLLM) compacting() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.compact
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
	name, spawn, toolDone, wake, side := "", "", false, false, false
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
		wake = strings.HasPrefix(one.text, "WAKE ")
		side = side || strings.Contains(one.text, "Ephemeral side-channel turn")
		msgs = append(msgs, one)
	}
	l.mu.Lock()
	for _, m := range msgs {
		for _, h := range m.images {
			if l.hues == nil {
				l.hues = map[string]int{}
			}
			l.hues[h]++
		}
	}
	l.mu.Unlock()
	if os.Getenv("STEER_TRACE") != "" {
		last := ""
		if len(msgs) > 0 {
			last = msgs[len(msgs)-1].text
		}
		fmt.Printf("TRACE name=%s tools=%d msgs=%d filler=%v len=%d last=%.160q\n", name, len(body.Tools), len(body.Messages), strings.Contains(string(raw), "FILLER"), len(raw), last)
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
	if wake && name == "" && body.Messages[len(body.Messages)-1].Role != "tool" && len(body.Tools) > 0 { // 主会话给收起了的子 agent 发消息：复活并开始新一轮
		args, _ := json.Marshal(map[string]any{"path": "agent://Scout", "content": "PAUSE7", "i": "x"})
		chunk(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": "call_wake", "type": "function",
			"function": map[string]any{"name": "write", "arguments": string(args)}}}}, nil)
		chunk(map[string]any{}, "tool_calls")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
		return
	}
	done := "done"
	if strings.Contains(string(raw), "BTW-ASK") {
		l.mu.Lock()
		l.btw = msgs
		l.mu.Unlock()
		select {
		case <-l.gate("(btw)"):
		case <-r.Context().Done():
			return
		}
	} else if l.compacting() && len(body.Tools) == 0 && strings.Contains(string(raw), "FILLER") && !strings.Contains(string(raw), "title") {
		l.mu.Lock()
		l.n["(compact)"]++
		l.mu.Unlock()
		done += " " + string(assignRe.Find(raw)) // 摘要里留着它是谁
		select {
		case <-l.gate("(compact)"):
		case <-r.Context().Done():
			return
		}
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
	chunk(map[string]any{"content": done}, "stop")
	l.mu.Lock()
	usage := l.usage
	l.mu.Unlock()
	if usage > 0 && name != "" && len(body.Tools) > 0 {
		b, _ := json.Marshal(map[string]any{"id": "c", "object": "chat.completion.chunk", "created": 0, "model": "m", "choices": []any{},
			"usage": map[string]int{"prompt_tokens": usage, "completion_tokens": 1, "total_tokens": usage + 1}})
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
	}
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
	// lose 目录里有哪个命令名的文件，那条命令的应答就丢在半路。
	lose string
}

// fixedLLM 是听在 127.0.0.1:7811 的假模型端，转给最近建的那套环境：同一个用例里可以先后建几套，后一套的 agent 不能连到前一套去。
var (
	fixedLLM  = sync.OnceValue(listenFixed)
	latestLLM atomic.Pointer[steerLLM]
)

func listenFixed() *httptest.Server {
	l, err := net.Listen("tcp", "127.0.0.1:7811")
	if err != nil {
		return nil
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if llm := latestLLM.Load(); llm != nil {
			llm.ServeHTTP(w, r)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	srv.Listener.Close()
	srv.Listener = l
	srv.Start()
	return srv
}

// serveLLM 起假模型端。下发的 models.yml 指向固定的 127.0.0.1:7811；那个端口空着时（脚本在单独的网络命名空间里跑）直接听在那里，fixed 为真。
func serveLLM(t *testing.T, llm *steerLLM) (url string, fixed bool) {
	if srv := fixedLLM(); srv != nil {
		latestLLM.Store(llm)
		t.Cleanup(func() {
			latestLLM.CompareAndSwap(llm, nil)
			srv.CloseClientConnections()
		})
		return srv.URL, true
	}
	srv := httptest.NewServer(llm)
	t.Cleanup(func() { srv.CloseClientConnections(); srv.Close() })
	return srv.URL, false
}

// newSteerRig 开一个线程：subs 是派出的子 agent（逗号分隔，停在第一次请求里），末尾带 " BUSY" 时主会话也停在半途；"main" 不派子 agent，停住主会话。
// 默认不让 omp 把图片转成 WebP；给了 wrapped 就用它启动 omp，照真实环境转。
// 包装脚本把进程号写进 $ORYN_AGENT_BIN.pid，有 .hold 时等着不启动。
func newSteerRig(t *testing.T, subs string, wrapped ...string) *steerRig {
	t.Helper()
	omp := coretest.PinnedOmp(t, "../..")
	reapOmp(t)
	s := newStack(t, config.Idle{AgentIdle: config.Duration(time.Hour), UserIdle: config.Duration(time.Hour), StopAfterFrozen: config.Duration(24 * time.Hour)})
	busy := strings.HasSuffix(subs, " BUSY")
	words := subs
	subs = strings.TrimSuffix(subs, " BUSY")
	r := &steerRig{stack: s, llm: &steerLLM{gates: map[string]chan struct{}{}, last: map[string][]steerSeen{}, side: map[string][]steerSeen{}, n: map[string]int{}}, att: map[string]string{}, lose: t.TempDir()}
	url, fixed := serveLLM(t, r.llm)
	run := "sh -c 'echo $$ > \"$0.pid\"; exec " + omp + " \"$@\"' \"$0\" \"$@\" | perl -ne 'BEGIN { $| = 1 } next if /^\\{.{0,200}\"command\":\"(\\w+)\"/ && -e \"" + r.lose + "/$1\"; print'\n"
	env := "export OMP_NO_WEBP=1 PI_NATIVES_DIR='" + nativesDir(omp) + "'\n"
	if len(wrapped) > 0 { // 开着转码，用给出的包装启动
		run, env = "echo $$ > \"$0.pid\"\nexec '"+wrapped[0]+"' \"$@\"\n", ""
	}
	wrap := filepath.Join(t.TempDir(), "omp")
	fix := redirectModels(url)
	if fixed {
		fix = ""
	}
	require.NoError(t, os.WriteFile(wrap, []byte("#!/bin/sh\nwhile [ -f \"$0.hold\" ]; do sleep 0.02; done\n"+fix+env+run), 0o755))
	t.Setenv("ORYN_AGENT_BIN", wrap)
	e := &m16Env{stack: s}
	e.raw(t, "PUT", "/api/v1/agent-config/files/models.yml", "providers:\n  fake:\n    baseUrl: "+url+
		"/v1\n    apiKey: k\n    api: openai-completions\n    models:\n      - {id: fake-model, name: Fake, input: [text, image], contextWindow: 1000000, maxTokens: 1000}\n", 200)
	e.raw(t, "PUT", "/api/v1/agent-config/files/config.yml", "modelRoles:\n  default: fake/fake-model\n  task: fake/fake-model\ntask:\n  agentIdleTtlMs: 300\ncompaction:\n  methodOrder: [soft]\n", 200)
	prompt := "SPAWN " + words
	if subs == "main" {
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
		ok := assert.Eventually(t, func() bool {
			if r.llm.started(n) {
				return true
			}
			if time.Since(asked) > 10*time.Second { // 那次请求赶在换地址之前：再说一遍
				asked = time.Now()
				r.cmd(map[string]any{"type": "prompt", "message": prompt})
			}
			return false
		}, 90*time.Second, 10*time.Millisecond, "子 agent %s 没有开始", n)
		if !ok {
			for _, pid := range pidsUnder(filepath.Dir(t.TempDir()) + "/") {
				t.Log(procState(pid))
			}
			t.FailNow()
		}
	}
	if busy {
		require.Eventually(t, func() bool { return r.llm.started("(main)") }, 60*time.Second, 10*time.Millisecond, "主会话没有停在半途")
	}
	for n := range hues {
		r.att[n] = s.upload(n+".png", r.id, swatch(n)).ID
	}
	return r
}

// reapOmp 在测试栈关掉之后、临时目录删除之前，让还在用这个目录的进程退出并等它们退完：omp 在管道里是 orbd 的孙进程，orbd 被杀时
// 收不到它的父进程死亡信号，会再写一会儿会话文件。只认 HOME 在本用例临时目录里的进程；90 秒没退出算失败：它退出前要等会话文件落盘，
// 磁盘停顿时实测最长 48 秒（单独启动 omp 再发 SIGTERM，200 次里 11 次超过 10 秒，都停在 wait_log_commit，之后都自己退出）。
func reapOmp(t *testing.T) {
	t.Helper()
	root := filepath.Dir(t.TempDir()) + "/"
	left := func() []int { return pidsUnder(root) }
	t.Cleanup(func() {
		told := map[int]bool{}
		ok := assert.Eventually(t, func() bool {
			pids := left()
			for _, pid := range pids {
				if !told[pid] {
					told[pid] = true
					_ = syscall.Kill(pid, syscall.SIGTERM)
				}
			}
			return len(pids) == 0
		}, 90*time.Second, 20*time.Millisecond, "还有进程在用临时目录")
		t.Logf("用例体已跑完；收尾时有 %d 个进程要结束，剩 %d 个", len(told), len(left()))
		if !ok {
			for _, pid := range left() {
				t.Logf("没有退出：%s", procState(pid))
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	})
}

// pidsUnder 是 HOME 在 root 里的进程。
func pidsUnder(root string) (pids []int) {
	envs, _ := filepath.Glob("/proc/[0-9]*/environ")
	for _, f := range envs {
		env, err := os.ReadFile(f)
		if err != nil || !bytes.Contains(env, []byte("HOME="+root)) {
			continue
		}
		if pid, err := strconv.Atoi(filepath.Base(filepath.Dir(f))); err == nil {
			pids = append(pids, pid)
		}
	}
	return pids
}

// procState 说明进程是谁、各线程停在内核哪里：磁盘停顿时看得出来。
func procState(pid int) string {
	cmd, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	status, _ := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	waits, _ := filepath.Glob(fmt.Sprintf("/proc/%d/task/*/wchan", pid))
	var on []string
	for _, w := range waits {
		b, _ := os.ReadFile(w)
		on = append(on, string(b))
	}
	return fmt.Sprintf("%d %s\n各线程停在 %v\n%s", pid, bytes.ReplaceAll(cmd, []byte{0}, []byte(" ")), on, status)
}

// nativesDir 是这份 omp 共用的原生模块目录：它在每个新的 HOME 里第一次启动都要解压约 160 MB，用例每次都是新的 HOME。
func nativesDir(omp string) string {
	fi, err := os.Stat(omp)
	if err != nil {
		return ""
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("oryn-e2e-natives-%d-%d", fi.Size(), fi.ModTime().UnixNano()))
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
	err := r.srv.Threads.Command(context.Background(), r.id, b, func(b json.RawMessage) { ch <- b })
	if te := (*threads.Error)(nil); errors.As(err, &te) { // 控制面当场拒绝，与 Core 拒绝同样看待
		return map[string]any{"success": false, "code": te.Code, "error": te.Message}
	}
	require.NoError(r.t, err)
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

// outcomes 是带着 red 的插话各自的撤回结果，等到都有结果为止。
func (r *steerRig) outcomes() (out []string) {
	r.t.Helper()
	require.Eventually(r.t, func() bool {
		rows, err := r.srv.Store.DB.Query("SELECT outcome FROM subagent_steers WHERE instr(refs, ?) > 0 ORDER BY created_at, key", r.att["red"])
		if err != nil {
			return false
		}
		defer rows.Close()
		out = nil
		for rows.Next() {
			var o string
			if rows.Scan(&o) != nil || o == "" || o == "removed" {
				return false
			}
			out = append(out, o)
		}
		return true
	}, 90*time.Second, 10*time.Millisecond, "插话没有处理完")
	return out
}

func (r *steerRig) redact() {
	r.t.Helper()
	r.withhold(r.id, []string{r.att["red"]}, []string{"m1"})
}

func (r *steerRig) loses(cmd string, on bool) {
	r.t.Helper()
	if on {
		require.NoError(r.t, os.WriteFile(filepath.Join(r.lose, cmd), nil, 0o600))
	} else {
		require.NoError(r.t, os.Remove(filepath.Join(r.lose, cmd)))
	}
}

// all 是模型全部请求里收到过的、含 text 的消息（逐个子 agent 取最近一次请求，它带着完整的上下文）。
func (r *steerRig) all(text string) (out []steerSeen) {
	r.llm.mu.Lock()
	defer r.llm.mu.Unlock()
	for _, ms := range r.llm.last {
		for _, m := range ms {
			if strings.Contains(m.text, text) {
				out = append(out, m)
			}
		}
	}
	return out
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
		r := newSteerRig(t, "Scout")
		r.steer("Scout", "look", "green")
		r.steer("Scout", "look", "red")
		r.steer("Scout", "look", "blue")
		r.redact()
		require.Equal(t, []string{"resent"}, r.outcomes())
		r.steer("Scout", "THE-END")
		got := r.read("Scout", "look", "THE-END")
		assert.Len(t, got, 3, "%v", got)
		assert.ElementsMatch(t, []string{"green", "blue"}, colours(got))
	})
	t.Run("两个子 agent 各有一条同文插话", func(t *testing.T) {
		r := newSteerRig(t, "Alpha,Beta")
		r.steer("Alpha", "look", "red")
		r.steer("Beta", "look", "green")
		r.redact()
		require.Equal(t, []string{"resent"}, r.outcomes())
		r.steer("Alpha", "THE-END")
		r.steer("Beta", "THE-END")
		a, b := r.read("Alpha", "look", "THE-END"), r.read("Beta", "look", "THE-END")
		assert.Len(t, a, 1)
		assert.Empty(t, colours(a))
		assert.Len(t, b, 1)
		assert.Equal(t, []string{"green"}, colours(b))
	})
	t.Run("撤回时已经读走", func(t *testing.T) {
		r := newSteerRig(t, "Scout")
		r.steer("Scout", "look", "red")
		r.steer("Scout", "PAUSE")
		require.Len(t, r.read("Scout", "look", "PAUSE"), 1)
		r.redact()
		assert.Equal(t, []string{"taken"}, r.outcomes())
	})
	for _, lost := range []string{"发出", "撤回", "补发"} {
		t.Run("丢了应答/"+lost, func(t *testing.T) {
			r := newSteerRig(t, "Scout")
			cmd := map[string]string{"发出": "steer_subagent", "撤回": "subagent_queue_remove", "补发": "steer_subagent"}[lost]
			if lost == "发出" { // 发出方等不到应答：消息其实已经在排队
				r.loses(cmd, true)
				b, _ := json.Marshal(map[string]any{"type": "steer_subagent", "subagentId": "Scout", "message": "look",
					"images": []any{map[string]any{"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(swatch("red")), "orynRef": r.att["red"]}}})
				require.NoError(t, r.srv.Threads.Command(context.Background(), r.id, b, func(json.RawMessage) {}))
				time.Sleep(time.Second)
				r.loses(cmd, false)
			} else {
				r.steer("Scout", "look", "red")
				r.loses(cmd, true)
			}
			r.redact()
			if lost != "发出" {
				time.Sleep(7 * time.Second) // 至少问过两次
				r.loses(cmd, false)
			}
			require.Equal(t, []string{"resent"}, r.outcomes())
			r.steer("Scout", "THE-END")
			got := r.read("Scout", "look", "THE-END")
			assert.Len(t, got, 1, "%v", got)
			assert.Empty(t, colours(got))
		})
	}
	// 撤回成功、应答丢了，子 agent 随后结束：不补发给之后的会话，放回输入框
	for _, after := range []string{"结束", "复活", "复活并在跑新一轮"} {
		t.Run("应答丢了之后"+after, func(t *testing.T) {
			r := newSteerRig(t, "Scout")
			r.steer("Scout", "look", "red", "green")
			r.loses("subagent_queue_remove", true)
			r.redact()
			require.Eventually(t, func() bool {
				q := r.cmd(map[string]any{"type": "get_subagent_queue", "subagentId": "Scout"})["data"].(map[string]any)
				return len(q["steering"].([]any)) == 0
			}, 10*time.Second, 10*time.Millisecond, "没有撤回")
			close(r.llm.gate("Scout"))
			r.ended("Scout")
			if after != "结束" {
				r.revive("Scout")
			}
			if after == "复活并在跑新一轮" {
				r.cmd(map[string]any{"type": "prompt", "message": "WAKE Scout"})
				require.Eventually(t, func() bool { return len(r.all("PAUSE7")) > 0 }, 30*time.Second, 10*time.Millisecond, "复活的子 agent 没有开始新一轮")
				r.steer("Scout", "THE-END")
			}
			r.loses("subagent_queue_remove", false)
			require.Equal(t, []string{"returned"}, r.outcomes())
			r.returned("look", "green")
			if after == "复活并在跑新一轮" {
				var key string
				require.NoError(t, r.srv.Store.DB.QueryRow("SELECT key FROM subagent_steers WHERE outcome = 'returned'").Scan(&key))
				d := r.cmd(map[string]any{"type": "subagent_queue_remove", "subagentId": "Scout", "messageId": key})["data"].(map[string]any)
				assert.Equal(t, "removed", d["status"])
				assert.NotEmpty(t, d["currentInstance"], "复活的会话应当在跑")
				assert.NotEqual(t, d["instance"], d["currentInstance"])
				assert.NotContains(t, d, "text")
				assert.NotContains(t, d, "images")
				close(r.llm.gate("Scout/PAUSE7"))
				require.Eventually(t, func() bool { return len(r.all("THE-END")) > 0 }, 30*time.Second, 10*time.Millisecond, "复活的子 agent 没有读到之后的消息")
			}
			time.Sleep(500 * time.Millisecond)
			assert.Empty(t, r.all("look"), "子 agent 收到了")
		})
	}
	t.Run("子 agent 已经结束", func(t *testing.T) {
		r := newSteerRig(t, "Scout")
		r.steer("Scout", "look", "red")
		close(r.llm.gate("Scout"))
		r.ended("Scout")
		r.redact()
		assert.Equal(t, []string{"unknown"}, r.outcomes())
		r.revive("Scout")
		assert.Len(t, r.all("look"), 1, "没有重发")
	})
	t.Run("命令的应答", func(t *testing.T) {
		r := newSteerRig(t, "Scout")
		steer := func(more map[string]any) map[string]any {
			f := map[string]any{"type": "steer_subagent", "subagentId": "Scout", "message": "look"}
			for k, v := range more {
				f[k] = v
			}
			return r.cmd(f)
		}
		remove := func(id string) map[string]any {
			return r.cmd(map[string]any{"type": "subagent_queue_remove", "subagentId": "Scout", "messageId": id})["data"].(map[string]any)
		}
		r.steer("Scout", "look", "red")
		r.steer("Scout", "look", "blue")
		q := r.cmd(map[string]any{"type": "get_subagent_queue", "subagentId": "Scout"})["data"].(map[string]any)["steering"].([]any)
		id := func(i int) string { return q[i].(map[string]any)["orynMessageId"].(string) }
		first := remove(id(0))
		assert.Equal(t, "removed", first["status"])
		assert.Equal(t, first["instance"], first["currentInstance"])
		assert.Equal(t, first, remove(id(0)))
		assert.Equal(t, "unknown", remove("s0")["status"])
		assert.Equal(t, true, steer(map[string]any{"orynInstance": first["instance"]})["success"])
		refused := steer(map[string]any{"orynInstance": "another"})
		assert.Equal(t, false, refused["success"])
		assert.Equal(t, "subagent_changed", refused["code"])
		r.steer("Scout", "PAUSE")
		got := r.read("Scout", "look", "PAUSE")
		assert.Len(t, got, 2)
		assert.Equal(t, []string{"blue"}, colours(got))
		assert.Equal(t, "taken", remove(id(1))["status"])
		assert.Equal(t, "removed", remove(id(0))["status"])
		close(r.llm.gate("Scout/PAUSE"))
	})
}

// 自动压缩、旁路提问正在进行时打码：排着的插话照样撤回，去掉图后恰好送到一次。主会话与子 agent 各跑一遍。
func TestE2ESteerRecallDuringOtherWorkRealOmp(t *testing.T) {
	for _, who := range []string{"main", "Scout"} {
		steer := func(r *steerRig, text string, imgs ...string) {
			if who != "main" {
				r.steer(who, text, imgs...)
				return
			}
			f := map[string]any{"type": "steer", "message": text}
			var list []any
			for _, n := range imgs {
				list = append(list, map[string]any{"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(swatch(n)), "orynRef": r.att[n]})
			}
			if len(list) > 0 {
				f["images"] = list
			}
			got := r.cmd(f)
			require.Equal(r.t, true, got["success"], "%v", got)
		}
		recalled := func(r *steerRig) {
			if who != "main" {
				require.Equal(r.t, []string{"resent"}, r.outcomes())
				return
			}
			require.Eventually(r.t, func() bool {
				q := r.cmd(map[string]any{"type": "get_queue"})["data"].(map[string]any)["steering"].([]any)
				return len(q) == 1 && len(q[0].(map[string]any)["images"].([]any)) == 1
			}, 30*time.Second, 20*time.Millisecond, "没有撤回重排")
		}
		check := func(r *steerRig) {
			require.Eventually(r.t, func() bool { return len(r.all("look")) > 0 }, 60*time.Second, 10*time.Millisecond, "没有送到")
			time.Sleep(500 * time.Millisecond)
			got := r.all("look")
			assert.Len(r.t, got, 1, "%v", got)
			assert.Equal(r.t, []string{"green"}, colours(got))
		}
		t.Run(who+"/自动压缩", func(t *testing.T) {
			r := newSteerRig(t, who)
			for i := range 6 { // 有足够多的旧内容可压缩
				steer(r, fmt.Sprintf("FILLER%d %s", i, strings.Repeat("words to summarize later ", 4000)))
			}
			steer(r, "PAUSE1")
			close(r.llm.gate(who))
			require.Eventually(t, func() bool { return len(r.all("PAUSE1")) > 0 }, 30*time.Second, 10*time.Millisecond)
			r.llm.mu.Lock()
			r.llm.usage, r.llm.compact = 990_000, true
			r.llm.mu.Unlock()
			steer(r, "look", "red", "green")
			close(r.llm.gate(who + "/PAUSE1"))
			require.Eventually(t, func() bool { return r.llm.started("(compact)") }, 60*time.Second, 10*time.Millisecond, "没有开始压缩")
			r.llm.mu.Lock()
			r.llm.usage = 0
			r.llm.mu.Unlock()
			require.Empty(t, r.all("look"), "压缩开始之前已经读走")
			r.redact()
			recalled(r)
			close(r.llm.gate("(compact)"))
			check(r)
		})
		t.Run(who+"/旁路提问", func(t *testing.T) {
			r := newSteerRig(t, who)
			steer(r, "look", "red", "green")
			got := r.cmd(map[string]any{"type": "btw", "question": "BTW-ASK"})
			require.Equal(t, true, got["success"], "%v", got)
			seen := func() []steerSeen {
				r.llm.mu.Lock()
				defer r.llm.mu.Unlock()
				return r.llm.btw
			}
			require.Eventually(t, func() bool { return len(seen()) > 0 }, 30*time.Second, 10*time.Millisecond, "旁路提问没有开始")
			assert.Empty(t, colours(seen()), "旁路提问带出了排着的图")
			r.redact()
			recalled(r)
			close(r.llm.gate("(btw)"))
			close(r.llm.gate(who))
			check(r)
		})
	}
}

// 撤回之后立刻重启控制面，以及应答还没回来就重启：用同一个标识接着问，恰好补发一次。
func TestE2ESubagentSteerRecallThenRestartRealOmp(t *testing.T) {
	run := func(t *testing.T, lose bool, delay time.Duration) {
		r := newSteerRig(t, "Scout")
		r.steer("Scout", "look", "red", "green")
		if lose {
			r.loses("subagent_queue_remove", true)
		}
		r.redact()
		time.Sleep(delay)
		r.restart()
		if lose {
			time.Sleep(3 * time.Second)
			r.loses("subagent_queue_remove", false)
		}
		require.Equal(t, []string{"resent"}, r.outcomes())
		r.steer("Scout", "THE-END")
		got := r.read("Scout", "look", "THE-END")
		assert.Len(t, got, 1, "%v", got)
		assert.Equal(t, []string{"green"}, colours(got))
	}
	for _, d := range []time.Duration{0, time.Millisecond, 3 * time.Millisecond, 6 * time.Millisecond, 10 * time.Millisecond, 20 * time.Millisecond, 50 * time.Millisecond} {
		t.Run(d.String(), func(t *testing.T) { run(t, false, d) })
	}
	t.Run("应答丢了", func(t *testing.T) { run(t, true, time.Second) })
}

// ended 等子 agent 结束（之后会被收起）。
func (r *steerRig) ended(sub string) {
	r.t.Helper()
	require.Eventually(r.t, func() bool {
		return r.cmd(map[string]any{"type": "steer_subagent", "subagentId": sub, "message": "ping"})["success"] != true
	}, 60*time.Second, 200*time.Millisecond, "子 agent 没有结束")
	time.Sleep(time.Second) // agentIdleTtlMs 之后收起
}

func (r *steerRig) revive(sub string) {
	r.t.Helper()
	got := r.cmd(map[string]any{"type": "revive_subagent", "agentId": sub})
	require.Equal(r.t, map[string]any{"ok": true}, got["data"], "%v", got)
}

// returned 核对放回输入框的那一份：有原来的文字与没被禁的附件，没有被禁的图。
func (r *steerRig) returned(text, keep string) {
	r.t.Helper()
	var d apigen.ComposerDraft
	r.rest("GET", "/api/v1/threads/"+r.id+"/composer-draft", nil, &d, 200)
	require.Len(r.t, d.Conflicts, 1)
	assert.Equal(r.t, text, d.Conflicts[0].Text)
	assert.Contains(r.t, d.Conflicts[0].State, r.att[keep])
	assert.NotContains(r.t, d.Conflicts[0].State, r.att["red"])
}

// 撤回与停止交错：不误停、不重复投递，说撤回了的模型一定没收到。
func TestE2ESubagentSteerRecallWhileStoppingRealOmp(t *testing.T) {
	run := func(t *testing.T, stop func(r *steerRig) map[string]any, before bool, delay time.Duration) {
		r := newSteerRig(t, "Scout BUSY")
		r.steer("Scout", "look", "red")
		r.steer("Scout", "other", "green")
		done := make(chan map[string]any, 1)
		if before {
			done <- stop(r)
			time.Sleep(delay)
		} else {
			go func() { time.Sleep(delay); done <- stop(r) }()
		}
		r.redact()
		outcome := r.outcomes()[0]
		stopped := <-done
		recalled := outcome == "resent" || outcome == "returned"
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
		t.Logf("停止应答 success=%v code=%v error=%v；子 agent 还在=%v 结果=%v；look %d 条，红 %d 绿 %d", stopped["success"], stopped["code"], stopped["error"], alive, outcome, looks, reds, greens)
		assert.LessOrEqual(t, looks, 1, "重复投递")
		if recalled {
			assert.Zero(t, reds, "说撤回了，模型却收到了")
		}
		if outcome == "returned" {
			assert.Zero(t, looks, "放回了输入框，却又送到了")
		}
		if alive {
			assert.Equal(t, 1, looks)
			assert.Equal(t, 1, greens)
			assert.True(t, recalled, "子 agent 一直没读，应当撤得回")
			return
		}
		// 没读到就结束了：两条都还列着（放回了输入框的除外），主人可以取回自己写的正文，不带被禁的图
		path := "/api/v1/threads/" + r.id + "/subagents/Scout/steers"
		var open struct{ Steers []apigen.SubagentSteer }
		r.rest("GET", path, nil, &open, 200)
		want := 2
		if outcome == "returned" {
			want = 1
		}
		assert.Len(t, open.Steers, want, "没读到的插话从页面上消失了")
		for _, s := range open.Steers {
			r.rest("DELETE", path+"/"+s.Key+"?restore=true", nil, nil, 204)
		}
		r.rest("GET", path, nil, &open, 200)
		assert.Empty(t, open.Steers)
		var d apigen.ComposerDraft
		r.rest("GET", "/api/v1/threads/"+r.id+"/composer-draft", nil, &d, 200)
		texts := []string{}
		for _, c := range d.Conflicts {
			texts = append(texts, c.Text)
			assert.NotContains(t, c.State, r.att["red"])
			assert.NotContains(t, c.Text, "[Oryn", "带上了写给 agent 的说明")
			if strings.Contains(c.Text, "other") {
				assert.Contains(t, c.State, r.att["green"])
			}
		}
		assert.Len(t, texts, 2, "%q", texts)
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
	r := newSteerRig(t, "Scout")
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
		outcome := r.outcomes()[0]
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
		require.Contains(t, []string{"resent", "taken"}, outcome)
		if outcome == "resent" {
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
	assert.Eventually(t, func() bool { _, err := os.Stat(copied); return errors.Is(err, os.ErrNotExist) }, 10*time.Second, 20*time.Millisecond, "orb 里的副本还在")

	var steers apigen.SubagentSteerList
	r.rest("GET", "/api/v1/threads/"+r.id+"/subagents/Scout/steers", nil, &steers, 200)
	require.Eventually(t, func() bool { // 去图补发的那条排在后面
		r.rest("GET", "/api/v1/threads/"+r.id+"/subagents/Scout/steers", nil, &steers, 200)
		return len(steers.Steers) == 2 && strings.Contains(steers.Steers[1].Message, "look")
	}, 10*time.Second, 20*time.Millisecond, "%v", steers.Steers)
	assert.False(t, steers.Steers[1].Redacted)
	r.steer("Scout", "PAUSE2")
	close(r.llm.gate("Scout/PAUSE"))
	seen := r.read("Scout", "look", "PAUSE2")
	assert.Len(t, seen, 1)
	assert.Empty(t, colours(seen))
	// 子 agent 的页面按正文认出转录里的那条，读到之后不再列成没读到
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
				if strings.TrimSpace(text) == strings.TrimSpace(steers.Steers[1].Message) {
					return true
				}
			}
		}
		return false
	}, 20*time.Second, 200*time.Millisecond, "转录里没有同样的正文：%s", steers.Steers[1].Message)
	close(r.llm.gate("Scout/PAUSE2"))
}

// lostRevokes 让删除环境内副本的请求都送不到（断线）。
type lostRevokes struct{ threads.Attachments }

func (lostRevokes) Revoke(context.Context, string, string, []string) error {
	return errors.New("link lost")
}

// 打码时断线，环境里没有遮住的副本没删掉：页面写明还在；重连后先删掉它，再把新内容交给 agent。没打码的图不动。
func TestE2EWithheldCopyLeftInOrbRealOmp(t *testing.T) {
	for _, to := range []string{"子 agent", "主会话"} {
		t.Run(to, func(t *testing.T) {
			sub := map[string]string{"子 agent": "Scout", "主会话": "main"}[to]
			r := newSteerRig(t, sub)
			frame := map[string]any{"type": "steer", "message": "look.", "orynAttachments": []string{r.att["red"], r.att["green"]}}
			if to == "子 agent" {
				frame["type"], frame["subagentId"] = "steer_subagent", sub
			}
			got := r.cmd(frame)
			require.Equal(t, true, got["success"], "%v", got)
			dir := filepath.Join(r.drv.HomeDir(r.orb), ".oryn", "attachments", r.id)
			onDisk := func(hue string) bool {
				_, err := os.Stat(filepath.Join(dir, r.att[hue]))
				return err == nil
			}
			require.True(t, onDisk("red") && onDisk("green"))

			r.srv.Threads.SetAttachments(lostRevokes{r.srv.Attachments})
			r.redact()
			left := func() (images []string) {
				var d apigen.ComposerDraft
				r.rest("GET", "/api/v1/threads/"+r.id+"/composer-draft", nil, &d, 200)
				for _, v := range d.Withheld.Recalls {
					if v.Copy != nil && *v.Copy != apigen.RecallCopyDeleted {
						images = append(images, v.Images...)
					}
				}
				return images
			}
			require.Eventually(t, func() bool { return slices.Equal(left(), []string{"red.png"}) }, 30*time.Second, 20*time.Millisecond, "没有告诉主人副本还在")
			require.True(t, onDisk("red"))

			r.restart()
			got = r.cmd(map[string]any{"type": "steer", "message": "next"}) // 重连后第一条交给 agent 的新内容
			require.Equal(t, true, got["success"], "%v", got)
			assert.False(t, onDisk("red"), "放行新内容时，没有遮住的副本还在环境里")
			assert.True(t, onDisk("green"))
			assert.Empty(t, left())
		})
	}
}

// 主会话已经读走、或只给了文件路径的消息，图之后打了码：环境里那份删掉，在线与控制面刚重启都一样；agent 按旧路径打不开，回合照常
// 继续；没打码的图不动。
func TestE2EWithheldCopyAfterDeliveredRealOmp(t *testing.T) {
	for _, form := range []string{"内联", "只给路径"} {
		for _, when := range []string{"在线", "控制面重启"} {
			t.Run(form+"/"+when, func(t *testing.T) {
				r := newSteerRig(t, "main")
				frame := map[string]any{"type": "steer", "message": "look.", "orynAttachments": []string{r.att["red"], r.att["green"]}}
				if form == "内联" {
					frame["images"] = []any{map[string]any{"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(swatch("red")), "orynRef": r.att["red"]}}
				}
				got := r.cmd(frame)
				require.Equal(t, true, got["success"], "%v", got)
				r.read("main", "look.", "look.")
				onDisk := func(hue string) bool {
					_, err := os.Stat(filepath.Join(r.drv.HomeDir(r.orb), ".oryn", "attachments", r.id, r.att[hue]))
					return err == nil
				}
				require.True(t, onDisk("red") && onDisk("green"))
				if when == "控制面重启" {
					r.restart()
				}
				r.redact()
				require.Eventually(t, func() bool { return !onDisk("red") }, 30*time.Second, 20*time.Millisecond, "没有遮住的图还在环境的磁盘上")
				assert.True(t, onDisk("green"))
				got = r.cmd(map[string]any{"type": "steer", "message": "next."})
				require.Equal(t, true, got["success"], "%v", got)
				var d apigen.ComposerDraft
				r.rest("GET", "/api/v1/threads/"+r.id+"/composer-draft", nil, &d, 200)
				for _, v := range d.Withheld.Recalls {
					assert.Equal(t, form == "内联", v.Inline, "%+v", v)
					if assert.NotNil(t, v.Copy) {
						assert.Equal(t, apigen.RecallCopyDeleted, *v.Copy)
					}
				}
			})
		}
	}
}
