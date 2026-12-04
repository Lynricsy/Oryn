package orbdrt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/omprpc"
)

// swap.probe（M37）：热换 / 回滚的目标 orb 在线程改绑之前验证每个线程的会话能在本机续上。真正的 agent.start 要等改绑之后
// 才能发（之前本 orb 不是线程的所属 orb，控制面拒绝它的帧），所以这里在会话目录的副本上拉起一个不登记、不转发帧的 omp，
// 只确认它能打开会话、打开的是控制面游标所在的那个主会话文件。副本保证探测不往真实会话写任何东西。

const (
	// swapProbeDefaultTimeout 是参数不带 timeoutSeconds 时整次探测的时限（同控制面 swap.probe_timeout 的缺省）。
	swapProbeDefaultTimeout = 5 * time.Minute
	// swapProbeIDPrefix 标记探测进程上 orbd 发出的命令 id。
	swapProbeIDPrefix = "swap-probe-"
)

// swapProbeItem 是校验过的一个待探测线程。
type swapProbeItem struct {
	id, dir, cwd string
	cursors      []apigen.LinkCtlEntryCursor
}

// swapProbe 依次探测参数里的线程（见 LinkCtlSwapProbeParams）。参数整体先校验，不合法时整次请求回 invalid_params；
// 单个线程不通过只体现在它自己的结果里。同一时刻只跑一个，另一个在途时回 busy。
func (r *Runtime) swapProbe(ctx context.Context, p apigen.LinkCtlSwapProbeParams) (apigen.LinkCtlSwapProbeResult, error) {
	items := make([]swapProbeItem, 0, len(p.Threads))
	for i, th := range p.Threads {
		if !validThreadID(th.ThreadID) {
			return apigen.LinkCtlSwapProbeResult{}, ctlErr(link.CodeInvalidParams, "threads[%d]: invalid threadId %q", i, th.ThreadID)
		}
		dir, err := r.safePath(th.SessionDir)
		if err != nil {
			return apigen.LinkCtlSwapProbeResult{}, ctlErr(link.CodeInvalidParams, "threads[%d].sessionDir: %v", i, err)
		}
		for j, c := range th.Cursors {
			if !filepath.IsLocal(filepath.FromSlash(c.File)) || c.Offset < 0 {
				return apigen.LinkCtlSwapProbeResult{}, ctlErr(link.CodeInvalidParams, "threads[%d].cursors[%d]: invalid cursor %q@%d", i, j, c.File, c.Offset)
			}
		}
		cwd := r.currentWorkdir()
		if th.Cwd != nil && *th.Cwd != "" {
			cwd = r.resolvePath(*th.Cwd)
		}
		items = append(items, swapProbeItem{id: th.ThreadID, dir: dir, cwd: cwd, cursors: th.Cursors})
	}
	if !r.swapProbeMu.TryLock() {
		return apigen.LinkCtlSwapProbeResult{}, ctlErr(link.CodeBusy, "another swap.probe is in progress")
	}
	defer r.swapProbeMu.Unlock()
	timeout := swapProbeDefaultTimeout
	if p.TimeoutSeconds != nil && *p.TimeoutSeconds > 0 {
		timeout = time.Duration(*p.TimeoutSeconds) * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	res := apigen.LinkCtlSwapProbeResult{Threads: make([]apigen.LinkCtlSwapProbeThreadResult, 0, len(items))}
	for _, it := range items {
		res.Threads = append(res.Threads, r.probeThread(ctx, it))
	}
	return res, nil
}

// probeThread 探测一个线程：游标落在盘上文件的整行边界 → 复制会话目录 → 在副本上打开会话并核对主会话文件；
// 无论结果如何，返回前探测进程已退出、副本已删除。
func (r *Runtime) probeThread(ctx context.Context, it swapProbeItem) apigen.LinkCtlSwapProbeThreadResult {
	out := apigen.LinkCtlSwapProbeThreadResult{ThreadID: it.id}
	fail := func(reason apigen.LinkCtlSwapProbeReason, detail string) apigen.LinkCtlSwapProbeThreadResult {
		// 到时之后的任何失败都归为 timeout：此时复制或 omp 的报错只是被取消的结果。
		if ctx.Err() != nil {
			reason = apigen.SwapProbeTimeout
		}
		out.Ok, out.Reason, out.Detail = false, &reason, &detail
		return out
	}
	if err := ctx.Err(); err != nil {
		return fail(apigen.SwapProbeTimeout, "the probe deadline passed before this thread")
	}
	if reason, detail := checkSwapCursors(it.dir, it.cursors); reason != "" {
		return fail(reason, detail)
	}
	cp := r.swapProbeDir(it.id)
	defer func() {
		if err := os.RemoveAll(cp); err != nil {
			r.log.Warn("remove swap probe copy failed", "thread", it.id, "err", err)
		}
	}()
	if err := r.copySessionForProbe(ctx, it.dir, cp); err != nil {
		return fail(apigen.SwapProbeCopyFailed, err.Error())
	}
	file, err := r.probeOpen(ctx, it.id, it.cwd, cp)
	if err != nil {
		return fail(apigen.SwapProbeOpenFailed, err.Error())
	}
	base := filepath.Base(file)
	out.SessionFile = &base
	if want := latestMainCursor(it.cursors); want != "" && base != want {
		return fail(apigen.SwapProbeSessionMismatch, fmt.Sprintf("omp opened %s, the transcript continues %s", base, want))
	}
	out.Ok = true
	return out
}

// swapProbeDir 是线程会话目录副本的位置：$HOME/.oryn/tmp/swap-probe/<线程>（orbd 启动时整个 tmp 被清空）。
func (r *Runtime) swapProbeDir(threadID string) string {
	return filepath.Join(r.tmpDir(), "swap-probe", threadID)
}

// checkSwapCursors 核对控制面游标与盘上会话文件：文件存在、不短于游标，且游标落在整行边界（offset > 0 时第 offset-1 字节是
// `\n`）。不通过时返回原因与说明，通过时原因为空。
func checkSwapCursors(dir string, cursors []apigen.LinkCtlEntryCursor) (apigen.LinkCtlSwapProbeReason, string) {
	for _, c := range cursors {
		path := filepath.Join(dir, filepath.FromSlash(c.File))
		fi, err := os.Stat(path)
		if err != nil {
			return apigen.SwapProbeCursorFileMissing, fmt.Sprintf("%s: %v", c.File, err)
		}
		if !fi.Mode().IsRegular() {
			return apigen.SwapProbeCursorFileMissing, fmt.Sprintf("%s is not a regular file", c.File)
		}
		if fi.Size() < c.Offset {
			return apigen.SwapProbeCursorBeyondEOF, fmt.Sprintf("%s has %d bytes, the cursor is at %d", c.File, fi.Size(), c.Offset)
		}
		if c.Offset == 0 {
			continue
		}
		b, err := readByteAt(path, c.Offset-1)
		if err != nil {
			return apigen.SwapProbeCursorFileMissing, fmt.Sprintf("%s: %v", c.File, err)
		}
		if b != '\n' {
			return apigen.SwapProbeCursorMidLine, fmt.Sprintf("%s: the cursor %d is not at a line boundary", c.File, c.Offset)
		}
	}
	return "", ""
}

func readByteAt(path string, off int64) (byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	var b [1]byte
	if _, err := f.ReadAt(b[:], off); err != nil {
		return 0, err
	}
	return b[0], nil
}

// latestMainCursor 返回游标里最新的主会话文件名：顶层 `*.jsonl` 中按名称最大者（文件名以创建时间开头，同 tailer 的排序）；
// 没有主会话游标（线程还没有入库的转录）时为空。
func latestMainCursor(cursors []apigen.LinkCtlEntryCursor) string {
	latest := ""
	for _, c := range cursors {
		if !strings.Contains(c.File, "/") && strings.HasSuffix(c.File, ".jsonl") && c.File > latest {
			latest = c.File
		}
	}
	return latest
}

// copySessionForProbe 把会话目录复制为 dst，用 fs.copyTree 的同一实现（按目标单飞、暂存后原子发布、随 ctx 取消）。
// 会话目录本身是符号链接时复制它指向的目录（副本里不能留下指回真实会话的链接）；会话目录不存在（线程还没起过 agent）时
// 副本是空目录，omp 照常在其中新建会话。
func (r *Runtime) copySessionForProbe(ctx context.Context, src, dst string) error {
	real, err := filepath.EvalSymlinks(src)
	if errors.Is(err, fs.ErrNotExist) {
		if err := os.RemoveAll(dst); err != nil {
			return err
		}
		return os.MkdirAll(dst, 0o755)
	}
	if err != nil {
		return err
	}
	if fi, err := os.Stat(real); err != nil {
		return err
	} else if !fi.IsDir() {
		return fmt.Errorf("%s is not a directory", src)
	}
	return r.copies.do(r.ctx, ctx, real, dst)
}

// probeOpen 在会话副本 dir 上拉起 omp（环境与参数同 agent.start 的 orb 形态，见 agentEnv / orbAgentArgs；不带 agent.start
// 才有的记忆、角色工具与提示词、浏览器转发前门），依次发 negotiate_protocol、open_session{sessionDir: dir} 与 get_state，
// 返回 get_state 报告的 sessionFile。进程不进线程表、帧不进任何 outbox；返回前杀掉整个进程组并等它退出。
// 期间弹出的对话框一律以取消作答（探测没有人能回答，也不该替主人做决定）。
func (r *Runtime) probeOpen(ctx context.Context, threadID, cwd, dir string) (string, error) {
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		return "", err
	}
	env := r.agentEnv(cwd, threadID)
	args := r.orbAgentArgs(env, cwd, dir, "")

	inR, inW, err := os.Pipe()
	if err != nil {
		return "", err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		return "", err
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		outR.Close()
		outW.Close()
		return "", err
	}
	cmd := r.bins.command(ctx, r.cfg.AgentBin, args...)
	cmd.Dir = cwd
	cmd.Env = envList(env)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, outW, errW
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	err = cmd.Start()
	inR.Close()
	outW.Close()
	errW.Close()
	if err != nil {
		inW.Close()
		outR.Close()
		errR.Close()
		return "", err
	}
	stderr := &lineRing{max: stderrTailLines}
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		stderr.consume(errR)
	}()
	frames := make(chan omprpc.Envelope, 16)
	stop := make(chan struct{})
	stdoutDone := make(chan struct{})
	go func() {
		defer close(stdoutDone)
		defer close(frames)
		dec := omprpc.NewDecoder(outR)
		for {
			frame, err := dec.Next()
			if err != nil {
				if omprpc.IsRecoverable(err) {
					continue
				}
				return
			}
			env, err := omprpc.ParseEnvelope(frame)
			if err != nil {
				continue
			}
			switch env.Type {
			case omprpc.TypeReady, omprpc.TypeResponse, "extension_ui_request":
				select {
				case frames <- env:
				case <-stop:
					return
				}
			}
		}
	}()
	defer func() {
		close(stop)
		_ = inW.Close()
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
		// 组里的后代已一并被杀，管道写端随之关闭；读端在读完后关掉。
		waitOrClose(stdoutDone, outR)
		waitOrClose(stderrDone, errR)
	}()

	p := &probeProc{w: omprpc.NewWriter(inW, 0), frames: frames, stderr: stderr}
	if err := p.waitReady(ctx); err != nil {
		return "", err
	}
	if _, err := p.request(ctx, map[string]any{"type": "negotiate_protocol", "protocolVersion": 2}); err != nil {
		return "", err
	}
	open, err := p.request(ctx, map[string]any{"type": "open_session", "sessionDir": dir})
	if err != nil {
		return "", err
	}
	var od struct {
		Data struct {
			Cancelled bool `json:"cancelled"`
		} `json:"data"`
	}
	if json.Unmarshal(open.Raw, &od) == nil && od.Data.Cancelled {
		return "", errors.New("open_session was cancelled")
	}
	st, err := p.request(ctx, map[string]any{"type": "get_state"})
	if err != nil {
		return "", err
	}
	var sd struct {
		Data struct {
			SessionFile string `json:"sessionFile"`
		} `json:"data"`
	}
	if err := json.Unmarshal(st.Raw, &sd); err != nil {
		return "", fmt.Errorf("get_state: %w", err)
	}
	if sd.Data.SessionFile == "" {
		return "", errors.New("get_state reported no session file")
	}
	return sd.Data.SessionFile, nil
}

