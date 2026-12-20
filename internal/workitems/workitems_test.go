package workitems

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

type env struct {
	ctx     context.Context
	st      *store.Store
	s       *Service
	changed []string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	e := &env{ctx: ctx, st: st}
	e.s = New(Config{Changed: func(id string) { e.changed = append(e.changed, id) }}, st)
	require.NoError(t, st.Q.InsertBot(ctx, db.InsertBotParams{ID: "bot_b", Persona: "", SpeechSince: 1, CreatedAt: 1, UpdatedAt: 1,
		CreatedBy: "owner", ComputerBinding: "shared", ShortID: "b"}))
	for _, id := range []string{"T-1", "T-2"} {
		_, err := st.DB.ExecContext(ctx, `INSERT INTO threads (id, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind)
			VALUES (?, 'auto', 'working', 0, 'd', 1, 1, 'work')`, id)
		require.NoError(t, err)
	}
	return e
}

var (
	primaryBot = Actor{Kind: ActorBot, BotID: "bot_primary", ThreadID: "A-1"}
	otherBot   = Actor{Kind: ActorBot, BotID: "bot_b"}
	owner      = Actor{Kind: ActorOwner}
)

func code(err error) string {
	var we *Error
	if errors.As(err, &we) {
		return we.Code
	}
	return ""
}

func (e *env) add(t *testing.T, title string) db.WorkItem {
	t.Helper()
	it, err := e.s.Add(e.ctx, AddInput{BotID: "bot_primary", Title: title, Icon: testIcon, DoneMeans: "merged", Actor: primaryBot})
	require.NoError(t, err)
	return it
}

// testIcon 是测试事项用的 Nerd 字形（nf-md-flask）。
const testIcon = "\U000F0093"

func (e *env) events(t *testing.T, id string) []db.WorkItemEvent {
	t.Helper()
	evs, err := e.s.Events(e.ctx, id, 0, 0)
	require.NoError(t, err)
	return evs
}

// 编号由计数表发放：连续递增；事项行即使被删掉（不该发生），也不会按 MAX+1 复用旧号。
func TestWorkItemNumbersNeverReused(t *testing.T) {
	e := newEnv(t)
	a, b := e.add(t, "a"), e.add(t, "b")
	assert.Equal(t, int64(1), a.Number)
	assert.Equal(t, int64(2), b.Number)
	assert.Equal(t, int64(1), a.Version)
	assert.Equal(t, "working", a.Status, "缺省 working")
	assert.Equal(t, "bot", a.CreatedBy)
	assert.Equal(t, "A-1", *a.OriginThreadID)
	_, err := e.st.DB.ExecContext(e.ctx, `DELETE FROM work_items WHERE id = ?`, b.ID)
	require.NoError(t, err)
	c := e.add(t, "c")
	assert.Equal(t, int64(3), c.Number, "不复用 #2")
	// 失败的写入回滚了取号：下一个仍是 4
	_, err = e.s.Add(e.ctx, AddInput{BotID: "bot_primary", Title: "x", Icon: testIcon, Links: []Link{{Kind: LinkThread, Ref: "T-missing"}}, Actor: primaryBot})
	assert.Equal(t, CodeInvalid, code(err))
	assert.Equal(t, int64(4), e.add(t, "d").Number)
	// 图标必填且须是单个 Nerd Font 字形：缺失、emoji、ASCII、两个字形都拒绝，也不占号
	for _, bad := range []string{"", " ", "🧪", "A", "\U000F0093\U000F0093"} {
		_, err = e.s.Add(e.ctx, AddInput{BotID: "bot_primary", Title: "x", Icon: bad, Actor: primaryBot})
		assert.Equal(t, CodeInvalid, code(err), "icon %q", bad)
	}
	iconed, err := e.s.Add(e.ctx, AddInput{BotID: "bot_primary", Title: "x", Icon: " \U000F0093 ", Actor: primaryBot})
	require.NoError(t, err)
	assert.Equal(t, "\U000F0093", iconed.Icon)
	assert.Equal(t, int64(5), iconed.Number, "拒绝的写入不占号")

	got, err := e.s.Get(e.ctx, "#3")
	require.NoError(t, err)
	assert.Equal(t, c.ID, got.ID)
	got, err = e.s.Get(e.ctx, c.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(3), got.Number)
	_, err = e.s.Get(e.ctx, "2")
	assert.Equal(t, CodeNotFound, code(err))
}

