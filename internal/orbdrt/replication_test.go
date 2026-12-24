package orbdrt

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/sessiondigest"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/store/storetest"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 会话文件 → 控制面条目的端到端复制：真实 tailer 经真实 link 对接真实 threads.Service 与数据库，
// 在指定的 ctl 方法上注入一次写库失败。结论一律按「库里的行（正文与先后）= 文件里的行」判断，不看条数。

// replOrbs 只记下 threads.Service 注册的处理器；复制路径不用其余方法。
type replOrbs struct {
	threads.Orbs
	reqs     map[string]func(context.Context, string, json.RawMessage) (any, error)
	notifies map[string]func(context.Context, string, json.RawMessage)
}

func (o *replOrbs) HandleRequest(m string, fn func(context.Context, string, json.RawMessage) (any, error)) {
	o.reqs[m] = fn
}

func (o *replOrbs) HandleNotify(m string, fn func(context.Context, string, json.RawMessage)) {
	o.notifies[m] = fn
}

func (o *replOrbs) HandleStream(string, func(context.Context, string, link.StreamHeader, *link.Stream)) {
}
func (o *replOrbs) Subscribe(func(threads.OrbEvent))             {}
func (o *replOrbs) SetQuiescence(func(string, func() bool) bool) {}
func (o *replOrbs) LinkGen(string) uint64                        { return 0 }
func (o *replOrbs) Ctl(string) (*link.Ctl, bool)                 { return nil, false }
func (o *replOrbs) Kick(string, string)                          {}
func (o *replOrbs) TouchAgent(context.Context, string)           {}
func (o *replOrbs) HasFeature(string, string) bool               { return false }
func (o *replOrbs) FlushEntries(context.Context, string, string) (bool, error) {
	return false, orbs.ErrOrbdOutdated
}
func (o *replOrbs) Features(string) (kind string, features []string) { return "", nil }

// replFault 让某个 ctl 方法的第 nth 次处理期间（以及其后的 hold 时间内）读写不了条目表，之后执行 after（可空）。
type replFault struct {
	method string
	nth    int
	hold   time.Duration
	after  func()
}

type replEnv struct {
	t       *testing.T
	cp      *fakeCP
	dataDir string
	home    string
	dir     string // 会话目录

	mu     sync.RWMutex // 写锁：换控制面进程
	st     *store.Store
	svc    *threads.Service
	orbs   *replOrbs
	faults []replFault

	callMu sync.Mutex
	calls  map[string]int
	hits   int

	// oldOrbd 去掉 entries.cursors 应答里的校验值：旧守护进程不认识它，其余行为与现在的相同。
	oldOrbd bool
}

const replMain = "2026-01-01_main.jsonl"

// replSlots 限制同时运行的环境数：每个都有完整的守护进程、控制面与数据库，全部并行会互相饿到超时。
var replSlots = make(chan struct{}, 4)

