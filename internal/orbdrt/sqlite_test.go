package orbdrt

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func sqliteFixture(t *testing.T) (*Runtime, string) {
	t.Helper()
	rt := startRuntime(t, newFakeCP(t), nil)
	dir := filepath.Join(rt.home, "workspace", "data")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	setWorkdir(rt, dir)
	return rt, dir
}

func seedSQLite(t *testing.T, file, script string, args ...any) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", file)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	_, err = db.Exec(script, args...)
	require.NoError(t, err)
	return db
}

func sqliteGET(rt *Runtime, op string, q url.Values) *httptest.ResponseRecorder {
	return serveLocal(rt, httptest.NewRequest(http.MethodGet, "/fs/sqlite/"+op+"?"+q.Encode(), nil))
}

func TestSQLiteBrowse(t *testing.T) {
	rt, dir := sqliteFixture(t)
	file := filepath.Join(dir, "test.db")
	prefix := strings.Repeat("界", 1365)
	db := seedSQLite(t, file, `CREATE TABLE "a""b" (id INTEGER PRIMARY KEY, "x ""y" TEXT NOT NULL, data BLOB, n INTEGER);
		CREATE VIEW v AS SELECT * FROM "a""b";
		INSERT INTO "a""b" VALUES (1, 'a', NULL, NULL), (2, ?, zeroblob(2097152), 9223372036854775807), (3, 'z', X'', 1)`, prefix+"中")
	require.NoError(t, db.Close())
	// 文件名不能被当成 SQLite URI 选项。
	name := "x #&%3f%2f.db"
	require.NoError(t, os.Rename(file, filepath.Join(dir, name)))
	q := pathQ(name)
	res := sqliteGET(rt, "tables", q)
	require.Equal(t, 200, res.Code, res.Body.String())
	assert.JSONEq(t, `{"tables":["a\"b"]}`, res.Body.String())
	q.Set("table", `a"b`)
	res = sqliteGET(rt, "schema", q)
	require.Equal(t, 200, res.Code, res.Body.String())
	assert.JSONEq(t, `{"columns":[{"name":"id","type":"INTEGER","notNull":false,"primaryKey":1},
		{"name":"x \"y","type":"TEXT","notNull":true,"primaryKey":0},
		{"name":"data","type":"BLOB","notNull":false,"primaryKey":0},
		{"name":"n","type":"INTEGER","notNull":false,"primaryKey":0}]}`, res.Body.String())
	q.Set("limit", "1")
	q.Set("order", `x "y desc`)
	res = sqliteGET(rt, "rows", q)
	require.Equal(t, 200, res.Code, res.Body.String())
	require.Less(t, res.Body.Len(), 5000, "分页响应不能包含整库或 BLOB 内容")
	assert.JSONEq(t, `{"columns":["id","x \"y","data","n"],"rows":[["2","`+strings.Repeat("界", 1364)+`…","<BLOB 2097152 字节>","9223372036854775807"]],"hasMore":true}`, res.Body.String())
	q.Set("offset", "1")
	q.Set("limit", "500")
	res = sqliteGET(rt, "rows", q)
	assert.JSONEq(t, `{"columns":["id","x \"y","data","n"],"rows":[["3","z","<BLOB 0 字节>","1"],["1","a",null,null]],"hasMore":false}`, res.Body.String())
	q.Set("offset", "3")
	assert.JSONEq(t, `{"columns":["id","x \"y","data","n"],"rows":[],"hasMore":false}`, sqliteGET(rt, "rows", q).Body.String())
}

func TestSQLiteScopeAndValidation(t *testing.T) {
	rt, dir := sqliteFixture(t)
	file := filepath.Join(dir, "test.db")
	require.NoError(t, seedSQLite(t, file, `CREATE TABLE t(x); INSERT INTO t VALUES (1)`).Close())
	mount := rt.linkedMountDir("repo")
	require.NoError(t, os.MkdirAll(mount, 0o700))
	require.NoError(t, seedSQLite(t, filepath.Join(mount, "test.db"), `CREATE TABLE linked(x)`).Close())
	assert.JSONEq(t, `{"tables":["linked"]}`, sqliteGET(rt, "tables", url.Values{"path": {"test.db"}, "mount": {"repo"}}).Body.String())
	assert.JSONEq(t, `{"tables":["t"]}`, sqliteGET(rt, "tables", url.Values{"path": {file}, "root": {"~/workspace"}}).Body.String())
	for _, tc := range []struct {
		key, value, code string
		status           int
	}{
		{"table", `t"; DROP TABLE t;--`, "table_not_found", 404},
		{"order", "missing asc", "invalid_request", 400},
		{"order", "x asc, x desc", "invalid_request", 400},
		{"order", "x desc; SELECT 1", "invalid_request", 400},
		{"order", "x", "invalid_request", 400},
		{"limit", "0", "invalid_request", 400},
		{"limit", "501", "invalid_request", 400},
		{"offset", "-1", "invalid_request", 400},
		{"offset", "x", "invalid_request", 400},
		{"path", "../linked/repo/test.db", "invalid_path", 400},
		{"path", `..\linked\repo\test.db`, "invalid_path", 400},
		{"path", "~/workspace/linked/repo/test.db", "invalid_path", 400},
		{"path", "missing.db", "not_found", 404},
		{"mount", "../data", "invalid_request", 400},
		{"root", "~/../outside", "invalid_path", 400},
		{"sql", "SELECT 1", "invalid_request", 400},
	} {
		t.Run(tc.key+"="+tc.value, func(t *testing.T) {
			q := url.Values{"path": {"test.db"}, "table": {"t"}}
			q.Set(tc.key, tc.value)
			res := sqliteGET(rt, "rows", q)
			assert.Equal(t, tc.status, res.Code, res.Body.String())
			var body struct{ Code string }
			require.NoError(t, json.Unmarshal(res.Body.Bytes(), &body))
			assert.Equal(t, tc.code, body.Code)
		})
	}
	assert.NoFileExists(t, filepath.Join(dir, "missing.db"))
	assert.Equal(t, 400, sqliteGET(rt, "tables", url.Values{"root": {dir}, "mount": {"repo"}, "path": {"test.db"}}).Code)
	if err := os.Symlink(filepath.Join(mount, "test.db"), filepath.Join(dir, "escape.db")); err == nil {
		assert.Equal(t, 400, sqliteGET(rt, "tables", pathQ("escape.db")).Code)
	}
}

