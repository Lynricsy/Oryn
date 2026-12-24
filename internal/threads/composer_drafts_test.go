package threads

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// composerSinkRec 记下输入框草稿的推送（cause@rev）。
type composerSinkRec struct {
	nopSink
	mu     sync.Mutex
	events []string
}

func (r *composerSinkRec) ComposerDraft(_ string, rev int64, _, cause string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, fmt.Sprintf("%s@%d", cause, rev))
}

func (r *composerSinkRec) take() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.events
	r.events = nil
	return out
}

func (f *fixture) putComposer(threadID string, base int64, text, device string) (bool, ComposerDraft) {
	f.t.Helper()
	res, err := f.s.PutComposerDraft(f.ctx, threadID, ComposerDraftInput{BaseRev: base, Text: text, State: "", Device: device})
	require.NoError(f.t, err)
	return res.Saved, res.Draft
}

func (f *fixture) composer(threadID string) ComposerDraft {
	f.t.Helper()
	d, err := f.s.GetComposerDraft(f.ctx, threadID)
	require.NoError(f.t, err)
	return d
}

func claimFrame(msg string, rev int64, device string, edited bool) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"type":"prompt","message":%q,"orynDraft":{"rev":%d,"device":%q,"edited":%t}}`, msg, rev, device, edited))
}

// 保存：基于当前版本才写入；过期且内容不同的不覆盖主草稿，存成冲突副本；
// 过期但内容相同视同已保存；新主草稿与某份副本相同时副本随之解决。
func TestPutComposerDraftVersioning(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	rec := &composerSinkRec{}
	f.s.SetSink(rec)

	saved, d := f.putComposer(th.id, 0, "明天", "devA")
	require.True(t, saved)
	assert.Equal(t, int64(1), d.Rev)
	saved, d = f.putComposer(th.id, 1, "明天开会", "devA")
	require.True(t, saved)
	assert.Equal(t, int64(2), d.Rev)

	// B 基于旧版本 1 写了别的内容：不覆盖，存成 B 的副本
	saved, d = f.putComposer(th.id, 1, "开会", "devB")
	assert.False(t, saved)
	assert.Equal(t, "明天开会", d.Text)
	assert.Equal(t, int64(2), d.Rev)
	require.Len(t, d.Conflicts, 1)
	assert.Equal(t, "devB", d.Conflicts[0].Device)
	assert.Equal(t, "开会", d.Conflicts[0].Text)

	// 过期但内容与主草稿相同：视同已保存，不留副本、不推送
	rec.take()
	saved, d = f.putComposer(th.id, 0, "明天开会", "devC")
	assert.True(t, saved)
	assert.Equal(t, int64(2), d.Rev)
	assert.Len(t, d.Conflicts, 1)
	assert.Empty(t, rec.take())

	// 主草稿改成与 B 的副本相同：副本随之解决
	saved, d = f.putComposer(th.id, 2, "开会", "devA")
	require.True(t, saved)
	assert.Empty(t, d.Conflicts)
	assert.Equal(t, []string{"saved@3"}, rec.take())

	// 副本数有上限（最旧的先删）
	for i := range maxComposerConflicts + 2 {
		f.putComposer(th.id, 0, fmt.Sprintf("x%d", i), fmt.Sprintf("dev%d", i))
	}
	d = f.composer(th.id)
	require.Len(t, d.Conflicts, maxComposerConflicts)
	assert.Equal(t, "x2", d.Conflicts[0].Text)

	require.NoError(t, f.s.DeleteComposerConflict(f.ctx, th.id, d.Conflicts[0].ID))
	requireCode(t, f.s.DeleteComposerConflict(f.ctx, th.id, d.Conflicts[0].ID), CodeComposerConflictNotFound)
	assert.Len(t, f.composer(th.id).Conflicts, maxComposerConflicts-1)
}

// 同一台设备连着被拒两次：两份都能取回，首页同样。接着同一份写的只顶替它自己的上一份；空内容不留副本。
func TestComposerConflictsKeepEveryCopy(t *testing.T) {
	f := newFixture(t, Config{})
	for _, scope := range []string{f.thread(f.orb("ready"), StateIdle).id, HomeComposerID} {
		put := func(in ComposerDraftInput) ComposerSaveResult {
			t.Helper()
			in.Device = "phone"
			res, err := f.s.PutComposerDraft(f.ctx, scope, in)
			require.NoError(t, err)
			return res
		}
		texts := func() (out []string) {
			for _, c := range f.composer(scope).Conflicts {
				out = append(out, c.Text)
			}
			slices.Sort(out)
			return out
		}
		f.putComposer(scope, 0, "主草稿", "desk")

		first := put(ComposerDraftInput{Text: "第一份"})
		assert.False(t, first.Saved)
		second := put(ComposerDraftInput{Text: "第二份"})
		assert.Equal(t, []string{"第一份", "第二份"}, texts())

		third := put(ComposerDraftInput{Text: "第二份接着写", Replaces: second.ConflictID})
		assert.Equal(t, []string{"第一份", "第二份接着写"}, texts())
		assert.NotEqual(t, second.ConflictID, third.ConflictID, "换了内容就换 id：按旧 id 丢弃的不能删掉新写的")

		// 应答丢了、原样再交一次：不多出一份
		put(ComposerDraftInput{Text: "第二份接着写"})
		assert.Equal(t, []string{"第一份", "第二份接着写"}, texts())

		// 别的设备点名也顶替不了这台设备的
		res, err := f.s.PutComposerDraft(f.ctx, scope, ComposerDraftInput{Text: "别处", Device: "desk2", Replaces: first.ConflictID})
		require.NoError(t, err)
		assert.Len(t, res.Draft.Conflicts, 3)

		empty := put(ComposerDraftInput{})
		assert.False(t, empty.Saved)
		assert.Empty(t, empty.ConflictID)
		assert.Len(t, empty.Draft.Conflicts, 3)
		assert.Equal(t, "主草稿", empty.Draft.Text)
	}
}

func TestPutComposerDraftValidation(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	for _, in := range []ComposerDraftInput{
		{Device: ""},
		{Device: "bad device"},
		{Device: "d", BaseRev: -1},
		{Device: "d", Text: strings.Repeat("x", maxComposerText+1)},
		{Device: "d", State: "{not json"},
		{Device: "d", State: `"` + strings.Repeat("x", maxComposerState) + `"`},
	} {
		_, err := f.s.PutComposerDraft(f.ctx, th.id, in)
		requireCode(t, err, CodeInvalidComposerDraft)
	}
	_, err := f.s.PutComposerDraft(f.ctx, "T-missing", ComposerDraftInput{Device: "d"})
	requireCode(t, err, "not_found")
}

// 发送认领：主草稿仍是发出的那一版 → 清空（rev + 1）；orynDraft 不交给 agent；同一版未改动的再发一次被拒。
func TestComposerClaimClearsAndDedupes(t *testing.T) {
	f, th, a := draftThread(t)
	rec := &composerSinkRec{}
	f.s.SetSink(rec)
	f.putComposer(th.id, 0, "明天开会", "devA")
	rec.take()

	require.NoError(t, f.s.Command(f.ctx, th.id, claimFrame("明天开会", 1, "devA", false), noReply))
	frame := recvFrame(t, a)
	assert.NotContains(t, frame, "orynDraft")
	assert.Contains(t, frame, `"message":"明天开会"`)
	d := f.composer(th.id)
	assert.Equal(t, int64(2), d.Rev)
	assert.Empty(t, d.Text)
	assert.Equal(t, []string{"sent@2"}, rec.take())

	// 另一台设备也看着第 1 版、同时按了发送：拒绝，不再下发
	requireCode(t, f.s.Command(f.ctx, th.id, claimFrame("明天开会", 1, "devB", false), noReply), CodeDraftAlreadySent)
	select {
	case got := <-a.out:
		t.Fatalf("重复发送不该下发：%s", got)
	case <-time.After(100 * time.Millisecond):
	}
	// 在第 1 版上改过再发：是新内容，照常发出（草稿已被别人改过的不清空）
	f.putComposer(th.id, 2, "B 的新输入", "devB")
	require.NoError(t, f.s.Command(f.ctx, th.id, claimFrame("明天开会，改了", 1, "devC", true), noReply))
	assert.Equal(t, "明天开会，改了", nextMessage(t, a))
	assert.Equal(t, "B 的新输入", f.composer(th.id).Text, "别的设备的新输入留着")
}

// 发出设备的接续：清空之后没有别的改动时，同一设备基于发出的版本保存照常写入；别的设备基于该版本的保存是冲突。
func TestComposerSaveContinuesAfterSend(t *testing.T) {
	f, th, a := draftThread(t)
	f.putComposer(th.id, 0, "第一条", "devA")
	require.NoError(t, f.s.Command(f.ctx, th.id, claimFrame("第一条", 1, "devA", false), noReply))
	recvFrame(t, a)

	saved, _ := f.putComposer(th.id, 1, "别的设备的旧稿", "devB")
	assert.False(t, saved, "别的设备基于已发出的版本：冲突")
	saved, d := f.putComposer(th.id, 1, "第二条", "devA")
	assert.True(t, saved)
	assert.Equal(t, "第二条", d.Text)
	assert.Equal(t, int64(3), d.Rev)
	// 之后的过期保存不再走接续
	saved, _ = f.putComposer(th.id, 1, "第三条", "devA")
	assert.False(t, saved)
}

// 没有随消息发出的附件（标着「先不发送」的）留在主草稿里：别的设备和刷新后的页面都看得到，也不会被过期的保存冲掉。
func TestComposerClaimKeepsUnsentAttachments(t *testing.T) {
	const kept = `{"tokens":[],"attachments":[{"key":"shot","name":"shot.png","size":3}]}`
	frame := func(msg string, rev int64) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"type":"prompt","message":%q,"orynDraft":{"rev":%d,"device":"devA","edited":false,"kept":%q}}`, msg, rev, kept))
	}
	t.Run("受理", func(t *testing.T) {
		f, th, a := draftThread(t)
		f.putComposer(th.id, 0, "明天开会", "devA")
		require.NoError(t, f.s.Command(f.ctx, th.id, frame("明天开会", 1), noReply))
		assert.NotContains(t, recvFrame(t, a), "shot.png", "留下的不交给 agent")
		d := f.composer(th.id)
		assert.Empty(t, d.Text)
		assert.Equal(t, kept, d.State)
		assert.Equal(t, int64(1), d.SentRev)
		// 别的设备基于发出的那版的保存：不覆盖留下的附件
		saved, d := f.putComposer(th.id, 1, "别的设备的旧稿", "devB")
		assert.False(t, saved)
		assert.Equal(t, kept, d.State)
		require.Len(t, d.Conflicts, 1)
	})
	t.Run("紧接着把留下的也发出", func(t *testing.T) {
		f, th, a := draftThread(t)
		f.putComposer(th.id, 0, "明天开会", "devA")
		require.NoError(t, f.s.Command(f.ctx, th.id, frame("明天开会", 1), noReply))
		recvFrame(t, a)
		// 还没收到清空的推送，仍基于第 1 版
		require.NoError(t, f.s.Command(f.ctx, th.id, claimFrame("这张也看下", 1, "devA", true), noReply))
		assert.Equal(t, "这张也看下", nextMessage(t, a))
		assert.Empty(t, f.composer(th.id).State, "已经发出的不再留着")
	})
	t.Run("没能受理时整份还原", func(t *testing.T) {
		f := newFixture(t, Config{})
		th := f.thread(f.boxOrb("stopped", true), StateIdle)
		f.putComposer(th.id, 0, "明天开会", "devA")
		requireCode(t, f.s.Command(f.ctx, th.id, frame("明天开会", 1), noReply), CodeBoxStopped)
		d := f.composer(th.id)
		assert.Equal(t, "明天开会", d.Text)
		assert.Empty(t, d.State)
	})
	t.Run("超过上限", func(t *testing.T) {
		f, th, _ := draftThread(t)
		big := json.RawMessage(fmt.Sprintf(`{"type":"prompt","message":"x","orynDraft":{"rev":0,"device":"d","edited":false,"kept":%q}}`, strings.Repeat("x", maxComposerState+1)))
		requireCode(t, f.s.Command(f.ctx, th.id, big, noReply), RouteInvalidFrame)
	})
}

