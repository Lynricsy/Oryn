package boxes

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// app 在 box 上建一个 app 行；live 为真时挂一个 live release id（只写列，不建 release 行）。
func (e *env) app(boxID, name, root string, source, live bool) {
	e.t.Helper()
	id := ids.New("bxa")
	n, err := e.st.Q.CountBoxApps(e.ctx, boxID)
	require.NoError(e.t, err)
	require.NoError(e.t, e.st.Q.CreateBoxApp(e.ctx, db.CreateBoxAppParams{
		ID: id, BoxID: boxID, Name: name, Port: 30000 + n, Public: true,
		Repo: "github.com/acme/x", Root: root, Source: source, CreatedAt: 1, UpdatedAt: 1,
	}))
	if live {
		rel := ids.New("bxr")
		_, err := e.st.Q.SetBoxAppLive(e.ctx, db.SetBoxAppLiveParams{
			LiveReleaseID: &rel, Repo: "github.com/acme/x", Root: root, Source: source, UpdatedAt: 2, ID: id,
		})
		require.NoError(e.t, err)
	}
}

func TestBoxOwnerStopSettlesHeldAnswers(t *testing.T) {
	e := newEnv(t, at("2026-11-20T12:00:00Z"))
	for _, actor := range []string{ActorAgent, ActorAssistant, ActorOwner} {
		t.Run(actor, func(t *testing.T) {
			b := e.box(actor, orbs.StateReady)
			_, err := e.st.DB.Exec(`INSERT INTO threads(id,orb_id,state_changed_at,session_dir,created_at,updated_at)
				VALUES (?,?,1,'d',1,1)`, actor, b.OrbID)
			require.NoError(t, err)
			_, err = e.st.DB.Exec(`INSERT INTO held_answers(id,thread_id,kind,request_id,key,state,body_enc,held_at,send_at)
				VALUES (?,?,'ui','r',?,'held',x'01',1,3001)`, actor, actor, actor)
			require.NoError(t, err)
			_, err = e.st.DB.Exec(`INSERT INTO thread_recoveries(thread_id,id,file,entry_id,provider,model,phase,reason,since,due_at)
				VALUES (?,'r','m','failed','lab','m','waiting','quota',1,2)`, actor)
			require.NoError(t, err)
			var notified string
			e.s.cfg.OwnerStopped = func(id string) {
				row, err := e.st.Reader().GetHeldAnswer(e.ctx, actor)
				require.NoError(t, err)
				require.Equal(t, "failed", row.State, "唤醒前必须已提交")
				notified = id
			}
			_, err = e.s.Stop(e.ctx, b.ID, Actor{Kind: actor, ThreadID: actor})
			require.NoError(t, err)
			row, err := e.st.Q.GetHeldAnswer(e.ctx, actor)
			require.NoError(t, err)
			var pending bool
			require.NoError(t, e.st.DB.QueryRow(`SELECT EXISTS (SELECT 1 FROM thread_recoveries WHERE thread_id=?)`, actor).Scan(&pending))
			require.Equal(t, actor != ActorOwner, pending)
			if actor == ActorOwner {
				require.Equal(t, b.OrbID, notified)
				require.Equal(t, "failed", row.State)
				require.Equal(t, new("stopped"), row.Reason)
				require.Nil(t, row.BodyEnc)
				require.Equal(t, new(e.row(actor).DesiredAt), row.SettledAt)
			} else {
				require.Empty(t, notified)
				require.Equal(t, "held", row.State)
				require.Equal(t, []byte{1}, row.BodyEnc)
			}
		})
	}
}

func TestThreadTarget(t *testing.T) {
	e := newEnv(t, at("2026-11-20T12:00:00Z"))
	b := e.box("b1", orbs.StateReady)
	e.app(b.ID, "hello", "", true, true)
	e.app(b.ID, "crm", "crm", true, true)
	e.app(b.ID, "bin", "bin", false, true)
	e.app(b.ID, "fresh", "", true, false)

	for _, tc := range []struct {
		name, box, app, cwd, code string
	}{
		{name: "machine", box: "b1", cwd: "~"},
		{name: "machine by id", box: b.ID, cwd: "~"},
		{name: "app at repo root", box: "b1", app: "hello", cwd: "~/apps/hello/current"},
		{name: "app in subfolder", box: "b1", app: "crm", cwd: "~/apps/crm/current/crm"},
		{name: "artifact-only app ignores root", box: "b1", app: "bin", cwd: "~/apps/bin/current"},
		{name: "first deploy in flight", box: "b1", app: "fresh", code: CodeAppNotDeployed},
		{name: "unknown app", box: "b1", app: "nope", code: CodeAppNotFound},
		{name: "unknown box", box: "zz", code: CodeBoxNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			orbID, cwd, err := e.s.ThreadTarget(e.ctx, tc.box, tc.app)
			if tc.code != "" {
				assert.Equal(t, tc.code, codeOf(err), "ThreadTarget(%q, %q) err = %v", tc.box, tc.app, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, b.OrbID, orbID)
			assert.Equal(t, tc.cwd, cwd)
		})
	}

	_, err := e.s.Stop(e.ctx, "b1", Actor{Kind: ActorOwner})
	require.NoError(t, err)
	_, _, err = e.s.ThreadTarget(e.ctx, "b1", "")
	assert.Equal(t, CodeBoxStopped, codeOf(err), "停着的 box 不能开线程")
}
