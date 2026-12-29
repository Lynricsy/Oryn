package threads

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// fakeLibrary 是测试用的 LibraryFiles：按对话目录给出沙箱路径，记录每次绑定与同步；missing 中的 id 返回 not_found。
type fakeLibrary struct {
	mu      sync.Mutex
	binds   []fakeBind
	missing map[string]bool
	syncs   []string
	sources map[string]LibrarySource
}

func (l *fakeLibrary) ReplySource(_ context.Context, _, target string) (LibrarySource, bool, error) {
	src, ok := l.sources[target]
	return src, ok, nil
}

func (l *fakeLibrary) SnapshotSource(_ context.Context, _, target string) (LibrarySource, error) {
	if src, ok := l.sources[target]; ok {
		return src, nil
	}
	return LibrarySource{}, errf("not_found", "unknown file")
}

type fakeBind struct {
	threadID string
	ids      []string
	inTx     bool
}

func (l *fakeLibrary) BindTx(_ context.Context, q *db.Queries, threadID string, ids []string) ([]DeliveredAttachment, error) {
	l.binds = append(l.binds, fakeBind{threadID: threadID, ids: ids, inTx: q != nil})
	out := make([]DeliveredAttachment, 0, len(ids))
	for _, id := range ids {
		if l.missing[id] {
			return nil, errf("not_found", "library: file not found: "+id)
		}
		out = append(out, DeliveredAttachment{ID: id, Name: "a.txt", Mime: "text/plain", Size: 3,
			Path: "~/library/threads/" + threadID + "/" + id + "/a.txt"})
	}
	return out, nil
}

func (l *fakeLibrary) RevokeHost() {}

func (l *fakeLibrary) SyncHost(_ context.Context, orbID string) error {
	l.mu.Lock() // 几处打码同时登记时会并发同步
	defer l.mu.Unlock()
	l.syncs = append(l.syncs, orbID)
	return nil
}

func frameMessage(t *testing.T, frame string) map[string]any {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(frame), &m))
	return m
}

type stalledLibrary struct{ fakeLibrary }

func (l *stalledLibrary) SyncHost(ctx context.Context, _ string) error {
	<-ctx.Done()
	return ctx.Err()
}

// 同步一直卡住时，主人仍能及时发出消息，附件块保持原格式。
func TestLibrarySlowSyncDeliversMessage(t *testing.T) {
	f := newFixture(t, Config{})
	f.s.SetLibrary(&stalledLibrary{})
	th := f.coordThread(f.orb("ready"), KindAssistant, StateIdle)
	a := fakeAgent(16)
	attach(th, a, apigen.AgentStatusReady)
	ctx, cancel := context.WithTimeout(f.ctx, 8*time.Second)
	defer cancel()
	start := time.Now()
	require.NoError(t, f.s.Command(ctx, th.id, json.RawMessage(`{"type":"prompt","message":"请看","orynFiles":["afl_1"]}`), noReply))
	m := frameMessage(t, recvFrame(t, a))
	assert.InDelta(t, 5, time.Since(start).Seconds(), 1)
	assert.Equal(t, "请看\n\n"+attachmentBlockHead+"- ~/library/threads/"+th.id+"/afl_1/a.txt (text/plain, 3 bytes)\n</oryn-attachments>", m["message"])
}

type timedLibrary struct {
	fakeLibrary
	budget time.Duration
}

func (l *timedLibrary) SyncHost(ctx context.Context, orbID string) error {
	deadline, _ := ctx.Deadline()
	l.budget = time.Until(deadline)
	return l.fakeLibrary.SyncHost(ctx, orbID)
}

