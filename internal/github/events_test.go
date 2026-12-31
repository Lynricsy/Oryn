package github

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/github/githubtest"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// drain 同步执行队列里的全部任务（任务里再入队的也一并执行）。
func (e *testEnv) drain() {
	e.t.Helper()
	for {
		select {
		case job := <-e.s.jobs:
			job(e.ctx)
		default:
			return
		}
	}
}

// hookURL 起一个把请求交给 HandleWebhook 的 webhook 端点。
func (e *testEnv) hookURL() string {
	e.t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.WriteHeader(e.s.HandleWebhook(r.Context(), r.Header, body))
	}))
	e.t.Cleanup(srv.Close)
	return srv.URL
}

// deliver 绕过验签把一次事件交给 ingest（webhook 来源）并处理队列，返回 guid。验签由 TestWebhookHookSignature 覆盖。
func (e *testEnv) deliver(event string, payload any) string {
	e.t.Helper()
	body, err := json.Marshal(payload)
	require.NoError(e.t, err)
	guid := ids.New("dlv")
	e.s.ingest(e.ctx, guid, event, body, "webhook", 0)
	e.drain()
	return guid
}

func (e *testEnv) delivery(guid string) db.GithubDelivery {
	e.t.Helper()
	d, err := e.st.Q.GetGithubDelivery(e.ctx, guid)
	require.NoError(e.t, err)
	return d
}

// hookHeaders 是仓库 hook 投递的请求头（按 hook 的 secret 签名）。
func hookHeaders(guid, event string, hookID, targetID int64, secret string, body []byte) http.Header {
	h := http.Header{}
	h.Set("X-GitHub-Delivery", guid)
	h.Set("X-GitHub-Event", event)
	h.Set("X-GitHub-Hook-ID", strconv.FormatInt(hookID, 10))
	h.Set("X-GitHub-Hook-Installation-Target-ID", strconv.FormatInt(targetID, 10))
	h.Set("X-GitHub-Hook-Installation-Target-Type", "repository")
	h.Set("X-Hub-Signature-256", githubtest.SignHook(secret, body))
	return h
}

func TestWebhookHookSignature(t *testing.T) {
	e := newEnv(t)
	body := []byte(`{"zen":"x"}`)
	// 没有 hook 行
	assert.Equal(t, http.StatusUnauthorized, e.s.HandleWebhook(e.ctx, hookHeaders("g0", "ping", 1, 42, "s", body), body))

	e.hookEnv()
	e.bindWidgets()
	row := e.hookRow(42)
	hookID, secret := *row.HookID, e.hookSecret(row)
	ok := hookHeaders("g1", "ping", hookID, 42, secret, body)

	// hook id 不对（查不到行）
	bad := ok.Clone()
	bad.Set("X-GitHub-Hook-ID", strconv.FormatInt(hookID+1, 10))
	assert.Equal(t, http.StatusUnauthorized, e.s.HandleWebhook(e.ctx, bad, body))
	bad.Set("X-GitHub-Hook-ID", "0x"+strconv.FormatInt(hookID, 16))
	assert.Equal(t, http.StatusUnauthorized, e.s.HandleWebhook(e.ctx, bad, body))
	// 签名不对：别的 secret、缺前缀
	bad = hookHeaders("g1", "ping", hookID, 42, "other", body)
	assert.Equal(t, http.StatusUnauthorized, e.s.HandleWebhook(e.ctx, bad, body))
	bad.Set("X-Hub-Signature-256", "sha1=00")
	assert.Equal(t, http.StatusUnauthorized, e.s.HandleWebhook(e.ctx, bad, body))
	// target id 与该行的仓库不符
	bad = hookHeaders("g1", "ping", hookID, 43, secret, body)
	assert.Equal(t, http.StatusUnauthorized, e.s.HandleWebhook(e.ctx, bad, body))
	bad.Del("X-GitHub-Hook-Installation-Target-ID")
	assert.Equal(t, http.StatusUnauthorized, e.s.HandleWebhook(e.ctx, bad, body))
	_, err := e.st.Q.GetGithubDelivery(e.ctx, "g1")
	assert.True(t, isNoRows(err))
	assert.Nil(t, e.hookRow(42).LastWebhookAt)

	noGUID := ok.Clone()
	noGUID.Del("X-GitHub-Delivery")
	assert.Equal(t, http.StatusBadRequest, e.s.HandleWebhook(e.ctx, noGUID, body))

	assert.Equal(t, http.StatusAccepted, e.s.HandleWebhook(e.ctx, ok, body))
	e.drain()
	d := e.delivery("g1")
	assert.Equal(t, "ignored:ping", d.Outcome)
	assert.Equal(t, "webhook", d.Source)
	assert.Equal(t, body, d.Payload, "M15：结束后保留载荷，供 replay 重放")
	row = e.hookRow(42)
	require.NotNil(t, row.LastWebhookAt)
	assert.Equal(t, e.clock.Now().UnixMilli(), *row.LastWebhookAt)
	require.NotNil(t, row.LastDeliverySrc)
	assert.Equal(t, "webhook", *row.LastDeliverySrc)

	// 经假服务以仓库 hook 身份真实投递
	status, guid := e.fake.DeliverHook("Acme/Widgets", "issues", map[string]any{"action": "edited"})
	require.Equal(t, http.StatusAccepted, status)
	e.drain()
	assert.Equal(t, "webhook", e.delivery(guid).Source)
}

