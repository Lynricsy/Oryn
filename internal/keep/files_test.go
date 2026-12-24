package keep

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/store/storetest"
)

const (
	thrA = "T-a"
	thrB = "T-b"
)

// fakeOrb 按 orbd 的约定应答 /keep/*。
type fakeOrb struct {
	mu    sync.Mutex
	files map[string]map[string]string // 线程 -> 路径 -> 内容
	mtime int64
	err   error
	// cut 让响应体发到一半断开；swap 让发出的内容与校验值不符（读的途中被改写）。
	cut, swap bool
	sent      int
	event     func(orbs.Event)
}

func (f *fakeOrb) Subscribe(fn func(orbs.Event)) { f.event = fn }

func (f *fakeOrb) put(thread, path, content string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.files[thread] == nil {
		f.files[thread] = map[string]string{}
	}
	f.files[thread][path] = content
	f.mtime++
}

func sumOf(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

func (f *fakeOrb) KeepCall(_ context.Context, _, path string, _ http.Header) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	u, _ := url.Parse(path)
	q := u.Query()
	files, ok := f.files[q.Get("thread")]
	if !ok {
		return nil, &orbs.OrbdError{Status: 404, Code: "not_found"}
	}
	h := http.Header{}
	if u.Path == "/keep/files" {
		list := apigen.OrbKeepFileList{Files: []apigen.OrbKeepFile{}}
		for p, c := range files {
			list.Files = append(list.Files, apigen.OrbKeepFile{Path: p, Size: int64(len(c)), MtimeMs: f.mtime})
		}
		b, _ := json.Marshal(list)
		return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(bytes.NewReader(b))}, nil
	}
	c := files[q.Get("path")]
	from, _ := strconv.Atoi(q.Get("from"))
	if from > len(c) || sumOf(c[:from]) != q.Get("sum") {
		from = 0
	}
	h.Set(orbs.KeepSumHeader, sumOf(c))
	h.Set(orbs.KeepPartSumHeader, sumOf(c[from:]))
	h.Set(orbs.KeepFromHeader, strconv.Itoa(from))
	h.Set(orbs.KeepSizeHeader, strconv.Itoa(len(c)))
	body := c[from:]
	if f.swap {
		body = strings.ToUpper(body)
	}
	var r io.Reader = strings.NewReader(body)
	if f.cut {
		r = io.MultiReader(strings.NewReader(body[:len(body)/2]), errReader{})
	}
	return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(&countReader{f: f, r: r})}, nil
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("link closed") }

type countReader struct {
	f *fakeOrb
	r io.Reader
}

func (c *countReader) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	c.f.sent += n
	return n, err
}

type env struct {
	*Service
	t    *testing.T
	dir  string
	st   *store.Store
	orb  *fakeOrb
	free int64
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, dir: t.TempDir(), orb: &fakeOrb{files: map[string]map[string]string{}}, free: 1 << 40}
	e.st = storetest.Open(t, t.Context(), e.dir)
	t.Cleanup(func() { _ = e.st.Close() })
	box, err := secrets.New(bytes.Repeat([]byte{7}, 32))
	require.NoError(t, err)
	e.exec(`INSERT INTO providers (id, name, token_hash, created_at) VALUES ('local', 'local', 'h', 1)`)
	require.NoError(t, e.st.Q.CreateOrb(t.Context(), db.CreateOrbParams{ID: "orb-1", TokenHash: "h", Type: "small", State: "ready", CreatedAt: 1, ProviderID: "local"}))
	for _, id := range []string{thrA, thrB} {
		e.exec(`INSERT INTO threads (id, orb_id, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind)
			VALUES (?, 'orb-1', 'auto', 'idle', 0, '/a', 1, 1, 'work')`, id)
	}
	e.Service = New(Config{DataDir: e.dir, Box: box, DiskFree: func() (int64, error) { return e.free, nil }, MinFree: func() int64 { return 1 << 30 }}, e.st, e.orb)
	return e
}

func (e *env) exec(q string, args ...any) {
	e.t.Helper()
	_, err := e.st.DB.ExecContext(context.Background(), q, args...)
	require.NoError(e.t, err)
}

func (e *env) count(q string) (n int) {
	e.t.Helper()
	require.NoError(e.t, e.st.DB.QueryRowContext(context.Background(), q).Scan(&n))
	return n
}

func (e *env) read(thread, path string) string {
	e.t.Helper()
	_, r, err := e.Open(e.t.Context(), thread, path)
	require.NoError(e.t, err)
	defer r.Close()
	b, err := io.ReadAll(r)
	require.NoError(e.t, err)
	return string(b)
}

func (e *env) onDisk() []string {
	e.t.Helper()
	ents, err := os.ReadDir(filepath.Join(e.dir, DirName))
	if !errors.Is(err, os.ErrNotExist) {
		require.NoError(e.t, err)
	}
	var out []string
	for _, x := range ents {
		out = append(out, x.Name())
	}
	return out
}

