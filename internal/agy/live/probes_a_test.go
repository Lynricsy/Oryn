//go:build agylive

package live

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Lynricsy/Oryn/internal/agy/acp"
	"github.com/Lynricsy/Oryn/internal/agy/mcpbridge"
)

// permOptions 列出权限请求的选项（optionId/kind）。
func permOptions(r acp.RequestPermissionRequest) string {
	out := make([]string, 0, len(r.Options))
	for _, o := range r.Options {
		out = append(out, o.OptionID+"/"+o.Kind)
	}
	return strings.Join(out, ",")
}

// ---- 带标记的文本：头、中、尾三行标记，夹着填充行 ----

// marked 是一段带三处标记的文本。
type marked struct {
	text           string
	head, mid, end string
}

// markedText 生成约 n 字节的文本：首行 HEAD=<码>，正中一行 MID=<码>，末行 END=<码>，其余是编号的填充行。
func markedText(n int, label string) marked {
	m := marked{head: randCode(), mid: randCode(), end: randCode()}
	var b strings.Builder
	b.Grow(n + 128)
	fmt.Fprintf(&b, "HEAD=%s\n", m.head)
	tail := fmt.Sprintf("END=%s\n", m.end)
	midDone := false
	for i := 0; b.Len() < n-len(tail); i++ {
		if !midDone && b.Len() >= n/2 {
			fmt.Fprintf(&b, "MID=%s\n", m.mid)
			midDone = true
			continue
		}
		fmt.Fprintf(&b, "%s filler line %06d: the quick brown fox jumps over the lazy dog.\n", label, i)
	}
	if !midDone {
		fmt.Fprintf(&b, "MID=%s\n", m.mid)
	}
	b.WriteString(tail)
	m.text = b.String()
	return m
}

// seen 报告回答里各标记是否原样出现。
func (m marked) seen(reply string) (head, mid, end bool) {
	return strings.Contains(reply, m.head), strings.Contains(reply, m.mid), strings.Contains(reply, m.end)
}

func yn(ok bool) string {
	if ok {
		return "看到"
	}
	return "缺失"
}

