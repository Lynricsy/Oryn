package sshgw

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/sshgw/sshgwtest"
)

func withGwLimits(mod func(*gwLimits)) func(*Config) {
	return func(c *Config) {
		c.gw = defaultGwLimits
		mod(&c.gw)
	}
}

func (e *gwEnv) gwConns() int {
	e.svc.gw.mu.Lock()
	defer e.svc.gw.mu.Unlock()
	return e.svc.gw.total
}

// 每 orb 的连接额度在握手之前生效：超额的连接握手失败，占着的连接关闭后额度归还。
func TestGatewayConnLimit(t *testing.T) {
	e := newGwEnvCfg(t, withGwLimits(func(l *gwLimits) { l.connsPerOrb = 1 }), sshgwtest.Options{})
	c1, _, err := e.connect(t, "web")
	require.NoError(t, err)
	_, _, err = e.connect(t, "web")
	require.Error(t, err, "超出每 orb 连接额度")
	require.Equal(t, 1, e.gwConns())

	_ = c1.Close()
	require.Eventually(t, func() bool { return e.gwConns() == 0 }, 5*time.Second, 10*time.Millisecond)
	_, _, err = e.connect(t, "web")
	require.NoError(t, err, "额度归还后可再连")
}

// 全局连接额度跨 orb 生效。
func TestGatewayGlobalConnLimit(t *testing.T) {
	e := newGwEnvCfg(t, withGwLimits(func(l *gwLimits) { l.connsGlobal = 1 }), sshgwtest.Options{})
	_, _, err := e.connect(t, "web")
	require.NoError(t, err)
	// 另一台 orb 直接走 serveConn：全局额度已满，连握手都不做就关掉
	a, b := net.Pipe()
	done := make(chan struct{})
	go func() { e.svc.serveConn(context.Background(), e.orb, a); close(done) }()
	_ = b.SetDeadline(time.Now().Add(5 * time.Second))
	n, err := b.Read(make([]byte, 64))
	require.Zero(t, n, "不发版本串")
	require.ErrorIs(t, err, io.EOF)
	<-done
}

// 握手期限：连上之后不说话的客户端在期限到时被关掉，连接额度随之归还。
func TestGatewayHandshakeDeadline(t *testing.T) {
	e := newGwEnvCfg(t, withGwLimits(func(l *gwLimits) { l.handshake = 200 * time.Millisecond }), sshgwtest.Options{})
	c, err := net.Dial("tcp", e.addr)
	require.NoError(t, err)
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	start := time.Now()
	_, err = io.ReadAll(c) // 服务端先发版本串，到期后关闭
	require.NoError(t, err, "到期被关闭（EOF），而不是等到测试的读超时")
	require.Less(t, time.Since(start), 3*time.Second)
	require.Eventually(t, func() bool { return e.gwConns() == 0 }, 5*time.Second, 10*time.Millisecond)
}

func requireShortage(t *testing.T, err error) {
	t.Helper()
	var oe *ssh.OpenChannelError
	require.True(t, errors.As(err, &oe), "%v", err)
	require.Equal(t, ssh.ResourceShortage, oe.Reason)
}

