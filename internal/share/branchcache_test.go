package share

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func idxOf(n int) *branchIndex {
	seqs := make([]int64, n)
	for i := range seqs {
		seqs[i] = int64(i + 1)
	}
	return newBranchIndex(seqs, nil)
}

// 同一键的并发未命中只算一次；出错不缓存；超出总 seq 预算按 LRU 淘汰。
func TestBranchCacheSingleFlightAndBudget(t *testing.T) {
	c := newBranchCache(100, 10)
	var builds atomic.Int32
	release := make(chan struct{})
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			idx, err := c.get("k", func() (*branchIndex, error) {
				builds.Add(1)
				<-release
				return idxOf(10), nil
			})
			assert.NoError(t, err)
			assert.Len(t, idx.branch, 10)
		})
	}
	require.Eventually(t, func() bool { return builds.Load() == 1 }, time.Second, time.Millisecond)
	close(release)
	wg.Wait()
	assert.EqualValues(t, 1, builds.Load(), "并发未命中只算一次")

	_, err := c.get("bad", func() (*branchIndex, error) { return nil, errors.New("boom") })
	require.Error(t, err)
	_, err = c.get("bad", func() (*branchIndex, error) { return idxOf(1), nil })
	require.NoError(t, err, "出错不缓存，下次重算")

	for i := range 10 {
		_, err := c.get(string(rune('a'+i)), func() (*branchIndex, error) { return idxOf(20), nil })
		require.NoError(t, err)
		assert.LessOrEqual(t, c.seqs, 100, "总 seq 数不超预算")
	}
	_, err = c.get("huge", func() (*branchIndex, error) { return idxOf(1000), nil })
	require.NoError(t, err)
	assert.NotContains(t, c.items, "huge", "比整个缓存还大的不缓存")
}

// 实时分享的分支按（线程、版本、last_seq、叶子）复用：翻页不再重建；线程有新条目（last_seq 变了）才重算。
func TestScopeReusesBranchIndex(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "data"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	const thread = "T-01932f6e-8d1a-7c3b-9f2e-00000000c0de"
	require.NoError(t, st.Q.CreateThread(ctx, db.CreateThreadParams{Kind: "work", ID: thread, Title: "t", TitleSource: "auto", State: "idle", SessionDir: "/x", CreatedAt: 1, UpdatedAt: 1}))
	add := func(id string, parent *string) {
		_, err := st.Q.UpsertEntry(ctx, db.UpsertEntryParams{ThreadID: thread, File: "s.jsonl", EntryID: id, ParentID: parent, Type: "message",
			Payload: []byte(`{"type":"message","message":{"role":"user","content":"x"}}`)})
		require.NoError(t, err)
	}
	add("a", nil)
	p := "a"
	add("b", &p)
	s := New(Config{}, st, nil, nil, nil, nil, nil)
	sh := db.ThreadShare{ID: "shr_x", ThreadID: thread, Mode: "live"}

	for range 5 {
		sc, err := s.scopeOf(ctx, sh)
		require.NoError(t, err)
		assert.Len(t, sc.branch, 2)
	}
	assert.Equal(t, 1, s.branches.builds, "同一版本反复取范围只算一次")
	p = "b"
	add("c", &p)
	sc, err := s.scopeOf(ctx, sh)
	require.NoError(t, err)
	assert.Len(t, sc.branch, 3)
	assert.Equal(t, 2, s.branches.builds, "有新条目后重算")
}