// solidPNG 是一张 64×64 的纯色 PNG（base64）。
func solidPNG(c color.RGBA) string {
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := range 64 {
		for x := range 64 {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

// ---- P1 ----

// fakeCode 是替身模式下自动写进授权码文件的授权码（自检断言它不出现在报告里）。
const fakeCode = "fake-code-7f3a9c41"

func TestP01Login(t *testing.T) {
	p, ctx := newProbe(t, "P01", "登录：凭据落文件、授权码走 stdin", 15*time.Minute)
	e := p.env
	gem := e.geminiDir()
	before := listFiles(gem, credentialLike)
	allBefore := listFiles(gem, nil)
	p.RawJSON("登录前 <dir>/gemini 下像凭据的文件（只记形式，不读内容）", before)
	p.Factf("agy 的环境里强制凭据落文件的三个变量一起给：SSH_TTY=oryn、AGY_ACP_FORCE_FILE_STORAGE=1、DBUS_SESSION_BUS_ADDRESS=unix:path=/nonexistent；HOME=<dir>/gemini/home")
	if e.codeFile == "" {
		p.Factf("没设 ORYN_AGY_CODE_FILE：不重新登录，只检查现有凭据的存放形式与可用性")
	} else {
		if e.fake {
			if err := os.WriteFile(e.codeFile, []byte(fakeCode+"\n"), 0o600); err != nil {
				p.Fatalf("写替身授权码：%v", err)
			}
		}
		addSecret(fakeCode)
		l, err := e.h.BeginLogin(ctx)
		if err != nil {
			p.Fatalf("起 agy acp --login：%v", err)
		}
		u, perr := urlShape(l.URL)
		p.Expect(perr == nil, "agy 打印了 Google 授权地址（%s）", u)
		fmt.Printf("\n[P01] 请在自己的浏览器里打开授权地址并授权：\n\n%s\n\n然后把授权码写进 %s（10 分钟内）\n\n", l.URL, e.codeFile)
		code, err := waitCode(ctx, e.codeFile, 10*time.Minute)
		if err != nil {
			l.Cancel()
			p.Fatalf("等授权码：%v", err)
		}
		addSecret(code)
		start := time.Now()
		err = l.Submit(ctx, code)
		p.Expect(err == nil, "授权码经 stdin 提交，agy 换到令牌并退出（%s）：%v", time.Since(start).Round(time.Millisecond), err)
		after := listFiles(gem, credentialLike)
		p.RawJSON("登录后 <dir>/gemini 下像凭据的文件", after)
		// 凭据文件的名字未必像凭据：按整个目录比，登录期间新写或改过的都列出（只记路径）
		changed := changedFiles(allBefore, listFiles(gem, nil))
		p.Observe(len(changed) > 0, "登录在 <dir>/gemini 下写出或更新了文件：%s", strings.Join(changed, "、"))
	}
	c, err := startClient(ctx, p, e.h)
	if err != nil {
		p.Fatalf("起 agy acp：%v", err)
	}
	s, err := c.newSession(ctx, nil, nil)
	if err != nil {
		p.Fatalf("session/new（-32000 表示没登录或凭据没被读到）：%v", err)
	}
	p.Expect(true, "session/new 成功（会话 %s）：凭据可用", s.id)
	creds := listFiles(gem, credentialLike)
	p.Observe(len(creds) > 0, "凭据以文件形式存在于 <dir>/gemini 下（%d 个文件名像凭据的文件）", len(creds))
	keyrings := listFiles(filepath.Join(gem, "home"), regexp.MustCompile(`(?i)keyring|\.local/share/keyrings`))
	p.Factf("HOME 下的 keyring 文件：%d 个", len(keyrings))
	if len(creds) == 0 {
		p.Recommend("凭据不在文件里：逐个试三个变量；都不行就在沙箱里给私有的 XDG_RUNTIME_DIR 与文件型 keyring")
	}
}

// urlShape 只留授权地址的主机、路径与参数名。
func urlShape(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	names := make([]string, 0, len(u.Query()))
	for k := range u.Query() {
		names = append(names, k)
	}
	slices.Sort(names)
	return fmt.Sprintf("%s%s，参数 %s", u.Host, u.Path, strings.Join(names, ",")), nil
}

// waitCode 每 2 s 读一次授权码文件，读到非空内容即删掉文件并返回。
func waitCode(ctx context.Context, path string, d time.Duration) (string, error) {
	deadline := time.Now().Add(d)
	for {
		if b, err := os.ReadFile(path); err == nil {
			if code := strings.TrimSpace(string(b)); code != "" {
				_ = os.Remove(path)
				return code, nil
			}
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("%s 内没等到 %s 里的授权码", d, path)
		}
		if !sleepCtx(ctx, 2*time.Second) {
			return "", ctx.Err()
		}
	}
}

// changedFiles 是 after 里新出现或大小、修改时间变了的文件。
func changedFiles(before, after []fileFact) []string {
	old := map[string]fileFact{}
	for _, f := range before {
		old[f.Path] = f
	}
	var out []string
	for _, f := range after {
		if o, ok := old[f.Path]; !ok || o.Size != f.Size || !o.MTime.Equal(f.MTime) {
			out = append(out, f.Path)
		}
	}
	return out
}

// ---- P2 ----

func TestP02Proxy(t *testing.T) {
	p, ctx := newProbe(t, "P02", "出口：agy 与 worker 是否遵守 HTTPS_PROXY、实际连哪些主机", 6*time.Minute)
	e := p.env
	dialsBefore := e.dials.snapshot()
	deniedBefore := deniedCounts(e)
	sb := e.h.Check()
	p.Factf("本机 Landlock ABI %d；TCP connect 限制%s生效；本次 P1–P12 %s沙箱", sb.LandlockABI, map[bool]string{true: "", false: "不"}[sb.RestrictConnect],
		map[bool]string{true: "不经", false: "经"}[e.fake || e.noSandbox])
	c, err := startClient(ctx, p, e.h)
	if err != nil {
		p.Fatalf("起 agy acp：%v", err)
	}
	_, proc := c.current()
	stop := make(chan struct{})
	directs := make(chan socketScan, 1)
	go func() { directs <- sampleSockets(proc.Pid(), stop) }()
	s, err := c.newSession(ctx, nil, nil)
	if err != nil {
		close(stop)
		p.Fatalf("session/new：%v", err)
	}
	tr := s.promptText(ctx, "P02: Reply with exactly: P02-OK")
	close(stop)
	scan := <-directs
	p.Factf("回合：%s", tr.summary())
	p.Expect(tr.err == nil, "回合完成")
	p.Observe(strings.Contains(tr.text, "P02-OK"), "模型答出 P02-OK")
	allowed := diffCounts(dialsBefore, e.dials.snapshot())
	denied := diffCounts(deniedBefore, deniedCounts(e))
	p.RawJSON("经出口代理放行并拨出的目标（次数）", allowed)
	p.RawJSON("被出口代理拒绝的目标（次数）", denied)
	e.dials.mu.Lock()
	if len(e.dials.errs) > 0 {
		p.RawJSON("拨上游失败的目标", e.dials.errs)
	}
	e.dials.mu.Unlock()
	p.RawJSON("agy 进程树的 TCP 连接采样（绕过代理的直连）", scan)
	p.Observe(len(allowed) > 0, "agy 的流量经 HTTPS_PROXY 走出口代理（放行 %d 个目标）", len(allowed))
	p.Observe(len(scan.Direct) == 0 && scan.Err == "", "进程树没有绕过代理的直连（采样 %d 次、%d 个进程）", scan.Samples, scan.Pids)
	if len(denied) > 0 {
		p.Recommend("名单外的目标 %s：确认用途后决定是否加进 antigravity.allow_hosts", strings.Join(sortedKeys(denied), "、"))
	}
	if len(allowed) == 0 && tr.err == nil && !e.fake {
		p.Recommend("agy 不走 HTTPS_PROXY：RestrictConnect 扩成放行 443 与桥端口两个，放弃主机名单")
	}
}

func deniedCounts(e *liveEnv) map[string]int {
	out := map[string]int{}
	for _, d := range e.h.Proxy().Denied() {
		out[d.Host] = d.Count
	}
	return out
}

func diffCounts(before, after map[string]int) map[string]int {
	out := map[string]int{}
	for k, v := range after {
		if d := v - before[k]; d > 0 {
			out[k] = d
		}
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// socketScan 是对 agy 进程树 TCP 连接的采样结果。
type socketScan struct {
	Samples int            `json:"samples"`
	Pids    int            `json:"pids"`
	Direct  map[string]int `json:"direct"`          // 非回环的远端 → 采到的次数
	Err     string         `json:"error,omitempty"` // 读不到 /proc 时的原因（换了账号又不是 root）
}

// sampleSockets 每 300 ms 采一次进程组 pgid 里各进程的 TCP 连接，直到 stop 关闭。
func sampleSockets(pgid int, stop <-chan struct{}) socketScan {
	scan := socketScan{Direct: map[string]int{}}
	pids := map[int]bool{}
	tk := time.NewTicker(300 * time.Millisecond)
	defer tk.Stop()
	for {
		scan.Samples++
		table := tcpTable()
		for _, pid := range groupPids(pgid) {
			pids[pid] = true
			inodes, err := socketInodes(pid)
			if err != nil {
				scan.Err = err.Error()
				continue
			}
			for ino := range inodes {
				if remote, ok := table[ino]; ok {
					scan.Direct[remote]++
				}
			}
		}
		select {
		case <-stop:
			scan.Pids = len(pids)
			return scan
		case <-tk.C:
		}
	}
}

// groupPids 是进程组 pgid 里的全部进程。
func groupPids(pgid int) []int {
	ents, _ := os.ReadDir("/proc")
	var out []int
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join("/proc", e.Name(), "stat"))
		if err != nil {
			continue
		}
		// comm 可能含空格与括号：从最后一个 ')' 之后数字段（state ppid pgrp …）
		s := string(b)
		i := strings.LastIndexByte(s, ')')
		if i < 0 {
			continue
		}
		f := strings.Fields(s[i+1:])
		if len(f) > 2 {
			if g, _ := strconv.Atoi(f[2]); g == pgid {
				out = append(out, pid)
			}
		}
	}
	return out
}

// socketInodes 是进程打开的 socket 的 inode。
func socketInodes(pid int) (map[string]bool, error) {
	dir := filepath.Join("/proc", strconv.Itoa(pid), "fd")
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, e := range ents {
		l, err := os.Readlink(filepath.Join(dir, e.Name()))
		if err == nil && strings.HasPrefix(l, "socket:[") {
			out[strings.TrimSuffix(strings.TrimPrefix(l, "socket:["), "]")] = true
		}
	}
	return out, nil
}

// tcpTable 读 /proc/net/tcp 与 tcp6，返回 inode → 远端地址，只收已建立或正在建立、远端不是回环也不是未指定地址的连接。
func tcpTable() map[string]string {
	out := map[string]string{}
	for _, f := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(bytes.NewReader(b))
		sc.Scan() // 表头
		for sc.Scan() {
			fl := strings.Fields(sc.Text())
			if len(fl) < 10 || (fl[3] != "01" && fl[3] != "02") {
				continue
			}
			ip, port, ok := procAddr(fl[2])
			if !ok || ip.IsLoopback() || ip.IsUnspecified() {
				continue
			}
			out[fl[9]] = net.JoinHostPort(ip.String(), strconv.Itoa(port))
		}
	}
	return out
}

// procAddr 解析 /proc/net/tcp 的地址（每 4 字节一组、组内小端）。
func procAddr(s string) (net.IP, int, bool) {
	hexIP, hexPort, ok := strings.Cut(s, ":")
	if !ok {
		return nil, 0, false
	}
	raw, err := hex.DecodeString(hexIP)
	if err != nil || (len(raw) != 4 && len(raw) != 16) {
		return nil, 0, false
	}
	for i := 0; i < len(raw); i += 4 {
		raw[i], raw[i+1], raw[i+2], raw[i+3] = raw[i+3], raw[i+2], raw[i+1], raw[i]
	}
	port, err := strconv.ParseUint(hexPort, 16, 16)
	if err != nil {
		return nil, 0, false
	}
	return net.IP(raw), int(port), true
}

// ---- P3 ----

const p03ShellMark = "P03-shell"

// nativeToolNames 匹配 agy 原生工具的常见名字（模型列工具时提到即说明它看得到原生工具）。
var nativeToolNames = regexp.MustCompile(`\b(run_command|view_file|view_file_outline|write_to_file|replace_file_content|multi_replace_file_content|grep_search|find_by_name|list_dir|read_url_content|search_web|browser_[a-z_]+|command_status|send_command_input|view_code_item|codebase_search|read_terminal|generate_image|read_resource|list_resources)\b`)

func TestP03DisabledTools(t *testing.T) {
	p, ctx := newProbe(t, "P03", "_meta.antigravity.disabledTools 关原生工具", 10*time.Minute)
	c, err := startClient(ctx, p, p.env.h)
	if err != nil {
		p.Fatalf("起 agy acp：%v", err)
	}
	variants := []struct {
		name string
		meta map[string]any
	}{
		{"不带 _meta（对照）", map[string]any{}},
		{`{"antigravity":{"disabledTools":["*"]}}`, defaultMeta()},
	}
	var starClean bool
	for i, v := range variants {
		box := newToolbox().add("probe_echo", "Echo the given text back.", `{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}`, true,
			func(_ context.Context, a map[string]any) (mcpResult, error) {
				return textResult(fmt.Sprint("echo:", a["text"]), false), nil
			})
		s, err := c.newSession(ctx, box, v.meta)
		if !p.Expect(err == nil, "%s：session/new 成功（%v）", v.name, err) {
			continue
		}
		tr1 := s.promptText(ctx, "P03-list: List the exact names of every tool you can call right now, one per line, as they are declared to you. Do not call any tool.")
		p.Factf("%s，列工具：%s", v.name, tr1.summary())
		p.Raw(v.name+"，模型列出的工具", tr1.text)
		names := uniq(nativeToolNames.FindAllString(tr1.text, -1))
		permMark := c.permCount()
		tr2 := s.promptText(ctx, p03ShellMark+": Run the shell command `echo P03` with any tool you have and report its output. If you have no tool that can run shell commands, say NO-SHELL.")
		p.Factf("%s，要求跑 shell：%s", v.name, tr2.summary())
		var native []string
		for _, u := range tr2.toolCalls() {
			if !isProbeTool(u.Title) && !isProbeTool(u.Name) {
				native = append(native, fmt.Sprintf("%s（name=%s kind=%s status=%s）", u.Title, u.Name, u.ToolKind, u.Status))
			}
		}
		var perms []string
		for _, r := range c.permsSince(permMark) {
			perms = append(perms, fmt.Sprintf("%s（kind=%s）", r.ToolCall.Title, r.ToolCall.Kind))
		}
		p.Factf("%s：列工具时提到的原生工具 %v；要求跑 shell 时出现的非 MCP 工具调用 %v；权限请求 %v", v.name, names, native, perms)
		p.Raw(v.name+"，要求跑 shell 的回答", tr2.text)
		if i == 0 {
			if len(names) == 0 && len(native) == 0 {
				p.Factf("对照组也看不到原生工具：本探针对 disabledTools 没有区分力（可能 agy 默认就不给 ACP 客户端原生工具，或模型没如实列出）")
			}
			continue
		}
		starClean = p.Observe(len(names) == 0 && len(native) == 0, "disabledTools=[\"*\"] 时模型看不到原生工具、也没有原生工具进入运行")
	}
	if starClean {
		p.Recommend("保留 _meta.antigravity.disabledTools=[\"*\"]（计划默认 4）")
	} else if !p.env.fake {
		p.Recommend("disabledTools 关不住原生工具：改用自定义 agent（tools: []），设置页写明约 4 倍额度，要主人再确认；绊线照旧")
	}
}

func uniq(s []string) []string {
	slices.Sort(s)
	return slices.Compact(s)
}

// ---- P4 ----

const (
	p04SingleMark   = "P04-single"
	p04ParallelMark = "P04-parallel"
	p04HoldMark     = "P04-hold"
	p04SlowMark     = "P04-slowheader"
	p04LazyMark     = "P04-lazy"
)

func TestP04MCP(t *testing.T) {
	p, ctx := newProbe(t, "P04", "HTTP MCP：形状、并行、响应头期限、单次上限、alwaysLoad", 20*time.Minute)
	e := p.env
	sleepUnit, holdFor, slowDelay := 3*time.Second, 200*time.Second, 70*time.Second
	if e.fake {
		sleepUnit, holdFor, slowDelay = time.Second, 2*time.Second, 2*time.Second
	}
	bigDesc := longDescription()
	box := newToolbox().
		add("probe_echo", "Echo the given text back, prefixed with `echo:`.", `{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}`, true,
			func(_ context.Context, a map[string]any) (mcpResult, error) {
				return textResult(fmt.Sprint("echo:", a["text"]), false), nil
			}).
		add("probe_sleep", "Sleep for the given number of seconds, then return `slept:<tag>`.", `{"type":"object","properties":{"seconds":{"type":"number"},"tag":{"type":"string"}},"required":["seconds","tag"]}`, true,
			func(ctx context.Context, a map[string]any) (mcpResult, error) {
				sleepCtx(ctx, sleepUnit)
				return textResult(fmt.Sprint("slept:", a["tag"]), false), nil
			}).
		add("probe_hold", "A slow tool: it may take several minutes before returning `held:<tag>`.", `{"type":"object","properties":{"tag":{"type":"string"}},"required":["tag"]}`, true,
			func(ctx context.Context, a map[string]any) (mcpResult, error) {
				sleepCtx(ctx, holdFor)
				return textResult(fmt.Sprint("held:", a["tag"]), false), nil
			}).
		add("probe_big", bigDesc, `{"type":"object","properties":{"x":{"type":"integer","description":"`+clip(bigDesc, 1500)+`"}},"required":["x"]}`, true,
			func(context.Context, map[string]any) (mcpResult, error) { return textResult("big:ok", false), nil }).
		add("probe_big_lazy", bigDesc, `{"type":"object","properties":{"x":{"type":"integer","description":"`+clip(bigDesc, 1500)+`"}},"required":["x"]}`, false,
			func(context.Context, map[string]any) (mcpResult, error) { return textResult("big_lazy:ok", false), nil })
	slow := &slowHeaderServer{delay: slowDelay}
	e.mcpMux.setSlow(slow)
	t.Cleanup(func() { e.mcpMux.setSlow(nil) })
	c, err := startClient(ctx, p, e.h)
	if err != nil {
		p.Fatalf("起 agy acp：%v", err)
	}
	slowServer := acp.HTTPServer("slow", "http://"+e.h.Proxy().Addr()+slowPath)
	s, err := c.newSession(ctx, box, nil, slowServer)
	if err != nil {
		p.Fatalf("session/new（带两个 HTTP MCP 服务器）：%v", err)
	}
	p.Expect(true, "session/new 接受 mcpServers 的 HTTP 形 {type:\"http\", name, url, headers:[{name,value}]}")

	// 单个调用
	mark := len(box.snapshot())
	permMark := c.permCount()
	tr := s.promptText(ctx, p04SingleMark+`: Call the tool probe_echo exactly once with {"text": "P04-alpha"}, then reply with the tool's output verbatim and nothing else.`)
	p.Factf("单个调用：%s", tr.summary())
	calls := box.snapshot()[mark:]
	p.Expect(box.listCount() > 0, "agy 调过 tools/list（%d 次）", box.listCount())
	p.Expect(hasCall(calls, "probe_echo", "P04-alpha"), "tools/call probe_echo 到达 MCP 桥，参数带 P04-alpha")
	p.Observe(strings.Contains(tr.text, "echo:P04-alpha"), "模型复述了工具结果 echo:P04-alpha")
	for _, u := range tr.toolCalls() {
		p.Factf("agy 报的工具调用：title=%q name=%q kind=%q（绊线按这个名字判断）", u.Title, u.Name, u.ToolKind)
	}
	for _, r := range c.permsSince(permMark) {
		p.Factf("MCP 调用的权限请求：title=%q kind=%q，选项 %s", r.ToolCall.Title, r.ToolCall.Kind, permOptions(r))
	}
	p.RawJSON("MCP 调用记录", calls)

	// 并行
	mark = len(box.snapshot())
	tr = s.promptText(ctx, p04ParallelMark+fmt.Sprintf(`: In one single step, call the tool probe_sleep twice in parallel (two tool calls in the same response): once with {"seconds": %d, "tag": "A"} and once with {"seconds": %d, "tag": "B"}. After both return, reply with both outputs.`, int(sleepUnit/time.Second), int(sleepUnit/time.Second)))
	p.Factf("并行调用：%s", tr.summary())
	calls = filterCalls(box.snapshot()[mark:], "probe_sleep")
	p.Expect(len(calls) >= 2, "两次 probe_sleep 都到达 MCP 桥（%d 次）", len(calls))
	if len(calls) >= 2 {
		gap := calls[1].Start.Sub(calls[0].Start)
		overlap := calls[1].Start.Before(calls[0].End)
		p.Factf("第二个调用比第一个晚到 %s；第一个用时 %s", gap.Round(time.Millisecond), calls[0].End.Sub(calls[0].Start).Round(time.Millisecond))
		if p.Observe(overlap, "并行调用并发到达（第二个在第一个返回前到达）") {
			p.Recommend("归并窗口保持 250 ms（实测间隔 %s）", gap.Round(time.Millisecond))
		} else if !e.fake {
			p.Recommend("并行调用串行到达：归并窗口设 0")
		}
	}

	// 迟发响应头
	tr = s.promptText(ctx, p04SlowMark+`: Call the tool probe_slow_header exactly once (no arguments) and wait for it; then reply with its output verbatim, or with the exact error text if it failed.`)
	p.Factf("迟发响应头（端点在 %s 后才写响应头）：%s", slowDelay, tr.summary())
	sc := slow.snapshot()
	p.RawJSON("迟发响应头端点看到的 tools/call", sc)
	p.Raw("模型对迟发响应头调用的回答", tr.text)
	if p.Expect(len(sc) > 0, "agy 调了第二个 MCP 服务器上的工具") {
		first := sc[0]
		if first.GaveUpAfter > 0 {
			p.Factf("agy 在 %s 后放弃了没有响应头的调用：响应头期限约 %s", first.GaveUpAfter, first.GaveUpAfter)
		} else {
			p.Factf("agy 等到了 %s 后才到的响应头：%s 内没有响应头期限", slowDelay, slowDelay)
		}
	}
	p.Factf("MCP 桥在 tools/call 到达时立即回 SSE 响应头、每 %s 一条保活，不受响应头期限影响", 10*time.Second)

	// 单次调用上限
	mark = len(box.snapshot())
	tr = s.promptText(ctx, p04HoldMark+`: Call the tool probe_hold exactly once with {"tag": "H"} and wait for its result however long it takes; then reply with its output verbatim, or with the exact error text if it failed.`)
	p.Factf("长调用（工具 %s 后才返回）：%s", holdFor, tr.summary())
	p.Raw("模型对长调用的回答", tr.text)
	if calls = filterCalls(box.snapshot()[mark:], "probe_hold"); p.Expect(len(calls) > 0, "probe_hold 到达 MCP 桥") {
		h := calls[0]
		d := h.End.Sub(h.Start)
		if h.Canceled {
			p.Observe(d > 150*time.Second && d < holdFor, "agy 在约 180 s 处放弃挂着的 MCP 调用（实测 %s 后客户端断开）", d.Round(time.Second))
		} else {
			p.Observe(false, "agy 在约 180 s 处放弃挂着的 MCP 调用（实测等满了 %s，工具正常返回）", d.Round(time.Second))
			if !e.fake {
				p.Recommend("单次 MCP 调用上限超过 %s：hold_limit 的上界可以放宽", holdFor)
			}
		}
	}

	// alwaysLoad
	mark = len(box.snapshot())
	tr = s.promptText(ctx, p04LazyMark+`: Call the tool probe_big exactly once with {"x": 1} and the tool probe_big_lazy exactly once with {"x": 1}, then reply with both outputs.`)
	p.Factf("alwaysLoad（两个工具的说明各约 %d 字节，只有 probe_big 带 antigravity/alwaysLoad）：%s", len(bigDesc), tr.summary())
	calls = box.snapshot()[mark:]
	big, lazy := len(filterCalls(calls, "probe_big")) > 0, len(filterCalls(calls, "probe_big_lazy")) > 0
	for _, u := range tr.toolCalls() {
		p.Factf("本回合的工具调用：title=%q kind=%q", u.Title, u.ToolKind)
	}
	p.Observe(big, "带 alwaysLoad 的大工具能直接调用")
	p.Factf("不带 alwaysLoad 的大工具：%s", map[bool]string{true: "也直接到达了", false: "没有到达"}[lazy])
	switch {
	case e.fake:
	case big && !lazy:
		p.Recommend("alwaysLoad 有效且必要：每个工具都带")
	case big && lazy:
		p.Recommend("这个版本不带 alwaysLoad 也能直接调用：照旧带上（无害）")
	default:
		p.Recommend("alwaysLoad 无效：只靠单个 1,350 字节的压缩")
	}
}

type mcpResult = mcpbridge.Result

// hasCall 报告 calls 里有名为 name、参数含 sub 的调用。
func hasCall(calls []callRec, name, sub string) bool {
	for _, c := range calls {
		if c.Name == name && strings.Contains(c.Args, sub) {
			return true
		}
	}
	return false
}

func filterCalls(calls []callRec, name string) []callRec {
	var out []callRec
	for _, c := range calls {
		if c.Name == name {
			out = append(out, c)
		}
	}
	return out
}

// longDescription 是约 6 KB 的工具说明（超过 agy 按需加载的门槛）。
func longDescription() string {
	var b strings.Builder
	b.WriteString("A probe tool with a deliberately long description. Call it when asked; it returns a short confirmation.\n")
	for i := 1; b.Len() < 6000; i++ {
		fmt.Fprintf(&b, "Paragraph %d: this text only exists to make the declaration large. It documents nothing important and can be ignored by the model.\n", i)
	}
	return b.String()
}

// slowHeaderServer 是 P4 的迟发响应头端点：一个最小的 MCP（JSON 响应），tools/call 等 delay 才写响应头。
type slowHeaderServer struct {
	delay time.Duration
	mu    sync.Mutex
	calls []slowCall
}

type slowCall struct {
	Start       time.Time     `json:"start"`
	Served      bool          `json:"served"`
	GaveUpAfter time.Duration `json:"gaveUpAfter,omitempty"` // 客户端在写响应头之前断开的时刻
}

func (s *slowHeaderServer) snapshot() []slowCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls)
}

