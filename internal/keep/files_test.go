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
	"github.com/Lynricsy/Oryn/internal/threads"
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
	code      fakeCode
	// lie 是路径 -> 谎报的整份校验值；onFile 在每次取文件时调用。
	lie    map[string]string
	onFile func(path string)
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

func (f *fakeOrb) del(thread, path string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.files[thread], path)
}

func sumOf(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

func (f *fakeOrb) KeepCall(_ context.Context, _, path string, hd http.Header) (*http.Response, error) {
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
		all, _ := json.Marshal(files) // 按路径排好序
		h.Set("ETag", sumOf(string(all)))
		if hd.Get("If-None-Match") == h.Get("ETag") {
			return &http.Response{StatusCode: 304, Header: h, Body: http.NoBody}, nil
		}
		return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(bytes.NewReader(b))}, nil
	}
	c := files[q.Get("path")]
	from, _ := strconv.Atoi(q.Get("from"))
	if from > len(c) || sumOf(c[:from]) != q.Get("sum") {
		from = 0
	}
	h.Set(orbs.KeepSumHeader, sumOf(c))
	if v := f.lie[q.Get("path")]; v != "" {
		h.Set(orbs.KeepSumHeader, v)
	}
	if f.onFile != nil {
		f.onFile(q.Get("path"))
	}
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
	t          *testing.T
	dir        string
	st         *store.Store
	orb        *fakeOrb
	free, size int64
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, dir: t.TempDir(), orb: &fakeOrb{files: map[string]map[string]string{}}, free: 1 << 40, size: 1 << 40}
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
	e.Service = New(Config{DataDir: e.dir, Box: box, DiskSize: func() (int64, error) { return e.size, nil }, DiskFree: func() (int64, error) { return e.free, nil }, MinFree: func() int64 { return 1 << 30 }}, e.st, e.orb)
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
	require.NoError(t, e.syncFiles(t.Context(), thrA))
	kept := e.onDisk()
	require.Len(t, kept, 1)
	e.orb.put(thrA, "s/local/a.md", second)
	for name, set := range map[string]func(on bool){
		"断开":  func(on bool) { e.orb.cut = on },
		"改写":  func(on bool) { e.orb.swap = on },
		"磁盘满": func(on bool) { e.free = map[bool]int64{true: 1 << 30, false: 1 << 40}[on] },
	} {
		set(true)
		require.Error(t, e.syncFiles(t.Context(), thrA), name)
		set(false)
		assert.Equal(t, first, e.read(thrA, "s/local/a.md"), name)
		assert.Equal(t, kept, e.onDisk(), name)
	}
	require.NoError(t, e.syncFiles(t.Context(), thrA))
	assert.Equal(t, second, e.read(thrA, "s/local/a.md"))
}

// 全部留存合计到了数据盘的十分之一就不再存大的，放得下的小文件照样存；腾出空间后补上。
func TestQuotaSkipsOnlyWhatDoesNotFit(t *testing.T) {
	e := newEnv(t)
	e.size = 1 << 20
	big := strings.Repeat("x", 200<<10)
	e.orb.put(thrA, "s/local/a-big.md", big)
	e.orb.put(thrA, "s/local/b-small.md", "small")
	require.ErrorIs(t, e.syncFiles(t.Context(), thrA), errQuota)
	assert.False(t, e.files.once(t.Context(), thrA, &job{}))
	st, err := e.Status(t.Context(), thrA)
	require.NoError(t, err)
	assert.EqualValues(t, "quota", *st.Pending)
	assert.Equal(t, "small", e.read(thrA, "s/local/b-small.md"))
	_, _, err = e.Open(t.Context(), thrA, "s/local/a-big.md")
	require.ErrorIs(t, err, ErrNotFound)
	e.size = 1 << 30
	require.NoError(t, e.syncFiles(t.Context(), thrA))
	assert.Equal(t, big, e.read(thrA, "s/local/a-big.md"))

	// 占着总量的旧文件删了，换成别的：先清掉旧的，重试就放得下
	e.size = 2 << 20
	e.orb.del(thrA, "s/local/a-big.md")
	other := strings.Repeat("y", 199<<10)
	e.orb.put(thrA, "s/local/c-other.md", other)
	require.ErrorIs(t, e.syncFiles(t.Context(), thrA), errQuota)
	require.NoError(t, e.syncFiles(t.Context(), thrA))
	assert.Equal(t, other, e.read(thrA, "s/local/c-other.md"))
}

