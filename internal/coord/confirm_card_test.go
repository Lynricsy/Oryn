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

// 确认卡上的操作名取 OpenAPI summary 的中文主干（去掉括注与反引号）；每个可能出卡的操作都有中文名，不露出英文 operationId。
func TestAPIOpLabelChinese(t *testing.T) {
	routes := apiRoutes()
	assert.Equal(t, "删除线程", apiOpLabel(routes["deleteThread"]))
	assert.Equal(t, "写入文件", apiOpLabel(routes["putAgentConfigFile"]))
	for op, pol := range apiPolicy {
		if pol.Class != opConfirm && pol.ConfirmWhen == nil {
			continue
		}
		rt, ok := routes[op]
		require.True(t, ok, op)
		label := apiOpLabel(rt)
		assert.True(t, strings.ContainsFunc(label, func(r rune) bool { return unicode.Is(unicode.Han, r) }), "%s: %q", op, label)
		assert.NotContains(t, label, op)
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
		assert.True(t, has("assistant.card.title."+k), k)
	}
	for _, r := range []string{reasonUnattended, reasonDeletion, reasonForceClose, reasonCancelOwner, reasonReopenOwner, reasonPayment,
		reasonAPISensitive, reasonAPICondition, reasonAgentConfig, reasonRoom, reasonDemonstration} {
		assert.True(t, has("assistant.card.reason."+r), r)
	}
	for op, pol := range apiPolicy {
		note := pol.Note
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

// 统一 diff：只有改动附近的上下文进分段，相隔远的改动分成两段；行号按旧 / 新文件计。
func TestUnifiedDiffHunks(t *testing.T) {
	var a, b []string
	for i := range 20 {
		line := string(rune('a' + i))
		a = append(a, line)
		b = append(b, line)
	}
	b[1] = "B"
	b = append(b[:15], append([]string{"new"}, b[15:]...)...)
	assert.Equal(t, "@@ -1,5 +1,5 @@\n a\n-b\n+B\n c\n d\n e\n@@ -13,6 +13,7 @@\n m\n n\n o\n+new\n p\n q\n r\n", unifiedDiff(a, b))
	assert.Empty(t, unifiedDiff(a, a))
	assert.Equal(t, "@@ -0,0 +1,2 @@\n+x\n+y\n", unifiedDiff(nil, []string{"x", "y"}))
}

// 非 JSON 文本按「键: 值」行打码：apiKey 改了写 changed，没改的写 ***，空值与变量引用原样；行内 Bearer 凭据抹掉。
func TestRedactConfigText(t *testing.T) {
	before := "providers:\n  openai:\n    apiKey: sk-old\n    token: same\n    baseUrl: https://x\n"
	after := "providers:\n  openai:\n    apiKey: sk-new\n    token: same\n    password: ${PW}\n    note: use Bearer abcdefghijkl here\n"
	b, a := redactConfig("models.yml", []byte(before), []byte(after))
	assert.Equal(t, "providers:\n  openai:\n    apiKey: ***\n    token: ***\n    baseUrl: https://x\n", b)
	assert.Equal(t, "providers:\n  openai:\n    apiKey: *** (changed)\n    token: ***\n    password: ${PW}\n    note: use Bearer *** here\n", a)
}
