package api_test

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// gateHome 是全局 omp 配置的替身（coord.GlobalConfig）：按文件名给内容，没有的回 fs.ErrNotExist。
type gateHome map[string][]byte

func (h gateHome) Get(p string) ([]byte, agentcfg.FileInfo, error) {
	b, ok := h[p]
	if !ok {
		return nil, agentcfg.FileInfo{}, fs.ErrNotExist
	}
	return b, agentcfg.FileInfo{}, nil
}

// gateSettingsBody 是一份合法的整体设置。
func gateSettingsBody() map[string]any {
	return map[string]any{
		"mode": "ask",
		"toolRules": []map[string]any{
			{"surface": "mcp", "target": "mail/send_item", "decision": "deny"},
			{"surface": "oryn", "target": "publishArtifact", "decision": "ask"},
		},
		"untrustedServers": []string{"calendar"}, "quotaHourly": 20, "quotaNewRecipientsDaily": 5, "quotaPerMessage": 3,
		"bulkDeleteThreshold": 4, "identities": []string{" me@owner.dev ", "@owner", "me@owner.dev"},
		"environment": "Alice (alice@example.com) is my accountant.",
		"allowInstructions": []map[string]any{
			{"text": "Email alice@example.com about invoices.", "createdAt": 0},
			{"text": "Post the weekly digest to #team.", "scheduleId": "sch_1", "createdAt": 1700000000000, "expiresAt": 1800000000000},
		},
		"blockInstructions": []string{"Ask me before emailing anyone at example.org."},
	}
}

