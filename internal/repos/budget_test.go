package repos

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/lfs"
)

// fakeGit 写一个假 git 脚本（忽略参数，执行 body），返回路径。受控环境不带自定义变量，路径直接写进脚本。
func fakeGit(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "git")
	require.NoError(t, os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755))
	return p
}

func countEntries(t *testing.T, dir string) int {
	t.Helper()
	ents, err := os.ReadDir(dir)
	require.NoError(t, err)
	return len(ents)
}

// pidGone 读假 git 记下的 pid，报告该进程是否已不存在（已退出且被 Wait 回收）。
func pidGone(t *testing.T, pidFile string) bool {
	t.Helper()
	b, err := os.ReadFile(pidFile)
	require.NoError(t, err)
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	require.NoError(t, err)
	return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

func TestBrowseGateBoundsGit(t *testing.T) {
	dir := t.TempDir()
	marks, rel := filepath.Join(dir, "marks"), filepath.Join(dir, "release")
	require.NoError(t, os.Mkdir(marks, 0o700))
	// 每个进程启动时留一个标记，直到 release 出现才退出
	bin := fakeGit(t, fmt.Sprintf("mkdir %q/$$\nwhile [ ! -e %q ]; do sleep 0.01; done\n", marks, rel))
	s := &Service{gitBin: bin, cfg: Config{Dir: dir}, browse: newBrowseGate(2)}
	s.browse.wait = 50 * time.Millisecond
	run := gitRun{dir: dir, read: true, limit: 64}
	ctx := browsing(context.Background())

	errs := make(chan error, 3)
	for range 2 {
		go func() {
			_, err := s.git(ctx, run, "log")
			errs <- err
		}()
	}
	waitFor(t, func() bool { return countEntries(t, marks) == 2 })

	// 名额满：排队到期回 repo_busy，不启动进程
	_, err := s.git(ctx, run, "log")
	require.ErrorIs(t, err, errRepoBusy)
	var re *Error
	require.ErrorAs(t, err, &re)
	assert.Equal(t, http.StatusServiceUnavailable, re.Status)
	// 请求已取消时不等排队期限
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	_, err = s.git(cctx, run, "log")
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, 2, countEntries(t, marks), "超出名额的请求不应启动 git")

	// 不带浏览标记的调用（后台拉取、推送记账）不受浏览名额限制
	go func() {
		_, err := s.git(context.Background(), run, "log")
		errs <- err
	}()
	waitFor(t, func() bool { return countEntries(t, marks) == 3 })

	require.NoError(t, os.WriteFile(rel, nil, 0o600))
	for range 3 {
		require.NoError(t, <-errs)
	}
	assert.Empty(t, s.browse.slots, "进程退出后名额应全部归还")
}

func TestBrowseSlotHeldUntilWait(t *testing.T) {
	dir := t.TempDir()
	s := &Service{gitBin: fakeGit(t, "echo hi\n"), cfg: Config{Dir: dir}, browse: newBrowseGate(1)}
	s.browse.wait = time.Millisecond
	ctx := browsing(context.Background())
	rc, err := s.openGit(ctx, gitRun{dir: dir, read: true}, "cat-file")
	require.NoError(t, err)
	// 进程可能早已退出，但还没被 Wait 回收：名额仍占着，新的浏览请求拿不到
	assert.Len(t, s.browse.slots, 1)
	_, err = s.git(ctx, gitRun{dir: dir, read: true, limit: 64}, "log")
	require.ErrorIs(t, err, errRepoBusy)
	b, err := io.ReadAll(rc)
	require.NoError(t, err)
	assert.Equal(t, "hi\n", string(b))
	require.NoError(t, rc.Close())
	assert.Empty(t, s.browse.slots)
}