func TestWebhookDedupAndUnknown(t *testing.T) {
	e := newEnv(t)
	var calls atomic.Int32
	e.s.handlers["test_event"] = func(context.Context, string, []byte) (string, error) {
		calls.Add(1)
		return "handled", nil
	}
	body := []byte(`{"action":"x"}`)
	e.s.ingest(e.ctx, "g-dup", "test_event", body, "webhook", 0)
	e.s.ingest(e.ctx, "g-dup", "test_event", body, "poll", 0)
	e.drain()
	e.s.ingest(e.ctx, "g-dup", "test_event", body, "webhook", 0)
	e.drain()
	assert.EqualValues(t, 1, calls.Load())
	assert.Equal(t, "handled", e.delivery("g-dup").Outcome)
	assert.Equal(t, "webhook", e.delivery("g-dup").Source)

	g := e.deliver("no_such_event", map[string]any{})
	assert.Equal(t, "ignored:event", e.delivery(g).Outcome)
	g = e.deliver("installation", map[string]any{"action": "created"})
	assert.Equal(t, "ignored:event", e.delivery(g).Outcome, "App 的安装事件不再处理")
}

func TestRepositoryRenamedEvent(t *testing.T) {
	e := newEnv(t)
	e.userEnv()
	e.widgets()
	p := e.project("https://github.com/acme/widgets")
	require.NoError(t, e.s.BindProject(e.ctx, p))
	e.fake.Rename("Acme/Widgets", "acme/gadgets")
	g := e.deliver("repository", map[string]any{
		"action": "renamed", "repository": map[string]any{"id": 42, "full_name": "acme/gadgets"},
	})
	assert.Equal(t, "handled", e.delivery(g).Outcome)
	assert.Equal(t, "https://github.com/acme/gadgets", *e.getProject(p).RepoUrl)

	g = e.deliver("repository", map[string]any{"action": "edited", "repository": map[string]any{"id": 42}})
	assert.Equal(t, "ignored:action", e.delivery(g).Outcome)
}

func TestRunRecoversPending(t *testing.T) {
	e := newEnv(t)
	e.oauthApp()
	e.s.cfg.PollInterval = 20 * time.Millisecond
	_, err := e.st.Q.InsertGithubDelivery(e.ctx, db.InsertGithubDeliveryParams{
		Guid: "pending-1", Event: "ping", Source: "webhook", Payload: []byte(`{}`), ReceivedAt: e.clock.Now().UnixMilli(),
	})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(e.ctx)
	done := make(chan struct{})
	go func() { e.s.Run(ctx); close(done) }()
	assert.Eventually(t, func() bool {
		d, err := e.st.Q.GetGithubDelivery(e.ctx, "pending-1")
		return err == nil && d.Outcome == "ignored:ping"
	}, 5*time.Second, 10*time.Millisecond)
	cancel()
	<-done
}

func TestDeliveryRetry(t *testing.T) {
	e := newEnv(t)
	e.oauthApp()
	var n atomic.Int32
	fails := int32(2)
	e.s.handlers["flaky"] = func(context.Context, string, []byte) (string, error) {
		if n.Add(1) <= fails {
			return "", &apiError{Status: 502, Message: "bad gateway"}
		}
		return "handled", nil
	}
	g := e.deliver("flaky", map[string]any{"action": "x"})
	// 按投递退避：第 1 次失败后 30s、第 2 次后 60s 才再处理，退避期内的恢复周期不重试
	for _, wait := range []time.Duration{30 * time.Second, 60 * time.Second} {
		assert.NotEqual(t, "handled", e.delivery(g).Outcome)
		before := n.Load()
		e.s.recoverPending(e.ctx)
		e.drain()
		assert.Equal(t, before, n.Load(), "退避期内不重试")
		e.clock.Add(wait)
		e.s.recoverPending(e.ctx)
		e.drain()
	}
	d := e.delivery(g)
	assert.Equal(t, "handled", d.Outcome)
	assert.EqualValues(t, 2, d.Attempts)
	assert.EqualValues(t, 3, n.Load())
	assert.Empty(t, e.s.retryAt, "处理完清掉退避记录")

	// 连续三次可重试错误 → error
	n.Store(0)
	fails = 100
	g = e.deliver("flaky", map[string]any{"action": "x"})
	for range 5 {
		e.clock.Add(time.Minute)
		e.s.recoverPending(e.ctx)
		e.drain()
	}
	d = e.delivery(g)
	assert.Regexp(t, `^error:`, d.Outcome)
	assert.EqualValues(t, 3, d.Attempts)
	assert.EqualValues(t, 3, n.Load())

	// 不可重试的错误直接失败
	e.s.handlers["broken"] = func(context.Context, string, []byte) (string, error) { return "", errf("not_found", "x") }
	g = e.deliver("broken", map[string]any{})
	assert.Equal(t, "error:github: not_found: x", e.delivery(g).Outcome)
}

