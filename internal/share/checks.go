package share

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/crosscheck"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// 「换人查」退回去的话在公开面上换成那遍检查的意见：谁查的、要改几处、每处的标题与说明。原文里的检查编号、第几轮和给模型的
// 指令不出网。检查的过程（隐藏线程）本来就不在分享里。

// publicCheckType 是公开面上检查条目的 customType（web `components/review/check-rows.ts` 的 CHECK_ROW）。
const publicCheckType = "oryn-check"

// checker 是查的那边：角色（及别名），或直接选的模型。
type checker struct{ role, alias, model string }

// publicCheckDetails 是公开检查条目的 details；role / alias 是本分享的不透明键（同来源记录）。
type publicCheckDetails struct {
	Role  string                   `json:"role,omitempty"`
	Alias string                   `json:"alias,omitempty"`
	Model string                   `json:"model,omitempty"`
	Items []apigen.ThreadCheckItem `json:"items"`
}

// checkBack 从一条消息里读出退回去的意见；不是这种消息时 ok 为假。
func checkBack(payload []byte) (id string, items []apigen.ThreadCheckItem, ok bool) {
	if !bytes.Contains(payload, []byte(crosscheck.CheckMessagePrefix)) {
		return "", nil, false
	}
	var p struct {
		Message struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(payload, &p) != nil || p.Message.Role != "user" {
		return "", nil, false
	}
	var text string
	if json.Unmarshal(p.Message.Content, &text) != nil {
		var blocks []struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(p.Message.Content, &blocks) != nil || len(blocks) == 0 {
			return "", nil, false
		}
		text = blocks[0].Text
	}
	return crosscheck.ParseBack(text)
}

// checkerOf 查一遍检查是谁做的；找不到或读不到时为空，公开面上只说换人查过。
func (s *Service) checkerOf(id string) checker {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := s.st.Q.GetThreadCheck(ctx, id)
	if err != nil {
		return checker{}
	}
	return checker{role: c.Role, alias: c.RoleAlias, model: c.Model}
}

// publicCheck 把退回去的话换成公开的检查条目；不是这种消息时 ok 为假。
func publicCheck(keys roleKeys, who func(id string) checker, e transcript.Entry) (transcript.Entry, bool) {
	if who == nil || e.Type != "message" || !transcript.IsMainFile(e.File) {
		return e, false
	}
	id, items, ok := checkBack(e.Payload)
	if !ok {
		return e, false
	}
	by := who(id)
	d := publicCheckDetails{Model: by.model, Items: items}
	if by.role != "" {
		d.Role = keys.of(by.role)
	}
	if by.alias != "" {
		d.Alias = keys.of(by.alias)
	}
	// 时间与链照原条目，其余字段一概不带
	out := struct {
		Type       string             `json:"type"`
		CustomType string             `json:"customType"`
		ID         string             `json:"id,omitempty"`
		ParentID   *string            `json:"parentId,omitempty"`
		Timestamp  string             `json:"timestamp,omitempty"`
		Content    string             `json:"content"`
		Display    bool               `json:"display"`
		Details    publicCheckDetails `json:"details"`
	}{}
	_ = json.Unmarshal(e.Payload, &out)
	out.Type, out.CustomType, out.Content, out.Display, out.Details = "custom_message", publicCheckType, checkText(items), true, d
	b, err := json.Marshal(out)
	if err != nil {
		b = []byte(`{"type":"custom_message"}`)
	}
	e.Type, e.Payload = "custom_message", b
	return e, true
}

// checkText 是意见的文字版，`.md` 用它。
func checkText(items []apigen.ThreadCheckItem) string {
	var b strings.Builder
	noun := "changes"
	if len(items) == 1 {
		noun = "change"
	}
	fmt.Fprintf(&b, "Another model checked this and asked for %d %s:\n", len(items), noun)
	for i, it := range items {
		fmt.Fprintf(&b, "\n%d. **%s**", i+1, it.Title)
		if it.Path != nil {
			b.WriteString(" `" + *it.Path)
			if it.Line != nil {
				fmt.Fprintf(&b, ":%d", *it.Line)
			}
			b.WriteByte('`')
		}
		if it.Detail != "" {
			b.WriteString("\n   " + strings.ReplaceAll(it.Detail, "\n", "\n   "))
		}
		b.WriteByte('\n')
	}
	return b.String()
}
