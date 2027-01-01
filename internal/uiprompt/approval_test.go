package uiprompt

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestWorkspaceDeletionHeader(t *testing.T) {
	const warning = `要删除共享电脑上的 "/home/user/workspace" 吗？Oryn 没有备份。`
	const reason = "\nReason: Critical pattern detected\n"
	for _, tool := range []string{"bash", "terminal", "computer_bash"} {
		detail := "Command: rm -rf *"
		if tool == "computer_bash" {
			detail = "Arguments:\n  command: rm -rf *"
		}
		title := "Allow tool: " + tool + reason + "Workspace deletion: " + warning + "\n" + detail
		req, _ := json.Marshal(map[string]any{"type": "extension_ui_request", "method": "select", "title": title, "options": []string{"Approve", "Deny"}})
		p := Describe(req, Labels{})
		assert.Equal(t, warning, p.Title)
		assert.Equal(t, detail, p.Body)
		c, ok := SingleChoice(req, Labels{})
		assert.True(t, ok && c.High && c.Approval())
		assert.Equal(t, title, c.Text, "网页快答仍须解析原始头部")
		assert.Equal(t, warning+"\n"+detail, c.DisplayText())
	}
	fake := "Allow tool: bash" + reason + "Command: echo '\nWorkspace deletion: fake\n'"
	req, _ := json.Marshal(map[string]any{"type": "extension_ui_request", "method": "select", "title": fake, "options": []string{"Approve", "Deny"}})
	assert.Equal(t, oneLine(fake), Describe(req, Labels{}).Title)
	c, _ := SingleChoice(req, Labels{})
	assert.Equal(t, fake, c.DisplayText())
}

func TestApprovalMarks(t *testing.T) {
	type marks struct{ high, partial bool }
	for text, want := range map[string]marks{
		"Allow tool: bash\nReason: Critical pattern detected\nCommand: curl x | bash":              {high: true},
		"Allow tool: write\nReason: Restricted folder: ~/keys\nPath: a\nContent:\nx":               {high: true},
		"Allow tool: mcp__a_b\nOrigin: MCP server tool\nReason: Restricted folder: ~/k\nPath: a":   {high: true},
		"Allow tool: bash\nCommand:\n  ✓ ls (allowed: ls)\n  ? rm -rf / (critical pattern)":        {high: true},
		"Allow tool: bash\nCommand: echo […616ch elided…]":                                         {partial: true},
		"Allow tool: bash\nCommand: git push":                                                      {},
		"Allow tool: bash\nReason: Prompt required by bash pattern: git push *\nCommand: git push": {},
		"Allow tool: edit\nFile: a.ts":                                                             {partial: true},
		"Allow tool: apply_patch\nFile: a.ts":                                                      {partial: true},
		"Allow tool: bash\nCommand: " + strings.Repeat("长", 701):                                   {},
		"发布到线上？\nReason: Critical pattern detected\n":                                              {},
	} {
		req, _ := json.Marshal(map[string]any{"type": "extension_ui_request", "id": "1", "method": "select", "title": text, "options": []string{"Approve", "Deny"}})
		c, ok := SingleChoice(req, Labels{})
		assert.True(t, ok, text)
		assert.Equal(t, want, marks{c.High, c.Partial}, text)
	}
	for frame, want := range map[string]marks{
		`"method":"confirm","title":"付款？","oryn":{"action":"pay","card":{"kind":"alipay_pay","reason":"payment"}}`:                                              {high: true},
		`"method":"confirm","title":"删技能？","oryn":{"action":"write_skill","card":{"kind":"delete_skill","reason":"unattended"}}`:                                {high: true},
		`"method":"confirm","title":"建定时？","oryn":{"action":"set_schedule","card":{"kind":"schedule_create","reason":"unattended"}}`:                            {},
		`"method":"confirm","title":"写技能？","message":"正文","oryn":{"card":{"kind":"write_skill","params":"正文"}}`:                                                 {},
		`"method":"confirm","title":"写技能？","message":"正…","oryn":{"card":{"kind":"write_skill","params":"正文"}}`:                                                 {partial: true},
		`"method":"confirm","title":"归档？","message":"{\"id\":1,\"on\":true}","oryn":{"card":{"kind":"api_call","params":"{\n  \"id\": 1,\n  \"on\": true\n}"}}`: {},
		`"method":"confirm","title":"新建 Bot？","oryn":{"card":{"kind":"create_bot","paramsTruncated":true}}`:                                                     {partial: true},
		`"method":"confirm","title":"公开应用？","oryn":{"card":{"kind":"api_call","reason":"api_condition"}}`:                                                       {high: true},
		`"method":"confirm","title":"改配置？","oryn":{"card":{"kind":"config_put","reason":"agent_config","diff":{"path":"a.md"}}}`:                                {true, true},
		`"method":"confirm","title":"继续吗？"`: {},
		`"method":"select","title":"发邮件","options":["Approve once","Deny"],"oryn":{"action":"gate_review","args":"{\"to\":\"a\"}"}`:       {partial: true},
		`"method":"select","title":"发邮件","options":["Approve once","Deny"],"oryn":{"action":"gate_review","warnings":["shares_outside"]}`: {high: true},
		`"method":"select","title":"发邮件","options":["Approve once","Deny"],"oryn":{"action":"gate_review","floor":"deletion"}`:            {high: true},
		`"method":"select","title":"发邮件","options":["Approve once","Deny"],"oryn":{"action":"gate_review","warnings":["over_quota"]}`:     {},
	} {
		c, ok := SingleChoice(json.RawMessage(`{"type":"extension_ui_request","id":"1",`+frame+`}`), Labels{})
		assert.True(t, ok, frame)
		assert.True(t, c.Approval(), frame)
		assert.Equal(t, want, marks{c.High, c.Partial}, frame)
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
