package sandboxes

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/jobs"
)

// queueOrbs 复用 fakeOrbs，SetSandboxNetwork 与 orbs.Service.SetSandboxNetwork 相同：入真实的持久任务队列，
// 再 jobs.Wait 等终态（调用方取消只移除等待者，任务照常执行）。
type queueOrbs struct {
	*fakeOrbs
	q        *jobs.Queue
	prov     string
	enqueued chan string
}

func (o *queueOrbs) SetSandboxNetwork(ctx context.Context, orbID, network string) error {
	o.rec("net:" + orbID + ":" + network)
	job, err := o.q.Enqueue(ctx, o.prov, orbID, jobs.OpSetNetwork, apigen.JobNetworkParams{Network: apigen.SandboxNetwork(network)})
	if err != nil {
		return err
	}
	o.enqueued <- job.ID
	done, err := o.q.Wait(ctx, job.ID)
	if err != nil {
		return err
	}
	if done.State != jobs.StateSucceeded {
		return errors.New("set_network failed")
	}
	return nil
}

// BX1-02：切到 none 的请求在任务入队后被取消，任务仍在队列里待 provider 执行；此时请求切回 egress，
// 不能按库里仍是 egress 的旧值短路返回，必须真的下发 set_network（否则 provider 随后断网，沙箱实际停在 none）。
// 两个任务按入队顺序执行完后，库值以最后成功的任务为准。
func TestNetworkPendingSwitchNotShortCircuited(t *testing.T) {
	var cfg *Config
	e := newEnv(t, func(c *Config) { cfg = c })
	q := jobs.New(e.st)
	o := &queueOrbs{fakeOrbs: e.orbs, q: q, prov: e.providerID(provFC), enqueued: make(chan string, 4)}
	e.s = New(*cfg, e.st, o)

	sb := e.create(map[string]any{"network": "egress"})
	require.Equal(t, "egress", e.row(sb.ID).Network)

	// 切到 none：任务入队后调用方断开。
	ctx, cancel := context.WithCancel(e.ctx)
	errc := make(chan error, 1)
	go func() {
		_, err := e.s.network(ctx, e.owner, networkParams{Sandbox: sb.ID, Network: "none"})
		errc <- err
	}()
	noneJob := <-o.enqueued
	cancel()
	require.Error(t, <-errc)
	require.Equal(t, "egress", e.row(sb.ID).Network, "任务尚未执行，库值不变")

	// 切回 egress：none 任务仍在途，必须入队新任务，而不是按旧库值直接成功。
	type result struct {
		res  any
		code string
	}
	done := make(chan result, 1)
	go func() {
		res, code := e.call("network", map[string]any{"sandbox": sb.ID, "network": "egress"})
		done <- result{res, code}
	}()
	var egressJob string
	select {
	case egressJob = <-o.enqueued:
	case r := <-done:
		t.Fatalf("在途切换期间按旧库值短路返回（code=%q）；provider 随后执行 none，沙箱实际断网", r.code)
	case <-time.After(5 * time.Second):
		t.Fatal("切回 egress 的请求既没入队也没返回")
	}

	// provider 按入队顺序执行两个任务。
	for _, want := range []string{noneJob, egressJob} {
		job, ok, err := q.Claim(e.ctx, o.prov, "", time.Second)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, want, job.ID)
		require.NoError(t, q.Complete(e.ctx, o.prov, job.ID, job.ClaimGen, jobs.Result{OK: true}))
	}
	r := <-done
	require.Empty(t, r.code)
	assert.Equal(t, apigen.SandboxNetworkEgress, r.res.(map[string]any)["sandbox"].(apigen.Sandbox).Network)
	assert.Equal(t, "egress", e.row(sb.ID).Network)
}