func TestConcurrentIntakeAndRecovery(t *testing.T) {
	e := newListenEnv(t)
	e.linkPull(e.workThread(e.prj), 13)
	e.exhaustFor(40 * time.Minute)
	e.deliver("issue_comment", issueCommentEvent(12, true, "alice", "head"))
	e.s.cfg.FlushInterval = time.Hour
	ctx, cancel := context.WithCancel(e.ctx)
	done := make(chan struct{})
	go func() { e.s.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	// 只并发生产者与恢复扫描，和真实服务一样由 Run 的一个 worker 消费。
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range maxPerLinkPerHour + 8 {
		number := int64(12)
		if i%4 == 0 {
			number = 13
		}
		body, err := json.Marshal(issueCommentEvent(number, true, "owner", itoa(int64(i))))
		require.NoError(t, err)
		wg.Go(func() {
			<-start
			e.s.ingest(ctx, fmt.Sprintf("parallel-%d", i), "issue_comment", body, "webhook", 0)
		})
	}
	wg.Go(func() {
		<-start
		for range 8 {
			e.s.recoverPending(ctx)
		}
	})
	close(start)
	wg.Wait()
	ran := make(chan struct{})
	require.True(t, e.s.enqueue(func(context.Context) { close(ran) }))
	select {
	case <-ran:
	case <-time.After(10 * time.Second):
		t.Fatal("投递队列没有处理完")
	}
	assert.Len(t, e.n.kinds(), 1, "排满只提醒一次")
	assert.Equal(t, 7, e.pendingReplies(), "另一条 PR 的评论全部入队")
}

// 三种未完成状态都找得到、各处理一次，按收到的先后；已结清的不碰。
func TestRecoverFindsEveryUnfinishedState(t *testing.T) {
	e := newEnv(t)
	var got []string
	e.s.handlers["ok"] = func(_ context.Context, _ string, body []byte) (string, error) {
		got = append(got, string(body))
		return "handled", nil
	}
	for _, r := range [][2]string{{"r-quota", quotaPrefix + "1"}, {"r-done", "ignored:event"}, {"r-pending", "pending"}, {"r-replay", replayPrefix + "x"}} {
		e.storeDelivery(r[0], r[1])
	}
	e.s.recoverPending(e.ctx)
	e.s.recoverPending(e.ctx) // 还在队列里的不重复入队
	e.drain()
	assert.Equal(t, []string{`{"id":"r-quota"}`, `{"id":"r-pending"}`, `{"id":"r-replay"}`}, got)
	assert.Equal(t, "ignored:event", e.delivery("r-done").Outcome)
}

// planDB 包装连接：记下 QueryContext 收到的 SQL 与参数，供测试对真实语句做 EXPLAIN QUERY PLAN。
type planDB struct {
	*sql.DB
	query string
	args  []any
}

func (p *planDB) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	p.query, p.args = q, args
	return p.DB.QueryContext(ctx, q, args...)
}

// 恢复扫描每 30 秒一次。查询条件和索引条件对不上时，SQLite 会改为把保留 7 天的投递连同正文全读一遍，登录和收发随之停几秒。
func TestRecoverScanUsesIndex(t *testing.T) {
	e := newEnv(t)
	pd := &planDB{DB: e.st.DB}
	_, err := db.New(pd).ListPendingGithubDeliveryRefs(e.ctx, db.ListPendingGithubDeliveryRefsParams{AfterAt: math.MinInt64, Lim: recoverPage})
	require.NoError(t, err)
	rows, err := e.st.DB.QueryContext(e.ctx, "EXPLAIN QUERY PLAN "+pd.query, pd.args...)
	require.NoError(t, err)
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		require.NoError(t, rows.Scan(&id, &parent, &notused, &detail))
		plan = append(plan, detail)
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, []string{"SEARCH github_deliveries USING INDEX github_deliveries_unfinished (received_at>?)"}, plan)
}

