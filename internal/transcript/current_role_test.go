package transcript

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCurrentRole(t *testing.T) {
	src := func(data string) Entry {
		return Entry{Type: "custom", Payload: json.RawMessage(`{"customType":"oryn-model-source","data":` + data + `}`)}
	}
	change := func(role string) Entry {
		return Entry{Type: "model_change", Payload: json.RawMessage(`{"model":"p/x","role":"` + role + `"}`)}
	}
	slow := src(`{"v":1,"source":"role","model":"p/m","role":"slow","alias":"default"}`)
	for name, tc := range map[string]struct {
		branch      []Entry
		role, alias string
	}{
		"没有记录":         {[]Entry{{Type: "message"}}, "", ""},
		"开场的 default":  {[]Entry{src(`{"v":1,"source":"startup","model":"p/m","role":"default"}`), {Type: "message"}}, "default", ""},
		"点了 role":      {[]Entry{slow, {Type: "message"}}, "slow", "default"},
		"重试回退不算切换":     {[]Entry{slow, change("fallback"), change("prewalk")}, "slow", "default"},
		"之后手动选模型":      {[]Entry{slow, src(`{"v":1,"source":"manual","model":"p/m"}`)}, "", ""},
		"没有来源的切换让记录失效": {[]Entry{slow, change("default")}, "", ""},
		"别名和 role 相同":  {[]Entry{src(`{"v":1,"source":"role","model":"p/m","role":"task","alias":"task"}`)}, "task", ""},
		"不认识的版本当作没有":   {[]Entry{slow, src(`{"v":2,"source":"role","model":"p/m","role":"plan"}`)}, "slow", "default"},
	} {
		t.Run(name, func(t *testing.T) {
			role, alias := CurrentRole(tc.branch)
			assert.Equal(t, [2]string{tc.role, tc.alias}, [2]string{role, alias})
		})
	}
}