func TestCoordinatorLibraryDeadline(t *testing.T) {
	f := newFixture(t, Config{})
	lib := &timedLibrary{}
	f.s.SetLibrary(lib)
	orb := f.orb("ready")
	th := f.coordThread(orb, KindAssistant, StateProvisioning)
	require.True(t, f.s.prepareCoordinator(f.ctx, nil, th, orb, &AgentProfile{}))
	assert.InDelta(t, 1, lib.budget.Seconds(), 0.5, "无附件不延长冷启动")
	out, err := f.s.CreateCoordinator(f.ctx, CoordinatorParams{
		Kind: KindAssistant, OrbID: orb, Prompt: "第一条", Files: []string{aflShot},
	})
	require.NoError(t, err)
	first, err := f.s.get(f.ctx, out.ID)
	require.NoError(t, err)
	require.True(t, f.s.prepareCoordinator(f.ctx, nil, first, orb, &AgentProfile{}))
	assert.InDelta(t, 5, lib.budget.Seconds(), 0.5, "首条消息已带附件")
}

// 助手对话的 prompt 带 orynFiles：绑定到本对话，下发的消息末尾是沙箱路径的附件块，帧上不再有 orynFiles。
func TestAssistantPromptWithLibraryFiles(t *testing.T) {
	f := newFixture(t, Config{})
	lib := &fakeLibrary{}
	f.s.SetLibrary(lib)
	th := f.coordThread(f.orb("ready"), KindAssistant, StateIdle)
	a := fakeAgent(16)
	attach(th, a, apigen.AgentStatusReady)

	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"看看这个","orynFiles":["afl_1","afl_2"]}`), noReply))
	m := frameMessage(t, recvFrame(t, a))
	assert.Equal(t, "prompt", m["type"])
	assert.NotContains(t, m, orynFilesKey)
	assert.Equal(t, "看看这个\n\n"+attachmentBlockHead+
		"- ~/library/threads/"+th.id+"/afl_1/a.txt (text/plain, 3 bytes)\n"+
		"- ~/library/threads/"+th.id+"/afl_2/a.txt (text/plain, 3 bytes)\n"+
		"</oryn-attachments>", m["message"])
	require.Len(t, lib.binds, 1)
	assert.Equal(t, fakeBind{threadID: th.id, ids: []string{"afl_1", "afl_2"}, inTx: true}, lib.binds[0])
	assert.Equal(t, []string{th.orbID}, lib.syncs, "绑定之后、送达 agent 之前把文件同步进协调宿主")

	// steer / follow_up 同样接受；文件不存在 → not_found，不下发
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"follow_up","message":"再看","orynFiles":["afl_3"]}`), noReply))
	assert.Contains(t, frameMessage(t, recvFrame(t, a))["message"], "~/library/threads/"+th.id+"/afl_3/a.txt")
	lib.missing = map[string]bool{"afl_x": true}
	err := f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"x","orynFiles":["afl_x"]}`), noReply)
	var te *Error
	require.ErrorAs(t, err, &te)
	assert.Equal(t, "not_found", te.Code)
	assert.Empty(t, sent(a))
}

// M52：Space 的协调对话也接受 orynFiles，绑定到本对话，消息末尾是沙箱路径的附件块，并同步进协调宿主。
func TestSpacePromptWithLibraryFiles(t *testing.T) {
	f := newFixture(t, Config{})
	lib := &fakeLibrary{}
	f.s.SetLibrary(lib)
	th := f.coordThread(f.orb("ready"), KindSpace, StateIdle)
	a := fakeAgent(16)
	attach(th, a, apigen.AgentStatusReady)

	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"分享进来的","orynFiles":["afl_1"]}`), noReply))
	m := frameMessage(t, recvFrame(t, a))
	assert.NotContains(t, m, orynFilesKey)
	assert.Equal(t, "分享进来的\n\n"+attachmentBlockHead+
		"- ~/library/threads/"+th.id+"/afl_1/a.txt (text/plain, 3 bytes)\n"+
		"</oryn-attachments>", m["message"])
	assert.Equal(t, []fakeBind{{threadID: th.id, ids: []string{"afl_1"}, inTx: true}}, lib.binds)
	assert.Equal(t, []string{th.orbID}, lib.syncs)
}