// 多出来的文件存了一半失败，随后又都删了：清单变回上次存好的样子，也不能当成没变过。
func TestListBackToPreviousStillCleansUp(t *testing.T) {
	e := newEnv(t)
	e.orb.put(thrA, "s/local/a.md", "a")
	require.NoError(t, e.syncFiles(t.Context(), thrA))
	e.orb.put(thrA, "s/local/b.md", "b")
	e.orb.put(thrA, "s/local/c.md", strings.Repeat("c", 200<<10))
	e.size = 1 << 20
	require.ErrorIs(t, e.syncFiles(t.Context(), thrA), errQuota)
	e.orb.del(thrA, "s/local/b.md")
	e.orb.del(thrA, "s/local/c.md")
	require.NoError(t, e.syncFiles(t.Context(), thrA))
	st, err := e.Status(t.Context(), thrA)
	require.NoError(t, err)
	assert.Equal(t, 1, st.Files)
}

// 从任意位置读，跨过几段也对。
func TestOpenSeeks(t *testing.T) {
	e := newEnv(t)
	want := ""
	for _, part := range []string{"one-", strings.Repeat("0123456789", 20<<10), "-three"} {
		want += part
		e.orb.put(thrA, "s/changes.jsonl", want)
		require.NoError(t, e.syncFiles(t.Context(), thrA))
	}
	_, r, err := e.Open(t.Context(), thrA, "s/changes.jsonl")
	require.NoError(t, err)
	defer r.Close()
	for _, at := range []int64{int64(len(want)) - 3, 2, 4, 150 << 10, 0, int64(len(want))} {
		_, err := r.Seek(at, io.SeekStart)
		require.NoError(t, err)
		got, err := io.ReadAll(r)
		require.NoError(t, err)
		assert.True(t, want[at:] == string(got), "从 %d 起", at)
	}
}

// 写好文件、没来得及登记就被杀掉的，与换下来的旧内容，都由清理收走；在用的不动。
func TestSweepRemovesUnregistered(t *testing.T) {
	e := newEnv(t)
	e.orb.put(thrA, "s/local/a.md", strings.Repeat("old ", 40<<10))
	require.NoError(t, e.syncFiles(t.Context(), thrA))
	e.orb.put(thrA, "s/local/a.md", strings.Repeat("new ", 40<<10))
	require.NoError(t, e.syncFiles(t.Context(), thrA))
	_, err := e.blobs.put(t.Context(), strings.NewReader(strings.Repeat("x", inlineMax+1)))
	e.blobs.held.Clear() // 进程在登记之前没了
	require.NoError(t, err)
	require.Len(t, e.onDisk(), 3)
	require.NoError(t, e.blobs.sweep(t.Context(), time.Now()))
	assert.Len(t, e.onDisk(), 3, "刚写的可能还没提交")
	require.NoError(t, e.blobs.sweep(t.Context(), time.Now().Add(2*orphanAge)))
	assert.Len(t, e.onDisk(), 1)
	assert.True(t, strings.HasPrefix(e.read(thrA, "s/local/a.md"), "new "))
}

// 分叉出来的线程带着同样的文件：不重存；删掉来源后仍读得到，两个都删掉后不留内容。
func TestSameContentIsShared(t *testing.T) {
	e := newEnv(t)
	body := strings.Repeat("plan ", 100)
	e.orb.put(thrA, "s1/local/a.md", body)
	require.NoError(t, e.syncFiles(t.Context(), thrA))
	e.orb.put(thrB, "s2/local/a.md", body)
	require.NoError(t, e.syncFiles(t.Context(), thrB))
	assert.Equal(t, 1, e.count("SELECT COUNT(*) FROM kept_blobs"))
	e.exec("DELETE FROM threads WHERE id = ?", thrA)
	assert.Equal(t, body, e.read(thrB, "s2/local/a.md"))
	e.exec("DELETE FROM threads WHERE id = ?", thrB)
	assert.Equal(t, 0, e.count("SELECT COUNT(*) FROM kept_blobs"))
}