// probeProc 是探测用 omp 的命令通道：只有调用方一个写者（对话框的取消应答也由它写）。
type probeProc struct {
	w      *omprpc.Writer
	frames <-chan omprpc.Envelope
	stderr *lineRing
	seq    int
}

func (p *probeProc) exitedErr(what string) error {
	return fmt.Errorf("omp exited %s: %s", what, lastLine(p.stderr.String()))
}

func (p *probeProc) waitReady(ctx context.Context) error {
	for {
		select {
		case env, ok := <-p.frames:
			if !ok {
				return p.exitedErr("before ready")
			}
			if env.Type == omprpc.TypeReady {
				return nil
			}
			p.answerDialog(env)
		case <-ctx.Done():
			return fmt.Errorf("waiting for ready: %w", ctx.Err())
		}
	}
}

// request 发一条命令并等它的应答；应答失败时返回 omp 的错误文本。
func (p *probeProc) request(ctx context.Context, frame map[string]any) (omprpc.Envelope, error) {
	p.seq++
	id := swapProbeIDPrefix + strconv.Itoa(p.seq)
	frame["id"] = id
	typ := frame["type"]
	if err := p.w.WriteFrame(frame); err != nil {
		return omprpc.Envelope{}, fmt.Errorf("%v: write: %w", typ, err)
	}
	for {
		select {
		case env, ok := <-p.frames:
			if !ok {
				return omprpc.Envelope{}, p.exitedErr(fmt.Sprintf("during %v", typ))
			}
			if env.IsResponse() && env.ID == id {
				if !env.OK() {
					return env, fmt.Errorf("%v failed: %s", typ, env.ErrorText())
				}
				return env, nil
			}
			p.answerDialog(env)
		case <-ctx.Done():
			return omprpc.Envelope{}, fmt.Errorf("%v: %w", typ, ctx.Err())
		}
	}
}

// answerDialog 以取消回答等待应答的对话框（同工具执行器的 computerDialogs）；通知类的 UI 请求不需要应答。
func (p *probeProc) answerDialog(env omprpc.Envelope) {
	if env.Type != "extension_ui_request" || env.ID == "" {
		return
	}
	var req struct {
		Method string `json:"method"`
	}
	if json.Unmarshal(env.Raw, &req) == nil && computerDialogs[req.Method] {
		_ = p.w.WriteFrame(map[string]any{"type": "extension_ui_response", "id": env.ID, "cancelled": true})
	}
}