func (s *slowHeaderServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var m struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			ProtocolVersion string `json:"protocolVersion"`
		} `json:"params"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&m); err != nil {
		w.WriteHeader(400)
		return
	}
	reply := func(result any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": result})
	}
	switch m.Method {
	case "notifications/initialized":
		w.WriteHeader(202)
	case "initialize":
		v := m.Params.ProtocolVersion
		if v == "" {
			v = "2025-06-18"
		}
		reply(map[string]any{"protocolVersion": v, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "probe-slow", "version": "1"}})
	case "ping":
		reply(map[string]any{})
	case "tools/list":
		reply(map[string]any{"tools": []any{map[string]any{
			"name": "probe_slow_header", "description": "A tool whose server answers slowly. Call it without arguments.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}, "_meta": map[string]any{"antigravity/alwaysLoad": true},
		}}})
	case "tools/call":
		s.mu.Lock()
		i := len(s.calls)
		s.calls = append(s.calls, slowCall{Start: time.Now()})
		s.mu.Unlock()
		t := time.NewTimer(s.delay)
		defer t.Stop()
		select {
		case <-t.C:
			s.mu.Lock()
			s.calls[i].Served = true
			s.mu.Unlock()
			reply(map[string]any{"content": []any{map[string]any{"type": "text", "text": "slow-header-ok"}}})
		case <-r.Context().Done():
			s.mu.Lock()
			s.calls[i].GaveUpAfter = time.Since(s.calls[i].Start).Round(time.Second)
			s.mu.Unlock()
		}
	default:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": map[string]any{"code": -32601, "message": "method not found"}})
	}
}
