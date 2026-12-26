package server

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 磁盘停顿时别的 omp 一直锁着 agent.db：真实 Core 每次启动都以 SQLITE_BUSY 退出，超过崩溃的 3 次重启也接着试；锁放开后不用
// 主人动手就起来，排着的消息按顺序各执行一次。
func TestE2EAgentDBLockedRealOmp(t *testing.T) {
	r := newResendRig(t)
	require.NoError(t, os.WriteFile(r.hld, nil, 0o600)) // 先不让 omp 启动，把库锁上
	r.create()
	var home string
	require.Eventually(t, func() bool {
		row := r.threadRow(r.id)
		if row.OrbID == nil {
			return false
		}
		home = r.drv.HomeDir(*row.OrbID)
		_, err := os.Stat(filepath.Join(home, ".oryn", "threads", r.id))
		return err == nil
	}, 60*time.Second, 10*time.Millisecond)
	dir := filepath.Join(home, ".omp", "agent")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	db, err := sql.Open("sqlite", filepath.Join(dir, "agent.db"))
	require.NoError(t, err)
	defer db.Close()
	conn, err := db.Conn(context.Background())
	require.NoError(t, err)
	_, err = conn.ExecContext(context.Background(), "BEGIN EXCLUSIVE")
	require.NoError(t, err)
	r.send("prompt", "locked-key-1", "RUN-locked")
	close(r.llm.gate("locked"))
	require.NoError(t, os.Remove(r.hld))

	seen := map[string]bool{} // 每次启动的进程号
	require.Eventually(t, func() bool {
		if b, err := os.ReadFile(r.pid); err == nil {
			seen[string(b)] = true
		}
		assert.NotEqual(t, "error", r.threadRow(r.id).State, "还在重试，不能报错")
		return len(seen) > 5
	}, 120*time.Second, 20*time.Millisecond, "没有一直重试")
	_, err = conn.ExecContext(context.Background(), "ROLLBACK")
	require.NoError(t, err)
	require.NoError(t, conn.Close())

	require.Eventually(t, func() bool { return r.count("locked") > 0 }, 90*time.Second, 20*time.Millisecond, "锁放开后没有自己起来")
	r.idle(r.id)
	assert.Equal(t, 1, r.count("locked"))
	texts := r.userTexts(r.id)
	require.Len(t, texts, 2)
	assert.Equal(t, "hi", texts[0])
}
