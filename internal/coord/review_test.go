package coord

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/crosscheck"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// fakeReviews 记下打开了换人查的线程，并由用例推进到哪一步。
type fakeReviews struct {
	mu   sync.Mutex
	open map[string]apigen.ThreadReviewSettings
	hold bool
}

func (f *fakeReviews) ReviewTx(ctx context.Context, q *db.Queries, threadID string, in apigen.ThreadReviewSettings) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.open[threadID] = in
	return q.SaveThreadReview(ctx, db.SaveThreadReviewParams{ThreadID: threadID, Enabled: true, State: crosscheck.ReviewWorking, Role: deref(in.Role), Works: "[]", Allowed: 2})
}
func (f *fakeReviews) Created(context.Context, string) {}
func (f *fakeReviews) Holding(string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hold
}

const reviewRoles = `modelRoles:
  default: "@maker"
  maker: anthropic/claude-opus-5-6:high
  twin: relay/claude-opus-5-6
  near: anthropic/claude-sonnet-5
  owl: openai/gpt-6.3-astra:high
  tiny: google/gemini-4-flash
cycleOrder: [maker, twin, near, owl]
modelTags:
  owl: { name: 枭叔 }
`

func newReviewEnv(t *testing.T, config string) (*env, *fakeReviews, apigen.Space) {
	e := newEnv(t, true)
	f := &fakeReviews{open: map[string]apigen.ThreadReviewSettings{}, hold: true}
	e.c.SetReviews(f)
	e.c.SetAgentConfig(fakeHome{"config.yml": []byte(config)}, nil)
	return e, f, e.space("Alpha", "")
}

func (e *env) reviewMode(sp apigen.Space, m apigen.SpaceReviewMode) {
	e.t.Helper()
	_, err := e.c.UpdateSpace(e.ctx, sp.ID, apigen.SpacePatch{ReviewMode: &m})
	require.NoError(e.t, err)
}

// 查不查：主人关着时只有明说才查；每次都查时可以单独说不查。谁来查：跳过同一个模型（别名、换了供应商也算），先挑别家的。
func TestCreateThreadReview(t *testing.T) {
	e, f, sp := newReviewEnv(t, reviewRoles)
	chat := e.spaceChat(sp)
	create := func(args string) (apigen.ThreadReviewSettings, bool) {
		id := details(t, e.call(chat, ToolCreateThread, `{"prompt":"go"`+args+`}`, true))["threadId"].(string)
		in, ok := f.open[id]
		return in, ok
	}

	_, on := create("")
	assert.False(t, on, "缺省不查")
	in, on := create(`,"review":true,"reviewFocus":"金额取整"`)
	require.True(t, on)
	assert.Equal(t, "owl", deref(in.Role))
	assert.Equal(t, "金额取整", deref(in.Focus))
	in, _ = create(`,"review":true,"modelRole":"owl"`)
	assert.Equal(t, "maker", deref(in.Role), "做的换了人，查的跟着换")

	e.reviewMode(sp, apigen.SpaceReviewAll)
	_, on = create("")
	assert.True(t, on)
	_, on = create(`,"review":false`)
	assert.False(t, on)

	for _, by := range []string{"maker", "twin", "nobody"} {
		r := e.call(chat, ToolCreateThread, `{"prompt":"go","review":true,"reviewBy":"`+by+`"}`, true)
		assert.True(t, r.IsError, by)
	}
	bad := apigen.SpaceReviewMode("maybe")
	_, err := e.c.UpdateSpace(e.ctx, sp.ID, apigen.SpacePatch{ReviewMode: &bad})
	assert.Error(t, err)
}

// 只配了一个模型：主人明说要查时报错，不能悄悄不查；「每次都查」则照常派出。
func TestCreateThreadReviewOneModel(t *testing.T) {
	e, f, sp := newReviewEnv(t, "modelRoles:\n  default: anthropic/claude-opus-5-6\n  slow: \"@default\"\n")
	chat := e.spaceChat(sp)
	assert.True(t, e.call(chat, ToolCreateThread, `{"prompt":"go","review":true}`, true).IsError)
	e.reviewMode(sp, apigen.SpaceReviewAll)
	details(t, e.call(chat, ToolCreateThread, `{"prompt":"go"}`, true))
	assert.Empty(t, f.open)
}