func newReplEnv(t *testing.T) *replEnv {
	t.Helper()
	replSlots <- struct{}{}
	t.Cleanup(func() { <-replSlots })
	e := &replEnv{t: t, cp: newFakeCP(t), dataDir: t.TempDir(), home: t.TempDir(), calls: map[string]int{}}
	e.dir = filepath.Join(e.home, ".oryn", "threads", thread1)
	require.NoError(t, os.MkdirAll(e.dir, 0o755))
	ctx := context.Background()
	e.st = storetest.Open(t, ctx, e.dataDir)
	require.NoError(t, e.st.Q.CreateProvider(ctx, db.CreateProviderParams{ID: "prov_1", Name: "p", TokenHash: "h", CreatedAt: 1}))
	require.NoError(t, e.st.Q.CreateOrb(ctx, db.CreateOrbParams{ID: "orb-test", ProviderID: "prov_1", Type: "small", State: "ready", StateChangedAt: 1, TokenHash: "t1", CreatedAt: 1}))
	orb := "orb-test"
	require.NoError(t, e.st.Q.CreateThread(ctx, db.CreateThreadParams{Kind: "work", ID: thread1, OrbID: &orb, TitleSource: "auto",
		State: "idle", SessionDir: "~/.oryn/threads/" + thread1, CreatedAt: 1, UpdatedAt: 1}))
	e.startService()
	t.Cleanup(func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.svc.Close()
		_ = e.st.Close()
	})
	e.cp.extra = func(method string, params json.RawMessage) (any, bool, error) {
		if !strings.HasPrefix(method, "entries.") {
			return nil, false, nil
		}
		var res any
		var err error
		e.handle(method, func() { res, err = e.orbs.reqs[method](ctx, "orb-test", params) })
		if cur, ok := res.(apigen.LinkCtlEntriesCursorsResult); ok && e.oldOrbd {
			for i := range cur.Cursors {
				cur.Cursors[i].Digest = nil
			}
		}
		return res, true, err
	}
	e.cp.extraNotify = func(method string, params json.RawMessage) bool {
		if !strings.HasPrefix(method, "entries.") {
			return false
		}
		e.handle(method, func() { e.orbs.notifies[method](ctx, "orb-test", params) })
		return true
	}
	return e
}

func (e *replEnv) startService() {
	e.orbs = &replOrbs{reqs: map[string]func(context.Context, string, json.RawMessage) (any, error){}, notifies: map[string]func(context.Context, string, json.RawMessage){}}
	e.svc = threads.New(threads.Config{DataDir: e.dataDir}, e.st, e.orbs)
}

func (e *replEnv) handle(method string, call func()) {
	e.callMu.Lock()
	e.calls[method]++
	n := e.calls[method]
	e.callMu.Unlock()
	e.mu.RLock()
	var fault *replFault
	for i := range e.faults {
		if f := &e.faults[i]; f.method == method && f.nth == n {
			fault = f
		}
	}
	if fault == nil {
		call()
		e.mu.RUnlock()
		return
	}
	restore := storetest.Break(e.t, e.st, "entries")
	call()
	time.Sleep(fault.hold)
	restore()
	e.mu.RUnlock()
	if fault.after != nil {
		fault.after()
	}
	e.callMu.Lock()
	e.hits++
	e.callMu.Unlock()
}

// arm 从现在起重新计数并装上故障。
func (e *replEnv) arm(faults ...replFault) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.callMu.Lock()
	defer e.callMu.Unlock()
	e.calls, e.hits, e.faults = map[string]int{}, 0, faults
}

// faulted 是已触发的故障数。
func (e *replEnv) faulted() int {
	e.callMu.Lock()
	defer e.callMu.Unlock()
	return e.hits
}

func (e *replEnv) count(method string) int {
	e.callMu.Lock()
	defer e.callMu.Unlock()
	return e.calls[method]
}

// restartCP 换一个控制面进程：内存状态全部丢掉，只剩数据库；link 随之断开。
func (e *replEnv) restartCP() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.svc.Close()
	_ = e.st.Close()
	st, err := store.Open(context.Background(), e.dataDir)
	if !assert.NoError(e.t, err) {
		return
	}
	e.st = st
	e.startService()
	e.cp.killLink()
}

// startOrbd 起一个守护进程并登记线程；返回停掉它的函数（停完才返回，不留下连接）。
func (e *replEnv) startOrbd() (stop func()) {
	e.t.Helper()
	rt, stop := startStoppableRuntime(e.t, e.cp, func(c *Config) {
		c.Home = e.home
		c.PollInterval = 50 * time.Millisecond
		c.ReconcileInterval = 50 * time.Millisecond
	})
	require.NoError(e.t, rt.reg.add(thread1, e.dir))
	rt.thread(thread1, e.dir)
	return stop
}