// 版本 CAS：expectedVersion 不符 → item_changed；成功写入版本加一，同一次写入的事件共用 action。
func TestWorkItemVersionCAS(t *testing.T) {
	e := newEnv(t)
	it := e.add(t, "fix login")
	stale := it.Version
	title := "fix login on Safari"
	next, evs, err := e.s.Update(e.ctx, UpdateInput{ID: it.ID, ExpectedVersion: &stale, Title: &title, Comment: "narrowed", Actor: primaryBot})
	require.NoError(t, err)
	assert.Equal(t, stale+1, next.Version)
	require.Len(t, evs, 2)
	assert.Equal(t, EventEdited, evs[0].Kind)
	assert.Equal(t, EventCommented, evs[1].Kind)
	assert.Equal(t, evs[0].ID, evs[0].Action)
	assert.Equal(t, evs[0].ID, evs[1].Action, "一次写入共用 action")
	assert.Equal(t, evs[1].ID, next.LastEventID)

	_, _, err = e.s.Update(e.ctx, UpdateInput{ID: it.ID, ExpectedVersion: &stale, Comment: "again", Actor: primaryBot})
	assert.Equal(t, CodeChanged, code(err), "旧版本写入被拒")
	_, _, err = e.s.Update(e.ctx, UpdateInput{ID: it.ID, Actor: primaryBot})
	assert.Equal(t, CodeInvalid, code(err), "什么都没给")
}

// 状态规则：waiting 必须带单行、200 字以内的 note；canceled 必须带 reason；force 必须带 reason、只用于关闭；离开 waiting
// 清掉等待说明；关闭记 closed_at，重开清掉。
func TestWorkItemStatusRules(t *testing.T) {
	e := newEnv(t)
	it := e.add(t, "ship")
	up := func(in UpdateInput) (db.WorkItem, error) {
		in.ID, in.Actor = it.ID, primaryBot
		got, _, err := e.s.Update(e.ctx, in)
		return got, err
	}
	for _, in := range []UpdateInput{
		{Status: StatusWaiting},
		{Status: StatusWaiting, Note: "line one\nline two"},
		{Status: StatusWaiting, Note: strings.Repeat("等", 201)},
		{Status: StatusCanceled},
		{Status: StatusDone, Force: true},
		{Status: StatusWorking, Force: true, Reason: "x"},
		{Note: "not waiting"},
		{Reason: "why"},
		{Status: "blocked"},
	} {
		_, err := up(in)
		assert.Equal(t, CodeInvalid, code(err), "%+v", in)
	}
	got, err := up(UpdateInput{Status: StatusWaiting, Note: "CI on main"})
	require.NoError(t, err)
	assert.Equal(t, "CI on main", *got.WaitNote)
	got, err = up(UpdateInput{Note: "review from Ann"})
	require.NoError(t, err)
	assert.Equal(t, StatusWaiting, got.Status)
	assert.Equal(t, "review from Ann", *got.WaitNote, "已在 waiting：只改说明")
	got, err = up(UpdateInput{Status: StatusDone, Force: true, Reason: "PR closed upstream"})
	require.NoError(t, err)
	assert.Nil(t, got.WaitNote)
	require.NotNil(t, got.ClosedAt)
	assert.Equal(t, "PR closed upstream", *got.CloseNote)
	got, err = up(UpdateInput{Status: StatusWorking})
	require.NoError(t, err)
	assert.Nil(t, got.ClosedAt)
	assert.Nil(t, got.CloseNote)
	got, err = up(UpdateInput{Status: StatusCanceled, Reason: "owner dropped it"})
	require.NoError(t, err)
	assert.Equal(t, StatusCanceled, got.Status)
	ev, ok, err := e.s.LastStatus(e.ctx, it.ID)
	require.NoError(t, err)
	require.True(t, ok)
	assert.JSONEq(t, `{"from":"working","to":"canceled","reason":"owner dropped it"}`, ev.Data)
}

// 只有所属 Bot 与主人能写；主人的写入记 mail = owed（同一次写入共用 action），不推进 others_last_event_id；Bot 的写入
// 不记 mail、推进 others_last_event_id。
func TestWorkItemWritersAndMail(t *testing.T) {
	e := newEnv(t)
	it := e.add(t, "report")
	_, _, err := e.s.Update(e.ctx, UpdateInput{ID: it.ID, Comment: "mine now", Actor: otherBot})
	assert.Equal(t, CodeForbidden, code(err))
	_, err = e.s.Add(e.ctx, AddInput{BotID: "bot_primary", Title: "x", Icon: testIcon, Actor: otherBot})
	assert.Equal(t, CodeForbidden, code(err))

	before, _ := e.s.Get(e.ctx, it.ID)
	got, evs, err := e.s.Update(e.ctx, UpdateInput{ID: it.ID, Status: StatusPlanned, Comment: "do it next week", Actor: owner})
	require.NoError(t, err)
	require.Len(t, evs, 2)
	for _, ev := range evs {
		require.NotNil(t, ev.Mail)
		assert.Equal(t, MailOwed, *ev.Mail)
		assert.Equal(t, evs[0].ID, ev.Action)
		assert.Equal(t, ActorOwner, ev.ActorKind)
	}
	assert.Equal(t, before.OthersLastEventID, got.OthersLastEventID, "主人的写入不算「别人的」")

	got, evs, err = e.s.Update(e.ctx, UpdateInput{ID: it.ID, Comment: "ok", Actor: primaryBot})
	require.NoError(t, err)
	assert.Nil(t, evs[0].Mail)
	assert.Equal(t, evs[0].ID, got.OthersLastEventID)
	assert.Contains(t, e.changed, "bot_primary")
}

