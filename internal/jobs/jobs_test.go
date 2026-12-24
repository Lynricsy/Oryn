package jobs

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

type fixture struct {
	st    *store.Store
	q     *Queue
	srv   *httptest.Server
	prov  db.Provider
	token string

	mu       sync.Mutex
	claimed  []db.Job
	finished []db.Job
	oks      []bool
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	f := &fixture{st: st, q: New(st), token: ids.Token("opv")}
	id := ids.New("prov")
	require.NoError(t, st.Q.CreateProvider(ctx, db.CreateProviderParams{ID: id, Name: "local", TokenHash: ids.Hash(f.token), CreatedAt: time.Now().UnixMilli()}))
	f.prov, err = st.Q.GetProvider(ctx, id)
	require.NoError(t, err)
	f.q.SetHooks(Hooks{
		OnClaimed: func(_ context.Context, j db.Job) {
			f.mu.Lock()
			f.claimed = append(f.claimed, j)
			f.mu.Unlock()
		},
		OnFinished: func(_ context.Context, j db.Job, ok bool) {
			f.mu.Lock()
			f.finished = append(f.finished, j)
			f.oks = append(f.oks, ok)
			f.mu.Unlock()
		},
	})
	f.srv = httptest.NewServer(f.q.Handler())
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fixture) post(t *testing.T, path string, body any, out any) int {
	t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, f.srv.URL+path, bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+f.token)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	if out != nil && resp.StatusCode == http.StatusOK {
		require.NoError(t, json.NewDecoder(resp.Body).Decode(out))
	}
	return resp.StatusCode
}

func hello(instance string) apigen.ProviderHelloRequest {
	return apigen.ProviderHelloRequest{
		InstanceID: instance, Driver: apigen.Docker, Version: "test",
		Capabilities: apigen.ProviderCapabilities{Freeze: true, MustExist: new(true), Snapshot: true},
		Types:        []apigen.OrbType{{Name: "small", Cpus: 2, MemoryMB: 4096}}, DefaultType: "small",
	}
}

func TestHelloLeaseAndBye(t *testing.T) {
	f := newFixture(t)
	var res apigen.ProviderHelloResponse
	require.Equal(t, http.StatusOK, f.post(t, "/provider/v1/hello", hello("a"), &res))
	assert.Equal(t, f.prov.ID, res.ProviderID)
	assert.Equal(t, 45, res.LeaseSeconds)

	p, err := f.st.Q.GetProvider(context.Background(), f.prov.ID)
	require.NoError(t, err)
	assert.Equal(t, "docker", p.Driver)
	assert.JSONEq(t, `[{"name":"small","cpus":2,"memoryMB":4096}]`, p.OrbTypes)

	// 另一实例：租约未过期 → 409。
	assert.Equal(t, http.StatusConflict, f.post(t, "/provider/v1/hello", hello("b"), nil))
	assert.Equal(t, http.StatusConflict, f.post(t, "/provider/v1/jobs/claim", apigen.ProviderClaimRequest{InstanceID: "b"}, nil))
	// 同一实例重复 hello 视为续租。
	assert.Equal(t, http.StatusOK, f.post(t, "/provider/v1/hello", hello("a"), nil))
	// bye 后另一实例可接管。
	assert.Equal(t, http.StatusNoContent, f.post(t, "/provider/v1/bye", map[string]string{"instanceId": "a"}, nil))
	assert.Equal(t, http.StatusOK, f.post(t, "/provider/v1/hello", hello("b"), nil))

	// 租约过期后也可接管。
	f.q.Now = func() time.Time { return time.Now().Add(time.Minute) }
	assert.Equal(t, http.StatusOK, f.post(t, "/provider/v1/hello", hello("c"), nil))

	// 声明 allowMultiple 的两个实例可并存。
	f.q.Now = time.Now
	m := hello("c")
	m.AllowMultiple = true
	assert.Equal(t, http.StatusOK, f.post(t, "/provider/v1/hello", m, nil))
	m.InstanceID = "d"
	assert.Equal(t, http.StatusOK, f.post(t, "/provider/v1/hello", m, nil))
}

