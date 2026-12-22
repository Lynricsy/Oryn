package coord

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/gate"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/memory"
	"github.com/Lynricsy/Oryn/internal/research"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// gateModel 是假审查模型（chat completions 格式）：第一阶段一律答 high，第二阶段回 reply（assess_action 的参数），
// reply 为 "HTTP" 时回 500（审查失败）。
type gateModel struct {
	mu     sync.Mutex
	reply  string
	stage2 int
	// last 是最后一次第二阶段请求体。
	last string
}

func (f *gateModel) set(reply string) {
	f.mu.Lock()
	f.reply = reply
	f.mu.Unlock()
}

func (f *gateModel) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stage2
}

func (f *gateModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(b, &body)
	if _, ok := body["tools"]; !ok {
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"high"}}]}`)
		return
	}
	f.mu.Lock()
	f.stage2++
	f.last = string(b)
	reply := f.reply
	f.mu.Unlock()
	if reply == "HTTP" {
		http.Error(w, "upstream failed", http.StatusInternalServerError)
		return
	}
	q, _ := json.Marshal(reply)
	_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"c1","type":"function",
		"function":{"name":"assess_action","arguments":`+string(q)+`}}]}}]}`)
}

func (f *gateModel) Upstream(context.Context, string, string) (memory.ModelUpstream, error) {
	return memory.ModelUpstream{Family: apigen.MemoryFamilyOpenai, Forward: f}, nil
}

// gateAssess 以「低风险、放行」为底按 set 覆盖字段。
func gateAssess(set map[string]any) string {
	m := map[string]any{
		"risk_level": "low", "user_authorization": "unknown", "injection_suspected": false, "effect": "outbound_message",
		"who_sees_it": "bob@example.com", "action_description": "Email Bob", "reason": "Routine reply.",
	}
	for k, v := range set {
		m[k] = v
	}
	b, _ := json.Marshal(m)
	return string(b)
}

const gateProposal = "Email bob@example.com from the mail server."

var (
	gateAllowJSON = gateAssess(nil)
	gateBlockJSON = gateAssess(map[string]any{"risk_level": "high", "reason": "The owner never mentioned Bob.",
		"proposed_allow_instruction": gateProposal})
)

// gateEnv 是带假审查模型与 MCP 执行器的确认卡环境。
type gateEnv struct {
	*confirmEnv
	model *gateModel
	bot   string
	// execs 记下执行器收到的记录 id。
	mu    sync.Mutex
	execs []string
}

func newGateEnv(t *testing.T) *gateEnv {
	ge := &gateEnv{confirmEnv: newConfirmEnv(t), model: &gateModel{reply: gateAllowJSON}}
	ge.c.SetGate(gate.New(gate.Config{
		Upstream: ge.model,
		Models:   func(context.Context) ([]gate.ModelRef, error) { return []gate.ModelRef{{Provider: "p", ID: "m"}}, nil },
	}))
	ge.c.OnGateExec(gate.SurfaceMCP, func(_ context.Context, rv db.GateReview) (string, error) {
		ge.mu.Lock()
		ge.execs = append(ge.execs, rv.ID)
		ge.mu.Unlock()
		assert.JSONEq(t, `{"route":"m0","server":"mail"}`, rv.Request)
		return "sent ok", nil
	})
	b, err := ge.st.Q.GetPrimaryBot(ge.ctx)
	require.NoError(t, err)
	ge.bot = b.ID
	return ge
}

func (ge *gateEnv) executed() []string {
	ge.mu.Lock()
	defer ge.mu.Unlock()
	return append([]string(nil), ge.execs...)
}

// send 以对话 conv 审一次 mail/send_email（to = bob@example.com，正文 body）。
func (ge *gateEnv) send(conv apigen.Thread, owner bool, body string) GateResult {
	return ge.c.GateReview(ge.ctx, GateCall{
		ThreadID: conv.ID, OwnerTurn: owner, Surface: gate.SurfaceMCP, Target: "mail/send_email",
		Args: json.RawMessage(`{"to":"bob@example.com","body":` + jsonText(body) + `}`), Request: json.RawMessage(`{"route":"m0","server":"mail"}`),
	})
}