// 链接：重复加入不再记事件；移除记 unlinked；线程链接的目标必须存在；格式不对 → invalid。
func TestWorkItemLinks(t *testing.T) {
	e := newEnv(t)
	it, err := e.s.Add(e.ctx, AddInput{BotID: "bot_primary", Title: "x", Icon: testIcon, Links: []Link{{Kind: LinkThread, Ref: "T-1"}, {Kind: LinkPR, Ref: "a/b#3"}},
		Actor: primaryBot})
	require.NoError(t, err)
	links, err := e.s.Links(e.ctx, it.ID)
	require.NoError(t, err)
	assert.Len(t, links, 2)
	_, evs, err := e.s.Update(e.ctx, UpdateInput{ID: it.ID, AddLinks: []Link{{Kind: LinkThread, Ref: "T-1"}, {Kind: LinkThread, Ref: "T-2"}},
		RemoveLinks: []Link{{Kind: LinkPR, Ref: "a/b#3"}}, Actor: primaryBot})
	require.NoError(t, err)
	require.Len(t, evs, 2)
	assert.Equal(t, EventUnlinked, evs[0].Kind)
	assert.Equal(t, EventLinked, evs[1].Kind)
	for _, l := range []Link{{Kind: LinkPR, Ref: "nope"}, {Kind: LinkURL, Ref: "ftp://x"}, {Kind: LinkTodo, Ref: "t1"}, {Kind: "issue", Ref: "1"},
		{Kind: LinkThread, Ref: "T-none"}} {
		_, _, err := e.s.Update(e.ctx, UpdateInput{ID: it.ID, AddLinks: []Link{l}, Actor: primaryBot})
		assert.Equal(t, CodeInvalid, code(err), "%+v", l)
	}
	byLink, err := e.s.ByLink(e.ctx, LinkThread, "T-2")
	require.NoError(t, err)
	require.Len(t, byLink, 1)
	assert.Equal(t, it.Number, byLink[0].Number)
}

// 关闭守卫的竞态复核：守卫检查时看到的链接之外又多了一个（检查之后才加入）→ item_changed，状态不变。
func TestWorkItemCheckedLinksRace(t *testing.T) {
	e := newEnv(t)
	it, err := e.s.Add(e.ctx, AddInput{BotID: "bot_primary", Title: "x", Icon: testIcon, Links: []Link{{Kind: LinkURL, Ref: "https://a.test"}}, Actor: primaryBot})
	require.NoError(t, err)
	checked := []Link{{Kind: LinkURL, Ref: "https://a.test"}}
	// 守卫看过之后，另一次写入加进一条线程
	_, _, err = e.s.Update(e.ctx, UpdateInput{ID: it.ID, AddLinks: []Link{{Kind: LinkThread, Ref: "T-1"}}, Actor: primaryBot})
	require.NoError(t, err)
	_, _, err = e.s.Update(e.ctx, UpdateInput{ID: it.ID, Status: StatusDone, CheckedLinks: checked, Actor: primaryBot})
	assert.Equal(t, CodeChanged, code(err))
	got, _ := e.s.Get(e.ctx, it.ID)
	assert.Equal(t, StatusWorking, got.Status)
	// 守卫看过全部链接时照常关闭
	_, _, err = e.s.Update(e.ctx, UpdateInput{ID: it.ID, Status: StatusDone, CheckedLinks: append(checked, Link{Kind: LinkThread, Ref: "T-1"}),
		Actor: primaryBot})
	require.NoError(t, err)
}

// 列表：按编号从新到旧，open / closed 分开，翻页。
func TestWorkItemList(t *testing.T) {
	e := newEnv(t)
	for _, n := range []string{"a", "b", "c"} {
		e.add(t, n)
	}
	_, err := e.s.Add(e.ctx, AddInput{BotID: "bot_b", Title: "other", Icon: testIcon, Actor: owner})
	require.NoError(t, err)
	first, _ := e.s.Get(e.ctx, "1")
	_, _, err = e.s.Update(e.ctx, UpdateInput{ID: first.ID, Status: StatusDone, Actor: primaryBot})
	require.NoError(t, err)
	rows, next, err := e.s.List(e.ctx, ListInput{BotID: "bot_primary", Limit: 1})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, int64(3), rows[0].Number)
	rows, next, err = e.s.List(e.ctx, ListInput{BotID: "bot_primary", Limit: 1, Before: next})
	require.NoError(t, err)
	assert.Equal(t, int64(2), rows[0].Number)
	assert.Zero(t, next)
	rows, _, err = e.s.List(e.ctx, ListInput{BotID: "bot_primary", Class: ClassClosed})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, int64(1), rows[0].Number)
	rows, _, err = e.s.List(e.ctx, ListInput{Class: ClassAll})
	require.NoError(t, err)
	assert.Len(t, rows, 4)
	assert.Equal(t, "owner", rows[0].CreatedBy)
}