func TestUnauthorized(t *testing.T) {
	f := newFixture(t)
	f.token = "opv_nope"
	assert.Equal(t, http.StatusUnauthorized, f.post(t, "/provider/v1/hello", hello("a"), nil))
	f.token = "odt_x"
	assert.Equal(t, http.StatusUnauthorized, f.post(t, "/provider/v1/jobs/claim", apigen.ProviderClaimRequest{InstanceID: "a"}, nil))
}

func TestClaimCompleteAndWait(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	require.Equal(t, http.StatusOK, f.post(t, "/provider/v1/hello", hello("a"), nil))

	// 空队列：超时 204。
	start := time.Now()
	assert.Equal(t, http.StatusNoContent, f.post(t, "/provider/v1/jobs/claim", apigen.ProviderClaimRequest{InstanceID: "a", WaitSeconds: 1}, nil))
	assert.GreaterOrEqual(t, time.Since(start), 900*time.Millisecond)

	// 长轮询中途入队 → 立即返回。
	type claimRes struct {
		code int
		res  apigen.ProviderClaimResponse
	}
	got := make(chan claimRes, 1)
	go func() {
		var r apigen.ProviderClaimResponse
		code := f.post(t, "/provider/v1/jobs/claim", apigen.ProviderClaimRequest{InstanceID: "a", WaitSeconds: 10}, &r)
		got <- claimRes{code, r}
	}()
	time.Sleep(150 * time.Millisecond)
	params := apigen.JobSpawnParams{Image: "img", Type: "small", Env: apigen.JobSpawnEnv{OrynURL: "http://x", OrynOrbID: "orb-1", OrynOrbToken: "oot_secret"}}
	job, err := f.q.Enqueue(ctx, f.prov.ID, "", OpSpawn, params)
	require.NoError(t, err)
	var c claimRes
	select {
	case c = <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("long poll did not return")
	}
	require.Equal(t, http.StatusOK, c.code)
	assert.Equal(t, job.ID, c.res.Job.ID)
	assert.Equal(t, apigen.Spawn, c.res.Job.Op)
	assert.Equal(t, 1, c.res.Job.Attempt)
	assert.Equal(t, "oot_secret", c.res.Job.Params["env"].(map[string]any)["ORYN_ORB_TOKEN"])

	waited := make(chan db.Job, 1)
	go func() {
		j, err := f.q.Wait(ctx, job.ID)
		assert.NoError(t, err)
		waited <- j
	}()
	time.Sleep(50 * time.Millisecond)
	require.Equal(t, http.StatusNoContent, f.post(t, "/provider/v1/jobs/"+job.ID+"/complete", apigen.ProviderCompleteRequest{ClaimGen: c.res.Job.ClaimGen, Ok: true, Output: "done", DurationMs: 5}, nil))
	select {
	case j := <-waited:
		assert.Equal(t, StateSucceeded, j.State)
		assert.Equal(t, "done", j.Output)
		assert.NotContains(t, j.Params, "oot_secret", "token scrubbed after finish")
	case <-time.After(5 * time.Second):
		t.Fatal("Wait did not return")
	}
	// 已完成的任务再上报 → 409；Wait 已终态任务立即返回。
	assert.Equal(t, http.StatusConflict, f.post(t, "/provider/v1/jobs/"+job.ID+"/complete", apigen.ProviderCompleteRequest{ClaimGen: c.res.Job.ClaimGen, Ok: true}, nil))
	assert.Equal(t, http.StatusNotFound, f.post(t, "/provider/v1/jobs/job_nope/complete", apigen.ProviderCompleteRequest{Ok: true}, nil))
	j, err := f.q.Wait(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, StateSucceeded, j.State)

	f.mu.Lock()
	defer f.mu.Unlock()
	require.Len(t, f.claimed, 1)
	require.Len(t, f.finished, 1)
	assert.True(t, f.oks[0])
}

