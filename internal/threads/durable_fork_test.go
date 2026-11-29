package threads

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// forkCreateOrbs 记录 Create 调用次数（不应发生）。
type forkCreateOrbs struct {
	nopOrbs
	creates atomic.Int32
}

func (c *forkCreateOrbs) Create(context.Context, OrbCreate) (db.Orb, error) {
	c.creates.Add(1)
	return db.Orb{ID: "orb-dup"}, nil
}

// fork copy 在「以快照建好 orb、尚未绑定线程」时重启：恢复按快照 id 找回那台 orb 复用，不再建第二台。
func TestRecoverForkReusesUnboundSnapshotOrb(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.Q.CreateProvider(ctx, db.CreateProviderParams{ID: "prov_1", Name: "local", TokenHash: "h", CreatedAt: 1}))
	const src, snap, made = "orb-src", "oryn-snap-fork1", "orb-made"
	for _, o := range []db.CreateOrbParams{
		{ID: src, ProviderID: "prov_1", Type: "small", State: "ready", StateChangedAt: 1, TokenHash: "t1", CreatedAt: 1},
		// orbs.insertOrb 建快照 orb 时 snapshot_of = image = 快照 id
		{ID: made, ProviderID: "prov_1", Type: "small", Image: snap, SnapshotOf: new(snap), State: "requested", StateChangedAt: 2, TokenHash: "t2", CreatedAt: 2},
	} {
		require.NoError(t, st.Q.CreateOrb(ctx, o))
	}
	const id = "T-fork-copy"
	require.NoError(t, st.Q.CreateThread(ctx, db.CreateThreadParams{Kind: "work", ID: id, TitleSource: "auto", State: StateProvisioning, SessionDir: "~/.oryn/threads/" + id}))
	op := forkOp{Stage: forkStageCreateOrb, Src: "T-src", SrcOrb: src, SnapshotID: snap, Type: "small"}
	_, err = st.DB.Exec(`UPDATE threads SET fork_op = ? WHERE id = ?`, op.bytes(), id)
	require.NoError(t, err)

	orbs := &forkCreateOrbs{}
	s := New(Config{DataDir: t.TempDir()}, st, orbs)
	t.Cleanup(s.Close)
	// New 已异步启动 recoverForks；再手动调一次会与它争 forkRunning，输的一方直接返回。等后台续作把线程绑定好再断言。
	require.Eventually(t, func() bool {
		th, err := st.Q.GetThread(ctx, id)
		return err == nil && th.OrbID != nil
	}, 5*time.Second, 10*time.Millisecond)

	assert.Zero(t, orbs.creates.Load(), "已建好的快照 orb 被复用")
	th, err := st.Q.GetThread(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, made, *th.OrbID)
}

// forkSnapOrbs 记录 Snapshot 的快照 id 与调用当时库里的 fork 续作，Create 返回一台新 orb。
type forkSnapOrbs struct {
	nopOrbs
	mu       sync.Mutex
	st       *store.Store
	thread   string
	snaps    []string
	persist  []string // 每次 Snapshot 调用时 threads.fork_op 里的 snapshotId
	creates  []OrbCreate
	createID string
}

func (c *forkSnapOrbs) Snapshot(ctx context.Context, _ string, snapID string) error {
	th, err := c.st.Q.GetThread(ctx, c.thread)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.snaps = append(c.snaps, snapID)
	if op := parseForkOp(th.ForkOp); op != nil {
		c.persist = append(c.persist, op.SnapshotID)
	}
	return nil
}

func (c *forkSnapOrbs) Create(_ context.Context, p OrbCreate) (db.Orb, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.creates = append(c.creates, p)
	return db.Orb{ID: c.createID}, nil
}

// fork copy 在快照阶段重启（B4）：续作用落库的快照 id 加入原快照任务，不生成新 id；升级前没有 id 的续作先把新 id
// 落库、再拍快照，之后的重启都复用它。
func TestRecoverForkSnapshotStageReusesSnapshotID(t *testing.T) {
	for _, tc := range []struct {
		name string
		snap string
	}{{"persisted", "oryn-snap-keep"}, {"legacy", ""}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			st, err := store.Open(ctx, t.TempDir())
			require.NoError(t, err)
			t.Cleanup(func() { _ = st.Close() })
			require.NoError(t, st.Q.CreateProvider(ctx, db.CreateProviderParams{ID: "prov_1", Name: "local", TokenHash: "h", CreatedAt: 1}))
			const src, made = "orb-src", "orb-made"
			for _, o := range []db.CreateOrbParams{
				{ID: src, ProviderID: "prov_1", Type: "small", State: "ready", StateChangedAt: 1, TokenHash: "t1", CreatedAt: 1},
				{ID: made, ProviderID: "prov_1", Type: "small", State: "requested", StateChangedAt: 2, TokenHash: "t2", CreatedAt: 2},
			} {
				require.NoError(t, st.Q.CreateOrb(ctx, o))
			}
			const id = "T-fork-snap"
			require.NoError(t, st.Q.CreateThread(ctx, db.CreateThreadParams{Kind: "work", ID: id, TitleSource: "auto", State: StateProvisioning, SessionDir: "~/.oryn/threads/" + id}))
			op := forkOp{Stage: forkStageSnapshot, Src: "T-src", SrcOrb: src, SnapshotID: tc.snap, Type: "small"}
			_, err = st.DB.Exec(`UPDATE threads SET fork_op = ? WHERE id = ?`, op.bytes(), id)
			require.NoError(t, err)

			orbs := &forkSnapOrbs{st: st, thread: id, createID: made}
			s := New(Config{DataDir: t.TempDir()}, st, orbs)
			t.Cleanup(s.Close)
			// New 已异步启动 recoverForks：等它把线程绑定到新 orb（续作结束）再断言
			require.Eventually(t, func() bool {
				th, err := st.Q.GetThread(ctx, id)
				return err == nil && th.OrbID != nil
			}, 5*time.Second, 10*time.Millisecond)
			orbs.mu.Lock()
			defer orbs.mu.Unlock()
			require.Len(t, orbs.snaps, 1)
			want := tc.snap
			if want == "" {
				want = orbs.snaps[0]
				assert.Regexp(t, `^oryn-snap-`, want)
			}
			assert.Equal(t, []string{want}, orbs.snaps, "续作用落库的快照 id")
			assert.Equal(t, []string{want}, orbs.persist, "快照 id 在拍快照之前已落库")
			require.Len(t, orbs.creates, 1)
			assert.Equal(t, want, orbs.creates[0].SnapshotID)
		})
	}
}

