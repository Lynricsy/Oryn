package threads

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// waitBlobGCIdle 等后台回收循环跑完第一轮（空库上回填立刻完成），之后它要 30 分钟才醒，测试可以直接驱动各步骤。
func waitBlobGCIdle(f *fixture) {
	f.t.Helper()
	require.Eventually(f.t, func() bool {
		st, err := f.st.Q.GetBlobGCState(f.ctx)
		return err == nil && st.BackfillDone
	}, 5*time.Second, 10*time.Millisecond)
	time.Sleep(50 * time.Millisecond) // 第一轮回收与目录扫尾在回填之后、同一协程里
}

func putBlob(f *fixture, content string) string {
	f.t.Helper()
	sum := sha256.Sum256([]byte(content))
	sha := hex.EncodeToString(sum[:])
	require.NoError(f.t, f.s.storeBlob(f.ctx, sha, int64(len(content)), bytes.NewReader([]byte(content))))
	return sha
}

func unrefAt(f *fixture, sha string) *int64 {
	f.t.Helper()
	b, err := f.st.Q.GetBlob(f.ctx, sha)
	require.NoError(f.t, err)
	return b.UnrefAt
}

func blobGone(f *fixture, sha string) bool {
	f.t.Helper()
	_, err := f.st.Q.GetBlob(f.ctx, sha)
	_, ferr := os.Stat(f.s.BlobPath(sha))
	return err != nil && os.IsNotExist(ferr)
}

func backdate(f *fixture, sha string, d time.Duration) {
	f.t.Helper()
	_, err := f.st.DB.ExecContext(f.ctx, `UPDATE blobs SET unref_at = ? WHERE sha256 = ?`, time.Now().Add(-d).UnixMilli(), sha)
	require.NoError(f.t, err)
}