func TestRetryUntilMaxAttempts(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	require.Equal(t, http.StatusOK, f.post(t, "/provider/v1/hello", hello("a"), nil))
	job, err := f.q.Enqueue(ctx, f.prov.ID, "", OpDelete, nil)
	require.NoError(t, err)
	for attempt := 1; attempt <= 3; attempt++ {
		var r apigen.ProviderClaimResponse
		require.Equal(t, http.StatusOK, f.post(t, "/provider/v1/jobs/claim", apigen.ProviderClaimRequest{InstanceID: "a", WaitSeconds: 1}, &r))
		assert.Equal(t, attempt, r.Job.Attempt)
		e := "boom"
		require.Equal(t, http.StatusNoContent, f.post(t, "/provider/v1/jobs/"+job.ID+"/complete", apigen.ProviderCompleteRequest{ClaimGen: r.Job.ClaimGen, Ok: false, Error: &e}, nil))
	}
	j, err := f.q.Wait(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, StateFailed, j.State)
	assert.EqualValues(t, 3, j.Attempt)
	assert.Equal(t, "boom", *j.Error)
	assert.Equal(t, http.StatusNoContent, f.post(t, "/provider/v1/jobs/claim", apigen.ProviderClaimRequest{InstanceID: "a", WaitSeconds: 0}, nil))
	f.mu.Lock()
	defer f.mu.Unlock()
	assert.Len(t, f.claimed, 3)
	require.Len(t, f.finished, 1)
	assert.False(t, f.oks[0])
}

// provider 明确拒绝调整配置时不重试；别的失败（例如 docker 出错）照常重试。
func TestResizeRefusalIsNotRetried(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	require.Equal(t, http.StatusOK, f.post(t, "/provider/v1/hello", hello("a"), nil))
	job, err := f.q.Enqueue(ctx, f.prov.ID, "", OpResize, apigen.JobResizeParams{Type: "small"})
	require.NoError(t, err)
	for _, e := range []string{"docker: exit status 1", "resize_busy: 放不下"} {
		var r apigen.ProviderClaimResponse
		require.Equal(t, http.StatusOK, f.post(t, "/provider/v1/jobs/claim", apigen.ProviderClaimRequest{InstanceID: "a", WaitSeconds: 1}, &r))
		require.Equal(t, http.StatusNoContent, f.post(t, "/provider/v1/jobs/"+job.ID+"/complete", apigen.ProviderCompleteRequest{ClaimGen: r.Job.ClaimGen, Ok: false, Error: &e}, nil))
	}
	j, err := f.q.Wait(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, StateFailed, j.State)
	assert.EqualValues(t, 2, j.Attempt)
}

func TestLeaseExpiryRequeue(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.q.ClaimLease = 20 * time.Millisecond
	job, err := f.q.Enqueue(ctx, f.prov.ID, "", OpSnapshot, apigen.JobSnapshotParams{SnapshotID: "oryn-snap-x"})
	require.NoError(t, err)
	c, ok, err := f.q.Claim(ctx, f.prov.ID, "", 0)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, job.ID, c.ID)
	time.Sleep(40 * time.Millisecond)
	require.NoError(t, f.q.Sweep(ctx))
	j, err := f.st.Q.GetJob(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, StateQueued, j.State)
	// 过期后迟到的完成上报被拒绝。
	assert.ErrorIs(t, f.q.Complete(ctx, f.prov.ID, job.ID, c.ClaimGen, Result{OK: true}), ErrNotClaimed)

	for range 2 {
		_, ok, err = f.q.Claim(ctx, f.prov.ID, "", 0)
		require.NoError(t, err)
		require.True(t, ok)
		time.Sleep(40 * time.Millisecond)
		require.NoError(t, f.q.Sweep(ctx))
	}
	j, err = f.st.Q.GetJob(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, StateFailed, j.State)
	assert.EqualValues(t, 3, j.Attempt)
}

func TestTailOutput(t *testing.T) {
	s := string(bytes.Repeat([]byte("界"), MaxOutputBytes))
	out := TailOutput(s)
	assert.LessOrEqual(t, len(out), MaxOutputBytes)
	assert.True(t, len(out) > MaxOutputBytes-4)
	assert.Equal(t, "界", out[:3])
	assert.Equal(t, "abc", TailOutput("abc"))
}