// rewrite 像 Core 一样写临时文件再改名换上。
func (e *replEnv) rewrite(file string, lines ...string) {
	e.t.Helper()
	p := filepath.Join(e.dir, file)
	require.NoError(e.t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(e.t, os.WriteFile(p+".tmp", []byte(strings.Join(lines, "\n")+"\n"), 0o644))
	require.NoError(e.t, os.Rename(p+".tmp", p))
}

func (e *replEnv) append(file string, lines ...string) {
	f, err := os.OpenFile(filepath.Join(e.dir, file), os.O_APPEND|os.O_WRONLY, 0)
	if !assert.NoError(e.t, err) {
		return
	}
	_, err = f.WriteString(strings.Join(lines, "\n") + "\n")
	assert.NoError(e.t, err)
	assert.NoError(e.t, f.Close())
}

func (e *replEnv) onDisk(file string) []string {
	b, err := os.ReadFile(filepath.Join(e.dir, file))
	require.NoError(e.t, err)
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

type replRow struct {
	Seq     int64
	Payload string
	Stale   bool
}

func (e *replEnv) rows(file string) []replRow {
	e.mu.RLock()
	defer e.mu.RUnlock()
	rs, err := e.st.DB.Query(`SELECT seq, payload, stale FROM entries WHERE thread_id = ? AND file = ? ORDER BY seq`, thread1, file)
	if err != nil { // 故障期间
		return nil
	}
	defer rs.Close()
	var out []replRow
	for rs.Next() {
		var r replRow
		var b []byte
		require.NoError(e.t, rs.Scan(&r.Seq, &b, &r.Stale))
		r.Payload = string(b)
		out = append(out, r)
	}
	return out
}

func (e *replEnv) digest(file string) (d string) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	_ = e.st.DB.QueryRow(`SELECT digest FROM entry_cursors WHERE thread_id = ? AND file = ?`, thread1, file).Scan(&d)
	return
}

func (e *replEnv) state(file string) (offset, state, rev int64) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	_ = e.st.DB.QueryRow(`SELECT c.byte_offset, c.state, t.transcript_rev FROM entry_cursors c JOIN threads t ON t.id = c.thread_id
		WHERE c.thread_id = ? AND c.file = ?`, thread1, file).Scan(&offset, &state, &rev)
	return
}

// settled 等到库里的行与文件逐条相同（正文、先后），且没有未完成的重发或核对。
func (e *replEnv) settled(file string) {
	e.t.Helper()
	want := e.onDisk(file)
	d := sessiondigest.New()
	for _, l := range want {
		d.Add([]byte(l))
	}
	size := int64(len(strings.Join(want, "\n")) + 1)
	var got []string
	ok := assert.Eventually(e.t, func() bool {
		got = nil
		clean := true
		for _, r := range e.rows(file) {
			got = append(got, r.Payload)
			clean = clean && !r.Stale
		}
		off, state, _ := e.state(file)
		return clean && off == size && state == 0 && assert.ObjectsAreEqual(want, got)
	}, 15*time.Second, 20*time.Millisecond)
	if !ok {
		require.Equal(e.t, want, got)
		off, state, _ := e.state(file)
		require.Failf(e.t, "未收敛", "offset=%d size=%d state=%d", off, size, state)
	}
	require.Equal(e.t, d.Sum(), e.digest(file), "游标上的校验值与文件相同")
}

// seed 直接写库，造出旧版控制面留下的状态；游标在文件末尾，state 同迁移 0170 的标记。
func (e *replEnv) seed(file string, offset, state int64, lines ...string) {
	e.t.Helper()
	ctx := context.Background()
	for _, l := range lines {
		pe, err := threads.ParseLine(l)
		require.NoError(e.t, err)
		_, err = e.st.Q.UpsertEntry(ctx, db.UpsertEntryParams{ThreadID: thread1, File: file, EntryID: pe.EntryID, ParentID: pe.ParentID, Type: pe.Type, Ts: pe.TS, Payload: pe.Payload})
		require.NoError(e.t, err)
	}
	require.NoError(e.t, e.st.Q.UpsertEntryCursor(ctx, db.UpsertEntryCursorParams{ThreadID: thread1, File: file, ByteOffset: offset}))
	_, err := e.st.DB.Exec(`UPDATE entry_cursors SET state = ? WHERE thread_id = ? AND file = ?`, state, thread1, file)
	require.NoError(e.t, err)
	_, err = e.st.DB.Exec(`UPDATE threads SET transcript_rev = 1 WHERE id = ?`, thread1)
	require.NoError(e.t, err)
	e.restartCP() // 让内存状态从库里重新加载
}