// Space 协调对话禁用按路径读写宿主文件的 `/todo import|export` 与能重新打开顾问的 `/advisor`；待办的其余子命令、
// 只有正文里提到这些词的消息，以及全局助手的对话都不受影响。
func TestSpaceDeniedSlash(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	space, asst := f.coordThread(orb, KindSpace, StateIdle), f.coordThread(orb, KindAssistant, StateIdle)
	sa, aa := fakeAgent(16), fakeAgent(16)
	attach(space, sa, apigen.AgentStatusReady)
	attach(asst, aa, apigen.AgentStatusReady)
	send := func(th *thread, msg string) error {
		frame, _ := json.Marshal(map[string]string{"type": "prompt", "message": msg})
		return f.s.Command(f.ctx, th.id, frame, noReply)
	}
	for _, msg := range []string{"/todo import ~/x.md", "/todo EXPORT", "/todo\texport /tmp/x", "/todo:import x", "/advisor", "/advisor on"} {
		var te *Error
		require.ErrorAs(t, send(space, msg), &te, msg)
		assert.Equal(t, CodeCoordinatorRestricted, te.Code, msg)
	}
	assert.Empty(t, sent(sa))
	for _, msg := range []string{"/todo", "/todo done 1", "/todo append import data", "说说 /todo import"} {
		require.NoError(t, send(space, msg), msg)
		assert.Equal(t, msg, frameMessage(t, recvFrame(t, sa))["message"])
	}
	require.NoError(t, send(asst, "/todo export"))
	assert.Equal(t, "/todo export", frameMessage(t, recvFrame(t, aa))["message"])
}

// orynAttachments 在助手对话与 Space 聊天上仍然拒绝；工作线程不接受 orynFiles；
// 非消息命令、重复 id 都是非法帧。
func TestLibraryFilesRestrictions(t *testing.T) {
	f := newFixture(t, Config{})
	f.s.SetLibrary(&fakeLibrary{})
	orb := f.orb("ready")
	asst := f.coordThread(orb, KindAssistant, StateIdle)
	attach(asst, fakeAgent(16), apigen.AgentStatusReady)
	space := f.coordThread(orb, KindSpace, StateIdle)
	attach(space, fakeAgent(16), apigen.AgentStatusReady)
	work := f.thread(orb, StateIdle)
	attach(work, fakeAgent(16), apigen.AgentStatusReady)

	for _, c := range []struct {
		thread *thread
		frame  string
		code   string
	}{
		{asst, `{"type":"prompt","message":"x","orynAttachments":["att_1"]}`, CodeCoordinatorRestricted},
		{asst, `{"type":"prompt","message":"x","orynAttachments":["att_1"],"orynFiles":["afl_1"]}`, CodeCoordinatorRestricted},
		{space, `{"type":"prompt","message":"x","orynAttachments":["att_1"]}`, CodeCoordinatorRestricted},
		{space, `{"type":"prompt","message":"x","orynAttachments":["att_1"],"orynFiles":["afl_1"]}`, CodeCoordinatorRestricted},
		{work, `{"type":"prompt","message":"x","orynFiles":["afl_1"]}`, "invalid"},
		{asst, `{"type":"set_session_name","name":"x","orynFiles":["afl_1"]}`, RouteInvalidFrame},
		{asst, `{"type":"compact","orynFiles":["afl_1"]}`, RouteInvalidFrame},
		{asst, `{"type":"prompt","message":"x","orynFiles":["afl_1","afl_1"]}`, "invalid"},
		{asst, `{"type":"prompt","message":"x","orynFiles":"afl_1"}`, RouteInvalidFrame},
	} {
		err := f.s.Command(f.ctx, c.thread.id, json.RawMessage(c.frame), noReply)
		var te *Error
		require.ErrorAs(t, err, &te, c.frame)
		assert.Equal(t, c.code, te.Code, c.frame)
	}
}