func TestPerOrbSerialization(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for _, id := range []string{"orb-a", "orb-b"} {
		require.NoError(t, f.st.Q.CreateOrb(ctx, db.CreateOrbParams{ID: id, ProviderID: f.prov.ID, Type: "s", State: "requested", StateChangedAt: 1, TokenHash: id, CreatedAt: 1}))
	}
	a1, err := f.q.Enqueue(ctx, f.prov.ID, "orb-a", OpSpawn, nil)
	require.NoError(t, err)
	a2, err := f.q.Enqueue(ctx, f.prov.ID, "orb-a", OpDelete, nil)
	require.NoError(t, err)
	b1, err := f.q.Enqueue(ctx, f.prov.ID, "orb-b", OpSpawn, nil)
	require.NoError(t, err)

	j, ok, err := f.q.Claim(ctx, f.prov.ID, "", 0)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, a1.ID, j.ID)
	a1Gen := j.ClaimGen
	// orb-a 有在途任务：下一条应为 orb-b 的任务，而不是 a2。
	j, ok, err = f.q.Claim(ctx, f.prov.ID, "", 0)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, b1.ID, j.ID)
	_, ok, err = f.q.Claim(ctx, f.prov.ID, "", 0)
	require.NoError(t, err)
	assert.False(t, ok, "a2 blocked while a1 is claimed")

	// 长轮询中的认领在 a1 完成后立即拿到 a2。
	got := make(chan string, 1)
	go func() {
		j, ok, err := f.q.Claim(ctx, f.prov.ID, "", 5*time.Second)
		if err == nil && ok {
			got <- j.ID
		} else {
			got <- ""
		}
	}()
	time.Sleep(100 * time.Millisecond)
	require.NoError(t, f.q.Complete(ctx, f.prov.ID, a1.ID, a1Gen, Result{OK: true}))
	select {
	case id := <-got:
		assert.Equal(t, a2.ID, id)
	case <-time.After(5 * time.Second):
		t.Fatal("a2 not claimed after a1 finished")
	}
}

// 迟到的旧认领完成上报不能被当作新认领的结果（CP3）。
func TestCompleteFencedByClaimGen(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	job, err := f.q.Enqueue(ctx, f.prov.ID, "", OpDelete, nil)
	require.NoError(t, err)
	first, ok, err := f.q.Claim(ctx, f.prov.ID, "", 0)
	require.NoError(t, err)
	require.True(t, ok)
	assert.EqualValues(t, 1, first.ClaimGen)

	// 第一次认领租约过期 → 重排 → 第二次认领。
	f.q.Now = func() time.Time { return time.Now().Add(f.q.ClaimLease + time.Minute) }
	require.NoError(t, f.q.Sweep(ctx))
	f.q.Now = time.Now
	second, ok, err := f.q.Claim(ctx, f.prov.ID, "", 0)
	require.NoError(t, err)
	require.True(t, ok)
	assert.EqualValues(t, 2, second.ClaimGen)

	// 第一次认领的迟到结果（HTTP 与直接调用都一样）被拒绝，任务仍是第二次认领。
	assert.Equal(t, http.StatusConflict, f.post(t, "/provider/v1/jobs/"+job.ID+"/complete",
		apigen.ProviderCompleteRequest{ClaimGen: first.ClaimGen, Ok: true}, nil))
	assert.ErrorIs(t, f.q.Complete(ctx, f.prov.ID, job.ID, first.ClaimGen, Result{OK: false, Error: "late"}), ErrNotClaimed)
	j, err := f.st.Q.GetJob(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, StateClaimed, j.State)
	assert.EqualValues(t, 2, j.ClaimGen)

	require.Equal(t, http.StatusNoContent, f.post(t, "/provider/v1/jobs/"+job.ID+"/complete",
		apigen.ProviderCompleteRequest{ClaimGen: second.ClaimGen, Ok: true}, nil))
	j, err = f.st.Q.GetJob(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, StateSucceeded, j.State)
}

