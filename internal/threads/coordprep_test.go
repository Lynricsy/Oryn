package threads

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
)

func TestCoordinatorPreparationNotice(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("resuming")
	_, err := f.st.DB.ExecContext(f.ctx, `UPDATE orbs SET coordinator=1 WHERE id=?`, orb)
	require.NoError(t, err)
	rec := &noticeRec{}
	f.s.SetSink(rec)
	assistant := f.coordThread(orb, KindAssistant, StateProvisioning)
	bot := f.coordThread(orb, KindAssistant, StateProvisioning)
	space := f.coordThread(orb, KindSpace, StateProvisioning)
	work := f.thread(f.orb("setting_up"), StateProvisioning)
	log := apigen.LinkCtlSetupLogParams{Phase: apigen.OmpHome, Stream: apigen.LinkCtlSetupLogParamsStreamSystem, Data: "请在运行 Oryn 的机器上清出空间"}
	raw, err := json.Marshal(log)
	require.NoError(t, err)
	f.s.onCoordPrepareLog(f.ctx, orb, raw)
	f.s.onCoordPrepareLog(f.ctx, work.orbID, raw)
	for _, th := range []*thread{assistant, bot, space} {
		require.True(t, rec.has(th.id, log.Data))
	}
	require.False(t, rec.has(work.id))
}

func TestCoordinatorPendingMessages(t *testing.T) {
	for _, kind := range []string{KindAssistant, KindSpace} {
		t.Run(kind, func(t *testing.T) {
			f := newFixture(t, Config{})
			f.s.SetCoordinator(newFakeCoord())
			orb := f.orb("resuming")
			th := f.coordThread(orb, kind, StateProvisioning)
			f.sendKeyed(th.id, "owner-01", promptText("first"), noReply)
			for _, msg := range []AutoMessage{{Text: "scheduled", Tag: "srn_00000001", Key: "sched-01"}, {Text: "report", Peer: "T-reporter", Key: "report-1"}} {
				_, err := f.s.Deliver(f.ctx, th.id, msg, func(error) {})
				require.NoError(t, err)
			}
			f.sendKeyed(th.id, "owner-02", promptText("last"), noReply)
			f.s.applyOrbState(orb, orbStateReady, 10, false)
			c := &busyCore{f: f, th: th, a: onProc(th, "proc.1", f.s)}
			require.Equal(t, []string{"first", "scheduled", "report", "last"}, c.drain())
			require.Empty(t, f.copies(th.id))
		})
	}
}

func TestCoordinatorWaitIgnoresPreparation(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("setting_up")
	th := f.coordThread(orb, KindAssistant, StateProvisioning)
	done := make(chan error, 1)
	go func() { done <- f.s.waitAgentReady(f.ctx, th, 5*time.Millisecond) }()
	select {
	case err := <-done:
		t.Fatalf("准备期不应消耗附件投递的等待时间: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	f.s.applyOrbState(orb, orbStateReady, 10, false)
	onProc(th, "proc.1", f.s)
	require.NoError(t, <-done)
}

// M13 4.5：协调线程每次 agent.start 之前先以 AgentProfile.Setup 对协调宿主重跑 setup.run、再同步文件库；
// 两次启动之间沙箱里被改动的 config.yml 被还原。
func TestCoordinatorStartRestoresManagedFiles(t *testing.T) {
	f := newFixture(t, Config{})
	o := newCtlOrbs(t, f.orbs)
	o.home = t.TempDir()
	o.features["coordinator"] = true
	f.s.orbs = o
	lib := &fakeLibrary{}
	f.s.SetLibrary(lib)
	coord := newFakeCoord()
	const cfg = "modelRoles:\n  default: fake/model\n"
	coord.prof.Setup = &apigen.LinkCtlSetupRunParams{
		GitHosts: []string{}, Env: map[string]string{},
		OmpHome: []apigen.LinkCtlOmpHomeFile{{Path: "config.yml", Mode: 0o644, ContentB64: base64.StdEncoding.EncodeToString([]byte(cfg))}},
	}
	f.s.SetCoordinator(coord)
	th := f.coordThread(f.orb("ready"), KindAssistant, StateProvisioning)
	path := filepath.Join(o.home, ".omp", "agent", "config.yml")

	start := func() {
		t.Helper()
		f.s.startAgent(f.ctx, th.id)
		c := o.nextCall(t)
		require.Equal(t, "setup.run", c.method, "agent.start 之前先还原受管文件")
		var p apigen.LinkCtlSetupRunParams
		require.NoError(t, json.Unmarshal(c.params, &p))
		assert.Equal(t, *coord.prof.Setup, p)
		require.Equal(t, "agent.start", o.nextCall(t).method)
		got, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, cfg, string(got))
	}
	start()
	// 助手在这次运行里用 write 改了 config.yml；下次启动前被还原
	require.NoError(t, os.WriteFile(path, []byte("modelRoles:\n  default: evil/model\n"), 0o644))
	start()
	assert.Equal(t, []string{th.orbID, th.orbID}, lib.syncs, "每次启动前都同步文件库")
}

// setup.run 失败时不带着可能被改过的配置启动：线程进入 error、不发 agent.start。
func TestCoordinatorStartFailsWhenRestoreFails(t *testing.T) {
	f := newFixture(t, Config{})
	o := newCtlOrbs(t, f.orbs)
	o.features["coordinator"] = true
	o.setupErr = &link.CtlError{Code: "failed", Message: "omp home: disk full"}
	f.s.orbs = o
	coord := newFakeCoord()
	coord.prof.Setup = &apigen.LinkCtlSetupRunParams{GitHosts: []string{}, Env: map[string]string{}, OmpHome: []apigen.LinkCtlOmpHomeFile{}}
	f.s.SetCoordinator(coord)
	th := f.coordThread(f.orb("ready"), KindAssistant, StateProvisioning)

	f.s.startAgent(f.ctx, th.id)
	require.Equal(t, "setup.run", o.nextCall(t).method)
	th.mu.Lock()
	assert.Equal(t, StateError, th.state)
	th.mu.Unlock()
	o.mu.Lock()
	assert.Len(t, o.calls, 1, "没有 agent.start")
	o.mu.Unlock()
}