// 命令没能受理（停着的 box 同步拒绝）：清空的草稿还原，发送记录撤销（同一版可以再发）。
func TestComposerClaimRestoredOnRejectedCommand(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.boxOrb("stopped", true), StateIdle)
	rec := &composerSinkRec{}
	f.s.SetSink(rec)
	f.putComposer(th.id, 0, "明天开会", "devA")
	rec.take()

	requireCode(t, f.s.Command(f.ctx, th.id, claimFrame("明天开会", 1, "devA", false), noReply), CodeBoxStopped)
	d := f.composer(th.id)
	assert.Equal(t, "明天开会", d.Text)
	assert.Equal(t, int64(3), d.Rev, "清空 + 还原各算一版")
	assert.Equal(t, []string{"sent@2", "restored@3"}, rec.take())
	// 发送记录已撤销：同一内容（第 3 版）可以再发；第 1 版也不再被当成已发出
	requireCode(t, f.s.Command(f.ctx, th.id, claimFrame("明天开会", 1, "devB", false), noReply), CodeBoxStopped)
}

// 受理后才失败（附件投递失败经 failCmd）：期间已有新输入的不还原内容，只撤销发送记录。
func TestComposerClaimRestoreKeepsNewerInput(t *testing.T) {
	f, th, _ := draftThread(t)
	gate := make(chan struct{})
	f.s.SetAttachments(&stubAttachments{deliver: func(context.Context, []string) ([]DeliveredAttachment, error) {
		<-gate
		return nil, errors.New("attachment_not_found")
	}})
	f.putComposer(th.id, 0, "带附件", "devA")
	reply := make(chan json.RawMessage, 1)
	frame := json.RawMessage(`{"type":"prompt","message":"带附件","orynAttachments":["att_missing"],"orynDraft":{"rev":1,"device":"devA","edited":false}}`)
	require.NoError(t, f.s.Command(f.ctx, th.id, frame, func(b json.RawMessage) { reply <- b }))
	assert.Empty(t, f.composer(th.id).Text, "受理时已清空")
	// 投递还没结束，别的设备打了新字
	saved, _ := f.putComposer(th.id, 2, "新输入", "devB")
	require.True(t, saved)
	close(gate)
	select {
	case b := <-reply:
		assert.Contains(t, string(b), `"success":false`)
	case <-time.After(5 * time.Second):
		t.Fatal("投递失败后没有合成失败应答")
	}
	d := f.composer(th.id)
	assert.Equal(t, "新输入", d.Text, "新输入不被旧稿覆盖")
	// 发送记录已撤销：第 1 版没有真正发出，不当作重复
	_, err := f.s.claimComposerDraft(f.ctx, th.id, &composerClaim{Rev: 1, Device: "devA"}, newSend{})
	assert.NoError(t, err)
}

// 帧上的 orynDraft 不合格式：整条命令被拒（不会把它交给 agent）。
func TestComposerClaimMalformed(t *testing.T) {
	f, th, _ := draftThread(t)
	err := f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"x","orynDraft":{"rev":-1,"device":"d"}}`), noReply)
	requireCode(t, err, RouteInvalidFrame)
}