// 巡检读到过期认领后，该认领被重排并重新认领：巡检用读到的旧记录处理时不得动到新认领（CP3）。
func TestSweepStaleReadDoesNotTouchNewerClaim(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	job, err := f.q.Enqueue(ctx, f.prov.ID, "", OpDelete, nil)
	require.NoError(t, err)
	_, ok, err := f.q.Claim(ctx, f.prov.ID, "", 0)
	require.NoError(t, err)
	require.True(t, ok)
	f.q.Now = func() time.Time { return time.Now().Add(f.q.ClaimLease + time.Minute) }
	now := f.q.nowMs()
	expired, err := f.st.Q.ListExpiredClaimedJobs(ctx, &now)
	require.NoError(t, err)
	require.Len(t, expired, 1)
	stale := expired[0]

	// 与巡检竞争：该认领先被（另一轮巡检）重排，再被重新认领。
	require.NoError(t, f.q.Sweep(ctx))
	f.q.Now = time.Now
	newer, ok, err := f.q.Claim(ctx, f.prov.ID, "", 0)
	require.NoError(t, err)
	require.True(t, ok)

	assert.ErrorIs(t, f.q.finishAttempt(ctx, stale, Result{OK: false, Error: "claim lease expired"}), ErrNotClaimed)
	j, err := f.st.Q.GetJob(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, StateClaimed, j.State)
	assert.Equal(t, newer.ClaimGen, j.ClaimGen)
	assert.EqualValues(t, 2, j.Attempt)
}

// 两个实例的 hello 交错：B 鉴权读到「无人持有」之后，A 拿到租约；B 必须得到 409（CP15）。
func TestHelloLeaseAcquireIsAtomic(t *testing.T) {
	f := newFixture(t)
	var fired atomic.Bool
	f.q.hookAfterAuth = func() {
		if fired.CompareAndSwap(false, true) {
			// 在 B 的请求处理途中插入 A 的 hello（A 的请求再次进入钩子时直接放行）。
			assert.Equal(t, http.StatusOK, f.post(t, "/provider/v1/hello", hello("a"), nil))
		}
	}
	assert.Equal(t, http.StatusConflict, f.post(t, "/provider/v1/hello", hello("b"), nil))
	p, err := f.st.Q.GetProvider(context.Background(), f.prov.ID)
	require.NoError(t, err)
	assert.Equal(t, "a", *p.InstanceID)

	// claim 续租同理：A 持有未过期租约时，B 的 claim 即使鉴权时读到的是旧行也拿不到。
	f.q.hookAfterAuth = nil
	assert.Equal(t, http.StatusConflict, f.post(t, "/provider/v1/jobs/claim", apigen.ProviderClaimRequest{InstanceID: "b"}, nil))
	p, err = f.st.Q.GetProvider(context.Background(), f.prov.ID)
	require.NoError(t, err)
	assert.Equal(t, "a", *p.InstanceID)
}

// 认领已经写库、应答没有到达 provider（控制面被强杀、连接断了）：同一个标识再来，拿回同一次认领，不等租约过期，也不多算一次尝试。
func TestLostClaimIsRepeated(t *testing.T) {
	f := newFixture(t)
	require.Equal(t, http.StatusOK, f.post(t, "/provider/v1/hello", hello("a"), nil))
	job, err := f.q.Enqueue(t.Context(), f.prov.ID, "", OpDelete, map[string]any{})
	require.NoError(t, err)
	claim := func(key string) (int, apigen.ProviderJob) {
		var r apigen.ProviderClaimResponse
		code := f.post(t, "/provider/v1/jobs/claim", apigen.ProviderClaimRequest{InstanceID: "a", ClaimKey: &key}, &r)
		return code, r.Job
	}
	code, _ := claim("key-1") // 这份应答没有到达
	require.Equal(t, http.StatusOK, code)

	f.srv.Close()
	f.q = New(f.st)
	f.srv = httptest.NewServer(f.q.Handler())
	t.Cleanup(f.srv.Close)
	code, _ = claim("key-2")
	assert.Equal(t, http.StatusNoContent, code, "别的 worker 拿不到")
	code, got := claim("key-1")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, job.ID, got.ID)
	assert.EqualValues(t, 1, got.ClaimGen)
	assert.Equal(t, 1, got.Attempt)

	require.NoError(t, f.q.Complete(t.Context(), f.prov.ID, job.ID, got.ClaimGen, Result{OK: true}))
	code, _ = claim("key-1")
	assert.Equal(t, http.StatusNoContent, code, "完成之后不再给")
}