func TestTurnQueuesCodeUntilStop(t *testing.T) {
	for _, stopped := range []bool{false, true} {
		e := newEnv(t)
		if stopped {
			// Run 先停文件队列，再停代码队列。夹在两者之间的回合结束通知不能再启动查询。
			e.files.stop()
		}
		e.StateChanged(threads.StateEvent{ThreadID: thrA, Prev: threads.StateWorking, State: threads.StateIdle})
		e.files.wg.Wait()
		assert.Equal(t, !stopped, e.code.busy("orb-1"), "文件队列已停=%t", stopped)
	}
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
				e.files.mark(thrA)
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
				require.NoError(t, e.syncFiles(t.Context(), thrA))
				e.orb.files[thrA] = map[string]string{}
				for p, c := range next {
					e.orb.put(thrA, p, c)
				}
				require.NoError(t, e.syncFiles(t.Context(), thrA))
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
	require.NoError(t, e.syncFiles(t.Context(), thrA))
	f := apigen.OrbKeepFile{Path: "b", Size: 4, MtimeMs: 1}
	e.orb.put(thrB, "b", "same")
	c, err := e.fetch(t.Context(), "orb-1", thrB, f, nil)
	require.NoError(t, err)
	require.NotNil(t, c.from)
	e.orb.put(thrA, "a", "else")
	require.NoError(t, e.syncFiles(t.Context(), thrA))
	require.Error(t, e.commit(t.Context(), []change{c}))
	assert.Zero(t, e.count("SELECT COUNT(*) FROM kept_files WHERE thread_id = 'T-b'"))
	require.NoError(t, e.syncFiles(t.Context(), thrB))
	assert.Equal(t, "same", e.read(thrB, "b"))
}

// 只恢复了数据库、内容文件不在：如实说内容不在，不打开错的，也不把坏的共用给别的文件；环境还在时重新取回。
func TestMissingContentIsReportedAndSavedAgain(t *testing.T) {
	e := newEnv(t)
	big := strings.Repeat("big ", 40<<10)
	e.orb.put(thrA, "big", big)
	e.orb.put(thrA, "small", "small")
	require.NoError(t, e.syncFiles(t.Context(), thrA))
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
	back, skipped := e.each(thrA)
	assert.Equal(t, map[string]string{"small": "small"}, back)
	assert.Equal(t, []string{"big"}, skipped)

	e.orb.put(thrB, "copy", big)
	require.NoError(t, e.syncFiles(t.Context(), thrB))
	assert.True(t, big == e.read(thrB, "copy"))

	clear(e.tags) // 换过数据目录，控制面重启过
	require.NoError(t, e.syncFiles(t.Context(), thrA))
	assert.True(t, big == e.read(thrA, "big"))
	st, err = e.Status(t.Context(), thrA)
	require.NoError(t, err)
	assert.Nil(t, st.Missing)
}

// each 按写回新环境的方式读出一个线程的全部留存。
func (e *env) each(thread string) (got map[string]string, skipped []string) {
	e.t.Helper()
	got = map[string]string{}
	skipped, err := e.Each(e.t.Context(), thread, func(p string, size int64, _ time.Time, r io.Reader) error {
		b, err := io.ReadAll(r)
		assert.Len(e.t, b, int(size))
		got[p] = string(b)
		return err
	})
	require.NoError(e.t, err)
	return got, skipped
}

// damage 改坏一份留存的密文：大的在文件里，小的在库里。
func (e *env) damage(thread, path string) {
	e.t.Helper()
	var id string
	var sealed []byte
	require.NoError(e.t, e.st.DB.QueryRowContext(e.t.Context(), `SELECT b.id, b.sealed FROM kept_file_parts AS p JOIN kept_blobs AS b ON b.id = p.blob_id
		WHERE p.thread_id = ? AND p.path = ? ORDER BY p.n LIMIT 1`, thread, path).Scan(&id, &sealed))
	if sealed != nil {
		sealed[len(sealed)/2] ^= 1
		e.exec("UPDATE kept_blobs SET sealed = ? WHERE id = ?", sealed, id)
		return
	}
	f := filepath.Join(e.dir, DirName, id)
	b, err := os.ReadFile(f)
	require.NoError(e.t, err)
	b[len(b)/2] ^= 1
	require.NoError(e.t, os.WriteFile(f, b, 0o600))
}