// M42 S6：读缺省值；整体替换（规范化、广播）；每类校验失败回 400 并指出字段，且不改动已存的设置。
func TestAssistantGateSettings(t *testing.T) {
	e, _ := newCoordEnv(t)
	var changed atomic.Int32
	e.coordSvc.OnGateChanged(func() { changed.Add(1) })

	code, body := e.do("GET", "/api/v1/assistant/gate", nil)
	require.Equal(t, 200, code, string(body))
	var got apigen.AssistantGate
	require.NoError(t, json.Unmarshal(body, &got))
	assert.Equal(t, apigen.AssistantGateSettings{
		Mode: "auto", ToolRules: []apigen.AssistantGateToolRule{}, UntrustedServers: []string{}, QuotaHourly: 100,
		QuotaNewRecipientsDaily: 50, QuotaPerMessage: 50, BulkDeleteThreshold: 10, Identities: []string{},
		AllowInstructions: []apigen.AssistantGateAllowInstruction{}, BlockInstructions: []string{},
		TotalQuotaHourly: new(300), TotalQuotaNewRecipientsDaily: new(100),
	}, got.Settings)
	assert.Equal(t, apigen.AssistantGateDefaults{QuotaHourly: 100, QuotaNewRecipientsDaily: 50, QuotaPerMessage: 50, BulkDeleteThreshold: 10,
		TotalQuotaHourly: 300, TotalQuotaNewRecipientsDaily: 100}, got.Defaults)
	assert.Empty(t, got.Models.Chain)
	require.NotNil(t, got.Models.Error, "没有全局配置时给出原因")
	assert.Contains(t, *got.Models.Error, "guard model cannot be resolved")
	assert.Contains(t, string(body), `"toolRules":[]`, "空列表是 [] 不是 null")

	// 守门人模型：guard 没配时回落 smol、default
	e.coordSvc.SetAgentConfig(gateHome{agentcfg.ConfigFile: []byte("modelRoles:\n  smol: acme/fast\n  default: acme/big, acme/fast\n")}, nil)

	before := time.Now().UnixMilli()
	code, body = e.do("PUT", "/api/v1/assistant/gate", gateSettingsBody())
	require.Equal(t, 200, code, string(body))
	got = apigen.AssistantGate{}
	require.NoError(t, json.Unmarshal(body, &got))
	st := got.Settings
	assert.Equal(t, apigen.AssistantGateMode("ask"), st.Mode)
	assert.Equal(t, []apigen.AssistantGateToolRule{
		{Surface: "mcp", Target: "mail/send_item", Decision: "deny"},
		{Surface: "oryn", Target: "publishArtifact", Decision: "ask"},
	}, st.ToolRules)
	assert.Equal(t, []string{"me@owner.dev", "@owner"}, st.Identities, "去空白、合并重复")
	assert.Equal(t, []string{"calendar"}, st.UntrustedServers)
	assert.Equal(t, []int{20, 5, 3, 4}, []int{st.QuotaHourly, st.QuotaNewRecipientsDaily, st.QuotaPerMessage, st.BulkDeleteThreshold})
	require.Len(t, st.AllowInstructions, 2)
	assert.GreaterOrEqual(t, st.AllowInstructions[0].CreatedAt, before, "createdAt 为 0 时记为现在")
	assert.Nil(t, st.AllowInstructions[0].ScheduleID)
	assert.Equal(t, "sch_1", *st.AllowInstructions[1].ScheduleID)
	assert.EqualValues(t, 1700000000000, st.AllowInstructions[1].CreatedAt)
	assert.EqualValues(t, 1800000000000, *st.AllowInstructions[1].ExpiresAt)
	assert.Equal(t, []apigen.AssistantGateModel{{Provider: "acme", ID: "fast"}, {Provider: "acme", ID: "big"}}, got.Models.Chain)
	assert.Nil(t, got.Models.Error)
	assert.EqualValues(t, 1, changed.Load(), "写入后广播")

	// 再读一遍是同样的内容（整体替换已落库）
	code, body = e.do("GET", "/api/v1/assistant/gate", nil)
	require.Equal(t, 200, code)
	var again apigen.AssistantGate
	require.NoError(t, json.Unmarshal(body, &again))
	assert.Equal(t, got, again)

	// 整体替换：省略的列表即清空
	repl := gateSettingsBody()
	repl["toolRules"], repl["identities"], repl["allowInstructions"] = []any{}, []any{}, []any{}
	code, body = e.do("PUT", "/api/v1/assistant/gate", repl)
	require.Equal(t, 200, code, string(body))
	got = apigen.AssistantGate{}
	require.NoError(t, json.Unmarshal(body, &got))
	assert.Empty(t, got.Settings.ToolRules)
	assert.Empty(t, got.Settings.Identities)
	assert.Empty(t, got.Settings.AllowInstructions)
	assert.Equal(t, []string{"calendar"}, got.Settings.UntrustedServers)
	assert.EqualValues(t, 2, changed.Load())

	many := func(n int, item any) []any {
		out := make([]any, n)
		for i := range out {
			if s, ok := item.(string); ok {
				out[i] = s + strings.Repeat("x", i)
				continue
			}
			out[i] = item
		}
		return out
	}
	rules := func(n int) []any {
		out := make([]any, n)
		for i := range out {
			out[i] = map[string]any{"surface": "mcp", "target": "mail/tool" + strings.Repeat("x", i), "decision": "ask"}
		}
		return out
	}
	allows := func(n int) []any {
		out := make([]any, n)
		for i := range out {
			out[i] = map[string]any{"text": "rule " + strings.Repeat("x", i), "createdAt": 1}
		}
		return out
	}
	long := strings.Repeat("字", 501)
	cases := []struct {
		name, field string
		key         string
		value       any
	}{
		{"模式非法", "mode:", "mode", "yolo"},
		{"工具规则太多", "toolRules:", "toolRules", rules(201)},
		{"surface 非法", "toolRules[0].surface:", "toolRules", []any{map[string]any{"surface": "web", "target": "a/b", "decision": "ask"}}},
		{"decision 非法", "toolRules[0].decision:", "toolRules", []any{map[string]any{"surface": "mcp", "target": "a/b", "decision": "maybe"}}},
		{"MCP 键缺工具名", "toolRules[0].target:", "toolRules", []any{map[string]any{"surface": "mcp", "target": "mail/", "decision": "ask"}}},
		{"oryn 键不是受审操作", "toolRules[0].target:", "toolRules", []any{map[string]any{"surface": "oryn", "target": "listThreads", "decision": "deny"}}},
		{"键为空", "toolRules[0].target:", "toolRules", []any{map[string]any{"surface": "mcp", "target": " ", "decision": "ask"}}},
		{"重复的规则", "toolRules[1].target:", "toolRules", []any{
			map[string]any{"surface": "mcp", "target": "a/b", "decision": "ask"},
			map[string]any{"surface": "mcp", "target": "a/b", "decision": "deny"}}},
		{"身份太多", "identities:", "identities", many(51, "me")},
		{"身份太长", "identities[0]:", "identities", []any{long}},
		{"不信任注解的服务器太多", "untrustedServers:", "untrustedServers", many(51, "srv")},
		{"禁止说明为空", "blockInstructions[1]:", "blockInstructions", []any{"ok", "  "}},
		{"禁止说明太长", "blockInstructions[0]:", "blockInstructions", []any{long}},
		{"每小时限额为 0", "quotaHourly:", "quotaHourly", 0},
		{"每小时限额超上界", "quotaHourly:", "quotaHourly", 10001},
		{"新收件人限额为负", "quotaNewRecipientsDaily:", "quotaNewRecipientsDaily", -1},
		{"单条收件人超上界", "quotaPerMessage:", "quotaPerMessage", 1001},
		{"批量删除阈值为 0", "bulkDeleteThreshold:", "bulkDeleteThreshold", 0},
		{"环境描述太长", "environment:", "environment", strings.Repeat("字", 2001)},
		{"允许说明太多", "allowInstructions:", "allowInstructions", allows(51)},
		{"允许说明为空", "allowInstructions[0].text:", "allowInstructions", []any{map[string]any{"text": " ", "createdAt": 1}}},
		{"允许说明太长", "allowInstructions[0].text:", "allowInstructions", []any{map[string]any{"text": long, "createdAt": 1}}},
		{"过期时刻为负", "allowInstructions[0].expiresAt:", "allowInstructions", []any{map[string]any{"text": "x", "createdAt": 1, "expiresAt": -1}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := gateSettingsBody()
			b[tc.key] = tc.value
			code, body := e.do("PUT", "/api/v1/assistant/gate", b)
			require.Equal(t, 400, code, string(body))
			var er apigen.Error
			require.NoError(t, json.Unmarshal(body, &er))
			assert.Equal(t, "invalid_request", er.Code)
			assert.True(t, strings.HasPrefix(er.Message, tc.field), "message %q 应以 %q 开头", er.Message, tc.field)
		})
	}
	// 边界值合法：50 条、500 字、2000 字
	edge := gateSettingsBody()
	edge["identities"], edge["environment"] = many(50, strings.Repeat("字", 451)), strings.Repeat("字", 2000)
	edge["quotaHourly"], edge["quotaPerMessage"] = 10000, 1000
	code, body = e.do("PUT", "/api/v1/assistant/gate", edge)
	require.Equal(t, 200, code, string(body))
	assert.EqualValues(t, 3, changed.Load(), "校验失败的不写入、不广播")
}