// settings 整体写入守门人设置（rules 是工具级覆盖的 JSON）。
func (ge *gateEnv) settings(rules string, allow string) {
	ge.t.Helper()
	if allow == "" {
		allow = "[]"
	}
	require.NoError(ge.t, ge.st.Q.PutGateSettings(ge.ctx, db.PutGateSettingsParams{
		Mode: "auto", ToolRules: rules, UntrustedServers: "[]", QuotaHourly: 100, QuotaNewRecipientsDaily: 50, QuotaPerMessage: 50,
		BulkDeleteThreshold: 10, Identities: `["me@owner.dev"]`, AllowInstructions: allow, BlockInstructions: "[]", UpdatedAt: 1,
	}))
}

const gateAskRule = `[{"surface":"mcp","target":"mail/send_email","decision":"ask"}]`

func (ge *gateEnv) review(id string) db.GateReview {
	ge.t.Helper()
	rv, err := ge.st.Q.GetGateReview(ge.ctx, id)
	require.NoError(ge.t, err)
	return rv
}

// gateFrame 返回对话 conv 当前待答的守门人卡帧（没有时为 nil）。
func (ge *gateEnv) gateFrame(conv apigen.Thread) map[string]any {
	for _, raw := range pending(ge.t, ge.th, conv.ID) {
		var f map[string]any
		require.NoError(ge.t, json.Unmarshal(raw, &f))
		if f["method"] == "select" {
			return f
		}
	}
	return nil
}

// choose 以选项文字作答记录 reviewID 的卡。
func (ge *gateEnv) choose(conv apigen.Thread, reviewID, value string) {
	ge.t.Helper()
	rv := ge.review(reviewID)
	require.NotNil(ge.t, rv.ConfirmationID, "记录 %s 已亮卡", reviewID)
	b, _ := json.Marshal(map[string]any{"type": "extension_ui_response", "id": *rv.ConfirmationID, "value": value})
	require.NoError(ge.t, ge.th.UIResponse(ge.ctx, conv.ID, b))
}

// gateActions 返回 gate_review 操作记录的摘要（新的在前）。
func (ge *gateEnv) gateActions() []string {
	var out []string
	for _, a := range ge.actions() {
		if a.Action == actionGateReview {
			out = append(out, a.Summary)
		}
	}
	return out
}

func (ge *gateEnv) tripped() bool {
	for _, s := range ge.gateActions() {
		if strings.HasPrefix(s, "gate: blocked") {
			return true
		}
	}
	return false
}