// 断网后 provider 已经重新来认领，控制面还没发现旧连接死了：任务落到旧请求上，新请求也立即拿到。
func TestClaimOnDeadRequestReachesNewOne(t *testing.T) {
	f := newFixture(t)
	type claimed struct {
		job db.Job
		ok  bool
	}
	got := make(chan claimed, 2)
	for range 2 {
		go func() {
			job, ok, err := f.q.Claim(t.Context(), f.prov.ID, "key-1", 20*time.Second)
			assert.NoError(t, err)
			got <- claimed{job, ok}
		}()
	}
	time.Sleep(50 * time.Millisecond) // 让两条都等上；没等上也不影响结论
	job, err := f.q.Enqueue(t.Context(), f.prov.ID, "", OpDelete, map[string]any{})
	require.NoError(t, err)
	for range 2 {
		select {
		case c := <-got:
			assert.True(t, c.ok)
			assert.Equal(t, job.ID, c.job.ID)
			assert.EqualValues(t, 1, c.job.ClaimGen)
		case <-time.After(5 * time.Second):
			t.Fatal("新请求一直等到长轮询超时")
		}
	}
}

// provider 进程没了、新实例能证明这一点时，立即接手它的任务；它迟到的回报（成功或失败）都不算数。证明不了时不动。
func TestReplacedInstanceReleasesClaims(t *testing.T) {
	for _, late := range []bool{true, false} {
		f := newFixture(t)
		ctx := context.Background()
		claim := func(inst, key string) (r apigen.ProviderClaimResponse, code int) {
			code = f.post(t, "/provider/v1/jobs/claim", apigen.ProviderClaimRequest{InstanceID: inst, ClaimKey: &key}, &r)
			return
		}
		require.Equal(t, http.StatusOK, f.post(t, "/provider/v1/hello", hello("a"), nil))
		j, err := f.q.Enqueue(ctx, f.prov.ID, "", OpDeleteSnapshot, map[string]any{})
		require.NoError(t, err)
		first, code := claim("a", "k1")
		require.Equal(t, http.StatusOK, code)

		// 只是另一个实例，不能证明 a 已经结束
		assert.Equal(t, http.StatusConflict, f.post(t, "/provider/v1/hello", hello("b"), nil))
		h := hello("b")
		h.ReplacesInstanceIds = []string{"", "x"}
		assert.Equal(t, http.StatusConflict, f.post(t, "/provider/v1/hello", h, nil))
		row, err := f.st.Q.GetJob(ctx, j.ID)
		require.NoError(t, err)
		require.Equal(t, StateClaimed, row.State)

		h.ReplacesInstanceIds = []string{"a"}
		require.Equal(t, http.StatusOK, f.post(t, "/provider/v1/hello", h, nil))
		report := func(gen int64, ok bool) int {
			return f.post(t, "/provider/v1/jobs/"+j.ID+"/complete", apigen.ProviderCompleteRequest{ClaimGen: gen, Ok: ok}, nil)
		}
		assert.Equal(t, http.StatusConflict, report(first.Job.ClaimGen, late), "重排之后、再次认领之前")
		second, code := claim("b", "k2")
		require.Equal(t, http.StatusOK, code)
		require.Equal(t, j.ID, second.Job.ID)
		assert.Equal(t, http.StatusConflict, report(first.Job.ClaimGen, late), "再次认领之后")

		// 续租时重复同样的申报（上一次的应答丢了）不影响自己手里的任务
		require.Equal(t, http.StatusOK, f.post(t, "/provider/v1/hello", h, nil))
		assert.Equal(t, http.StatusNoContent, report(second.Job.ClaimGen, true))
		row, err = f.st.Q.GetJob(ctx, j.ID)
		require.NoError(t, err)
		assert.Equal(t, StateSucceeded, row.State)
	}
}