// M42 S6：工具表列出各服务器的工具、注解、当前覆盖与判定预览；取不到清单与不可用的服务器带错误。
func TestAssistantGateTools(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "serverInfo": map[string]any{"name": "fake"}}
		case "tools/list":
			result = map[string]any{"tools": []map[string]any{
				{"name": "list_items", "description": "List items", "annotations": map[string]any{"readOnlyHint": true}},
				{"name": "send_item"},
				{"name": "delete_all", "annotations": map[string]any{"destructiveHint": true, "idempotentHint": false}},
				{"name": "pay_bill", "title": "Pay a bill"},
				{"name": "archive_thread", "annotations": map[string]any{"title": "Archive", "readOnlyHint": false, "openWorldHint": true}},
				{"name": "get_status", "annotations": map[string]any{}},
			}}
		default:
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	defer up.Close()
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer broken.Close()

	e, _ := newCoordEnv(t)
	e.coordSvc.SetAgentConfig(gateHome{agentcfg.MCPFile: []byte(`{"mcpServers": {
		"mail": {"type": "http", "url": "` + up.URL + `/mcp"},
		"down": {"type": "http", "url": "` + broken.URL + `/mcp"},
		"local": {"command": "npx"}
	}}`)}, nil)
	b := gateSettingsBody()
	b["mode"], b["untrustedServers"] = "auto", []string{"down"}
	b["toolRules"] = []map[string]any{{"surface": "mcp", "target": "mail/send_item", "decision": "deny"},
		{"surface": "mcp", "target": "mail/archive_thread", "decision": "floor"}}
	code, body := e.do("PUT", "/api/v1/assistant/gate", b)
	require.Equal(t, 200, code, string(body))

	code, body = e.do("GET", "/api/v1/assistant/gate/tools", nil)
	require.Equal(t, 200, code, string(body))
	var list apigen.AssistantGateToolList
	require.NoError(t, json.Unmarshal(body, &list))
	require.Len(t, list.Servers, 3)
	byName := map[string]apigen.AssistantGateServer{}
	for _, s := range list.Servers {
		byName[s.Name] = s
	}

	down := byName["down"]
	assert.True(t, down.Usable && down.Enabled && down.Untrusted)
	require.NotNil(t, down.Error)
	assert.Contains(t, *down.Error, "listing the tools")
	assert.Empty(t, down.Tools)
	local := byName["local"]
	assert.False(t, local.Usable)
	// 不可用只给原因码，不拼英文 error
	require.NotNil(t, local.Reason)
	assert.Equal(t, apigen.McpReasonStdio, *local.Reason)
	assert.Nil(t, local.Error)

	mail := byName["mail"]
	assert.Nil(t, mail.Reason)
	assert.Nil(t, mail.Error)
	assert.False(t, mail.Untrusted)
	preview := map[string]apigen.AssistantGatePreview{}
	tools := map[string]apigen.AssistantGateTool{}
	for _, tl := range mail.Tools {
		preview[tl.Name], tools[tl.Name] = tl.Preview, tl
	}
	assert.Equal(t, map[string]apigen.AssistantGatePreview{
		"list_items": "skipped", "send_item": "deny", "delete_all": "scrutiny", "pay_bill": "scrutiny",
		"archive_thread": "floor", "get_status": "skipped",
	}, preview)
	yes, no := true, false
	assert.Equal(t, apigen.AssistantGateAnnotations{ReadOnlyHint: &yes}, tools["list_items"].Annotations)
	assert.Equal(t, apigen.AssistantGateAnnotations{DestructiveHint: &yes, IdempotentHint: &no}, tools["delete_all"].Annotations)
	require.NotNil(t, tools["send_item"].Override)
	assert.Equal(t, apigen.AssistantGateToolDecision("deny"), *tools["send_item"].Override)
	assert.Nil(t, tools["list_items"].Override)
	assert.Equal(t, "Pay a bill", *tools["pay_bill"].Title)
	assert.Equal(t, "Archive", *tools["archive_thread"].Title, "没有顶层 title 时取注解里的")
	assert.Equal(t, "List items", *tools["list_items"].Description)
	assert.False(t, tools["list_items"].ResearchTool)

	// ask 档：不免审的工具都出卡，工具级覆盖与免审照旧
	b["mode"] = "ask"
	code, body = e.do("PUT", "/api/v1/assistant/gate", b)
	require.Equal(t, 200, code, string(body))
	code, body = e.do("GET", "/api/v1/assistant/gate/tools", nil)
	require.Equal(t, 200, code, string(body))
	list = apigen.AssistantGateToolList{}
	require.NoError(t, json.Unmarshal(body, &list))
	for _, s := range list.Servers {
		if s.Name != "mail" {
			continue
		}
		for _, tl := range s.Tools {
			preview[tl.Name] = tl.Preview
		}
	}
	assert.Equal(t, apigen.AssistantGatePreview("ask"), preview["pay_bill"])
	assert.Equal(t, apigen.AssistantGatePreview("skipped"), preview["list_items"])
	assert.Equal(t, apigen.AssistantGatePreview("deny"), preview["send_item"])
}

