package orbdrt

import (
	"os"
	"path/filepath"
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