const replHeader = `{"type":"session","version":3,"id":"0197","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/x"}`

func replLine(id, parent, text string) string {
	p := "null"
	if parent != "" {
		p = `"` + parent + `"`
	}
	return fmt.Sprintf(`{"type":"message","id":%q,"parentId":%s,"timestamp":"2026-01-01T00:00:01.000Z","message":{"role":"user","content":%q}}`, id, p, text)
}

func fileSize(lines []string) int64 { return int64(len(strings.Join(lines, "\n")) + 1) }

var (
	replOld = []string{replHeader, replLine("old1", "", "旧一"), replLine("old2", "old1", "旧二")}
	replNew = []string{replHeader, replLine("new1", "", "新一"), replLine("new2", "new1", "新二"), replLine("new3", "new2", "新三")}
	// replEdited 与 replOld 条目 id 相同、正文变长（Core 改写已有条目，如给压缩条目补上警告）。
	replEdited = []string{replHeader, replLine("old1", "", "改过的旧一，比原来长"), replLine("old2", "old1", "旧二"), replLine("old3", "old2", "旧三")}
)

func TestRewriteSurvivesStoreFailure(t *testing.T) {
	const reset, appnd, done = "entries.reset", "entries.append", "entries.reset_done"
	restart := func(e *replEnv) func() { return e.restartCP }
	drop := func(e *replEnv) func() { return e.cp.killLink }
	more := func(e *replEnv) func() {
		return func() { e.append(replMain, replLine("more", "new3", "失败期间的新内容")) }
	}
	type step struct {
		method string
		nth    int
		after  func(*replEnv) func()
		hold   time.Duration
	}
	for name, steps := range map[string][]step{
		"没有失败":           nil,
		"重置写失败":          {{reset, 1, nil, 0}},
		"重置与补做都失败":       {{reset, 1, nil, 0}, {appnd, 1, nil, 0}},
		"重发中途写失败":        {{appnd, 1, nil, 0}},
		"完成写失败":          {{done, 1, nil, 0}},
		"完成连续两次写失败":      {{done, 1, nil, 2500 * time.Millisecond}},
		"三步各失败一次":        {{reset, 1, nil, 0}, {appnd, 1, nil, 0}, {done, 1, nil, 0}},
		"重置失败期间有新内容":     {{reset, 1, more, 0}},
		"完成失败期间有新内容":     {{done, 1, more, 0}},
		"重置失败后断线":        {{reset, 1, drop, 0}},
		"完成失败后断线":        {{done, 1, drop, 0}},
		"重置失败后控制面重启":     {{reset, 1, restart, 0}},
		"补做失败后控制面重启":     {{reset, 1, nil, 0}, {appnd, 1, restart, 0}},
		"完成失败后控制面重启":     {{done, 1, restart, 0}},
		"重置失败、重启后重置再次失败": {{reset, 1, restart, 0}, {reset, 2, nil, 0}},
	} {
		for kind, body := range map[string][]string{"换掉条目": replNew, "改写正文": replEdited, "旧守护进程": replEdited} {
			t.Run(name+"/"+kind, func(t *testing.T) {
				t.Parallel()
				e := newReplEnv(t)
				e.oldOrbd = kind == "旧守护进程"
				e.rewrite(replMain, replOld...)
				e.startOrbd()
				e.settled(replMain)
				var fs []replFault
				for _, s := range steps {
					f := replFault{method: s.method, nth: s.nth, hold: s.hold}
					if s.after != nil {
						f.after = s.after(e)
					}
					fs = append(fs, f)
				}
				e.arm(fs...)
				e.rewrite(replMain, body...)
				require.Eventually(t, func() bool { return e.count(done) > 0 && e.faulted() == len(fs) }, 15*time.Second, 10*time.Millisecond, "故障没有全部触发")
				e.settled(replMain)
				// 收敛后照常续传
				e.append(replMain, replLine("tail", "x", "后续"))
				e.settled(replMain)
			})
		}
	}
}

