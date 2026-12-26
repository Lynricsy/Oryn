package threads

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

func (f *fixture) checkRole(th *thread, role, alias string) {
	f.t.Helper()
	row, err := f.st.Q.GetThreadIndex(f.ctx, th.id)
	require.NoError(f.t, err)
	api, err := f.s.threadAPI(f.ctx, &row)
	require.NoError(f.t, err)
	require.Equal(f.t, optStr(role), api.ModelRole)
	require.Equal(f.t, optStr(alias), api.ModelRoleAlias)
}

func sourceLine(id, parent, data string) string {
	p := "null"
	if parent != "" {
		p = strconv.Quote(parent)
	}
	return `{"type":"custom","id":"` + id + `","parentId":` + p + `,"customType":"oryn-model-source","data":` + data + `}`
}

const (
	slowSource   = `{"v":1,"source":"role","model":"p/m","role":"slow"}`
	manualSource = `{"v":1,"source":"manual","model":"p/m"}`
)

// 列表里的 role 跟着活动分支走：选 role 后有，切到选 role 之前再切回来随之变化，手动选模型后没有。
func TestThreadModelRoleFollowsBranch(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	check := func(role, alias string) { t.Helper(); f.checkRole(th, role, alias) }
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

// 普通消息也会换来源：同一 ID 原位改写父指针，或新消息接到更早的条目上。
func TestThreadModelRoleFollowsParents(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	_, end := f.appendLines(th, orb, "main.jsonl", 0,
		sourceLine("a", "", slowSource), sourceLine("b", "a", manualSource), msgLine("u", "b", "user", 3))
	f.checkRole(th, "", "")
	_, end = f.appendLines(th, orb, "main.jsonl", end, msgLine("u", "a", "user", 3))
	f.checkRole(th, "slow", "")
	_, end = f.appendLines(th, orb, "main.jsonl", end, msgLine("v", "b", "user", 4))
	f.checkRole(th, "", "")
	f.appendLines(th, orb, "main.jsonl", end, msgLine("w", "u", "user", 5))
	f.checkRole(th, "slow", "")
}

// role 与条目、游标同一事务提交：提交之后中断也不会漏掉。
func TestIngestCommitsModelRoleWithEntries(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	ctx, cancel := context.WithCancel(f.ctx)
	f.s.afterIngestCommit = cancel
	raw, err := json.Marshal(apigen.LinkCtlEntriesAppendParams{ThreadID: th.id, File: "main.jsonl", BaseOffset: 0, EndOffset: 10,
		Lines: []string{sourceLine("a", "", slowSource)}})
	require.NoError(t, err)
	_, err = f.s.onAppend(ctx, orb, raw)
	require.NoError(t, err)
	f.checkRole(th, "slow", "")
}
