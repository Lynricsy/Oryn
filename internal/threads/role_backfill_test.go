package threads

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// cancelSink 在收到第一次推送时调用 fn。
type cancelSink struct {
	indexSink
	once sync.Once
	fn   func()
}

func (c *cancelSink) IndexUpsert(t apigen.Thread) {
	c.indexSink.IndexUpsert(t)
	c.once.Do(c.fn)
}

func roleLine(id, parent, source, role string) string {
	return fmt.Sprintf(`{"type":"custom","id":%q,"parentId":%q,"customType":"oryn-model-source","data":{"v":1,"source":%q,"model":"p/m","role":%q}}`, id, parent, source, role)
}

func (f *fixture) modelRole(id string) string {
	f.t.Helper()
	row, err := f.st.Q.GetThread(f.ctx, id)
	require.NoError(f.t, err)
	if row.ModelRole == nil {
		return ""
	}
	return *row.ModelRole
}

// upgraded 把库退回刚升级完的样子：role 全空，游标在最前。
func (f *fixture) upgraded() {
	f.t.Helper()
	_, err := f.st.DB.ExecContext(f.ctx, `UPDATE threads SET model_role = NULL, model_role_alias = NULL`)
	require.NoError(f.t, err)
	require.NoError(f.t, f.st.Q.SetStatsState(f.ctx, db.SetStatsStateParams{Key: stateRoleCursor, Value: "~"}))
}

// 升级前的线程按活动分支补上 role 并推送；手动选过模型的留空，归档的补上但不推送，坏条目不挡后面的线程。
func TestBackfillModelRoles(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	role, manual, broken, branch, archived := f.thread(orb, StateIdle), f.thread(orb, StateIdle), f.thread(orb, StateIdle), f.thread(orb, StateIdle), f.thread(orb, StateIdle)
	f.appendLines(role, orb, "m.jsonl", 0, roleLine("r", "", "startup", "default"), msgLine("u", "r", "user", 1))
	f.appendLines(manual, orb, "m.jsonl", 0, roleLine("r", "", "role", "slow"), roleLine("m", "r", "manual", ""))
	f.appendLines(broken, orb, "m.jsonl", 0, roleLine("r", "", "role", "slow"), `{"type":"custom","id":"x","parentId":"r","customType":"other","note":"oryn-model-source"}`)
	f.appendLines(branch, orb, "m.jsonl", 0, roleLine("r", "", "role", "slow"), msgLine("u", "r", "user", 1), roleLine("r2", "u", "role", "plan"))
	branch.mu.Lock()
	leaf := "u"
	f.s.switchLeafLocked(f.ctx, branch, &leaf, true)
	branch.mu.Unlock()
	f.appendLines(archived, orb, "m.jsonl", 0, roleLine("r", "", "role", "slow"))
	_, err := f.st.DB.ExecContext(f.ctx, `UPDATE threads SET archived_at = 1 WHERE id = ?`, archived.id)
	require.NoError(t, err)
	f.upgraded()
	sink := &indexSink{}
	f.s.SetSink(sink)

	require.NoError(t, f.s.BackfillModelRoles(f.ctx))
	require.Equal(t, "default", f.modelRole(role.id))
	require.Equal(t, "", f.modelRole(manual.id))
	require.Equal(t, "slow", f.modelRole(broken.id))
	require.Equal(t, "slow", f.modelRole(branch.id), "跟活动分支走，不取别的分支上更晚的记录")
	require.Equal(t, "slow", f.modelRole(archived.id))
	pushed := map[string]string{}
	for _, u := range sink.snapshot() {
		require.NotNil(t, u.ModelRole)
		pushed[u.ID] = *u.ModelRole
	}
	require.Equal(t, map[string]string{role.id: "default", broken.id: "slow", branch.id: "slow"}, pushed)
}

// 中断后从断开的地方接着补，补过的不再算；全部补完后再启动什么都不做。
func TestBackfillModelRolesResumes(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	var ids []string
	for range roleBackfillBatch + 10 {
		th := f.thread(orb, StateIdle)
		f.appendLines(th, orb, "m.jsonl", 0, roleLine("r", "", "role", "slow"))
		ids = append(ids, th.id)
	}
	f.upgraded()
	ctx, cancel := context.WithCancel(f.ctx)
	f.s.SetSink(&cancelSink{fn: cancel})
	require.ErrorIs(t, f.s.BackfillModelRoles(ctx), context.Canceled)
	var done []string
	for _, id := range ids {
		if f.modelRole(id) != "" {
			done = append(done, id)
		}
	}
	require.NotEmpty(t, done)
	require.Less(t, len(done), len(ids))

	mark := func() {
		for _, id := range done {
			_, err := f.st.DB.ExecContext(f.ctx, `UPDATE threads SET model_role = 'mark' WHERE id = ?`, id)
			require.NoError(t, err)
		}
	}
	mark()
	require.NoError(t, f.s.BackfillModelRoles(f.ctx))
	for _, id := range ids {
		require.NotEmpty(t, f.modelRole(id))
	}
	for _, id := range done {
		require.Equal(t, "mark", f.modelRole(id), "补过的不该再算")
	}
	done = ids
	mark()
	require.NoError(t, f.s.BackfillModelRoles(f.ctx))
	require.Equal(t, "mark", f.modelRole(ids[0]), "补完后不该再扫")
}

// 补旧数据时同一条线程来了新消息：不论谁先写，留下的都是新选的 role。
func TestBackfillModelRolesKeepsNewer(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	const n = 30
	ths, ends := make([]*thread, n), make([]int64, n)
	for i := range ths {
		ths[i] = f.thread(orb, StateIdle)
		_, ends[i] = f.appendLines(ths[i], orb, "m.jsonl", 0, roleLine("r", "", "role", "slow"))
	}
	f.upgraded()
	res := make(chan error, 1)
	go func() { res <- f.s.BackfillModelRoles(f.ctx) }()
	for i, th := range ths {
		f.appendLines(th, orb, "m.jsonl", ends[i], roleLine("r2", "r", "role", "plan"))
	}
	require.NoError(t, <-res)
	for _, th := range ths {
		require.Equal(t, "plan", f.modelRole(th.id))
	}
}