// 连续两次重写，第一次的重置、第二次的重置分别失败。
func TestRewriteTwiceSurvivesStoreFailure(t *testing.T) {
	t.Parallel()
	for nth := 1; nth <= 2; nth++ {
		t.Run(fmt.Sprint(nth), func(t *testing.T) {
			t.Parallel()
			e := newReplEnv(t)
			e.rewrite(replMain, replOld...)
			e.startOrbd()
			e.settled(replMain)
			second := append(append([]string{}, replEdited...), replLine("new4", "old3", "第二次重写"), replLine("new5", "new4", "再加一条"))
			f := replFault{method: "entries.reset", nth: nth}
			if nth == 1 {
				f.after = func() { e.rewrite(replMain, second...) }
			}
			e.arm(f)
			e.rewrite(replMain, replNew...)
			if nth == 2 {
				e.settled(replMain)
				e.rewrite(replMain, second...)
			}
			e.settled(replMain)
			assert.Equal(t, second, e.onDisk(replMain))
		})
	}
}

// 重发到一半守护进程重启：新进程不知道文件被重写过，由游标上的「重发未完成」让它整个重来。
func TestRewriteInterruptedByOrbdRestart(t *testing.T) {
	t.Parallel()
	e := newReplEnv(t)
	e.rewrite(replMain, replOld...)
	stop := e.startOrbd()
	e.settled(replMain)
	hit := make(chan struct{})
	e.arm(replFault{method: "entries.reset_done", nth: 1, after: func() { close(hit) }})
	e.rewrite(replMain, replNew...)
	<-hit
	stop()
	e.restartCP()
	e.startOrbd()
	e.settled(replMain)
}

// 重写在中间插入条目：保留下来的旧条目换到新条目之后，seq 先后与文件一致。
func TestRewriteKeepsFileOrder(t *testing.T) {
	t.Parallel()
	e := newReplEnv(t)
	e.rewrite(replMain, replOld...)
	e.startOrbd()
	e.settled(replMain)
	e.rewrite(replMain, replHeader, replLine("old1", "", "旧一"), replLine("mid", "old1", "插入"), replLine("old2", "mid", "旧二"))
	e.settled(replMain)
	var leaf string
	require.NoError(t, e.st.DB.QueryRow(`SELECT leaf_entry_id FROM threads WHERE id = ?`, thread1).Scan(&leaf))
	assert.Equal(t, "old2", leaf)
}

