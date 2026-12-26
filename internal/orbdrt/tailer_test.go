package orbdrt

import (
	"fmt"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 空闲线程的 tailer 没有文件事件时不做周期全量扫描；写入只增量同步被写的文件，不重新列目录。
// PollInterval 调得很小：若退回到轮询（以前每 2s 一次全量扫描），计数会明显增长。
func TestTailerIdleDoesNoPeriodicFullScan(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, func(c *Config) {
		c.PollInterval = 20 * time.Millisecond
		c.ReconcileInterval = time.Hour
	})
	dir := filepath.Join(rt.home, ".oryn", "threads", thread1)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "S"), 0o755))
	main := filepath.Join(dir, "S.jsonl")
	require.NoError(t, os.WriteFile(main, []byte(`{"type":"session","id":"s"}`+"\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "S", "task-1.jsonl"), []byte(`{"type":"message","id":"x"}`+"\n"), 0o644))
	require.NoError(t, rt.reg.add(thread1, dir))
	th := rt.thread(thread1, dir)
	require.Eventually(t, func() bool { return len(cp.mainLines(thread1)) == 1 }, 10*time.Second, 10*time.Millisecond)

	time.Sleep(300 * time.Millisecond)
	base := th.tail.fullScans.Load()
	require.Positive(t, base)
	time.Sleep(300 * time.Millisecond)
	assert.Equal(t, base, th.tail.fullScans.Load(), "空闲时没有周期全量扫描")

	// 追加一行：经事件增量同步，不重新列目录
	f, err := os.OpenFile(main, os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = f.WriteString(`{"type":"message","id":"a"}` + "\n")
	require.NoError(t, err)
	require.NoError(t, f.Close())
	require.Eventually(t, func() bool { return len(cp.mainLines(thread1)) == 2 }, 10*time.Second, 10*time.Millisecond)
	assert.Equal(t, base, th.tail.fullScans.Load(), "写入只增量同步")

	// 新的子 agent 转录：结构变化触发一次重新列目录并复制它
	require.NoError(t, os.WriteFile(filepath.Join(dir, "S", "task-2.jsonl"), []byte(`{"type":"message","id":"y"}`+"\n"), 0o644))
	require.Eventually(t, func() bool {
		cp.mu.Lock()
		defer cp.mu.Unlock()
		return cp.files[thread1]["S/task-2.jsonl"] != nil
	}, 10*time.Second, 10*time.Millisecond)
	assert.Greater(t, th.tail.fullScans.Load(), base)
}

// F13-02：追补积压（fork 后整文件、重连后从游标续传）按批发 entries.append，控制面每批一个事务、占着唯一的 DB 连接；
// 单批行数须封顶在约 100 行，让每批事务短到不阻塞其它读写。断言确定的批大小，不测耗时。
func TestReadBatchCapsLinesPerBatch(t *testing.T) {
	const total, limit = 1000, 100
	var b strings.Builder
	for i := range total {
		fmt.Fprintf(&b, `{"type":"message","id":"m%d","message":{"role":"user","content":"hi"}}`+"\n", i)
	}
	path := filepath.Join(t.TempDir(), "S.jsonl")
	require.NoError(t, os.WriteFile(path, []byte(b.String()), 0o644))
	fh, err := os.Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = fh.Close() })
	size, err := fh.Seek(0, io.SeekEnd)
	require.NoError(t, err)

	var off int64
	batches, lines := 0, 0
	for off < size {
		got, end, blocked, err := readBatch(fh, off, nil)
		require.NoError(t, err)
		require.Nil(t, blocked)
		require.NotEmpty(t, got)
		assert.LessOrEqual(t, len(got), limit, "单批行数超过上限")
		batches++
		lines += len(got)
		off = end
	}
	assert.Equal(t, total, lines, "所有行都被读出")
	assert.Equal(t, total/limit, batches, "1000 行按每批 100 行分批")
}

// entries.flush 答追平时，会话文件里已有的行都已经在控制面了；这台机器上没有的线程没有文件在读，也算追平。
func TestEntriesFlush(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	cp.ctlNow(t)
	const thread = "T-flush"
	dir := filepath.Join(rt.home, ".oryn", "threads", thread)
	require.NoError(t, os.MkdirAll(dir, 0o755))
	rt.thread(thread, dir)
	file := filepath.Join(dir, "2026-01-01_s.jsonl")
	var want []string
	for _, id := range []string{"aaaaaaaa", "bbbbbbbb", "cccccccc"} {
		want = append(want, `{"type":"message","id":"`+id+`"}`)
		require.NoError(t, os.WriteFile(file, []byte(strings.Join(want, "\n")+"\n"), 0o644))
		var res apigen.LinkCtlEntriesFlushResult
		require.NoError(t, cp.call(t, "entries.flush", apigen.LinkCtlEntriesFlushParams{ThreadID: thread}, &res))
		assert.True(t, res.Current)
		assert.Equal(t, want, cp.mainLines(thread))
	}
	var res apigen.LinkCtlEntriesFlushResult
	require.NoError(t, cp.call(t, "entries.flush", apigen.LinkCtlEntriesFlushParams{ThreadID: "T-none"}, &res))
	assert.True(t, res.Current)
}