// 校验值是环境报的，不能当真：报出别的线程那份的校验值，拿不到它的内容；追加时谎报整份的，也不能让别的线程日后共用到它。
func TestLyingChecksum(t *testing.T) {
	secret := strings.Repeat("A 的内容", 40)
	fake := strings.Repeat("B 的内容", 40)
	require.Len(t, fake, len(secret))
	t.Run("整份", func(t *testing.T) {
		e := newEnv(t)
		e.orb.put(thrA, "a", secret)
		require.NoError(t, e.syncFiles(t.Context(), thrA))
		e.orb.put(thrB, "b", fake)
		e.orb.lie = map[string]string{"b": sumOf(secret)}
		require.Error(t, e.syncFiles(t.Context(), thrB))
		assert.Zero(t, e.count("SELECT COUNT(*) FROM kept_files WHERE thread_id = '"+thrB+"'"))
	})
	t.Run("追加", func(t *testing.T) {
		e := newEnv(t)
		half := len(fake) / 2
		e.orb.put(thrB, "b", fake[:half])
		require.NoError(t, e.syncFiles(t.Context(), thrB))
		e.orb.put(thrB, "b", fake)
		e.orb.lie = map[string]string{"b": sumOf(secret)}
		require.Error(t, e.syncFiles(t.Context(), thrB))
		assert.Equal(t, fake[:half], e.read(thrB, "b"), "上一份不变")
		e.orb.put(thrA, "a", secret)
		require.NoError(t, e.syncFiles(t.Context(), thrA))
		assert.Equal(t, secret, e.read(thrA, "a"))
	})
}

// 一份留存损坏：不给出错的内容，不拦着其余的写回；页面列得出是哪一份，换到新环境后也还列着；环境还在时整份重新取回。
func TestDamagedCopy(t *testing.T) {
	for name, n := range map[string]int{"库里": 1, "文件里": 40 << 10} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			body := strings.Repeat("bad ", n)
			e.orb.put(thrA, "s/local/bad.md", body)
			e.orb.put(thrA, "s/local/good.md", "good")
			require.NoError(t, e.syncFiles(t.Context(), thrA))
			e.damage(thrA, "s/local/bad.md")

			_, _, err := e.Open(t.Context(), thrA, "s/local/bad.md")
			require.ErrorIs(t, err, ErrMissing)
			got, skipped := e.each(thrA)
			assert.Equal(t, map[string]string{"s/local/good.md": "good"}, got)
			assert.Equal(t, []string{"s/local/bad.md"}, skipped)
			list := func() []string {
				st, err := e.Status(t.Context(), thrA)
				require.NoError(t, err)
				return st.MissingPaths
			}
			assert.Equal(t, []string{"s/local/bad.md"}, list())

			// 别的线程有同样内容：不共用坏的这份
			e.orb.put(thrB, "copy", body)
			require.NoError(t, e.syncFiles(t.Context(), thrB))
			assert.True(t, body == e.read(thrB, "copy"))

			// 新环境里没有它：登记留着，页面照样列出
			e.orb.files[thrA] = map[string]string{"s/local/good.md": "good"}
			require.NoError(t, e.syncFiles(t.Context(), thrA))
			assert.Equal(t, []string{"s/local/bad.md"}, list())

			e.orb.put(thrA, "s/local/bad.md", body)
			require.NoError(t, e.syncFiles(t.Context(), thrA))
			assert.Empty(t, list())
			assert.True(t, body == e.read(thrA, "s/local/bad.md"))
		})
	}
}

// 已存的前半损坏后又追加：整份重新取，不把新的接在坏的后面。
func TestAppendToDamagedCopy(t *testing.T) {
	e := newEnv(t)
	e.orb.put(thrA, "log", "first ")
	require.NoError(t, e.syncFiles(t.Context(), thrA))
	e.damage(thrA, "log")
	e.orb.put(thrA, "log", "first second")
	require.NoError(t, e.syncFiles(t.Context(), thrA))
	assert.Equal(t, "first second", e.read(thrA, "log"))
}