func TestBrowseEntryPointsGated(t *testing.T) {
	e, pid, _ := readEnv(t, nil, nil)
	e.svc.browse = newBrowseGate(1)
	e.svc.browse.wait = 10 * time.Millisecond
	e.svc.browse.slots <- struct{}{} // 名额被别的请求占满
	ctx := context.Background()

	_, err := e.svc.Refs(ctx, pid, apigen.RepoRefBranch, "", nil)
	require.ErrorIs(t, err, errRepoBusy)
	_, err = e.svc.Tree(ctx, pid, "", "", false)
	require.ErrorIs(t, err, errRepoBusy)
	_, err = e.svc.Blob(ctx, pid, "", "README.md", "", false)
	require.ErrorIs(t, err, errRepoBusy)
	// 状态接口不计入浏览名额
	st, err := e.svc.Status(ctx, pid)
	require.NoError(t, err)
	assert.Equal(t, StateReady, st.State)

	<-e.svc.browse.slots
	_, err = e.svc.Refs(ctx, pid, apigen.RepoRefBranch, "", nil)
	require.NoError(t, err)
}

func TestSmartHTTPIdleAndTotalDeadline(t *testing.T) {
	for name, xt := range map[string]xferTimes{
		"idle":  {idle: 200 * time.Millisecond, total: time.Hour},
		"total": {idle: time.Hour, total: 200 * time.Millisecond},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSmartServer(t, nil)
			pidFile := filepath.Join(t.TempDir(), "pid")
			// 不读输入、不写输出、永不退出的 git
			s.env.svc.gitBin = fakeGit(t, fmt.Sprintf("echo $$ > %q\nexec sleep 600\n", pidFile))
			s.env.svc.xfer = xt
			resp, body := smartDo(t, http.MethodGet, s.owner()+"/info/refs?service=git-upload-pack", nil, nil)
			assert.Equal(t, http.StatusGatewayTimeout, resp.StatusCode)
			assert.Contains(t, body, "传输超时")
			assertSmartReleased(t, s, pidFile)
		})
	}
}

// assertSmartReleased 等处理函数结束，断言 git 进程已退出、名额已归还。
func assertSmartReleased(t *testing.T, s *smartServer, pidFile string) {
	t.Helper()
	select {
	case <-s.done:
	case <-time.After(30 * time.Second):
		t.Fatal("处理函数没有结束")
	}
	assert.True(t, pidGone(t, pidFile), "git 进程应已终止")
	s.env.svc.smart.mu.Lock()
	defer s.env.svc.smart.mu.Unlock()
	assert.Zero(t, s.env.svc.smart.total, "名额应已归还")
	assert.Empty(t, s.env.svc.smart.byOrb)
}

func TestSmartHTTPWriteStall(t *testing.T) {
	s := newSmartServer(t, nil)
	pidFile := filepath.Join(t.TempDir(), "pid")
	// 源源不断输出的 git；客户端一个字节也不读，连接缓冲写满后写响应停滞
	s.env.svc.gitBin = fakeGit(t, fmt.Sprintf("echo $$ > %q\nexec cat /dev/zero\n", pidFile))
	s.env.svc.xfer = xferTimes{stall: 200 * time.Millisecond, idle: time.Hour, total: time.Hour}

	conn, err := net.Dial("tcp", s.Listener.Addr().String())
	require.NoError(t, err)
	defer conn.Close()
	_, err = fmt.Fprint(conn, "GET /orb/r.git/info/refs?service=git-upload-pack HTTP/1.1\r\nHost: x\r\n\r\n")
	require.NoError(t, err)
	<-s.started
	assertSmartReleased(t, s, pidFile)
}

func TestSmartHTTPReceivePackFinishGrace(t *testing.T) {
	s := newSmartServer(t, nil)
	pidFile := filepath.Join(t.TempDir(), "pid")
	// 不读请求体、永不退出的 receive-pack：以前客户端断开后它会一直占着名额与推送锁
	s.env.svc.gitBin = fakeGit(t, fmt.Sprintf("echo $$ > %q\nexec sleep 600\n", pidFile))
	s.env.svc.xfer = xferTimes{finish: 200 * time.Millisecond, idle: time.Hour, total: time.Hour}

	conn, err := net.Dial("tcp", s.Listener.Addr().String())
	require.NoError(t, err)
	_, err = fmt.Fprintf(conn, "POST /orb/r.git/git-receive-pack HTTP/1.1\r\nHost: x\r\n"+
		"Content-Type: application/x-git-receive-pack-request\r\nContent-Length: %d\r\n\r\n0000", 1<<20)
	require.NoError(t, err)
	<-s.started
	waitFor(t, func() bool { _, err := os.Stat(pidFile); return err == nil })
	require.NoError(t, conn.Close())
	assertSmartReleased(t, s, pidFile)
}

