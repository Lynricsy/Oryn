package coord

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 每个会出确认卡的操作，请求体（含各层）与查询参数的字段都有中英文叫法，同一张卡上不重名。
func TestAPIArgNames(t *testing.T) {
	han := func(s string) bool {
		return strings.ContainsFunc(s, func(r rune) bool { return unicode.Is(unicode.Han, r) })
	}
	for _, n := range apiArgNames {
		assert.NotEmpty(t, n.zh, n.key)
		assert.True(t, n.en != "" && !han(n.en), n.key)
	}
	routes := apiRoutes()
	for op, pol := range apiPolicy {
		if pol.Class != opConfirm && pol.ConfirmWhen == nil {
			continue
		}
		rt := routes[op]
		var walk func(parent string, sc map[string]any, seen map[string]string, depth int)
		field := func(parent, name string, seen map[string]string) {
			if apiArgQuiet[name] {
				return
			}
			i := apiArgKey(parent, name)
			if !assert.GreaterOrEqual(t, i, 0, "%s：apiArgNames 缺 %s.%s", op, parent, name) {
				return
			}
			label := apiArgNames[i].zh
			if prev, dup := seen[label]; dup && prev != name {
				t.Errorf("%s：%s 与 %s 都叫「%s」", op, prev, name, label)
			}
			seen[label] = name
		}
		walk = func(parent string, sc map[string]any, seen map[string]string, depth int) {
			if depth > 6 {
				return
			}
			for _, k := range []string{"allOf", "oneOf", "anyOf"} {
				subs, _ := sc[k].([]any)
				for _, s := range subs {
					if m, ok := s.(map[string]any); ok {
						walk(parent, m, seen, depth+1)
					}
				}
			}
			if items, ok := sc["items"].(map[string]any); ok {
				walk(parent, items, seen, depth+1)
			}
			props, _ := sc["properties"].(map[string]any)
			for name, p := range props {
				field(parent, name, seen)
				if m, ok := p.(map[string]any); ok {
					walk(name, m, map[string]string{}, depth+1)
				}
			}
		}
		seen := map[string]string{}
		for _, p := range rt.QueryParams {
			field("", p.Name, seen)
		}
		walk("", rt.BodySchema, seen, 0)
	}
}

// 带请求体的卡：参数写成人话的键值，正文与键值里没有 JSON、地址和接口名；原始请求只在「详情」用的那一项里，密钥都打码。
func TestAPICardArgs(t *testing.T) {
	ce := newConfirmEnv(t)
	ce.c.SetAPI(&fakeAPI{})
	proj := ce.project("Oryn")
	open := func(op, args string) (db.AssistantConfirmation, *confirmCard) {
		res := ce.call(ce.assistant(), ToolOryn, `{"op":"`+op+`","args":`+args+`}`, true)
		require.False(t, res.IsError, res.Text)
		var v map[string]any
		require.NoError(t, json.Unmarshal([]byte(res.Text), &v))
		row, err := ce.st.Q.GetAssistantConfirmation(ce.ctx, v["confirmationId"].(string))
		require.NoError(t, err)
		var p confirmParams
		require.NoError(t, json.Unmarshal([]byte(row.Params), &p))
		return row, p.Card
	}

	row, card := open("putSecret", `{"name":"A/B","body":{"value":"s3cret","mode":"proxy","hosts":["a.com","b.com"]}}`)
	assert.Equal(t, "内容：已隐藏\n允许的主机：a.com、b.com\n方式：只加到请求里，不进 orb", row.Summary)
	assert.Equal(t, []confirmFact{{Key: "内容", Value: "已隐藏"}, {Key: "允许的主机", Value: "a.com、b.com"}, {Key: "方式", Value: "只加到请求里，不进 orb"}}, card.Facts[1:])
	assert.Empty(t, card.Params)
	assert.Equal(t, "request", card.Facts[0].Key)
	assert.True(t, strings.HasPrefix(card.Facts[0].Value, "PUT /api/v1/secrets/A/B\n\n{\n"), card.Facts[0].Value)
	assert.NotContains(t, card.Facts[0].Value, "s3cret")

	// 编号写成名字，多行的进「内容」，正文与它同文：通知不会误标「没显示全」
	script := "echo " + strings.Repeat("x", 300) + "\nexit 0"
	body, err := json.Marshal(map[string]any{"id": proj, "body": map[string]any{
		"setupScript": script, "githubGates": map[string]any{"push": true, "testCmd": "go test ./..."}, "description": ""}})
	require.NoError(t, err)
	row, card = open("updateProject", string(body))
	assert.Contains(t, card.Facts, confirmFact{Key: "推送和 PR 检查 · 推送前检查", Value: "是"})
	assert.Contains(t, card.Facts, confirmFact{Key: "推送和 PR 检查 · 测试命令", Value: "go test ./..."})
	assert.Contains(t, card.Facts, confirmFact{Key: "简介", Value: "清空"})
	assert.Equal(t, "初始化脚本：\n"+script, card.Params)
	assert.Contains(t, row.Summary, card.Params)
	assert.NotContains(t, row.Summary, `"`)

	_, card = open("putMcpServer", `{"name":"x","body":{"url":"https://m.test","layer":"project","projectId":"`+proj+`"}}`)
	assert.Contains(t, card.Facts, confirmFact{Key: "项目", Value: "Oryn"})
	assert.Contains(t, card.Facts, confirmFact{Key: "加到哪里", Value: "项目"})
}

// 卡片正文不写地址后，批准执行的操作记录仍写明是哪个操作、对哪个对象、带什么参数（打码）。
func TestAPIConfirmAudit(t *testing.T) {
	ce := newConfirmEnv(t)
	ce.c.SetAPI(&fakeAPI{})
	id := ce.project("Oryn")
	ce.doneTodo(id, "ptd_1", "完成", 1)
	conv := ce.assistant()
	want := map[string]string{
		"clearDoneProjectTodos": "DELETE /api/v1/projects/" + id + "/todos\n" + `{"id":"` + id + `"}`,
		"putSecret":             "PUT /api/v1/secrets/K\n" + `{"body":{"mode":"env","value":"***"},"name":"K"}`,
	}
	for op, args := range map[string]string{
		"clearDoneProjectTodos": `{"id":"` + id + `"}`,
		"putSecret":             `{"name":"K","body":{"value":"s3cret","mode":"env"}}`,
	} {
		res := ce.call(conv, ToolOryn, `{"op":"`+op+`","args":`+args+`}`, true)
		require.False(t, res.IsError, res.Text)
		var v map[string]any
		require.NoError(t, json.Unmarshal([]byte(res.Text), &v))
		before := len(ce.actions())
		ce.c.UIAnswered(ce.ctx, conv.ID, v["confirmationId"].(string), json.RawMessage(`{"confirmed":true}`))
		acts := ce.actions()
		require.Len(t, acts, before+1)
		assert.True(t, slices.ContainsFunc(acts, func(a db.CoordAction) bool { return a.Summary == want[op] }), "%s：%+v", op, acts)
	}
}

// 表里漏了的字段不露名字，但值照样看得到。
func TestAPIArgRowsUnknown(t *testing.T) {
	rows := apiArgWriter{}.rows(`{"brandNew":"v1","another":true,"enabled":false}`, nil)
	assert.Equal(t, []confirmFact{{Key: "启用", Value: "否"}, {Key: "其他设置", Value: "是\nv1"}}, rows)
}
