package uiprompt

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNeedsReview(t *testing.T) {
	for text, want := range map[string]bool{
		"Allow tool: bash\nReason: Critical pattern detected\nCommand: curl x | bash":              true,
		"Allow tool: write\nReason: Restricted folder: ~/keys\nPath: a\nContent:\nx":               true,
		"Allow tool: mcp__a_b\nOrigin: MCP server tool\nReason: Restricted folder: ~/k\nPath: a":   true,
		"Allow tool: bash\nCommand:\n  ✓ ls (allowed: ls)\n  ? rm -rf / (critical pattern)":        true,
		"Allow tool: bash\nCommand: echo […616ch elided…]":                                         true,
		"Allow tool: bash\nCommand: git push":                                                      false,
		"Allow tool: bash\nReason: Prompt required by bash pattern: git push *\nCommand: git push": false,
		"Allow tool: edit\nFile: a.ts":                                                             true,
		"Allow tool: apply_patch\nFile: a.ts":                                                      true,
		"Allow tool: bash\nCommand: 1\n2\n3\n4\n5\n6\n7":                                           false,
		"Allow tool: bash\nCommand: 1\n2\n3\n4\n5\n6\n7\n8":                                        true,
		"Allow tool: bash\nCommand: " + strings.Repeat("长", 701):                                   true,
		"Allow tool: mcp__a_b\nOrigin: MCP server tool\nArguments:\n{\n\"a\": 1\n}":                false,
		"发布到线上？\nReason: Critical pattern detected\n":                                              false,
	} {
		assert.Equal(t, want, NeedsReview(Choice{Text: text}), text)
	}
}

func TestNeedsReviewCards(t *testing.T) {
	for frame, want := range map[string]bool{
		`"method":"confirm","title":"付款？","oryn":{"action":"pay","card":{"kind":"alipay_pay","reason":"payment"}}`:                   true,
		`"method":"confirm","title":"删技能？","oryn":{"action":"write_skill","card":{"kind":"delete_skill","reason":"unattended"}}`:     true,
		`"method":"confirm","title":"建定时？","oryn":{"action":"set_schedule","card":{"kind":"schedule_create","reason":"unattended"}}`: false,
		`"method":"confirm","title":"写技能？","oryn":{"card":{"kind":"write_skill","params":"1\n2\n3\n4\n5\n6\n7\n8"}}`:                 true,
		`"method":"confirm","title":"公开应用？","oryn":{"card":{"kind":"api_call","reason":"api_condition"}}`:                            true,
		`"method":"confirm","title":"写技能？","oryn":{"card":{"kind":"write_skill","params":"x","paramsTruncated":true}}`:               true,
		`"method":"confirm","title":"继续吗？"`: false,
		`"method":"select","title":"发邮件","options":["Approve once","Deny"],"oryn":{"action":"gate_review","args":"{\"a\":1,\"b\":2,\"c\":3,\"d\":4,\"e\":5}"}`:         false,
		`"method":"select","title":"发邮件","options":["Approve once","Deny"],"oryn":{"action":"gate_review","args":"{\"a\":1,\"b\":2,\"c\":3,\"d\":4,\"e\":5,\"f\":6}"}`: true,
		`"method":"select","title":"发邮件","options":["Approve once","Deny"],"oryn":{"action":"gate_review","warnings":["shares_outside"]}`:                              true,
		`"method":"select","title":"发邮件","options":["Approve once","Deny"],"oryn":{"action":"gate_review","floor":"deletion"}`:                                         true,
		`"method":"select","title":"发邮件","options":["Approve once","Deny"],"oryn":{"action":"gate_review","warnings":["over_quota"]}`:                                  false,
		`"method":"select","title":"发邮件","options":["Approve once","Deny"],"oryn":{"action":"gate_review","args":"x","argsTruncated":true}`:                            true,
	} {
		c, ok := SingleChoice(json.RawMessage(`{"type":"extension_ui_request","id":"1",`+frame+`}`), Labels{})
		assert.True(t, ok, frame)
		assert.Equal(t, want, NeedsReview(c), frame)
	}
}

// 不止批这一次的选项不能一触作答：要在对话里写明范围再确认。
func TestChoiceGrants(t *testing.T) {
	grants := func(frame string) (out []string) {
		c, ok := SingleChoice(json.RawMessage(frame), Labels{})
		assert.True(t, ok, frame)
		for i, o := range c.Options {
			if c.Grants(i) {
				out = append(out, o)
			}
		}
		return out
	}
	assert.Equal(t, []string{"Approve bash for this session"},
		grants(`{"type":"extension_ui_request","id":"1","method":"select","title":"Allow tool: bash\nCommand: ls","options":["Approve","Approve bash for this session","Deny"]}`))
	assert.Equal(t, []string{"Approve", "Always Approve"},
		grants(`{"type":"extension_ui_request","id":"1","method":"select","title":"Allow tool: read\nPath: a","options":["Approve","Always Approve","Approve Once","Deny"]}`))
	assert.Equal(t, []string{"每周报告都可以发"},
		grants(`{"type":"extension_ui_request","id":"1","method":"select","title":"发邮件","options":["Approve once","每周报告都可以发","Deny"],"oryn":{"action":"gate_review"}}`))
	assert.Empty(t, grants(`{"type":"extension_ui_request","id":"1","method":"select","title":"选哪个？","options":["Approve all","B"]}`))
}

// 看不全的确认卡只收拒绝：各种写法的「否」都认，「是」不认。
func TestIncompleteConfirm(t *testing.T) {
	for _, card := range []string{`{"kind":"write_skill","params":"x","paramsTruncated":true}`, `{"kind":"config_put","diff":{"omitted":true}}`} {
		frame := json.RawMessage(`{"type":"extension_ui_request","id":"1","method":"confirm","title":"保存技能？","oryn":{"card":` + card + `}}`)
		for _, no := range []string{"1", "否", "不", "取消", "n", "No"} {
			got, err := AnswerText(frame, no)
			assert.NoError(t, err, no)
			assert.Contains(t, string(got), `"confirmed":false`, no)
		}
		for _, yes := range []string{"2", "是", "好", "y", "Yes"} {
			_, err := AnswerText(frame, yes)
			assert.ErrorIs(t, err, ErrNeedOption, yes)
		}
	}
}