// 新建助手对话带首条消息：文件在建线程的事务里绑定到新对话，首条 prompt（提示词 + 沙箱路径块）随线程行落库，
// agent 就绪后最先下发。
func TestCreateCoordinatorWithFirstMessage(t *testing.T) {
	f := newFixture(t, Config{})
	lib := &fakeLibrary{}
	f.s.SetLibrary(lib)
	orb := f.orb("ready")
	out, err := f.s.CreateCoordinator(f.ctx, CoordinatorParams{
		Kind: KindAssistant, OrbID: orb, Model: "p/m", ThinkingLevel: "high", Prompt: "帮我总结", Files: []string{"afl_1"},
		Images: []apigen.ImageContent{{Type: "image", Data: "aGk=", MimeType: "image/png"}},
	})
	require.NoError(t, err)
	require.Len(t, lib.binds, 1)
	assert.Equal(t, fakeBind{threadID: out.ID, ids: []string{"afl_1"}, inTx: true}, lib.binds[0])
	row, err := f.st.Q.GetThread(f.ctx, out.ID)
	require.NoError(t, err)
	require.NotNil(t, row.ThinkingLevel)
	assert.Equal(t, "high", *row.ThinkingLevel)
	require.NotEmpty(t, row.StartupFrames)

	th, err := f.s.get(f.ctx, out.ID)
	require.NoError(t, err)
	a := fakeAgent(8)
	attach(th, a, apigen.AgentStatusReady)
	th.mu.Lock()
	f.s.onReadyLocked(f.ctx, th)
	th.mu.Unlock()
	frames := afterMark(t, sent(a))
	require.NotEmpty(t, frames)
	m := frameMessage(t, frames[0])
	assert.Equal(t, "prompt", m["type"])
	assert.Equal(t, "帮我总结\n\n"+attachmentBlockHead+"- ~/library/threads/"+out.ID+"/afl_1/a.txt (text/plain, 3 bytes)\n</oryn-attachments>", m["message"])
	assert.Len(t, m["images"], 1)
}

func TestCreateCoordinatorFirstMessageRules(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")

	// 不带首条消息：与以前一样没有首批命令
	out, err := f.s.CreateCoordinator(f.ctx, CoordinatorParams{Kind: KindAssistant, OrbID: orb})
	require.NoError(t, err)
	row, err := f.st.Q.GetThread(f.ctx, out.ID)
	require.NoError(t, err)
	assert.Empty(t, row.StartupFrames)

	// 文件库未装配时不接受 files；Space 聊天不接受首条消息
	var te *Error
	_, err = f.s.CreateCoordinator(f.ctx, CoordinatorParams{Kind: KindAssistant, OrbID: orb, Files: []string{"afl_1"}})
	require.ErrorAs(t, err, &te)
	assert.Equal(t, "invalid", te.Code)
	_, err = f.s.CreateCoordinator(f.ctx, CoordinatorParams{Kind: KindSpace, OrbID: orb, Prompt: "x"})
	require.ErrorAs(t, err, &te)
	assert.Equal(t, "invalid", te.Code)

	// 绑定失败：整个创建回滚，不留下线程
	lib := &fakeLibrary{missing: map[string]bool{"afl_x": true}}
	f.s.SetLibrary(lib)
	before, err := f.st.Q.ListThreadsByOrb(f.ctx, &orb)
	require.NoError(t, err)
	_, err = f.s.CreateCoordinator(f.ctx, CoordinatorParams{Kind: KindAssistant, OrbID: orb, Prompt: "x", Files: []string{"afl_x"}})
	require.ErrorAs(t, err, &te)
	assert.Equal(t, "not_found", te.Code)
	after, err := f.st.Q.ListThreadsByOrb(f.ctx, &orb)
	require.NoError(t, err)
	assert.Len(t, after, len(before))
}