func TestDirSizeBudget(t *testing.T) {
	dir := t.TempDir()
	const files, size = 300, 10 // 每个子目录多于一批（sizeBatch）
	for d := range 3 {
		sub := filepath.Join(dir, "d"+strconv.Itoa(d), "nested")
		require.NoError(t, os.MkdirAll(sub, 0o700))
		for i := range files {
			require.NoError(t, os.WriteFile(filepath.Join(sub, strconv.Itoa(i)), make([]byte, size), 0o600))
		}
	}
	ctx := context.Background()

	n, err := dirSize(ctx, dir, -1)
	require.NoError(t, err)
	assert.EqualValues(t, 3*files*size, n)

	// 一超过上限就停：累计值刚好越过上限，没有扫完整棵树
	n, err = dirSize(ctx, dir, 1000)
	require.NoError(t, err)
	assert.Greater(t, n, int64(1000))
	assert.LessOrEqual(t, n, int64(1000+size))

	cctx, cancel := context.WithCancel(ctx)
	cancel()
	n, err = dirSize(cctx, dir, -1)
	require.ErrorIs(t, err, context.Canceled)
	assert.Zero(t, n)

	n, err = dirSize(ctx, filepath.Join(dir, "missing"), -1)
	require.NoError(t, err)
	assert.Zero(t, n)
}

func TestLFSFlightAdmission(t *testing.T) {
	e, prj := lfsEnv(t, nil)
	e.svc.lfsc.max = 2
	e.fake.Lock()
	e.fake.LFSStall = true
	e.fake.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p1 := putObj(e, "first")
	for _, p := range []lfs.Pointer{p1, putObj(e, "second")} {
		go func() { _, _ = e.svc.lfsObject(ctx, prj, p) }()
	}
	waitFor(t, func() bool { return e.fake.LFSActive() == 2 })

	// 新对象：任务已满，立即回繁忙（503、lfs_unreachable），不排队、不访问上游
	batches := e.lfsBatches()
	_, err := e.svc.lfsObject(context.Background(), prj, putObj(e, "third"))
	require.ErrorIs(t, err, errLFSBusy)
	assert.Equal(t, "lfs_unreachable", errCode(err))
	assert.Equal(t, batches, e.lfsBatches())

	// 同一对象仍然单飞加入，不受上限影响
	jctx, jcancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer jcancel()
	_, err = e.svc.lfsObject(jctx, prj, p1)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestLFSFlightWithdrawnWithoutWaiters(t *testing.T) {
	e, prj := lfsEnv(t, nil)
	e.fake.Lock()
	e.fake.LFSStall = true
	e.fake.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// 占满该项目的 lfsPerProject 个下载名额
	for i := range lfsPerProject {
		p := putObj(e, "busy "+strconv.Itoa(i))
		go func() { _, _ = e.svc.lfsObject(ctx, prj, p) }()
	}
	waitFor(t, func() bool { return e.fake.LFSActive() == lfsPerProject })
	batches := e.lfsBatches()

	c := e.svc.lfsc
	queued := putObj(e, "queued")
	key := prj.ID + "/" + queued.OID
	qctx, qcancel := context.WithCancel(context.Background())
	errs := make(chan error, 1)
	go func() {
		_, err := e.svc.lfsObject(qctx, prj, queued)
		errs <- err
	}()
	waitFor(t, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.flights[key] != nil
	})
	qcancel()
	require.ErrorIs(t, <-errs, context.Canceled)
	// 唯一的等待者走了、任务还没开始下载：撤销并让出名额
	waitFor(t, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.flights[key] == nil && c.n == lfsPerProject
	})
	assert.Equal(t, batches, e.lfsBatches(), "撤销的任务不应访问上游")
}