// 传到一半断开、读的途中被改写、磁盘不够：都算没存好，上一份原样留着，不留半份。
func TestFailedSyncKeepsPreviousCopy(t *testing.T) {
	e := newEnv(t)
	first, second := strings.Repeat("first ", 40<<10), strings.Repeat("second ", 40<<10)
	e.orb.put(thrA, "s/local/a.md", first)
	require.NoError(t, e.sync(t.Context(), thrA, &job{}))
	kept := e.onDisk()
	require.Len(t, kept, 1)
	e.orb.put(thrA, "s/local/a.md", second)
	for name, set := range map[string]func(on bool){
		"断开":  func(on bool) { e.orb.cut = on },
		"改写":  func(on bool) { e.orb.swap = on },
		"磁盘满": func(on bool) { e.free = map[bool]int64{true: 1 << 30, false: 1 << 40}[on] },
	} {
		set(true)
		require.Error(t, e.sync(t.Context(), thrA, &job{}), name)
		set(false)
		assert.Equal(t, first, e.read(thrA, "s/local/a.md"), name)
		assert.Equal(t, kept, e.onDisk(), name)
	}
	require.NoError(t, e.sync(t.Context(), thrA, &job{}))
	assert.Equal(t, second, e.read(thrA, "s/local/a.md"))
}

// 写好文件、没来得及登记就被杀掉的，与换下来的旧内容，都由清理收走；在用的不动。
func TestSweepRemovesUnregistered(t *testing.T) {
	e := newEnv(t)
	e.orb.put(thrA, "s/local/a.md", strings.Repeat("old ", 40<<10))
	require.NoError(t, e.sync(t.Context(), thrA, &job{}))
	e.orb.put(thrA, "s/local/a.md", strings.Repeat("new ", 40<<10))
	require.NoError(t, e.sync(t.Context(), thrA, &job{}))
	_, err := e.blobs.put(strings.NewReader(strings.Repeat("x", inlineMax+1)))
	require.NoError(t, err)
	require.Len(t, e.onDisk(), 3)
	require.NoError(t, e.blobs.sweep(t.Context(), time.Now()))
	assert.Len(t, e.onDisk(), 3, "刚写的可能还没提交")
	require.NoError(t, e.blobs.sweep(t.Context(), time.Now().Add(2*orphanAge)))
	assert.Len(t, e.onDisk(), 1)
	assert.True(t, strings.HasPrefix(e.read(thrA, "s/local/a.md"), "new "))
}

// 分叉出来的线程带着同样的文件：不重传、不重存；删掉来源后仍读得到，两个都删掉后不留内容。
func TestSameContentIsShared(t *testing.T) {
	e := newEnv(t)
	body := strings.Repeat("plan ", 100)
	e.orb.put(thrA, "s1/local/a.md", body)
	require.NoError(t, e.sync(t.Context(), thrA, &job{}))
	sent := e.orb.sent
	e.orb.put(thrB, "s2/local/a.md", body)
	require.NoError(t, e.sync(t.Context(), thrB, &job{}))
	assert.Equal(t, sent, e.orb.sent)
	assert.Equal(t, 1, e.count("SELECT COUNT(*) FROM kept_blobs"))
	e.exec("DELETE FROM threads WHERE id = ?", thrA)
	assert.Equal(t, body, e.read(thrB, "s2/local/a.md"))
	e.exec("DELETE FROM threads WHERE id = ?", thrB)
	assert.Equal(t, 0, e.count("SELECT COUNT(*) FROM kept_blobs"))
}

// 存不成时如实标出原因：连不上的等 orb 连上，其它的自己重试；存好后标记消失。
func TestPendingUntilSaved(t *testing.T) {
	for name, c := range map[string]struct {
		err    error
		reason apigen.SessionFilesPending
		linkUp bool
	}{
		"连不上":  {orbs.ErrOrbNotReady, "unreachable", true},
		"镜像太旧": {orbs.ErrOrbdOutdated, "outdated", true},
		"出错":   {errors.New("boom"), "failed", false},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			synctest.Test(t, func(t *testing.T) {
				ctx, stop := context.WithCancel(context.Background())
				done := make(chan struct{})
				go func() { defer close(done); e.Run(ctx) }()
				defer func() { stop(); <-done }()
				e.orb.put(thrA, "s/local/a.md", "x")
				e.orb.mu.Lock()
				e.orb.err = c.err
				e.orb.mu.Unlock()
				e.Mark(thrA)
				time.Sleep(2 * time.Second)
				synctest.Wait()
				got, err := e.Status(ctx, thrA)
				require.NoError(t, err)
				require.NotNil(t, got.Pending)
				assert.Equal(t, c.reason, *got.Pending)

				e.orb.mu.Lock()
				e.orb.err = nil
				e.orb.mu.Unlock()
				if c.linkUp {
					e.orb.event(orbs.Event{Kind: orbs.EventLinkUp, OrbID: "orb-1"})
				}
				time.Sleep(10 * time.Second)
				synctest.Wait()
				got, err = e.Status(ctx, thrA)
				require.NoError(t, err)
				assert.Nil(t, got.Pending)
				assert.Equal(t, 1, got.Files)
			})
		})
	}
}

