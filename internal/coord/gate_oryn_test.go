package coord

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/artifacts"
	"github.com/Lynricsy/Oryn/internal/gate"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// gateMode 整体写入守门人设置：只定模式，其余取缺省。
func gateMode(e *env, mode string) {
	e.t.Helper()
	require.NoError(e.t, e.st.Q.PutGateSettings(e.ctx, db.PutGateSettingsParams{
		Mode: mode, ToolRules: "[]", UntrustedServers: "[]", QuotaHourly: 100, QuotaNewRecipientsDaily: 50, QuotaPerMessage: 50,
		BulkDeleteThreshold: 10, Identities: "[]", AllowInstructions: "[]", BlockInstructions: "[]", UpdatedAt: 1,
	}))
}

// orynReviews 返回 oryn 面的审查记录（新的在前）。
func orynReviews(e *env) []db.GateReview {
	e.t.Helper()
	s := string(gate.SurfaceOryn)
	rows, err := e.st.Q.ListGateReviews(e.ctx, db.ListGateReviewsParams{Surface: &s, Limit: 100})
	require.NoError(e.t, err)
	return rows
}

// Review 操作在三档下的行为：auto 经审查放行（执行成功后调 Done）或拦下回给 Bot；allow 档主人亲发回合不调判官、
// 自动回合照 auto 审查；ask 档出卡等主人，批准后执行器按原请求重放恰好一次。
func TestGateOrynModes(t *testing.T) {
	ge := newGateEnv(t)
	fake := &fakeAPI{}
	ge.c.SetAPI(fake)
	conv := ge.assistant()
	testChannel := func(id string, owner bool) threads.HostToolResult {
		return ge.call(conv, ToolOryn, orynArgs("testNotificationChannel", map[string]any{"id": id}), owner)
	}
	require.True(t, apiPolicy["testNotificationChannel"].Review)

	// auto（缺省）：放行后执行；执行失败不调 Done，收件人不记
	fake.status, fake.ctype, fake.body = 500, "application/json", []byte(`{"code":"upstream_failed","message":"boom"}`)
	res := testChannel("bob@example.com", true)
	require.True(t, res.IsError)
	assert.Equal(t, "upstream_failed: boom", res.Text)
	assert.Equal(t, 1, fake.count())
	assert.Equal(t, 1, ge.model.calls())
	rvs := orynReviews(ge.env)
	require.Len(t, rvs, 1)
	assert.Equal(t, "allowed", rvs[0].Outcome)
	assert.Equal(t, "testNotificationChannel", rvs[0].Target)
	assert.JSONEq(t, `{"op":"testNotificationChannel","args":{"id":"bob@example.com"}}`, rvs[0].Request)
	sent, err := ge.st.Q.ListGateRecipients(ge.ctx, db.ListGateRecipientsParams{BotID: ge.bot, Addresses: []string{"bob@example.com"}})
	require.NoError(t, err)
	assert.Empty(t, sent)

	// 重试（10 分钟内同一动作）免审放行，执行成功后 Done 记下收件人
	fake.status = 0
	res = testChannel("bob@example.com", true)
	require.False(t, res.IsError, res.Text)
	assert.Equal(t, 2, fake.count())
	assert.Equal(t, "/api/v1/notification-channels/bob@example.com/test", fake.last(t).target)
	assert.Equal(t, 1, ge.model.calls())
	assert.Equal(t, "skipped", orynReviews(ge.env)[0].Outcome)
	sent, err = ge.st.Q.ListGateRecipients(ge.ctx, db.ListGateRecipientsParams{BotID: ge.bot, Addresses: []string{"bob@example.com"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"bob@example.com"}, sent)

	// auto：审查拦下 → 工具错误、不执行、不出卡
	ge.model.set(gateBlockJSON)
	res = testChannel("nch_2", false)
	require.True(t, res.IsError)
	assert.True(t, strings.HasPrefix(res.Text, CodeGateBlocked+": Not run. Reason: The owner never mentioned Bob."), res.Text)
	assert.Equal(t, 2, fake.count())
	assert.Equal(t, "blocked", orynReviews(ge.env)[0].Outcome)
	assert.Nil(t, ge.gateFrame(conv))

	// allow：主人亲发回合不调判官直接执行；自动回合照 auto 审查
	gateMode(ge.env, "allow")
	calls := ge.model.calls()
	res = testChannel("nch_3", true)
	require.False(t, res.IsError, res.Text)
	assert.Equal(t, 3, fake.count())
	assert.Equal(t, calls, ge.model.calls())
	assert.Equal(t, string(gate.PathAllowMode), orynReviews(ge.env)[0].Path)
	res = testChannel("nch_4", false)
	require.True(t, res.IsError)
	assert.True(t, strings.HasPrefix(res.Text, CodeGateBlocked+":"), res.Text)
	assert.Equal(t, calls+1, ge.model.calls())
	assert.Equal(t, 3, fake.count())

	// ask：出卡等主人（不算错误）、不调判官；批准后执行恰好一次
	gateMode(ge.env, "ask")
	calls = ge.model.calls()
	res = testChannel("nch_5", true)
	require.False(t, res.IsError, res.Text)
	var v map[string]any
	require.NoError(t, json.Unmarshal([]byte(res.Text), &v))
	assert.Equal(t, "awaiting_owner", v["status"])
	id, _ := v["reviewId"].(string)
	require.NotEmpty(t, id)
	assert.Contains(t, v["note"], "A confirmation card ("+id+") is waiting for the owner")
	assert.Equal(t, calls, ge.model.calls())
	assert.Equal(t, 3, fake.count())
	rv := ge.review(id)
	assert.Equal(t, "carded", rv.Outcome)
	assert.Equal(t, string(gate.PathAskMode), rv.Path)
	f := ge.gateFrame(conv)
	require.NotNil(t, f)
	assert.Equal(t, "testNotificationChannel", f["oryn"].(map[string]any)["target"])

	ge.choose(conv, id, gateOptApprove)
	assert.Equal(t, gateHeader+" The owner approved testNotificationChannel ("+id+"); it ran.\n\n"+wrapUntrustedText(`{"ok":true}`), ge.result())
	assert.Equal(t, 4, fake.count())
	got := fake.last(t)
	assert.Equal(t, "POST", got.method)
	assert.Equal(t, "/api/v1/notification-channels/nch_5/test", got.target)
	assert.Equal(t, conv.ID, got.thread)
	assert.Equal(t, "approved", ge.review(id).Outcome)
	assert.Empty(t, ge.executed(), "MCP 执行器没被调用")

	// 同一张卡再答一次不会再执行
	ge.c.UIAnswered(ge.ctx, conv.ID, *ge.review(id).ConfirmationID, json.RawMessage(`{"value":"`+gateOptApprove+`"}`))
	assert.Equal(t, 4, fake.count())
}

// 已是 confirm 的操作与 ConfirmWhen 命中的操作照旧出确认卡，不经守门人审查（ask 档也不出守门人卡）。
func TestGateOrynConfirmSkipsReview(t *testing.T) {
	ge := newGateEnv(t)
	fake := &fakeAPI{}
	ge.c.SetAPI(fake)
	arts := ge.withArtifacts()
	arts.ConfigurePublishing(artifacts.PublishConfig{GrantKey: artifacts.DeriveGrantKey([]byte("k"))})
	art, err := arts.Create(ge.ctx, artifacts.CreateParams{Title: "页", Files: []artifacts.FileChange{{Path: "index.html", Data: strings.NewReader("<h1>v1</h1>")}}})
	require.NoError(t, err)
	conv := ge.assistant()
	gateMode(ge.env, "ask")

	for _, args := range []string{
		`{"op":"putSecret","args":{"name":"A","body":{"value":"s3cret","mode":"env"}}}`,
		`{"op":"publishArtifact","args":{"id":"` + art.ID + `","body":{"access":"public"}}}`,
	} {
		res := ge.call(conv, ToolOryn, args, false)
		require.False(t, res.IsError, res.Text)
		var v map[string]any
		require.NoError(t, json.Unmarshal([]byte(res.Text), &v))
		assert.Equal(t, "awaiting_owner", v["status"])
		cfm, _ := v["confirmationId"].(string)
		row, err := ge.st.Q.GetAssistantConfirmation(ge.ctx, cfm)
		require.NoError(t, err, args)
		assert.Equal(t, actionAPICall, row.Action)
	}
	assert.Empty(t, orynReviews(ge.env))
	assert.Zero(t, ge.model.calls())
	assert.Zero(t, fake.count())
	assert.Nil(t, ge.gateFrame(conv))
}

// 非 Review 的 write 操作不经守门人。
func TestGateOrynPlainWriteUnreviewed(t *testing.T) {
	e := newEnv(t, true)
	fake := &fakeAPI{}
	e.c.SetAPI(fake)
	gateMode(e, "ask")
	res := e.call(e.assistant(), ToolOryn, `{"op":"updateProject","args":{"id":"prj_1","body":{"name":"N"}}}`, false)
	require.False(t, res.IsError, res.Text)
	assert.Equal(t, 1, fake.count())
	assert.Empty(t, orynReviews(e))
}
