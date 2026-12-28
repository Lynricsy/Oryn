package coord

import (
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 改全局 mcp.json 的确认卡：卡面是 config_put，带改动前后的统一 diff；令牌、Authorization 头这类值打码，
// 改了的密钥写 "*** (changed)"，变量引用照常显示；新增的服务器整段是增行。批准前不执行。
func TestOrynConfigPutCardDiff(t *testing.T) {
	ce := newConfirmEnv(t)
	fake := &fakeAPI{}
	ce.c.SetAPI(fake)
	ce.c.SetAgentConfig(fakeHome{"mcp.json": []byte(`{"mcpServers":{"linear":{"url":"https://mcp.linear.app/mcp","headers":{"Authorization":"Bearer old-secret-token"}}}}`)}, nil)
	conv := ce.assistant()

	after := `{"mcpServers":{"linear":{"url":"https://mcp.linear.app/mcp","headers":{"Authorization":"Bearer new-secret-token"}},` +
		`"gh":{"url":"https://api.githubcopilot.com/mcp","env":{"GITHUB_TOKEN":"${GH_TOKEN}"}}}}`
	res := ce.call(conv, ToolOryn, orynArgs("putAgentConfigFile", map[string]any{"path": "mcp.json", "body": after}), false)
	require.False(t, res.IsError, res.Text)
	assert.Zero(t, fake.count(), "批准之前不执行")

	frames := pending(t, ce.th, conv.ID)
	require.Len(t, frames, 1)
	var f struct {
		Oryn struct {
			Card confirmCard `json:"card"`
		} `json:"oryn"`
	}
	require.NoError(t, json.Unmarshal(frames[0], &f))
	card := f.Oryn.Card
	assert.Equal(t, cardConfigPut, card.Kind)
	assert.Equal(t, "mcp.json", card.Object)
	assert.Equal(t, reasonAgentConfig, card.Reason)
	require.NotNil(t, card.Diff)
	d := card.Diff.Unified
	assert.NotContains(t, d, "secret-token")
	assert.Contains(t, d, "-        \"Authorization\": \"***\"\n+        \"Authorization\": \"*** (changed)\"\n")
	assert.Contains(t, d, `+        "GITHUB_TOKEN": "${GH_TOKEN}"`)
	assert.True(t, strings.HasPrefix(d, "@@ "), d)
}

// 每个可能出确认卡或守门人卡的操作都有中英文叫法，不露接口名；漏写的有中文兜底。
func TestAPIOpNames(t *testing.T) {
	han := func(s string) bool {
		return strings.ContainsFunc(s, func(r rune) bool { return unicode.Is(unicode.Han, r) })
	}
	routes := apiRoutes()
	for op, pol := range apiPolicy {
		if pol.Class != opConfirm && pol.ConfirmWhen == nil && !pol.Review {
			continue
		}
		n, ok := apiOpNames[op]
		require.True(t, ok, "apiOpNames 缺 %s", op)
		assert.True(t, han(n.zh), "%s: %q", op, n.zh)
		assert.True(t, n.en != "" && !han(n.en), "%s: %q", op, n.en)
	}
	assert.Equal(t, "写入文件", apiOpName("missing", routes["putAgentConfigFile"], false))
	assert.Equal(t, "一项 Oryn 操作", apiOpName("missing", apiRoute{Path: "/api/v1/x"}, false))
	assert.Equal(t, "Change something in Oryn", apiOpName("missing", apiRoute{Path: "/api/v1/x"}, true))
}

// 清除已完成的待办：标题说清做什么、对哪个项目，正文不带接口名、地址与 JSON；地址只在卡面的键值里。
func TestAPICardClearDoneTodos(t *testing.T) {
	ce := newConfirmEnv(t)
	ce.c.SetAPI(&fakeAPI{})
	id := ce.project("Oryn")
	for _, en := range []bool{false, true} {
		if en {
			require.NoError(t, ce.st.Q.CreateOwner(ce.ctx, db.CreateOwnerParams{DisplayName: "o", UserHandle: []byte("h"), CreatedAt: 1}))
			_, err := ce.st.Q.SetOwnerLanguage(ce.ctx, string(apigen.En))
			require.NoError(t, err)
		}
		res := ce.call(ce.assistant(), ToolOryn, `{"op":"clearDoneProjectTodos","args":{"id":"`+id+`"}}`, true)
		require.False(t, res.IsError, res.Text)
		var v map[string]any
		require.NoError(t, json.Unmarshal([]byte(res.Text), &v))
		row, err := ce.st.Q.GetAssistantConfirmation(ce.ctx, v["confirmationId"].(string))
		require.NoError(t, err)
		var params confirmParams
		require.NoError(t, json.Unmarshal([]byte(row.Params), &params))
		want := "允许 Bot 执行「清除已完成的待办 · Oryn」？"
		if en {
			want = "Clear completed to-dos · Oryn?"
		}
		assert.Equal(t, want, params.Title)
		assert.Empty(t, row.Summary)
		assert.Empty(t, params.Card.Params)
		assert.Equal(t, fact("request", "DELETE /api/v1/projects/"+id+"/todos\n\n{\n  \"id\": \""+id+"\"\n}"), params.Card.Facts, "编号只在收着的详情里")
	}
}

// 主人看的参数只留要改的内容：路径上的编号不重复，只有请求体时不套外层。
func TestShownArgs(t *testing.T) {
	rt := apiRoute{PathParams: []apiParam{{Name: "id"}}}
	for _, c := range [][3]string{
		{"", "", ""},
		{"", `{"id":"prj_1"}`, ""},
		{"", `{"id":"prj_1","body":{}}`, ""},
		{"", `{"id":"prj_1","body":{"name":"x"}}`, `{"name":"x"}`},
		{"", `{"id":"prj_1","purgeData":true}`, `{"purgeData":true}`},
		{"permanent", `{"id":"art_1","permanent":true}`, ""},
	} {
		assert.Equal(t, c[2], shownArgs(rt, opPolicy{NeedQuery: c[0]}, c[1]), c[1])
	}
}

// 中文界面里确认卡不露英文：每种卡面有标题与说明、每个原因码与策略说明有译文，每个登记了执行函数的动作有标题与动作名
// （语言包是 Web 的 zh-CN.json）。
func TestConfirmCardZhStrings(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "web", "src", "i18n", "locales", "zh-CN.json"))
	require.NoError(t, err)
	var zh map[string]any
	require.NoError(t, json.Unmarshal(raw, &zh))
	has := func(path string) bool {
		var v any = zh
		for _, k := range strings.Split(path, ".") {
			m, ok := v.(map[string]any)
			if !ok {
				return false
			}
			v = m[k]
		}
		s, ok := v.(string)
		return ok && s != ""
	}
	for _, k := range []string{cardScheduleCreate, cardScheduleUpdate, cardScheduleDelete, cardItemUpdate, cardAlipayPay, cardAPICall,
		cardConfigPut, cardConfigDelete, cardUpdateProfile, cardWriteSkill, cardDeleteSkill, cardCreateBot, cardArchiveBot, cardCreateRoom,
		cardSetRoomMembers} {
		assert.True(t, has("assistant.card.kind."+k), k)
		// 通知与推送里的标题由服务端写，和网页卡片必须是同一句
		title := zh["assistant"].(map[string]any)["card"].(map[string]any)["title"].(map[string]any)[k]
		assert.Equal(t, title, strings.ReplaceAll(cardTitlesZH[k], "%s", "{{object}}"), k)
	}
	for _, r := range []string{reasonUnattended, reasonDeletion, reasonForceClose, reasonCancelOwner, reasonReopenOwner, reasonPayment,
		reasonAPISensitive, reasonAPICondition, reasonAgentConfig, reasonRoom, reasonDemonstration} {
		assert.True(t, has("assistant.card.reason."+r), r)
	}
	for op, pol := range apiPolicy {
		note := pol.Note
		if note != "" {
			notes := zh["assistant"].(map[string]any)["card"].(map[string]any)["value"].(map[string]any)["note"].(map[string]any)
			assert.Equal(t, notes[op], policyNoteZH[op], op)
			if zh, ok := policyNoteZH[op+"_forgotten"]; ok {
				assert.Equal(t, notes[op+"_forgotten"], zh, op)
			}
		}
		if pol.ConfirmWhen != nil {
			note = cmp.Or(pol.ConfirmNote, note)
		} else if pol.Class != opConfirm {
			continue
		}
		if note != "" {
			assert.True(t, has("assistant.card.value.note."+op), op)
		}
	}
	assert.True(t, has("assistant.card.value.note."+ToolArchiveBot))
	for action := range newEnv(t, false).c.confirmers {
		assert.True(t, has("assistant.confirm."+action), action)
		assert.True(t, has("automation.action."+action), action)
	}
}

// 非 JSON 文本按「键: 值」行打码：apiKey 改了写 changed，没改的写 ***，空值与变量引用原样；行内 Bearer 凭据抹掉。
func TestRedactConfigText(t *testing.T) {
	before := "providers:\n  openai:\n    apiKey: sk-old\n    token: same\n    baseUrl: https://x\n"
	after := "providers:\n  openai:\n    apiKey: sk-new\n    token: same\n    password: ${PW}\n    note: use Bearer abcdefghijkl here\n"
	b, a := redactConfig("models.yml", []byte(before), []byte(after))
	assert.Equal(t, "providers:\n  openai:\n    apiKey: ***\n    token: ***\n    baseUrl: https://x\n", b)
	assert.Equal(t, "providers:\n  openai:\n    apiKey: *** (changed)\n    token: ***\n    password: ${PW}\n    note: use Bearer *** here\n", a)
}