// 首次留存很多大文件要很久：每个大文件收完就登记；还没登记的，清理时也不删。
func TestLongFirstSync(t *testing.T) {
	e := newEnv(t)
	body := strings.Repeat("x", batchBytes)
	e.orb.put(thrA, "1", body+"1")
	e.orb.put(thrA, "2", body+"2")
	n := 0
	e.orb.onFile = func(string) {
		assert.Equal(t, n, e.count("SELECT COUNT(*) FROM kept_files"), "前一个大文件已经登记")
		n++
	}
	require.NoError(t, e.syncFiles(t.Context(), thrA))
	require.Equal(t, 2, n)

	b, err := e.blobs.put(t.Context(), strings.NewReader(strings.Repeat("y", 200<<10)))
	require.NoError(t, err)
	old := time.Now().Add(-2 * orphanAge)
	require.NoError(t, os.Chtimes(e.blobs.path(b.id), old, old))
	require.NoError(t, e.blobs.sweep(t.Context(), time.Now()))
	assert.FileExists(t, e.blobs.path(b.id), "还在等着登记")
	e.blobs.settle(b)
	require.NoError(t, e.blobs.sweep(t.Context(), time.Now()))
	assert.NoFileExists(t, e.blobs.path(b.id))
}

// 一条旁问记录损坏或不完整，其余的照样打得开。
func TestBtwSkipsBrokenRecord(t *testing.T) {
	e := newEnv(t)
	for id, body := range map[string]string{"1": `{"id":"1","status":"complete"}`, "2": `{"id":"2","status":"complete"}`, "3": `{"id":"3","sta`} {
		e.orb.put(thrA, "s/btw-history/entry-"+id+".json", body)
	}
	require.NoError(t, e.syncFiles(t.Context(), thrA))
	e.damage(thrA, "s/btw-history/entry-1.json")
	recs, err := e.Btw(t.Context(), thrA)
	require.NoError(t, err)
	require.Len(t, recs, 1)
	assert.Equal(t, "2", recs[0]["id"])
	st, err := e.Status(t.Context(), thrA)
	require.NoError(t, err)
	assert.Equal(t, []string{"s/btw-history/entry-1.json"}, st.MissingPaths)
}

// 只恢复了数据库就换新环境，之后补回 kept/：在页面上打开过也不会丢登记。环境里又出现这个文件之后，才按环境里的增删走。
func TestRecoveredCopyIsNotDeleted(t *testing.T) {
	e := newEnv(t)
	body := strings.Repeat("big ", 40<<10)
	e.orb.put(thrA, "s/local/a.md", body)
	require.NoError(t, e.syncFiles(t.Context(), thrA))
	dir := filepath.Join(e.dir, DirName)
	require.NoError(t, os.Rename(dir, dir+".bak"))
	_, skipped := e.each(thrA)
	require.Equal(t, []string{"s/local/a.md"}, skipped)
	e.orb.files[thrA] = map[string]string{"s/local/b.md": "new env"}
	require.NoError(t, e.syncFiles(t.Context(), thrA))
	require.NoError(t, os.RemoveAll(dir))
	require.NoError(t, os.Rename(dir+".bak", dir))
	for range 2 {
		assert.True(t, body == e.read(thrA, "s/local/a.md"))
		st, err := e.Status(t.Context(), thrA)
		require.NoError(t, err)
		assert.Empty(t, st.MissingPaths, "读得出来就不再列")
		require.NoError(t, e.syncFiles(t.Context(), thrA))
	}
	e.orb.put(thrA, "s/local/a.md", body)
	require.NoError(t, e.syncFiles(t.Context(), thrA))
	delete(e.orb.files[thrA], "s/local/a.md")
	require.NoError(t, e.syncFiles(t.Context(), thrA))
	_, _, err := e.Open(t.Context(), thrA, "s/local/a.md")
	require.ErrorIs(t, err, ErrNotFound)
}