// 会话与端口转发通道各有独立额度（每连接、每 orb）；超额按 ResourceShortage 拒绝，通道关闭后归还。
func TestGatewayChannelLimits(t *testing.T) {
	echo, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = echo.Close() })
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			go func() { _, _ = io.Copy(c, c); _ = c.Close() }()
		}
	}()
	e := newGwEnvCfg(t, withGwLimits(func(l *gwLimits) {
		l.sessionsPerConn, l.forwardsPerConn, l.sessionsPerOrb = 1, 1, 2
	}), sshgwtest.Options{AllowDirectTCPIP: true}, func(h *apigen.SSHHostCreate) { h.AllowForward = new(true) })

	c, _, err := e.connect(t, "web")
	require.NoError(t, err)
	s1, err := c.NewSession()
	require.NoError(t, err)
	_, err = c.NewSession()
	requireShortage(t, err)

	// 会话占满不影响端口转发的额度；转发自己也有上限
	f1, err := c.Dial("tcp", echo.Addr().String())
	require.NoError(t, err)
	_, err = c.Dial("tcp", echo.Addr().String())
	requireShortage(t, err)

	// 每 orb 额度：第二条连接还能开一个会话，第三条不行
	c2, _, err := e.connect(t, "web")
	require.NoError(t, err)
	s2, err := c2.NewSession()
	require.NoError(t, err)
	c3, _, err := e.connect(t, "web")
	require.NoError(t, err)
	_, err = c3.NewSession()
	requireShortage(t, err)

	// 关掉通道后额度归还
	_ = s1.Close()
	_ = s2.Close()
	_ = f1.Close()
	require.Eventually(t, func() bool {
		s, err := c.NewSession()
		if err != nil {
			return false
		}
		_ = s.Close()
		return true
	}, 5*time.Second, 20*time.Millisecond)
	require.Eventually(t, func() bool {
		f, err := c.Dial("tcp", echo.Addr().String())
		if err != nil {
			return false
		}
		_ = f.Close()
		return true
	}, 5*time.Second, 20*time.Millisecond)
}

// fsTestDir 在本机（假目标机直接服务本机文件系统）建一个有 n 个文件的目录。
func fsTestDir(t *testing.T, n int) string {
	t.Helper()
	dir := t.TempDir()
	for i := range n {
		require.NoError(t, os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%04d", i)), nil, 0o644))
	}
	return dir
}

// 分批枚举：收够上限即停，只读到覆盖上限的那几批；名字总量预算同样截断；恰好收完不算截断。
func TestListDirBatched(t *testing.T) {
	e := newGwEnv(t, sshgwtest.Options{})
	ctx := context.Background()
	dir := fsTestDir(t, 600)
	fc, release, err := e.svc.acquire(ctx, e.host.ID)
	require.NoError(t, err)
	defer release()

	d, err := openDirSession(ctx, fc.up.client)
	require.NoError(t, err)
	var seen int
	batches, err := d.list(ctx, dir, func(b []os.FileInfo) bool { seen += len(b); return false })
	require.NoError(t, err)
	require.Equal(t, 1, batches, "回调说停就不再读下一批")
	require.Less(t, seen, 600, "一批不是整个目录")
	batches, err = d.list(ctx, dir, func([]os.FileInfo) bool { return true })
	require.NoError(t, err)
	require.Greater(t, batches, 1, "大目录分多批读完")
	d.Close()

	fis, truncated, err := listDir(ctx, fc.up.client, dir, 10, 1<<20)
	require.NoError(t, err)
	require.True(t, truncated)
	require.Len(t, fis, 10)
	fis, truncated, err = listDir(ctx, fc.up.client, dir, 600, 1<<20)
	require.NoError(t, err)
	require.False(t, truncated)
	require.Len(t, fis, 600)
	fis, truncated, err = listDir(ctx, fc.up.client, dir, 600, 5*20) // 每个名字 5 字节
	require.NoError(t, err)
	require.True(t, truncated)
	require.Len(t, fis, 20)

	// 枚举中途取消：停在下一批之前，返回取消错误
	cctx, cancel := context.WithCancel(ctx)
	d, err = openDirSession(cctx, fc.up.client)
	require.NoError(t, err)
	defer d.Close()
	calls := 0
	_, err = d.list(cctx, dir, func([]os.FileInfo) bool { calls++; cancel(); return true })
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, 1, calls)

	_, _, err = listDir(ctx, fc.up.client, filepath.Join(dir, "nope"), 10, 1<<20)
	require.ErrorIs(t, err, os.ErrNotExist)
}