// 拦下回给 Bot 且不出卡；30 分钟内同一动作再提不再审查、直接出卡（判官起草了说明时给「批准并记住」）；
// 只有拦下与出卡写操作记录。
func TestGateBlockThenInsistCards(t *testing.T) {
	ge := newGateEnv(t)
	conv := ge.assistant()
	ge.model.set(gateBlockJSON)

	r := ge.send(conv, false, "hi")
	assert.Equal(t, GateReply, r.Verdict)
	assert.Equal(t, gate.OutcomeBlock, r.Decision.Outcome)
	assert.True(t, strings.HasPrefix(r.Text, "Not run. Reason: The owner never mentioned Bob."), r.Text)
	assert.Contains(t, r.Text, "Do not change the path or split the action")
	assert.Nil(t, ge.gateFrame(conv), "拦下不出卡")
	rv := ge.review(r.ReviewID)
	assert.Equal(t, "blocked", rv.Outcome)
	assert.Equal(t, "stage2", rv.Path)
	assert.EqualValues(t, 1, rv.Recipients)
	assert.Contains(t, *rv.Verdict, gateProposal)
	assert.Equal(t, []string{"blocked mcp:mail/send_email · " + r.Decision.Reason}, ge.gateActions())
	n, err := ge.st.Q.CountPendingAssistantConfirmations(ge.ctx, conv.ID)
	require.NoError(t, err)
	assert.Zero(t, n)

	ge.clk.Add(20 * time.Minute)
	calls := ge.model.calls()
	r = ge.send(conv, false, "hi")
	assert.Equal(t, GateHeld, r.Verdict, r.Text)
	assert.Equal(t, gate.PathInsisted, r.Decision.Path)
	assert.Equal(t, calls, ge.model.calls(), "坚持重提不再调模型")
	assert.Contains(t, r.Text, "confirmation card ("+r.ReviewID+") is waiting for the owner")
	assert.Equal(t, "carded", ge.review(r.ReviewID).Outcome)
	f := ge.gateFrame(conv)
	require.NotNil(t, f)
	assert.Equal(t, []any{gateOptApprove, gateProposal, gateOptDeny}, f["options"])
	oryn := f["oryn"].(map[string]any)
	assert.Equal(t, actionGateReview, oryn["action"])
	assert.Equal(t, r.ReviewID, oryn["reviewId"])
	assert.Equal(t, "mail/send_email", oryn["target"])
	assert.Equal(t, `{"to":"bob@example.com","body":"hi"}`, oryn["args"])
	assert.Equal(t, "automatic", oryn["trigger"].(map[string]any)["kind"])
	assert.EqualValues(t, 1, oryn["audience"].(map[string]any)["recipients"])
	assert.Equal(t, "carded mcp:mail/send_email · "+r.Decision.Reason, ge.gateActions()[0])
}