// 入队之后、处理之前别处已经结清的，不再处理，结果也不改；还没结清的不因此漏掉。
func TestRecoverRechecksBeforeProcessing(t *testing.T) {
	e := newEnv(t)
	var got []string
	e.s.handlers["ok"] = func(_ context.Context, _ string, body []byte) (string, error) {
		got = append(got, string(body))
		return "handled", nil
	}
	e.storeDelivery("s-done", "pending")
	e.storeDelivery("s-left", replayPrefix+"x")
	e.s.recoverPending(e.ctx)
	require.NoError(t, e.st.Q.FinishGithubDelivery(e.ctx, db.FinishGithubDeliveryParams{Guid: "s-done", Outcome: "ignored:elsewhere"}))
	e.drain()
	assert.Equal(t, []string{`{"id":"s-left"}`}, got)
	assert.Equal(t, "ignored:elsewhere", e.delivery("s-done").Outcome)
	assert.Equal(t, "handled", e.delivery("s-left").Outcome)
}

// storeDelivery 只把一条投递写进库，不入队，像上次停机时留下的。
func (e *testEnv) storeDelivery(guid, state string) {
	e.t.Helper()
	_, err := e.st.Q.InsertGithubDelivery(e.ctx, db.InsertGithubDeliveryParams{
		Guid: guid, Event: "ok", Source: "webhook", Payload: []byte(`{"id":"` + guid + `"}`), ReceivedAt: e.clock.Now().UnixMilli(),
	})
	require.NoError(e.t, err)
	require.NoError(e.t, e.st.Q.FinishGithubDelivery(e.ctx, db.FinishGithubDeliveryParams{Guid: guid, Outcome: state}))
}

func TestEnqueueFullQueue(t *testing.T) {
	e := newEnv(t)
	for range jobQueueSize {
		require.True(t, e.s.enqueue(func(context.Context) {}))
	}
	assert.False(t, e.s.enqueueDelivery("g-full", "ping"))
	e.s.qmu.Lock()
	assert.False(t, e.s.inflight["g-full"])
	e.s.qmu.Unlock()
	e.drain()
}

// 积压远多于队列空位时，恢复只按游标领取空位数的投递 id（队列里不带正文），处理完一批再领下一批。
func TestRecoverClaimsOnlyFreeSlots(t *testing.T) {
	e := newEnv(t)
	const backlog = maxQueuedDeliveries*2 + 10
	for i := range backlog {
		_, err := e.st.Q.InsertGithubDelivery(e.ctx, db.InsertGithubDeliveryParams{
			Guid: fmt.Sprintf("g-%04d", i), Event: "ping", Source: "webhook", Payload: []byte(`{"zen":"x"}`), ReceivedAt: int64(i),
		})
		require.NoError(t, err)
	}
	pending := func() int {
		var n int
		require.NoError(t, e.st.DB.QueryRowContext(e.ctx, `SELECT COUNT(*) FROM github_deliveries WHERE outcome = 'pending'`).Scan(&n))
		return n
	}
	e.s.recoverPending(e.ctx)
	assert.Len(t, e.s.jobs, maxQueuedDeliveries, "只领取空位数")
	e.s.recoverPending(e.ctx)
	assert.Len(t, e.s.jobs, maxQueuedDeliveries, "在途的不重复领取，满额不再领")
	e.drain()
	assert.Equal(t, backlog-maxQueuedDeliveries, pending())
	for pending() > 0 {
		e.s.recoverPending(e.ctx)
		require.LessOrEqual(t, len(e.s.jobs), maxQueuedDeliveries)
		e.drain()
	}
	d := e.delivery("g-0000")
	assert.Equal(t, "ignored:ping", d.Outcome, "worker 按 id 读正文处理")
}

// 读体预算：同时读体的请求数与在途字节都有上限，满了立即拒绝；释放后可再占用，重复释放无害。
func TestReserveWebhookBody(t *testing.T) {
	e := newEnv(t)
	big, ok := e.s.ReserveWebhookBody(webhookMaxBody)
	require.True(t, ok)
	big2, ok := e.s.ReserveWebhookBody(webhookMaxBody)
	require.True(t, ok)
	_, ok = e.s.ReserveWebhookBody(webhookInflightBytes - 2*webhookMaxBody + 1)
	assert.False(t, ok, "字节预算满")
	big()
	big()
	big2()
	var rel []func()
	for range webhookMaxInflight {
		r, ok := e.s.ReserveWebhookBody(1 << 10)
		require.True(t, ok)
		rel = append(rel, r)
	}
	_, ok = e.s.ReserveWebhookBody(1)
	assert.False(t, ok, "并发满")
	for _, r := range rel {
		r()
	}
	_, ok = e.s.ReserveWebhookBody(webhookInflightBytes)
	assert.True(t, ok, "全部释放后预算复原")
}