// 做完先不报；停下来等主人时报一次；查完一起报，带上退回去改之后的答复与查的结果。
func TestReportAfterReview(t *testing.T) {
	e, f, sp := newReviewEnv(t, reviewRoles)
	id := details(t, e.call(e.spaceChat(sp), ToolCreateThread, `{"prompt":"go","review":true}`, true))["threadId"].(string)
	gen := e.report(id).Gen

	e.c.TurnEnded(threads.TurnEvent{ThreadID: id, Tag: gen, Status: threads.TurnCompleted, Text: "first answer", HasText: true})
	e.waitReport(id)
	assert.Empty(t, e.sent(), "还没查，先不报")

	e.c.TurnEnded(threads.TurnEvent{ThreadID: id, Tag: crosscheck.BackTagPrefix + "chk_1", Status: threads.TurnCompleted, Text: "fixed it", HasText: true})
	e.waitReport(id)
	assert.Empty(t, e.sent())

	e.c.ReviewMoved(id, "还差 1 处，怎么办？")
	e.waitReport(id)
	got := e.sent()
	require.Len(t, got, 1)
	assert.Contains(t, got[0], `"outcome":"needs_input","question":"还差 1 处，怎么办？"`)
	require.True(t, e.hasReport(id))

	f.hold = false
	e.exec(t, `UPDATE thread_reviews SET state = 'accepted', backs = 2, items = 1 WHERE thread_id = ?`, id)
	e.c.ReviewMoved(id, "")
	e.waitReport(id)
	got = e.sent()
	require.Len(t, got, 1)
	assert.Contains(t, got[0], "first answer")
	assert.Contains(t, got[0], "fixed it")
	assert.Contains(t, got[0], `"review":{"by":"枭叔","role":"owl","result":"accepted","sentBack":2,"open":1}`)
}

// 协调者听到的是主人给检查者起的名字：角色自己的，其次别名的；没起名用角色 id，直接选模型的用模型名。
func TestCheckerName(t *testing.T) {
	e, _, sp := newReviewEnv(t, reviewRoles)
	assert.Equal(t, "枭叔", e.c.checkerName("owl", "", ""))
	assert.Equal(t, "枭叔", e.c.checkerName("slow", "owl", ""))
	assert.Equal(t, "near", e.c.checkerName("near", "", "anthropic/claude-sonnet-5"))
	assert.Equal(t, "claude-sonnet-5", e.c.checkerName("", "", "anthropic/claude-sonnet-5"))
	assert.Equal(t, "枭叔", details(t, e.call(e.spaceChat(sp), ToolCreateThread, `{"prompt":"go","review":true}`, true))["reviewBy"])
}

// 改到一半出错：不等查完，照常报出错，写明查到哪一步。
func TestReportFixBroke(t *testing.T) {
	e, _, sp := newReviewEnv(t, reviewRoles)
	id := details(t, e.call(e.spaceChat(sp), ToolCreateThread, `{"prompt":"go","review":true}`, true))["threadId"].(string)
	gen := e.report(id).Gen
	e.c.TurnEnded(threads.TurnEvent{ThreadID: id, Tag: gen, Status: threads.TurnCompleted, Text: "first answer", HasText: true})
	e.waitReport(id)
	e.exec(t, `UPDATE thread_reviews SET state = 'fixing', backs = 2, items = 3 WHERE thread_id = ?`, id)
	e.c.TurnEnded(threads.TurnEvent{ThreadID: id, Tag: crosscheck.BackTagPrefix + "chk_1", Status: threads.TurnError, Error: "quota"})
	e.waitReport(id)
	got := e.sent()
	require.Len(t, got, 1)
	assert.Contains(t, got[0], `"outcome":"error"`)
	assert.Contains(t, got[0], "quota")
	assert.Contains(t, got[0], `"review":{"by":"枭叔","role":"owl","result":"unfinished","sentBack":2,"open":3}`)
}

// 控制面重启后没有扣下的那份：查完之前不报，查完从会话记录里找回做完那一轮。
func TestReportAfterReviewRestarted(t *testing.T) {
	e, _, sp := newReviewEnv(t, reviewRoles)
	target := e.workIn(sp, "w")
	require.NoError(t, e.st.Q.SaveThreadReview(e.ctx, db.SaveThreadReviewParams{ThreadID: target.ID, Enabled: true, State: crosscheck.ReviewChecking, Role: "owl", Works: "[]", Allowed: 2}))
	chat := e.spaceChat(sp)
	details(t, e.call(chat, ToolSendMessage, `{"threadId":"`+target.ID+`","message":"do it"}`, true))
	r := e.report(target.ID)
	e.c.disarm(r.Gen)
	at := r.RequestedAt + 1
	u := e.entry(target.ID, "", "user", e.c.sourceLine(toolCtx{HostToolCall: threads.HostToolCall{ThreadID: chat.ID}, space: &db.Space{ID: sp.ID, Name: sp.Name}})+"\ndo it", "", "", at)
	e.entry(target.ID, u, "assistant", "the answer", "stop", "", at+1)

	idle := threads.StateEvent{ThreadID: target.ID, Prev: threads.StateWorking, State: threads.StateIdle}
	e.c.StateChanged(idle)
	e.waitReport(target.ID)
	assert.Empty(t, e.sent(), "还在查")

	e.exec(t, `UPDATE thread_reviews SET state = 'passed' WHERE thread_id = ?`, target.ID)
	e.c.ReviewMoved(target.ID, "")
	e.waitReport(target.ID)
	got := e.sent()
	require.Len(t, got, 1)
	assert.Contains(t, got[0], `"reply":"the answer"`)
	assert.Contains(t, got[0], `"review":{"by":"枭叔","role":"owl","result":"passed"}`)
}