func TestSQLiteDoesNotChangeFiles(t *testing.T) {
	rt, dir := sqliteFixture(t)
	file := filepath.Join(dir, "test.db")
	db := seedSQLite(t, file, `PRAGMA journal_mode=WAL; CREATE TABLE t(v); INSERT INTO t VALUES ('wal')`)
	type stamp struct {
		Hash [32]byte
		Time time.Time
	}
	snapshot := func() map[string]stamp {
		state := make(map[string]stamp)
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		for _, e := range entries {
			b, err := os.ReadFile(filepath.Join(dir, e.Name()))
			require.NoError(t, err)
			info, err := e.Info()
			require.NoError(t, err)
			state[e.Name()] = stamp{sha256.Sum256(b), info.ModTime()}
		}
		return state
	}
	check := func() {
		t.Helper()
		before := snapshot()
		q := pathQ("test.db")
		assert.JSONEq(t, `{"tables":["t"]}`, sqliteGET(rt, "tables", q).Body.String())
		q.Set("table", "t")
		assert.Equal(t, 200, sqliteGET(rt, "schema", q).Code)
		assert.JSONEq(t, `{"columns":["v"],"rows":[["wal"]],"hasMore":false}`, sqliteGET(rt, "rows", q).Body.String())
		assert.Equal(t, before, snapshot())
	}
	require.FileExists(t, file+"-wal")
	check()
	require.NoError(t, db.Close())
	require.NoFileExists(t, file+"-wal")
	check()
	require.NoError(t, seedSQLite(t, file, `PRAGMA journal_mode=DELETE`).Close())
	check()
	require.NoError(t, os.WriteFile(file+"-journal", nil, 0o600))
	check()
	require.NoError(t, os.WriteFile(file+"-journal", []byte("hot"), 0o600))
	before := snapshot()
	assert.Equal(t, 409, sqliteGET(rt, "tables", pathQ("test.db")).Code)
	assert.Equal(t, before, snapshot())
}

func TestSQLiteQueryOnly(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "test.db")
	require.NoError(t, seedSQLite(t, file, `CREATE TABLE t(v)`).Close())
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	defer root.Close()
	files, err := inspectSQLite(root, "test.db")
	require.NoError(t, err)
	ctx := t.Context()
	_, err = files.query(ctx, func(conn *sql.Conn) (any, error) {
		var queryOnly int
		require.NoError(t, conn.QueryRowContext(ctx, "PRAGMA query_only").Scan(&queryOnly))
		require.Equal(t, 1, queryOnly)
		_, err := conn.ExecContext(ctx, "INSERT INTO t VALUES (1)")
		require.ErrorContains(t, err, "readonly")
		// 即使撤销 query_only，连接和 VFS 也必须拒绝写入。
		_, err = conn.ExecContext(ctx, "PRAGMA query_only=0")
		require.NoError(t, err)
		_, err = conn.ExecContext(ctx, "DROP TABLE t")
		require.ErrorContains(t, err, "readonly")
		return nil, nil
	})
	require.NoError(t, err)
}

func TestSQLiteQueryInterrupted(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, seedSQLite(t, filepath.Join(dir, "test.db"), `CREATE TABLE t(v)`).Close())
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	defer root.Close()
	files, err := inspectSQLite(root, "test.db")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = files.query(ctx, func(conn *sql.Conn) (any, error) {
		var n int
		err := conn.QueryRowContext(ctx, `WITH RECURSIVE seq(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM seq WHERE i<100000000) SELECT max(i) FROM seq`).Scan(&n)
		assert.ErrorIs(t, err, context.DeadlineExceeded)
		return nil, err
	})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Less(t, time.Since(start), 2*time.Second)
}

func TestSQLiteRequestCancellation(t *testing.T) {
	rt, dir := sqliteFixture(t)
	require.NoError(t, seedSQLite(t, filepath.Join(dir, "test.db"), `CREATE TABLE t(v)`).Close())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/fs/sqlite/rows?path=test.db&table=t", nil)
	res := serveLocal(rt, req)
	assert.Empty(t, res.Body.String(), "取消后不能再写入页面数据")
	assert.Equal(t, 200, sqliteGET(rt, "tables", pathQ("test.db")).Code)
}
