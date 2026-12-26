package threads

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// 列表里的 role 跟着活动分支走：选 role 后有，切到选 role 之前再切回来随之变化，手动选模型后没有。
func TestThreadModelRoleFollowsBranch(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	check := func(role, alias string) {
		t.Helper()
		row, err := f.st.Q.GetThreadIndex(f.ctx, th.id)
		require.NoError(t, err)
		api, err := f.s.threadAPI(f.ctx, &row)
		require.NoError(t, err)
		require.Equal(t, optStr(role), api.ModelRole)
		require.Equal(t, optStr(alias), api.ModelRoleAlias)
	}
	_, end := f.appendLines(th, orb, "main.jsonl", 0, msgLine("u1", "", "user", 1))
	check("", "")
	_, end = f.appendLines(th, orb, "main.jsonl", end,
		`{"type":"custom","id":"r","parentId":"u1","customType":"oryn-model-source","data":{"v":1,"source":"role","model":"p/m","role":"slow","alias":"plan"}}`,
		msgLine("u2", "r", "user", 2))
	check("slow", "plan")

	move := func(leaf string) {
		th.mu.Lock()
		defer th.mu.Unlock()
		f.s.switchLeafLocked(f.ctx, th, &leaf, true)
	}
	move("u1")
	check("", "")
	move("u2")
	check("slow", "plan")

	f.appendLines(th, orb, "main.jsonl", end,
		`{"type":"custom","id":"m","parentId":"u2","customType":"oryn-model-source","data":{"v":1,"source":"manual","model":"p/m"}}`)
	check("", "")
}