// forkGateOrbs 在 Snapshot 或 Create 入口挂屏障：进入时关闭 entered，等 gate 关闭后放行。
type forkGateOrbs struct {
	*stubOrbs
	at      string // "snapshot" | "create"
	entered chan struct{}
	gate    chan struct{}
}

func (g *forkGateOrbs) wait(stage string) {
	if g.at == stage {
		close(g.entered)
		<-g.gate
	}
}

func (g *forkGateOrbs) Snapshot(ctx context.Context, src, snap string) error {
	g.wait("snapshot")
	return g.stubOrbs.Snapshot(ctx, src, snap)
}

func (g *forkGateOrbs) Create(ctx context.Context, p OrbCreate) (db.Orb, error) {
	g.wait("create")
	return g.stubOrbs.Create(ctx, p)
}

// F06-01：env=copy 分叉的后台快照 / 建 orb 尚未结束时删除新线程，之后建出的副本 orb 没有线程引用，
// 必须由后台回收（删除它也释放本次快照），不能留在 provider 上。
func TestForkCopyDeletedDuringBackgroundReleasesOrb(t *testing.T) {
	for _, at := range []string{"snapshot", "create"} {
		t.Run(at, func(t *testing.T) {
			ctx := context.Background()
			dir := t.TempDir()
			st, err := store.Open(ctx, dir)
			require.NoError(t, err)
			t.Cleanup(func() { _ = st.Close() })
			base := &stubOrbs{st: st, wakes: make(chan string, 16)}
			g := &forkGateOrbs{stubOrbs: base, at: at, entered: make(chan struct{}), gate: make(chan struct{})}
			s := New(Config{DataDir: dir}, st, g)
			t.Cleanup(s.Close)
			f := &fixture{t: t, ctx: ctx, st: st, orbs: base, sink: &recSink{}, s: s}
			s.SetSink(f.sink)

			srcOrb := f.orb("ready")
			src := f.thread(srcOrb, StateIdle)
			leaf := "e1"
			src.mu.Lock()
			src.leaf = &leaf
			src.mu.Unlock()

			child, err := s.Fork(ctx, src.id, nil, "copy")
			require.NoError(t, err)
			ct, err := s.get(ctx, child.ID)
			require.NoError(t, err)
			select {
			case <-g.entered:
			case <-time.After(5 * time.Second):
				t.Fatal("后台未进入 " + at)
			}

			// 后台仍卡在快照 / 建 orb：删除仍在 provisioning 的新线程，删除提交后再放行
			require.NoError(t, s.Delete(ctx, child.ID))
			_, err = st.Q.GetThread(ctx, child.ID)
			require.Error(t, err, "线程行已删除")
			close(g.gate)
			require.Eventually(t, func() bool {
				base.mu.Lock()
				n := len(base.creates)
				base.mu.Unlock()
				ct.mu.Lock()
				running := ct.forkRunning
				ct.mu.Unlock()
				return n == 1 && !running
			}, 5*time.Second, 10*time.Millisecond, "后台建 orb 并尝试绑定后结束")

			var unbound []string
			rows, err := st.DB.QueryContext(ctx, `SELECT o.id FROM orbs o WHERE o.id <> ? AND o.deleted_at IS NULL
				AND NOT EXISTS (SELECT 1 FROM threads t WHERE t.orb_id = o.id)`, srcOrb)
			require.NoError(t, err)
			for rows.Next() {
				var id string
				require.NoError(t, rows.Scan(&id))
				unbound = append(unbound, id)
			}
			require.NoError(t, rows.Err())
			require.NoError(t, rows.Close())
			require.Len(t, unbound, 1, "后台建出了副本 orb")
			base.mu.Lock()
			deletes := append([]string(nil), base.deletes...)
			base.mu.Unlock()
			assert.Equal(t, unbound, deletes, "无线程引用的副本 orb 被回收")
		})
	}
}
