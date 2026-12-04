package threads

import (
	"context"
	"sync"
	"testing"

	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// kickOrbs 记录被关闭 link 的 orb。
type kickOrbs struct {
	nopOrbs
	mu     sync.Mutex
	kicked []string
}

func (k *kickOrbs) Kick(orbID, _ string) {
	k.mu.Lock()
	k.kicked = append(k.kicked, orbID)
	k.mu.Unlock()
}

func (k *kickOrbs) list() []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return append([]string(nil), k.kicked...)
}

// 已删除的线程（orb 磁盘上留着会话目录、hello 仍报上来）只回 foreign_thread 让 orbd 放弃它，不关闭 link；
// 否则 orb 每次重连都被踢，永远到不了 ready。真正属于别的 orb 的线程仍关闭 link。
func TestOwnThreadDeletedIsDroppedNotKicked(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	orbs := &kickOrbs{}
	s := New(Config{DataDir: t.TempDir()}, st, orbs)
	t.Cleanup(s.Close)

	_, err = s.ownThread(ctx, "orb-a", "T-deleted")
	var ce *link.CtlError
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, "foreign_thread", ce.Code)
	assert.Empty(t, orbs.list(), "已删除的线程不应关闭 link")

	const other = "T-other"
	require.NoError(t, st.Q.CreateThread(ctx, db.CreateThreadParams{Kind: "work", ID: other, Title: "", TitleSource: "auto", State: StateIdle, SessionDir: sessionDirOf(other)}))
	th, err := s.get(ctx, other)
	require.NoError(t, err)
	th.mu.Lock()
	th.orbID = "orb-b"
	th.mu.Unlock()

	_, err = s.ownThread(ctx, "orb-a", other)
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, "forbidden", ce.Code)
	assert.Equal(t, []string{"orb-a"}, orbs.list(), "别的 orb 的线程仍关闭 link")

	got, err := s.ownThread(ctx, "orb-b", other)
	require.NoError(t, err)
	assert.Equal(t, other, got.id)
}

// M37 搬迁豁免：已完成搬迁的来源 orb 重连报上搬走的线程 → foreign_thread、不关闭 link；搬迁未完成时、或无关的 orb
// 报上 → forbidden 并关闭 link；线程删除后来源 orb 再报 → foreign_thread（原行为）。
func TestOwnThreadSwappedAwayIsDroppedNotKicked(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	orbs := &kickOrbs{}
	s := New(Config{DataDir: t.TempDir()}, st, orbs)
	t.Cleanup(s.Close)
	from, to, other := mkOrbRow(ctx, st, "frozen"), mkOrbRow(ctx, st, "ready"), mkOrbRow(ctx, st, "ready")
	const th = "T-moved"
	require.NoError(t, st.Q.CreateThread(ctx, db.CreateThreadParams{Kind: "work", ID: th, OrbID: &to, TitleSource: "auto", State: StateIdle, SessionDir: sessionDirOf(th)}))
	require.NoError(t, st.Q.CreateSwapOp(ctx, db.CreateSwapOpParams{ID: "swp_1", Kind: "snapshot", Stage: "rebind", FromOrbID: &from, ToOrbID: &to,
		TargetProvider: "p", TargetType: "large", RequestedBy: "owner", Now: 1}))
	require.NoError(t, st.Q.AddSwapOpThread(ctx, db.AddSwapOpThreadParams{OpID: "swp_1", ThreadID: th}))
	var ce *link.CtlError

	_, err = s.ownThread(ctx, from, th)
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, "forbidden", ce.Code, "搬迁未完成：不豁免")
	assert.Equal(t, []string{from}, orbs.list())

	n, err := st.Q.FinishSwapOp(ctx, db.FinishSwapOpParams{ID: "swp_1", FromStage: "rebind", Stage: "done", Now: 2})
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	_, err = s.ownThread(ctx, from, th)
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, "foreign_thread", ce.Code, "已完成搬迁的来源 orb")
	assert.Equal(t, []string{from}, orbs.list(), "不再关闭 link")

	_, err = s.ownThread(ctx, other, th)
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, "forbidden", ce.Code, "无关的 orb")
	assert.Equal(t, []string{from, other}, orbs.list())

	got, err := s.ownThread(ctx, to, th)
	require.NoError(t, err)
	assert.Equal(t, th, got.id)

	_, err = st.Q.DeleteThread(ctx, th)
	require.NoError(t, err)
	s2 := New(Config{DataDir: t.TempDir()}, st, orbs)
	t.Cleanup(s2.Close)
	_, err = s2.ownThread(ctx, from, th)
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, "foreign_thread", ce.Code, "线程已删除")
	assert.Equal(t, []string{from, other}, orbs.list())
}
