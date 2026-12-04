package nettunnel

import (
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pair 返回一条隧道两端的「对端」：客户端 c 连着 down，上游 u 连着 up。
func pair(t *testing.T) (c, down, up, u net.Conn) {
	t.Helper()
	c, down = net.Pipe()
	up, u = net.Pipe()
	t.Cleanup(func() { _ = c.Close(); _ = u.Close() })
	return c, down, up, u
}

// 集合额度与共享额度：任一满了都 ErrLimit；Release 归还两份额度；只生效一次。
func TestSetLimitAndBudget(t *testing.T) {
	b := NewBudget(3)
	s1 := &Set{Max: 2, Budget: b}
	s2 := &Set{Budget: b}

	t1, err := s1.Reserve()
	require.NoError(t, err)
	t2, err := s1.Reserve()
	require.NoError(t, err)
	_, err = s1.Reserve()
	assert.ErrorIs(t, err, ErrLimit, "超出集合额度")
	t3, err := s2.Reserve()
	require.NoError(t, err)
	_, err = s2.Reserve()
	assert.ErrorIs(t, err, ErrLimit, "Max 为 0 的集合仍受共享额度约束")
	assert.EqualValues(t, 3, b.InUse())

	t1.Release()
	t1.Release()
	assert.EqualValues(t, 2, b.InUse(), "Release 只归还一次")
	assert.Equal(t, 1, s1.Count())
	t2.Release()
	t3.Release()
	assert.Zero(t, b.InUse())

	b.SetMax(0)
	_, err = (&Set{Budget: b}).Reserve()
	assert.ErrorIs(t, err, ErrLimit, "SetMax 之后按新上限")
	assert.Zero(t, b.InUse())
}

// Run 双向转发；任一端关闭后两端都关掉并归还额度。
func TestRunForwardsAndReleases(t *testing.T) {
	b := NewBudget(10)
	s := &Set{Budget: b}
	tn, err := s.Reserve()
	require.NoError(t, err)
	c, down, up, u := pair(t)
	done := make(chan struct{})
	go func() { tn.Run(down, down, up); close(done) }()

	go func() { _, _ = c.Write([]byte("ping")) }()
	buf := make([]byte, 4)
	_, err = io.ReadFull(u, buf)
	require.NoError(t, err)
	assert.Equal(t, "ping", string(buf))
	go func() { _, _ = u.Write([]byte("pong")) }()
	_, err = io.ReadFull(c, buf)
	require.NoError(t, err)
	assert.Equal(t, "pong", string(buf))

	_ = u.Close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("上游关闭后 Run 没有结束")
	}
	_, err = c.Read(buf)
	assert.Error(t, err, "客户端一侧也被关掉")
	assert.Zero(t, s.Count())
	assert.Zero(t, b.InUse())
}

// Close 关掉在用的隧道并拒绝新的；Run 之前已被回收的隧道立即关掉两端。
func TestSetClose(t *testing.T) {
	s := &Set{}
	running, err := s.Reserve()
	require.NoError(t, err)
	pending, err := s.Reserve()
	require.NoError(t, err)
	c, down, up, _ := pair(t)
	done := make(chan struct{})
	go func() { running.Run(down, down, up); close(done) }()
	require.Eventually(t, func() bool { running.mu.Lock(); defer running.mu.Unlock(); return running.down != nil }, time.Second, 5*time.Millisecond)

	s.Close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Close 之后 Run 没有结束")
	}
	_, err = c.Read(make([]byte, 1))
	assert.Error(t, err)
	_, err = s.Reserve()
	assert.ErrorIs(t, err, ErrLimit, "关闭后不再接受隧道")

	c2, down2, up2, u2 := pair(t)
	pending.Run(down2, down2, up2)
	_, err = c2.Read(make([]byte, 1))
	assert.Error(t, err, "已回收的隧道 Run 时立即关闭")
	_, err = u2.Read(make([]byte, 1))
	assert.Error(t, err)
	assert.Zero(t, s.Count())
}

// 两个方向都空闲超过 Idle 才回收；Idle 为 0 不回收。
func TestIdleReclaim(t *testing.T) {
	s := &Set{Idle: 200 * time.Millisecond}
	tn, err := s.Reserve()
	require.NoError(t, err)
	c, down, up, u := pair(t)
	done := make(chan struct{})
	go func() { tn.Run(down, down, up); close(done) }()
	go func() { _, _ = io.Copy(io.Discard, u) }()
	for range 6 {
		_, err := c.Write([]byte("x"))
		require.NoError(t, err)
		time.Sleep(80 * time.Millisecond)
	}
	assert.Equal(t, 1, s.Count(), "持续有数据不回收")
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("空闲到期后没有回收")
	}
	assert.Zero(t, s.Count())

	keep := &Set{}
	tn, err = keep.Reserve()
	require.NoError(t, err)
	_, down, up, _ = pair(t)
	go tn.Run(down, down, up)
	time.Sleep(300 * time.Millisecond)
	assert.Equal(t, 1, keep.Count(), "Idle 为 0 不按空闲回收")
	keep.Close()
}