// 递归删除按批进行：多批、多层都能删干净；请求取消时立即停下，剩下的不再删。
func TestRemoveAllBatchedAndCancelable(t *testing.T) {
	e := newGwEnv(t, sshgwtest.Options{})
	ctx := context.Background()
	dir := fsTestDir(t, 300)
	sub := filepath.Join(dir, "sub", "deeper")
	require.NoError(t, os.MkdirAll(sub, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(sub, "x"), nil, 0o644))

	fc, release, err := e.svc.acquire(ctx, e.host.ID)
	require.NoError(t, err)
	fi, err := fc.c.Lstat(dir)
	require.NoError(t, err)
	cctx, cancel := context.WithCancel(ctx)
	d, err := openDirSession(cctx, fc.up.client)
	require.NoError(t, err)
	cancel()
	require.ErrorIs(t, removeAll(cctx, fc.c, d, dir, fi), context.Canceled)
	d.Close()
	ents, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, ents, 301, "取消之后一个也没删")
	release()

	require.NoError(t, e.svc.FsDelete(ctx, e.host.ID, dir))
	_, err = os.Stat(dir)
	require.ErrorIs(t, err, os.ErrNotExist)
}

// 每主机在用的 SFTP 请求有上限，满了立即回 busy；归还后可再取。
func TestSFTPPerHostBusy(t *testing.T) {
	e := newGwEnv(t, sshgwtest.Options{})
	ctx := context.Background()
	var rels []func()
	for range fsMaxBusy {
		_, rel, err := e.svc.acquire(ctx, e.host.ID)
		require.NoError(t, err)
		rels = append(rels, rel)
	}
	_, _, err := e.svc.acquire(ctx, e.host.ID)
	requireCode(t, err, "busy", "")
	rels[0]()
	_, rel, err := e.svc.acquire(ctx, e.host.ID)
	require.NoError(t, err)
	rel()
	for _, r := range rels[1:] {
		r()
	}
}

func (e *gwEnv) cachedConn() *fsConn {
	e.svc.fsMu.Lock()
	defer e.svc.fsMu.Unlock()
	return e.svc.fsConns[e.host.ID]
}

// 卡死的 SFTP 连接（有请求久等无应答）即便还被请求占着也会被回收；正常往来的不会。
func TestSFTPStuckConnReaped(t *testing.T) {
	e := newGwEnv(t, sshgwtest.Options{})
	ctx := context.Background()
	fc, release, err := e.svc.acquire(ctx, e.host.ID)
	require.NoError(t, err)
	defer release()
	_, err = fc.c.Getwd()
	require.NoError(t, err)
	e.svc.reapFs()
	require.Same(t, fc, e.cachedConn(), "有请求在用、应答正常：不回收")

	fc.watch.sent(1) // 模拟一个发出后再无应答的请求
	fc.watch.mu.Lock()
	fc.watch.since = time.Now().Add(-fsStuckTTL - time.Second)
	fc.watch.mu.Unlock()
	e.svc.reapFs()
	require.Nil(t, e.cachedConn(), "卡死：即便仍被占着也回收")
	_, err = fc.c.Getwd()
	require.Error(t, err, "连接已关，卡在其上的调用出错返回")
}

// 包计数：跨多次写入拆开的包头与正文都能正确计数；收发相抵后不再算等待。
func TestSftpWatchFrames(t *testing.T) {
	var f frameCounter
	pkt := []byte{0, 0, 0, 3, 'a', 'b', 'c', 0, 0, 0, 1, 'z'}
	require.Equal(t, 0, f.feed(pkt[:2]))
	require.Equal(t, 0, f.feed(pkt[2:6]))
	require.Equal(t, 2, f.feed(pkt[6:]))

	w := newSftpWatch()
	now := time.Now()
	w.now = func() time.Time { return now }
	w.sent(2)
	require.False(t, w.stuck(now.Add(time.Minute), 2*time.Minute))
	require.True(t, w.stuck(now.Add(3*time.Minute), 2*time.Minute))
	w.received(1)
	require.True(t, w.stuck(now.Add(3*time.Minute), 2*time.Minute), "仍有一个未答")
	now = now.Add(3 * time.Minute)
	w.received(1)
	require.False(t, w.stuck(now.Add(time.Hour), 2*time.Minute), "全部应答后不算卡住")
}
