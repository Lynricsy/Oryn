package share_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 退回去的话在公开面上只剩那遍检查的意见：两种分享的条目、`.md` 里都没有检查编号、第几轮和给模型的指令，意见里的已知密钥
// 照样遮住；谁查的走身份接口，没退回过意见的角色不出现。
func TestPublicCheckBack(t *testing.T) {
	e := newEnv(t)
	e.roleThread()
	e.put("PAY_KEY", keyA)
	require.NoError(t, e.st.Q.InsertThreadCheck(e.ctx, db.InsertThreadCheckParams{ID: "chk_1", ThreadID: tid, Role: "Nahida", Model: "openai/gpt-x", CreatedAt: 1}))
	text := "[Oryn check chk_1 · round 1 · automatic]\nAnother model checked your work and found something to change. Fix each point below and nothing else, then say briefly what you did about each. If you are sure one of them is wrong, leave the code alone and say why.\n" +
		"\n1. 少了响应头 (src/a.ts:88)\n   日志里打印了 " + keyA + "\n\n2. 没有测试\n   补一条\n"
	e.add(tid, "s1.jsonl", "u2", "a1", "message", msg("user", text))
	e.add(tid, "s1.jsonl", "a2", "u2", "message", msg("assistant", "都改好了"))
	e.leaf(tid, "a2")

	for _, mode := range []apigen.ShareMode{apigen.ShareModeSnapshot, apigen.ShareModeLive} {
		sh := e.share(tid, mode, false)
		pub := e.public(sh.Slug)
		for _, gone := range []string{"chk_1", "round 1", "Oryn check", "Fix each point", "leave the code alone", keyA} {
			assert.NotContains(t, pub, gone, mode)
		}
		assert.Equal(t, 2, strings.Count(pub, "少了响应头")-1, "条目的 content 与 details 各一次，另有 .md 一次")

		id, err := e.svc.PublicIdentity(e.ctx, sh.Slug)
		require.NoError(t, err)
		var key string
		var roles []string
		for _, r := range id.Roles {
			roles = append(roles, r.Role)
			if r.Role == "Nahida" {
				key = r.Key
			}
		}
		assert.ElementsMatch(t, []string{"Mare", "Nahida"}, roles)

		var found bool
		for _, en := range e.allEntries(sh.Slug, 50) {
			if en["type"] != "custom_message" {
				continue
			}
			found = true
			b, _ := json.Marshal(payloadOf(en)["details"])
			assert.JSONEq(t, `{"role":"`+key+`","model":"openai/gpt-x","items":[{"title":"少了响应头","path":"src/a.ts","line":88,"detail":"日志里打印了 [REDACTED:credential]"},{"title":"没有测试","detail":"补一条"}]}`, string(b))
		}
		assert.True(t, found, mode)
	}
}