// 同一轮里来源也在变：互换内容、来源同时被改写或删掉，每个文件都要读回自己的内容。大小两种内容分别放在库里与文件里。
func TestSharedSourceChangesInSameRound(t *testing.T) {
	for size, n := range map[string]int{"库里": 1, "文件里": 40 << 10} {
		one, two, three := strings.Repeat("one ", n), strings.Repeat("two ", n), strings.Repeat("three ", n)
		for name, next := range map[string]map[string]string{
			"互换":      {"a": two, "b": one},
			"来源被改写":   {"a": two, "b": three},
			"来源被删掉":   {"a": two},
			"两份都来自一份": {"a": two, "b": three, "c": two},
			"轮换":      {"a": two, "b": three, "c": one},
		} {
			t.Run(size+name, func(t *testing.T) {
				e := newEnv(t)
				e.orb.put(thrA, "a", one)
				e.orb.put(thrA, "b", two)
				require.NoError(t, e.sync(t.Context(), thrA, &job{}))
				e.orb.files[thrA] = map[string]string{}
				for p, c := range next {
					e.orb.put(thrA, p, c)
				}
				require.NoError(t, e.sync(t.Context(), thrA, &job{}))
				rows, err := e.st.Reader().ListKeptFiles(t.Context(), thrA)
				require.NoError(t, err)
				require.Len(t, rows, len(next))
				for _, r := range rows {
					got := e.read(thrA, r.Path)
					assert.True(t, next[r.Path] == got, "%s 读回了别的内容", r.Path)
					assert.Equal(t, r.Sha256, sumOf(got), r.Path)
				}
				assert.Zero(t, e.count("SELECT COUNT(*) FROM kept_blobs WHERE id NOT IN (SELECT blob_id FROM kept_file_parts)"), "没有多余的块")
			})
		}
	}
}

// 取文件与提交之间，另一条线程的来源被改写：不接错的内容，这一轮算没存好，下一轮重新取。
func TestSharedSourceChangesBeforeCommit(t *testing.T) {
	e := newEnv(t)
	e.orb.put(thrA, "a", "same")
	require.NoError(t, e.sync(t.Context(), thrA, &job{}))
	f := apigen.OrbKeepFile{Path: "b", Size: 4, MtimeMs: 1}
	e.orb.put(thrB, "b", "same")
	c, err := e.fetch(t.Context(), "orb-1", thrB, f, nil)
	require.NoError(t, err)
	require.NotNil(t, c.from)
	e.orb.put(thrA, "a", "else")
	require.NoError(t, e.sync(t.Context(), thrA, &job{}))
	require.Error(t, e.commit(t.Context(), []change{c}))
	assert.Zero(t, e.count("SELECT COUNT(*) FROM kept_files WHERE thread_id = 'T-b'"))
	require.NoError(t, e.sync(t.Context(), thrB, &job{}))
	assert.Equal(t, "same", e.read(thrB, "b"))
}

// 只恢复了数据库、内容文件不在：如实说内容不在，不打开错的，也不把坏的共用给别的文件；环境还在时重新取回。
func TestMissingContentIsReportedAndSavedAgain(t *testing.T) {
	e := newEnv(t)
	big := strings.Repeat("big ", 40<<10)
	e.orb.put(thrA, "big", big)
	e.orb.put(thrA, "small", "small")
	require.NoError(t, e.sync(t.Context(), thrA, &job{}))
	for _, f := range e.onDisk() {
		require.NoError(t, os.Remove(filepath.Join(e.dir, DirName, f)))
	}
	_, _, err := e.Open(t.Context(), thrA, "big")
	require.ErrorIs(t, err, ErrMissing)
	assert.Equal(t, "small", e.read(thrA, "small"))
	st, err := e.Status(t.Context(), thrA)
	require.NoError(t, err)
	assert.Equal(t, 2, st.Files)
	require.NotNil(t, st.Missing)
	assert.Equal(t, 1, *st.Missing)
	var back []string
	require.NoError(t, e.Each(t.Context(), thrA, func(p string, _ int64, _ time.Time, _ io.Reader) error { back = append(back, p); return nil }))
	assert.Equal(t, []string{"small"}, back)

	e.orb.put(thrB, "copy", big)
	require.NoError(t, e.sync(t.Context(), thrB, &job{}))
	assert.True(t, big == e.read(thrB, "copy"))

	require.NoError(t, e.sync(t.Context(), thrA, &job{}))
	assert.True(t, big == e.read(thrA, "big"))
	st, err = e.Status(t.Context(), thrA)
	require.NoError(t, err)
	assert.Nil(t, st.Missing)
}