// 旧版控制面留下的受损对话：条数、总长度与游标都和文件相同，内容却是旧的。
func TestDamagedTranscriptIsRepaired(t *testing.T) {
	file := []string{replHeader, replLine("new1", "", "新一"), replLine("new2", "new1", "新二"), replLine("new3", "new2", "新三")}
	damaged := []string{replHeader, replLine("old1", "", "旧一"), replLine("old2", "old1", "旧二"), file[3]}
	require.Equal(t, fileSize(file), fileSize(damaged))
	for name, tc := range map[string]struct {
		file, rows []string
		faults     []replFault
		restart    bool
	}{
		"条目被换掉":      {file: file, rows: damaged},
		"同 id 正文是旧的": {file: file, rows: []string{replHeader, file[1], replLine("new2", "new1", "旧二"), file[3]}},
		"缺一条":        {file: file, rows: []string{replHeader, file[1], file[3]}},
		"多一条":        {file: file, rows: append(append([]string{}, file...), replLine("gone", "new3", "文件里没有"))},
		"先后不一致":      {file: file, rows: []string{replHeader, file[3], file[1], file[2]}},
		"核对时读库失败":    {file: file, rows: damaged, faults: []replFault{{method: "entries.append", nth: 1}}},
		"补正时重置失败":    {file: file, rows: damaged, faults: []replFault{{method: "entries.reset", nth: 1}}},
		"补正时追加失败":    {file: file, rows: damaged, faults: []replFault{{method: "entries.append", nth: 2}}},
		"补正时完成失败":    {file: file, rows: damaged, faults: []replFault{{method: "entries.reset_done", nth: 1}}},
		"补正时控制面重启":   {file: file, rows: damaged, faults: []replFault{{method: "entries.reset", nth: 1}}, restart: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newReplEnv(t)
			// 环境里已经没有的会话文件、同线程的另一个会话文件都不受影响
			e.seed("gone.jsonl", 10, 1, replLine("g1", "", "只在控制面"))
			sub := []string{replHeader, replLine("s1", "", "子")}
			subFile := strings.TrimSuffix(replMain, ".jsonl") + "/task.jsonl"
			e.rewrite(subFile, sub...)
			e.seed(subFile, fileSize(sub), 0, sub...)
			before := e.rows(subFile)
			gone := e.rows("gone.jsonl")

			e.rewrite(replMain, tc.file...)
			e.seed(replMain, fileSize(tc.file), 1, tc.rows...)
			faults := tc.faults
			if tc.restart {
				faults[0].after = e.restartCP
			}
			e.arm(faults...)
			e.startOrbd()
			// 任何时刻都不会清空：旧条目留到重发完成
			stopWatch := make(chan struct{})
			watched := make(chan struct{})
			go func() {
				defer close(watched)
				for {
					select {
					case <-stopWatch:
						return
					case <-time.After(time.Millisecond):
					}
					e.mu.RLock()
					var n int
					err := e.st.DB.QueryRow(`SELECT count(*) FROM entries WHERE thread_id = ? AND file = ?`, thread1, replMain).Scan(&n)
					e.mu.RUnlock()
					if err == nil {
						assert.GreaterOrEqual(t, n, min(len(tc.rows), len(tc.file)))
					}
				}
			}()
			e.settled(replMain)
			close(stopWatch)
			<-watched
			assert.Equal(t, len(tc.faults), e.faulted())
			assert.Equal(t, before, e.rows(subFile))
			assert.Equal(t, gone, e.rows("gone.jsonl"))
			e.append(replMain, replLine("tail", "new3", "后续"))
			e.settled(replMain)
		})
	}
}

// 没有受损的线程：核对后除了清掉标记没有任何改动，不重置、不重发，之后重连也不再核对。
func TestIntactTranscriptIsLeftAlone(t *testing.T) {
	for name, extra := range map[string][]string{"没有新内容": nil, "断开期间有新内容": {replLine("new4", "new3", "新四")}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newReplEnv(t)
			title := func(s string) string { return fmt.Sprintf(`{"type":"title","title":%q}`, s) }
			var body []string
			for i := range 250 { // 分多批核对
				body = append(body, replLine(fmt.Sprintf("m%03d", i), "", "内容"))
			}
			seeded := append(append([]string{title("旧标题"), replHeader}, body...), replNew[1:]...)
			disk := append([]string{title("新标题")}, seeded[1:]...) // 标题槽由 omp 原地改写，不算不一致
			e.rewrite(replMain, append(append([]string{}, disk...), extra...)...)
			e.seed(replMain, fileSize(disk), 1, seeded...)
			before := e.rows(replMain)
			e.arm()
			e.startOrbd()
			require.Eventually(t, func() bool {
				off, state, _ := e.state(replMain)
				return state == 0 && off == fileSize(e.onDisk(replMain))
			}, 15*time.Second, 10*time.Millisecond)
			after := e.rows(replMain)
			require.Len(t, after, len(before)+len(extra))
			assert.Equal(t, before, after[:len(before)])
			for i, l := range extra {
				assert.Equal(t, l, after[len(before)+i].Payload)
			}
			_, _, rev := e.state(replMain)
			assert.EqualValues(t, 1, rev, "转录版本不变，客户端不重拉")
			assert.Zero(t, e.count("entries.reset"))

			e.arm()
			e.cp.killLink()
			require.Eventually(t, func() bool { return e.count("entries.cursors") > 0 }, 10*time.Second, 10*time.Millisecond)
			e.append(replMain, replLine("tail", "new3", "后续"))
			require.Eventually(t, func() bool { return len(e.rows(replMain)) == len(after)+1 }, 10*time.Second, 10*time.Millisecond)
			assert.Equal(t, 1, e.count("entries.append"), "重连后不再核对")
			assert.Zero(t, e.count("entries.reset"))
		})
	}
}

