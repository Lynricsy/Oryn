package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// openWALDB 用生产的写连接串建一个只有一张表的库，不带后台 checkpoint。
func openWALDB(t *testing.T) (conn *sql.DB, path string) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "x.db")
	conn, err := sql.Open("sqlite", writeDSN(path))
	require.NoError(t, err)
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = conn.Close() })
	_, err = conn.Exec(`CREATE TABLE t (b BLOB)`)
	require.NoError(t, err)
	return conn, path
}

// writePages 逐条提交，让 WAL 至少增加 n 页。
func writePages(t *testing.T, conn *sql.DB, n int) {
	t.Helper()
	const perCommit = 256
	for range (n + perCommit - 1) / perCommit {
		_, err := conn.Exec(`INSERT INTO t VALUES (zeroblob(?))`, perCommit*4096)
		require.NoError(t, err)
	}
}

func walState(t *testing.T, conn *sql.DB) (pages, done int) {
	t.Helper()
	pages, done, err := walCheckpoint(context.Background(), conn, "NOOP")
	require.NoError(t, err)
	return pages, done
}

// 写连接的提交不顺带 checkpoint（否则磁盘停顿时全部写入都等它的 fsync），直到兜底上限才自己写回。
func TestWriterLeavesCheckpointToBackground(t *testing.T) {
	conn, _ := openWALDB(t)
	writePages(t, conn, 2*checkpointPages)
	pages, done := walState(t, conn)
	assert.Greater(t, pages, checkpointPages)
	assert.Zero(t, done, "提交时没有写回")

	writePages(t, conn, writerCheckpointPages)
	pages, _ = walState(t, conn)
	assert.Less(t, pages, writerCheckpointPages, "没有后台写回时由写连接兜底，WAL 已从头复用")
}

// 后台写回：WAL 不够长时不动；够长后全部写回，下一次写入从头复用 WAL，内容不丢。
func TestCheckpointerStep(t *testing.T) {
	ctx := context.Background()
	conn, path := openWALDB(t)
	c, err := startCheckpointer(path, time.Hour) // 只手动调用 step
	require.NoError(t, err)
	defer func() { require.NoError(t, c.close()) }()

	writePages(t, conn, checkpointPages/2)
	require.NoError(t, c.step(ctx))
	_, done := walState(t, conn)
	assert.Zero(t, done)

	// 有人在读旧快照时只能写回一部分，读完后接着写回
	reader, err := sql.Open("sqlite", readDSN(path))
	require.NoError(t, err)
	defer reader.Close()
	tx, err := reader.BeginTx(ctx, nil)
	require.NoError(t, err)
	var before int
	require.NoError(t, tx.QueryRow(`SELECT count(*) FROM t`).Scan(&before))
	writePages(t, conn, checkpointPages)
	require.NoError(t, c.step(ctx))
	pages, done := walState(t, conn)
	assert.Positive(t, done)
	assert.Less(t, done, pages)
	require.NoError(t, tx.Rollback())

	require.NoError(t, c.step(ctx))
	pages, done = walState(t, conn)
	assert.Equal(t, pages, done)

	writePages(t, conn, 1)
	pages, _ = walState(t, conn)
	assert.Less(t, pages, checkpointPages, "从头复用 WAL")
	var after int
	require.NoError(t, conn.QueryRow(`SELECT count(*) FROM t WHERE length(b) > 0`).Scan(&after))
	assert.Greater(t, after, before)
}

// 写回正在进行时关闭不会卡住，已提交的内容重新打开后都在。
func TestCheckpointerClose(t *testing.T) {
	conn, path := openWALDB(t)
	c, err := startCheckpointer(path, time.Millisecond)
	require.NoError(t, err)
	writePages(t, conn, 3*checkpointPages)
	var want int
	require.NoError(t, conn.QueryRow(`SELECT count(*) FROM t`).Scan(&want))
	require.NoError(t, c.close())
	require.NoError(t, conn.Close())

	re, err := sql.Open("sqlite", writeDSN(path))
	require.NoError(t, err)
	defer re.Close()
	var got int
	require.NoError(t, re.QueryRow(`SELECT count(*) FROM t`).Scan(&got))
	assert.Equal(t, want, got)
	var ok string
	require.NoError(t, re.QueryRow(`PRAGMA integrity_check`).Scan(&ok))
	assert.Equal(t, "ok", ok)
}