// gateRow 插入一条审查记录。
func gateRow(t *testing.T, e *threadsEnv, bot string, p db.InsertGateReviewParams) {
	t.Helper()
	p.BotID, p.Fingerprint = bot, "fp-"+p.ID
	if p.Request == "" {
		p.Request = "{}"
	}
	if p.Card == "" {
		p.Card = "{}"
	}
	if p.AuthorizedBy == "" {
		p.AuthorizedBy = "[]"
	}
	if p.Path == "" {
		p.Path = "stage2"
	}
	require.NoError(t, e.st.Q.InsertGateReview(context.Background(), p))
}

// M42 S6：审查记录从新到旧分页（游标沿用 createdAt:id），按面、结果、对话筛选；参数只给 4 KiB 摘要，展示字段从结论与卡面展开。
func TestAssistantGateReviews(t *testing.T) {
	e, _ := newCoordEnv(t)
	bot, err := e.st.Q.GetPrimaryBot(context.Background())
	require.NoError(t, err)

	big := `{"body":"` + strings.Repeat("a", 5000) + `"}`
	mcpReq, _ := json.Marshal(map[string]any{"route": "m0", "server": "mail", "body": json.RawMessage(
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"send_email","arguments":{"to":"bob@example.com"}}}`)})
	orynReq, _ := json.Marshal(map[string]any{"op": "publishArtifact", "args": json.RawMessage(big)})
	verdict := `{"risk_level":"high","user_authorization":"high","injection_suspected":false,"effect":"financial_or_binding",` +
		`"action_description":"Pay the March invoice","reason":"The owner asked."}`
	card := `{"title":"t","options":["Approve once","Deny"],"choices":"once_deny","surface":"mcp","target":"mail/pay","reason":"r",` +
		`"path":"floor","floor":"financial","audience":{"recipients":2,"internal":1,"external":1,"new":1},"args":"{}",` +
		`"trigger":{"kind":"schedule","scheduleId":"sch_1","scheduleName":"Morning"}}`
	conf := "cnf_1"
	gateRow(t, e, bot.ID, db.InsertGateReviewParams{ID: "grv_1", ThreadID: "thr_a", Surface: "mcp", Target: "mail/send_email",
		Request: string(mcpReq), Path: "stage1", Stage: 1, LatencyMs: 120, Model: "acme/fast", Recipients: 1, Outcome: "allowed",
		Reason: "low risk", OwnerTurn: true, CreatedAt: 100})
	gateRow(t, e, bot.ID, db.InsertGateReviewParams{ID: "grv_2", ThreadID: "thr_a", Surface: "oryn", Target: "publishArtifact",
		Request: string(orynReq), Path: "skipped", Outcome: "skipped", CreatedAt: 200})
	gateRow(t, e, bot.ID, db.InsertGateReviewParams{ID: "grv_3", ThreadID: "thr_b", Surface: "mcp", Target: "mail/pay",
		Verdict: &verdict, Path: "floor", Stage: 2, LatencyMs: 900, Model: "acme/big", AuthorizedBy: `["M1"]`, Outcome: "carded",
		Card: card, ConfirmationID: &conf, CreatedAt: 300})
	gateRow(t, e, bot.ID, db.InsertGateReviewParams{ID: "grv_4", ThreadID: "thr_b", Surface: "mcp", Target: "mail/delete",
		Outcome: "blocked", CreatedAt: 300})

	list := func(query string) apigen.AssistantGateReviewPage {
		t.Helper()
		code, body := e.do("GET", "/api/v1/assistant/gate/reviews"+query, nil)
		require.Equal(t, 200, code, string(body))
		assert.NotContains(t, string(body), `"request"`)
		var page apigen.AssistantGateReviewPage
		require.NoError(t, json.Unmarshal(body, &page))
		return page
	}
	ids := func(p apigen.AssistantGateReviewPage) []string {
		var out []string
		for _, it := range p.Items {
			out = append(out, it.ID)
		}
		return out
	}

	p1 := list("?limit=2")
	assert.Equal(t, []string{"grv_4", "grv_3"}, ids(p1), "同一时刻按 id 倒序")
	require.NotNil(t, p1.NextCursor)
	p2 := list("?limit=2&cursor=" + *p1.NextCursor)
	assert.Equal(t, []string{"grv_2", "grv_1"}, ids(p2))
	assert.Nil(t, p2.NextCursor)

	assert.Equal(t, []string{"grv_2"}, ids(list("?surface=oryn")))
	assert.Equal(t, []string{"grv_4"}, ids(list("?outcome=blocked")))
	assert.Equal(t, []string{"grv_2", "grv_1"}, ids(list("?threadId=thr_a")))
	assert.Equal(t, []string{"grv_3"}, ids(list("?threadId=thr_b&surface=mcp&outcome=carded")))

	all := list("")
	byID := map[string]apigen.AssistantGateReview{}
	for _, it := range all.Items {
		byID[it.ID] = it
	}
	r1 := byID["grv_1"]
	assert.Equal(t, `{"to":"bob@example.com"}`, r1.Args, "MCP 取 tools/call 的 arguments")
	assert.False(t, r1.ArgsTruncated)
	assert.Equal(t, 1, r1.Stage)
	assert.EqualValues(t, 120, r1.LatencyMs)
	assert.Equal(t, 1, r1.Recipients)
	assert.True(t, r1.OwnerTurn)
	assert.Nil(t, r1.Verdict)
	assert.Nil(t, r1.Audience)

	r2 := byID["grv_2"]
	assert.Len(t, r2.Args, 4<<10, "oryn 取 args，截到 4 KiB")
	assert.True(t, r2.ArgsTruncated)
	assert.True(t, strings.HasPrefix(r2.Args, `{"body":"aaa`))

	r3 := byID["grv_3"]
	assert.Equal(t, "Pay the March invoice", *r3.ActionDescription)
	assert.Equal(t, "financial_or_binding", *r3.Effect)
	assert.Equal(t, "financial", *r3.Floor)
	assert.Nil(t, r3.Quota)
	assert.Equal(t, &apigen.AssistantGateAudience{Recipients: 2, Internal: 1, External: 1, New: 1}, r3.Audience)
	require.NotNil(t, r3.Trigger)
	assert.Equal(t, "schedule", r3.Trigger.Kind)
	assert.Equal(t, "Morning", *r3.Trigger.ScheduleName)
	assert.Equal(t, []string{"M1"}, r3.AuthorizedBy)
	assert.Equal(t, "high", r3.Verdict["risk_level"])
	assert.Equal(t, "cnf_1", *r3.ConfirmationID)
	assert.Equal(t, "{}", r3.Args, "取不到 request 里的参数时用卡面的")

	for _, q := range []string{"?cursor=bad", "?cursor=12:", "?limit=0", "?limit=201", "?outcome=nope", "?surface=web"} {
		code, body := e.do("GET", "/api/v1/assistant/gate/reviews"+q, nil)
		assert.Equal(t, 400, code, q+": "+string(body))
	}
}

// M42 S6：近 7 天统计按口径计数，按天分桶；窗口外的不计。
func TestAssistantGateStats(t *testing.T) {
	e, _ := newCoordEnv(t)
	bot, err := e.st.Q.GetPrimaryBot(context.Background())
	require.NoError(t, err)
	now := time.Now()
	today, yesterday, old := now.UnixMilli(), now.Add(-24*time.Hour).UnixMilli(), now.Add(-8*24*time.Hour).UnixMilli()
	rows := []db.InsertGateReviewParams{
		{Path: "skipped", Outcome: "skipped", CreatedAt: today},
		{Path: "retry_allowed", Outcome: "skipped", CreatedAt: today},
		{Path: "stage1", Stage: 1, LatencyMs: 100, Outcome: "allowed", CreatedAt: today},
		{Path: "stage2", Stage: 2, LatencyMs: 300, Outcome: "blocked", CreatedAt: today},
		{Path: "floor", Stage: 2, LatencyMs: 500, Outcome: "carded", CreatedAt: today},
		{Path: "quota", Outcome: "queued", CreatedAt: today},
		{Path: "tool_deny", Outcome: "refused", CreatedAt: today},
		{Path: "floor", Outcome: "approved", CreatedAt: yesterday},
		{Path: "tool_ask", Outcome: "expired", CreatedAt: yesterday},
		{Path: "stage1", Stage: 1, LatencyMs: 50, Outcome: "allowed", CreatedAt: old},
	}
	for i, r := range rows {
		r.ID, r.ThreadID, r.Surface, r.Target = "grv_"+string(rune('a'+i)), "thr_1", "mcp", "mail/x"
		gateRow(t, e, bot.ID, r)
	}

	code, body := e.do("GET", "/api/v1/assistant/gate/stats", nil)
	require.Equal(t, 200, code, string(body))
	var st apigen.AssistantGateStats
	require.NoError(t, json.Unmarshal(body, &st))
	loc, err := time.LoadLocation(st.Timezone)
	require.NoError(t, err)
	require.Len(t, st.Days, 7)
	assert.Equal(t, now.In(loc).Format(time.DateOnly), st.Days[6].Date, "最后一天是今天")
	assert.Equal(t, now.In(loc).AddDate(0, 0, -1).Format(time.DateOnly), st.Days[5].Date)
	assert.Equal(t, st.Days[0].Start, st.Since)

	assert.Equal(t, apigen.AssistantGateStatCounts{Calls: 7, Skipped: 2, Reviewed: 3, Blocked: 1, Cards: 2, FloorCards: 1,
		QuotaCards: 1, AvgLatencyMs: 300}, st.Days[6].Counts)
	assert.Equal(t, apigen.AssistantGateStatCounts{Calls: 2, Cards: 2, FloorCards: 1}, st.Days[5].Counts)
	assert.Equal(t, apigen.AssistantGateStatCounts{Calls: 9, Skipped: 2, Reviewed: 3, Blocked: 1, Cards: 4, FloorCards: 2,
		QuotaCards: 1, AvgLatencyMs: 300}, st.Totals, "8 天前的不计")
	for _, d := range st.Days[:5] {
		assert.Zero(t, d.Counts.Calls, d.Date)
	}
}