// replOffline 是守护进程看不到时文件可能变成的样子；同 id、同长度的一种只有内容能说明问题。
var replOffline = map[string][]string{
	"换掉条目且更长":     replNew,
	"改写正文且更长":     replEdited,
	"同 id 同长度":    {replHeader, replLine("old1", "", "新一"), replLine("old2", "old1", "旧二")},
	"同 id 同长度再追加": {replHeader, replLine("old1", "", "新一"), replLine("old2", "old1", "旧二"), replLine("old3", "old2", "旧三")},
	"变短":          {replHeader, replLine("new1", "", "新一")},
}

// 双重启：重置写库失败，补做之前控制面与守护进程都重启，两边的内存都丢了。
func TestRewriteSurvivesDoubleRestart(t *testing.T) {
	for name, body := range replOffline {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newReplEnv(t)
			e.rewrite(replMain, replOld...)
			stop := e.startOrbd()
			e.settled(replMain)
			// 每一次重置和补做都失败，直到两边都停下
			var fs []replFault
			for n := 1; n <= 200; n++ {
				fs = append(fs, replFault{method: "entries.reset", nth: n}, replFault{method: "entries.append", nth: n})
			}
			e.arm(fs...)
			e.rewrite(replMain, body...)
			require.Eventually(t, func() bool { return e.faulted() >= 2 }, 15*time.Second, 5*time.Millisecond)
			stop()
			e.arm()
			e.restartCP()
			e.startOrbd()
			e.settled(replMain)
			e.append(replMain, replLine("tail", "x", "后续"))
			e.settled(replMain)
		})
	}
}

// 守护进程没在运行时文件被重写：重新启动后认得出来。
func TestRewriteWhileOrbdIsDown(t *testing.T) {
	for name, body := range replOffline {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newReplEnv(t)
			e.rewrite(replMain, replOld...)
			stop := e.startOrbd()
			e.settled(replMain)
			stop()
			e.rewrite(replMain, body...)
			e.startOrbd()
			e.settled(replMain)
		})
	}
}

// 守护进程重启而文件没被重写（只追加过、标题槽被原地改写）：从游标续传，不重置、不重发已有内容。
func TestOrbdRestartResumesUnchangedFile(t *testing.T) {
	t.Parallel()
	e := newReplEnv(t)
	title := func(s string) string { return fmt.Sprintf(`{"type":"title","v":1,"title":%q}`, s) }
	body := append([]string{title("旧标题")}, replOld...)
	e.rewrite(replMain, body...)
	stop := e.startOrbd()
	e.settled(replMain)
	stop()
	before := e.rows(replMain)

	f, err := os.OpenFile(filepath.Join(e.dir, replMain), os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = f.WriteString(title("新标题")) // 与旧标题等长
	require.NoError(t, err)
	require.NoError(t, f.Close())
	more := replLine("old3", "old2", "停机期间追加")
	e.append(replMain, more)
	e.arm()
	e.startOrbd()
	require.Eventually(t, func() bool { return len(e.rows(replMain)) == len(before)+1 }, 15*time.Second, 10*time.Millisecond)
	after := e.rows(replMain)
	assert.Equal(t, before, after[:len(before)])
	assert.Equal(t, more, after[len(before)].Payload)
	assert.Zero(t, e.count("entries.reset"))
	assert.Equal(t, 1, e.count("entries.append"))
}