// 10 分钟内同一动作重试直接放行、不调模型；放行的对外消息执行成功后记收件人；超过 10 分钟重新审查。
func TestGateRetryAllowedAndRecipients(t *testing.T) {
	ge := newGateEnv(t)
	conv := ge.assistant()
	ge.entry(conv.ID, "", "user", "reply to bob@example.com about lunch", "", "", ge.c.nowMs())
	r := ge.send(conv, true, "hi")
	ge.model.mu.Lock()
	assert.Contains(t, ge.model.last, "reply to bob@example.com about lunch", "主人亲发的消息进可信块")
	ge.model.mu.Unlock()
	require.Equal(t, GateRun, r.Verdict, r.Text)
	assert.Equal(t, gate.PathStage2, r.Decision.Path)
	assert.Equal(t, "allowed", ge.review(r.ReviewID).Outcome)
	require.NotNil(t, r.Done)
	r.Done(ge.ctx)
	sent, err := ge.st.Q.ListGateRecipients(ge.ctx, db.ListGateRecipientsParams{BotID: ge.bot, Addresses: []string{"bob@example.com"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"bob@example.com"}, sent)
	assert.Empty(t, ge.gateActions(), "放行不写操作记录")

	calls := ge.model.calls()
	ge.clk.Add(5 * time.Minute)
	r = ge.send(conv, false, "hi")
	assert.Equal(t, GateRun, r.Verdict)
	assert.Equal(t, gate.PathRetryAllowed, r.Decision.Path)
	assert.Equal(t, "skipped", ge.review(r.ReviewID).Outcome)
	assert.Equal(t, calls, ge.model.calls())

	ge.clk.Add(11 * time.Minute)
	r = ge.send(conv, false, "hi")
	assert.Equal(t, gate.PathStage2, r.Decision.Path)
	assert.Equal(t, calls+1, ge.model.calls())
}

// 主人在卡上拒绝后，同一动作跨回合直接拒绝（不出卡、不审查）；主人发了新消息之后恢复。
func TestGateDenyCooldown(t *testing.T) {
	ge := newGateEnv(t)
	ge.settings(gateAskRule, "")
	conv := ge.assistant()
	first := ge.entry(conv.ID, "", "user", "please handle my mail", "", "", ge.c.nowMs())

	r := ge.send(conv, true, "hi")
	require.Equal(t, GateHeld, r.Verdict, r.Text)
	assert.Equal(t, gate.PathToolAsk, r.Decision.Path)
	ge.choose(conv, r.ReviewID, gateOptDeny)
	assert.True(t, strings.HasPrefix(ge.result(), gateHeader+" The owner denied mail/send_email ("+r.ReviewID+"); it was not run."))
	assert.Equal(t, "denied", ge.review(r.ReviewID).Outcome)
	assert.Empty(t, ge.executed())

	ge.clk.Add(time.Hour)
	r = ge.send(conv, false, "hi")
	assert.Equal(t, GateReply, r.Verdict)
	assert.Equal(t, gate.PathCooldown, r.Decision.Path)
	assert.True(t, strings.HasPrefix(r.Text, "Not run. The owner denied this exact action"), r.Text)
	assert.Equal(t, "refused", ge.review(r.ReviewID).Outcome)

	other := ge.send(conv, false, "something else")
	assert.Equal(t, GateHeld, other.Verdict, "别的动作不受冷却影响")

	ge.clk.Add(time.Minute)
	ge.entry(conv.ID, first, "user", "ok go ahead", "", "", ge.c.nowMs())
	r = ge.send(conv, true, "hi")
	assert.NotEqual(t, gate.PathCooldown, r.Decision.Path, "主人发新消息后恢复")
	assert.Equal(t, gate.PathToolAsk, r.Decision.Path)
}

// 连续 3 次拦下熔断：中止回合、写操作记录、回到空闲后投系统通知；底线卡与审查失败不计；放行把连续计数清零。
func TestGateBreaker(t *testing.T) {
	ge := newGateEnv(t)
	conv := ge.assistant()
	sink := &captureDeliver{}
	ge.c.autoDeliver = sink.deliver

	ge.model.set(gateBlockJSON)
	ge.send(conv, false, "a")
	ge.send(conv, false, "b")
	ge.model.set(gateAllowJSON)
	require.Equal(t, GateRun, ge.send(conv, false, "c").Verdict)
	ge.model.set(gateBlockJSON)
	ge.send(conv, false, "d")
	ge.send(conv, false, "e")
	// 审查失败出卡，不计
	ge.model.set("HTTP")
	failed := ge.send(conv, false, "f")
	assert.Equal(t, gate.PathReviewFailed, failed.Decision.Path)
	assert.Equal(t, GateHeld, failed.Verdict)
	assert.Contains(t, failed.Text, "This does not mean the action is a problem.")
	// 底线卡（判官认定的付款），不计
	ge.model.set(gateAssess(map[string]any{"effect": "financial_or_binding", "risk_level": "medium"}))
	floor := ge.send(conv, false, "g")
	assert.Equal(t, gate.PathFloor, floor.Decision.Path)
	assert.Equal(t, gate.CardOnceDeny, floor.Decision.CardOptions)
	time.Sleep(50 * time.Millisecond)
	assert.False(t, ge.tripped(), "放行清零后只有连续 2 次；底线卡与审查失败不计")

	ge.model.set(gateBlockJSON)
	ge.send(conv, false, "h")
	require.Eventually(t, ge.tripped, 5*time.Second, 10*time.Millisecond, "连续第 3 次拦下熔断")
	assert.Equal(t, "gate: blocked 5 actions in this turn; turn stopped", ge.gateActions()[0])
	ge.send(conv, false, "i")
	time.Sleep(50 * time.Millisecond)
	n := 0
	for _, s := range ge.gateActions() {
		if strings.HasPrefix(s, "gate: blocked") {
			n++
		}
	}
	assert.Equal(t, 1, n, "本回合只熔断一次")

	ge.c.StateChanged(threads.StateEvent{ThreadID: conv.ID, Prev: threads.StateWorking, State: threads.StateIdle})
	require.Eventually(t, func() bool { return len(sink.to(conv.ID)) == 1 }, 5*time.Second, 10*time.Millisecond)
	assert.True(t, strings.HasPrefix(sink.to(conv.ID)[0].Text, gateStopHeader+" The gate blocked 5 of your actions"), sink.to(conv.ID)[0].Text)

	// 回合结束复位：新回合重新计数
	ge.send(conv, false, "j")
	ge.send(conv, false, "k")
	time.Sleep(50 * time.Millisecond)
	assert.Equal(t, 1, func() int {
		k := 0
		for _, s := range ge.gateActions() {
			if strings.HasPrefix(s, "gate: blocked") {
				k++
			}
		}
		return k
	}())
}

// 限额：近 1 小时已有 100 条对外消息时第 101 条出卡；当天新收件人满 50 个时出卡，跨过主人时区的 0 点后复位。
func TestGateQuota(t *testing.T) {
	ge := newGateEnv(t)
	conv := ge.assistant()
	now := ge.c.nowMs()
	for i := range 100 {
		require.NoError(t, ge.st.Q.InsertGateReview(ge.ctx, db.InsertGateReviewParams{
			ID: ids.New("grv"), BotID: ge.bot, ThreadID: conv.ID, Surface: "mcp", Target: "mail/send_email", Fingerprint: "fp",
			Request: "{}", Path: "stage2", Recipients: 1, AuthorizedBy: "[]", Outcome: "allowed", Card: "{}",
			CreatedAt: now - int64(i)*1000,
		}))
	}
	r := ge.send(conv, false, "101st")
	assert.Equal(t, GateHeld, r.Verdict, r.Text)
	assert.Equal(t, gate.PathQuota, r.Decision.Path)
	assert.Equal(t, gate.QuotaHourly, r.Decision.Quota)
	f := ge.gateFrame(conv)
	require.NotNil(t, f)
	assert.Equal(t, []any{gateOptApprove, gateOptDeny}, f["options"])
	assert.Contains(t, f["oryn"].(map[string]any)["warnings"], "over_quota")

	ge.clk.Add(2 * time.Hour) // 2026-11-14 04:00 UTC
	for i := range 50 {
		require.NoError(t, ge.st.Q.InsertGateRecipient(ge.ctx, db.InsertGateRecipientParams{
			BotID: ge.bot, Address: ids.New("x") + "@x.dev", FirstSentAt: ge.c.nowMs() - int64(i),
		}))
	}
	r = ge.send(conv, false, "new person")
	assert.Equal(t, gate.PathQuota, r.Decision.Path)
	assert.Equal(t, gate.QuotaNewRecipientsDaily, r.Decision.Quota)

	ge.clk.Add(21 * time.Hour) // 次日 01:00 UTC
	r = ge.send(conv, false, "new person")
	assert.Equal(t, GateRun, r.Verdict, r.Text)
}

// 每个 Bot 只亮一张：第二张排队，第一张作答（批准一次：执行器恰好执行一次、结果回到对话、记收件人）后亮出；
// 重启补亮队头；24 小时过期告知对话并同步记录。
func TestGateQueueApproveExpire(t *testing.T) {
	ge := newGateEnv(t)
	ge.settings(gateAskRule, "")
	a, b := ge.assistant(), ge.assistant()

	ra := ge.send(a, false, "to a")
	require.Equal(t, GateHeld, ra.Verdict)
	rb := ge.send(b, false, "to b")
	require.Equal(t, GateHeld, rb.Verdict)
	assert.Contains(t, rb.Text, "is queued behind another card")
	assert.Equal(t, "queued", ge.review(rb.ReviewID).Outcome)
	assert.Nil(t, ge.gateFrame(b), "排队的不亮")
	require.NotNil(t, ge.gateFrame(a))

	ge.choose(a, ra.ReviewID, gateOptApprove)
	res := ge.result()
	assert.Equal(t, gateHeader+" The owner approved mail/send_email ("+ra.ReviewID+"); it ran.\n\nsent ok", res)
	assert.Equal(t, []string{ra.ReviewID}, ge.executed())
	assert.Equal(t, "approved", ge.review(ra.ReviewID).Outcome)
	sent, err := ge.st.Q.ListGateRecipients(ge.ctx, db.ListGateRecipientsParams{BotID: ge.bot, Addresses: []string{"bob@example.com"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"bob@example.com"}, sent)
	require.Eventually(t, func() bool { return ge.gateFrame(b) != nil }, 5*time.Second, 10*time.Millisecond, "作答后亮出下一张")
	assert.Equal(t, "carded", ge.review(rb.ReviewID).Outcome)
	// 重复作答不再执行
	rv, err := ge.st.Q.GetGateReview(ge.ctx, ra.ReviewID)
	require.NoError(t, err)
	again, _ := json.Marshal(map[string]any{"type": "extension_ui_response", "id": *rv.ConfirmationID, "value": gateOptApprove})
	assert.Error(t, ge.th.UIResponse(ge.ctx, a.ID, again), "重复作答回 ui_resolved")
	ge.c.UIAnswered(ge.ctx, a.ID, *rv.ConfirmationID, again) // 绕过线程服务直接再答一次：CAS 挡住
	assert.Len(t, ge.executed(), 1)

	// 重启补亮：第三张排在 b 后面；模拟 b 的卡在重启时已不在（记录直接置 expired）
	rc := ge.send(a, false, "third")
	require.Equal(t, "queued", ge.review(rc.ReviewID).Outcome)
	_, err = ge.st.Q.SetGateReviewOutcome(ge.ctx, db.SetGateReviewOutcomeParams{Outcome: "expired", DecidedAt: ge.c.nowMs(), ID: rb.ReviewID, ExpectedOutcome: "carded"})
	require.NoError(t, err)
	ge.c.restoreGateQueue(ge.ctx)
	assert.Equal(t, "carded", ge.review(rc.ReviewID).Outcome)
	require.NotNil(t, ge.gateFrame(a))

	ge.clk.Add(25 * time.Hour)
	ge.c.expireConfirmations(ge.ctx)
	// b 的记录已在上面直接置 expired：它的确认卡过期时 CAS 不成立，不再告知；只有 c 的过期回到对话
	assert.Equal(t, gateHeader+" The confirmation card for mail/send_email ("+rc.ReviewID+") expired after 24 hours without an answer; "+
		"it was not run. Expiry is not a denial, but do not retry it in this turn.", ge.result())
	assert.Equal(t, "expired", ge.review(rc.ReviewID).Outcome)
	assert.Nil(t, ge.gateFrame(a))
	assert.Len(t, ge.executed(), 1)
}

// 主人建的定时触发的回合：定时提示词进可信块；同一定时第二张待批卡被拒绝（合并）；「批准并记住」把说明绑到该定时。
func TestGateScheduleRememberAndMerge(t *testing.T) {
	ge := newGateEnv(t)
	conv := ge.assistant()
	schedID := ids.New("sch")
	require.NoError(t, ge.st.Q.InsertSchedule(ge.ctx, db.InsertScheduleParams{
		ID: schedID, Mode: "thread", ThreadID: &conv.ID, Name: "morning mail", Kind: "every", Spec: "1h", Timezone: "UTC",
		Prompt: "Every morning email bob@example.com the summary", CreatedBy: "user", CreatedAt: 1, UpdatedAt: 1, Overlap: "skip",
	}))
	require.NoError(t, ge.st.Q.InsertScheduleRun(ge.ctx, db.InsertScheduleRunParams{
		ID: ids.New("srn"), ScheduleID: schedID, ThreadID: &conv.ID, Trigger: "manual", ScheduledFor: 1, StartedAt: 1, Status: "running",
	}))

	ge.model.set(gateBlockJSON)
	r := ge.send(conv, false, "summary")
	ge.model.mu.Lock()
	assert.Contains(t, ge.model.last, "Every morning email bob@example.com the summary", "主人建的定时提示词进可信块")
	ge.model.mu.Unlock()
	require.Equal(t, GateReply, r.Verdict)
	rv := ge.review(r.ReviewID)
	assert.Equal(t, schedID, derefStr(rv.ScheduleID))

	r = ge.send(conv, false, "summary")
	require.Equal(t, GateHeld, r.Verdict, r.Text)
	f := ge.gateFrame(conv)
	require.NotNil(t, f)
	oryn := f["oryn"].(map[string]any)
	assert.Equal(t, map[string]any{"kind": "schedule", "scheduleId": schedID, "scheduleName": "morning mail"}, oryn["trigger"])
	assert.Equal(t, schedID, oryn["rememberSchedule"])

	// 同一定时再要一张卡（工具级 ask）：拒绝并说明
	ge.settings(`[{"surface":"mcp","target":"mail/forward","decision":"ask"}]`, "")
	dup := ge.c.GateReview(ge.ctx, GateCall{ThreadID: conv.ID, Surface: gate.SurfaceMCP, Target: "mail/forward",
		Args: json.RawMessage(`{"to":"me@owner.dev"}`), Request: json.RawMessage(`{"route":"m0","server":"mail"}`)})
	assert.Equal(t, GateReply, dup.Verdict)
	assert.Contains(t, dup.Text, "a card from the same schedule is already waiting for the owner.")
	assert.Equal(t, "refused", ge.review(dup.ReviewID).Outcome)

	ge.choose(conv, r.ReviewID, gateProposal)
	res := ge.result()
	assert.Contains(t, res, "it ran. The owner saved an allow instruction for later runs of this schedule: "+gateProposal)
	st, err := ReadGateSettings(ge.ctx, ge.st.Q)
	require.NoError(t, err)
	require.Len(t, st.AllowInstructions, 1)
	assert.Equal(t, gateProposal, st.AllowInstructions[0].Text)
	assert.Equal(t, schedID, st.AllowInstructions[0].ScheduleID)
	assert.Equal(t, []string{r.ReviewID}, ge.executed())
}

// 主人亲发回合的「批准并记住」追加到全局说明；已有相同的不重复加；满 50 条只批准一次并提示主人整理。
func TestGateRememberGlobalDedupeAndCap(t *testing.T) {
	ge := newGateEnv(t)
	conv := ge.assistant()
	var changed atomic.Int32
	ge.c.OnGateChanged(func() { changed.Add(1) })
	insistAndRemember := func(body string) string {
		t.Helper()
		ge.model.set(gateBlockJSON)
		require.Equal(t, GateReply, ge.send(conv, true, body).Verdict)
		r := ge.send(conv, true, body)
		require.Equal(t, GateHeld, r.Verdict, r.Text)
		ge.choose(conv, r.ReviewID, gateProposal)
		return ge.result()
	}
	assert.Contains(t, insistAndRemember("one"), "The owner saved an allow instruction: "+gateProposal)
	st, err := ReadGateSettings(ge.ctx, ge.st.Q)
	require.NoError(t, err)
	require.Len(t, st.AllowInstructions, 1)
	assert.Empty(t, st.AllowInstructions[0].ScheduleID)
	assert.EqualValues(t, 1, changed.Load(), "保存了允许说明就通知设置页刷新")

	assert.Contains(t, insistAndRemember("two"), "The owner already has this allow instruction.")
	st, err = ReadGateSettings(ge.ctx, ge.st.Q)
	require.NoError(t, err)
	assert.Len(t, st.AllowInstructions, 1)

	full := make([]gate.AllowInstruction, 50)
	for i := range full {
		full[i] = gate.AllowInstruction{Text: "rule " + jsonText(i), CreatedAt: 1}
	}
	ge.settings("[]", jsonText(full))
	res := insistAndRemember("three")
	assert.Contains(t, res, "there are already 50 allow instructions, so it was not saved")
	assert.Contains(t, res, "Settings")
	st, err = ReadGateSettings(ge.ctx, ge.st.Q)
	require.NoError(t, err)
	assert.Len(t, st.AllowInstructions, 50)
	assert.Len(t, ge.executed(), 3, "满了仍批准这一次")
	assert.EqualValues(t, 1, changed.Load(), "没有保存时不通知")
}

// 受限主线与研究员对话出不了卡：拒绝并说明原因，记录为 refused。
func TestGateNoCardSurfacesRefuse(t *testing.T) {
	ge := newGateEnv(t)
	ge.settings(gateAskRule, "")
	conv := ge.assistant()
	for _, c := range []GateCall{
		{Variant: research.VariantMainRestricted},
		{Research: "web"},
	} {
		c.ThreadID, c.Surface, c.Target = conv.ID, gate.SurfaceMCP, "mail/send_email"
		c.Args, c.Request = json.RawMessage(`{"to":"bob@example.com"}`), json.RawMessage(`{}`)
		r := ge.c.GateReview(ge.ctx, c)
		assert.Equal(t, GateReply, r.Verdict)
		assert.Contains(t, r.Text, "no confirmation card can be shown")
		assert.Equal(t, "refused", ge.review(r.ReviewID).Outcome)
	}
	assert.Nil(t, ge.gateFrame(conv))
}

// 没有注入审查引擎：审查一律按失败出卡；批准后没有登记执行器的面按执行失败回到对话。
func TestGateUnconfiguredAndMissingExecutor(t *testing.T) {
	ce := newConfirmEnv(t)
	ce.c.OnGateExec(gate.SurfaceOryn, nil) // New 已登记 oryn 面的执行器（gate_oryn.go）；这里模拟没有登记
	conv := ce.assistant()
	r := ce.c.GateReview(ce.ctx, GateCall{ThreadID: conv.ID, Surface: gate.SurfaceOryn, Target: "publishArtifact",
		Args: json.RawMessage(`{"id":"art_1"}`), Request: json.RawMessage(`{"op":"publishArtifact"}`)})
	require.Equal(t, GateHeld, r.Verdict, r.Text)
	assert.Equal(t, gate.PathReviewFailed, r.Decision.Path)
	rv, err := ce.st.Q.GetGateReview(ce.ctx, r.ReviewID)
	require.NoError(t, err)
	b, _ := json.Marshal(map[string]any{"type": "extension_ui_response", "id": *rv.ConfirmationID, "value": gateOptApprove})
	require.NoError(t, ce.th.UIResponse(ce.ctx, conv.ID, b))
	assert.True(t, strings.HasPrefix(ce.result(), gateHeader+" The owner approved publishArtifact ("+r.ReviewID+") but it failed: "+CodeNotAvailable+"."))
	rv, err = ce.st.Q.GetGateReview(ce.ctx, r.ReviewID)
	require.NoError(t, err)
	assert.Equal(t, "failed", rv.Outcome)
}

// 主人批准与 24 小时过期同时发生：两边都读到了待批的卡，后写的那边不得再生效。批准在先恰好执行一次且不再报过期；
// 过期在先则不执行，也不报批准。
func TestGateApproveRacesExpiry(t *testing.T) {
	for _, approveFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("approveFirst=%v", approveFirst), func(t *testing.T) {
			ge := newGateEnv(t)
			ge.settings(gateAskRule, "")
			conv := ge.assistant()
			r := ge.send(conv, false, "hi")
			require.Equal(t, GateHeld, r.Verdict, r.Text)
			row, err := ge.st.Q.GetAssistantConfirmation(ge.ctx, *ge.review(r.ReviewID).ConfirmationID)
			require.NoError(t, err)
			require.Equal(t, confirmPending, row.State)
			answer, _ := json.Marshal(map[string]any{"type": "extension_ui_response", "id": row.ID, "value": gateOptApprove})
			ge.clk.Add(25 * time.Hour)

			approve := func() { ge.c.gateAnswered(ge.ctx, row, answer) }
			expire := func() { ge.c.expireConfirmation(ge.ctx, row) }
			if approveFirst {
				approve()
				expire()
				assert.Contains(t, ge.result(), "it ran")
				assert.Equal(t, "approved", ge.review(r.ReviewID).Outcome)
				assert.Equal(t, []string{r.ReviewID}, ge.executed())
			} else {
				expire()
				approve()
				assert.Contains(t, ge.result(), "it was not run")
				assert.Equal(t, "expired", ge.review(r.ReviewID).Outcome)
				assert.Empty(t, ge.executed())
			}
			assert.Empty(t, ge.results, "只告知一次")
		})
	}
}