// C7：条目引用的 blob 随条目登记引用；删线程后不再被引用的 blob 过了宽限期才回收，仍被引用的不删。
func TestBlobGCByRefsAndGrace(t *testing.T) {
	f := newFixture(t, Config{})
	waitBlobGCIdle(f)
	orb := f.orb("ready")
	keep, gone := f.thread(orb, StateIdle), f.thread(orb, StateIdle)

	shared := putBlob(f, "shared image")
	only := putBlob(f, "only in deleted thread")
	loose := putBlob(f, "never referenced")
	require.NoError(t, os.WriteFile(f.s.BlobPath(only)+".poster.jpg", []byte("poster"), 0o600))
	assert.NotNil(t, unrefAt(f, shared), "登记时还没有引用：从登记起计时")

	line := func(id, sha string) string {
		return fmt.Sprintf(`{"type":"message","id":%q,"parentId":null,"message":{"role":"user","content":[{"type":"image","data":"blob:sha256:%s"}],"timestamp":1}}`, id, sha)
	}
	f.appendLines(keep, orb, "main.jsonl", 0, line("k1", shared))
	f.appendLines(gone, orb, "main.jsonl", 0, line("g1", shared), line("g2", only))
	assert.Nil(t, unrefAt(f, shared), "入库登记引用后停止计时")
	assert.Nil(t, unrefAt(f, only))

	require.NoError(t, f.s.Delete(f.ctx, gone.id))
	assert.Nil(t, unrefAt(f, shared), "另一线程仍引用")
	assert.NotNil(t, unrefAt(f, only), "最后一条引用随线程删除：开始计时")

	n, err := f.s.collectBlobs(f.ctx)
	require.NoError(t, err)
	assert.Zero(t, n, "宽限期内不删")

	backdate(f, only, blobGrace+time.Minute)
	backdate(f, loose, blobGrace+time.Minute)
	reref := putBlob(f, "re-referenced before collection")
	backdate(f, reref, blobGrace+time.Minute)
	f.appendLines(keep, orb, "main.jsonl", int64(len(line("k1", shared))+1), line("k2", reref))

	n, err = f.s.collectBlobs(f.ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	assert.True(t, blobGone(f, only), "无引用且过了宽限期：行与文件都删")
	assert.NoFileExists(t, f.s.BlobPath(only)+".poster.jpg")
	assert.True(t, blobGone(f, loose))
	for _, sha := range []string{shared, reref} {
		_, err := f.st.Q.GetBlob(f.ctx, sha)
		require.NoError(t, err, "仍被引用的不删")
		_, err = os.Stat(f.s.BlobPath(sha))
		require.NoError(t, err)
	}
}

// C7：迁移前已有的 blob 由启动回填从条目解析引用；回填完成时给从未被引用的旧 blob 起算宽限期。
func TestBlobRefBackfill(t *testing.T) {
	f := newFixture(t, Config{})
	waitBlobGCIdle(f)
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	used := putBlob(f, "old referenced")
	orphan := putBlob(f, "old orphan")
	// 迁移前的样子：条目里有引用、blob_refs 为空、unref_at 都是 NULL、回填未完成
	for i := range blobBackfillBatch + 3 { // 跨页
		payload := fmt.Sprintf(`{"type":"message","id":"e%d"}`, i)
		if i == blobBackfillBatch+1 {
			payload = `{"type":"message","content":"blob:sha256:` + used + ` and again blob:sha256:` + used + `"}`
		}
		_, err := f.st.Q.UpsertEntry(f.ctx, db.UpsertEntryParams{ThreadID: th.id, File: "main.jsonl", EntryID: fmt.Sprintf("e%d", i), Type: "message", Payload: []byte(payload)})
		require.NoError(t, err)
	}
	_, err := f.st.DB.ExecContext(f.ctx, `UPDATE blobs SET unref_at = NULL; DELETE FROM blob_refs; UPDATE blob_gc_state SET backfill_done = 0, backfill_thread = '', backfill_seq = 0`)
	require.NoError(t, err)

	done, err := f.s.backfillBlobRefs(f.ctx)
	require.NoError(t, err)
	require.True(t, done)
	var refs []string
	rows, err := f.st.DB.QueryContext(f.ctx, `SELECT sha256 || '@' || thread_id FROM blob_refs`)
	require.NoError(t, err)
	for rows.Next() {
		var r string
		require.NoError(t, rows.Scan(&r))
		refs = append(refs, r)
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, []string{used + "@" + th.id}, refs)
	assert.Nil(t, unrefAt(f, used))
	assert.NotNil(t, unrefAt(f, orphan), "从未被引用的旧 blob 开始计时（宽限期后才删）")
	assert.False(t, blobGone(f, orphan), "回填本身不删任何 blob")
}

// C7：先 Rename 后登记失败留下的文件与崩溃残留的临时文件由目录扫尾删除，已登记的不动。
func TestBlobSweepUnregisteredFiles(t *testing.T) {
	f := newFixture(t, Config{})
	waitBlobGCIdle(f)
	reg := putBlob(f, "registered")
	stray := strings.Repeat("ab", 32)
	require.NoError(t, os.MkdirAll(filepath.Dir(f.s.BlobPath(stray)), 0o700))
	require.NoError(t, os.WriteFile(f.s.BlobPath(stray), []byte("x"), 0o600))
	for _, sha := range []string{stray, reg} {
		require.NoError(t, os.WriteFile(f.s.BlobPath(sha)+".poster.jpg", []byte("poster"), 0o600))
	}
	tmp := filepath.Join(filepath.Dir(f.s.BlobPath(stray)), blobTmpPrefix+"123")
	require.NoError(t, os.WriteFile(tmp, []byte("partial"), 0o600))
	old := time.Now().Add(-2 * blobTmpStale)
	require.NoError(t, os.Chtimes(tmp, old, old))
	fresh := filepath.Join(filepath.Dir(f.s.BlobPath(stray)), blobTmpPrefix+"456")
	require.NoError(t, os.WriteFile(fresh, []byte("receiving"), 0o600))

	n, err := f.s.sweepBlobFiles(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 3, n)
	for _, p := range []string{f.s.BlobPath(stray), f.s.BlobPath(stray) + ".poster.jpg", tmp} {
		_, err := os.Stat(p)
		assert.True(t, os.IsNotExist(err), p)
	}
	for _, p := range []string{f.s.BlobPath(reg), f.s.BlobPath(reg) + ".poster.jpg", fresh} {
		_, err := os.Stat(p)
		assert.NoError(t, err, p)
	}
}

// 在途字节预算：额度占满时等待（可取消），释放后放行。
func TestBlobInflightBudget(t *testing.T) {
	b := newByteBudget(100)
	require.NoError(t, b.acquire(context.Background(), 80))
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	assert.ErrorIs(t, b.acquire(ctx, 30), context.DeadlineExceeded, "超额时等待直到取消")
	got := make(chan error, 1)
	go func() { got <- b.acquire(context.Background(), 30) }()
	time.Sleep(20 * time.Millisecond)
	b.release(80)
	select {
	case err := <-got:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("释放后应放行")
	}
}
