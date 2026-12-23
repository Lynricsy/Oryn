package threads

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/store/storetest"
)

// forkLinkedOrbs 的 Create 建真实的 orb 行，CopyLinked 同 orbs.Service 复制挂载行。
type forkLinkedOrbs struct {
	nopOrbs
	st *store.Store
}

func (o *forkLinkedOrbs) Create(ctx context.Context, _ OrbCreate) (db.Orb, error) {
	id, err := createOrbRow(ctx, o.st, "requested")
	if err != nil {
		return db.Orb{}, err
	}
	return o.st.Q.GetOrb(ctx, id)
}

func (o *forkLinkedOrbs) CopyLinked(ctx context.Context, fromOrb, toOrb string) error {
	return o.st.Q.CopyOrbRepos(ctx, db.CopyOrbReposParams{ToOrb: toOrb, FromOrb: fromOrb, Now: 2})
}

// M53 S4：fork copy 新建的 orb 在绑定线程之前接替源 orb 的关联仓库挂载（新行 pending）。
func TestForkCopyCopiesLinkedRepos(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t, ctx, t.TempDir())
	t.Cleanup(func() { _ = st.Close() })
	src, err := createOrbRow(ctx, st, "ready")
	require.NoError(t, err)
	var want []string
	for _, name := range []string{"core", "docs"} {
		pid := ids.New("prj")
		require.NoError(t, st.Q.CreateProject(ctx, db.CreateProjectParams{ID: pid, Name: name, RepoUrl: new("https://github.com/acme/" + name), CreatedAt: 1, UpdatedAt: 1}))
		_, err := st.Q.InsertOrbRepo(ctx, db.InsertOrbRepoParams{OrbID: src, ProjectID: pid, MountName: name, CreatedAt: 1})
		require.NoError(t, err)
		require.NoError(t, st.Q.SetOrbRepoState(ctx, db.SetOrbRepoStateParams{State: "ready", OrbID: src, MountName: name}))
		want = append(want, pid+":"+name)
	}
	const id = "T-fork-linked"
	require.NoError(t, st.Q.CreateThread(ctx, db.CreateThreadParams{Kind: "work", ID: id, TitleSource: "auto", State: StateProvisioning, SessionDir: "~/.oryn/threads/" + id}))
	op := forkOp{Stage: forkStageCreateOrb, Src: "T-src", SrcOrb: src, SnapshotID: "oryn-snap-linked", Type: "medium"}
	_, err = st.DB.Exec(`UPDATE threads SET fork_op = ? WHERE id = ?`, op.bytes(), id)
	require.NoError(t, err)

	s := New(Config{DataDir: t.TempDir()}, st, &forkLinkedOrbs{st: st})
	t.Cleanup(s.Close)
	var orbID string
	require.Eventually(t, func() bool {
		th, err := st.Q.GetThread(ctx, id)
		if err != nil || th.OrbID == nil {
			return false
		}
		orbID = *th.OrbID
		return true
	}, 5*time.Second, 10*time.Millisecond)

	rows, err := st.Q.ListOrbRepos(ctx, orbID)
	require.NoError(t, err)
	var got []string
	for _, r := range rows {
		got = append(got, r.ProjectID+":"+r.MountName)
		assert.Equal(t, "pending", r.State)
	}
	assert.Equal(t, want, got, "新 orb 的挂载与源 orb 一致")
}
