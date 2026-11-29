package threads

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/orbs"
)

// OD1-03：删除线程时它的 agent.start 仍在 orbd 上等应答（runner 的登录 shell 较慢）：删除发出的 agent.stop 可能先于这次
// 启动生效，迟到的成功应答须补发 agent.stop，且不再登记已删线程的 SSH 公钥。
func TestDeleteThreadDuringAgentStart(t *testing.T) {
	f := newFixture(t, Config{})
	f.projectWithID("prj_a")
	o := newCtlOrbs(t, f.orbs)
	mo := &memOrbs{Orbs: o, kinds: map[string]string{}, feats: map[string][]string{}}
	f.s.orbs = mo
	ra := newFakeRunnerAgent()
	f.s.SetRunnerAgent(ra)
	runner := f.orb("ready")
	mo.kinds[runner], mo.feats[runner] = orbs.KindRunner, []string{"fs", orbs.FeatureOmpHomeApply, "ssh"}
	o.startPub = "ssh-ed25519 AAAAkey1"
	entered, release := make(chan struct{}), make(chan struct{})
	o.startHook = func() {
		close(entered)
		<-release
	}
	th := f.threadIn(runner, "prj_a")

	done := make(chan struct{})
	go func() {
		defer close(done)
		f.s.startAgent(f.ctx, th.id)
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("agent.start 未到达 orbd")
	}
	require.NoError(t, f.s.Delete(f.ctx, th.id))
	close(release)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("startAgent 未返回")
	}

	o.mu.Lock()
	var methods []string
	for _, c := range o.calls {
		if c.method == "agent.start" || c.method == "agent.stop" {
			methods = append(methods, c.method)
		}
	}
	o.mu.Unlock()
	// agent.start 在 orbd 上挂住时先到达；其后删除的 agent.stop 不能停掉尚未发布的启动，应答迟到后须再停一次
	assert.Equal(t, []string{"agent.start", "agent.stop", "agent.stop"}, methods)
	assert.Empty(t, ra.key(th.id), "已删线程的 SSH 公钥不得被重新登记")
}
