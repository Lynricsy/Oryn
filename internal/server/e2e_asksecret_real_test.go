package server

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 带密钥引用的提问回答作为主人的一条消息发出（web/src/lib/ask-secret.ts），在真实的控制面、orbd 与钉住的 omp 上验证：
// 消息结束提问，agent 看到的是占位、执行工具时拿到真值；模型请求、转录、数据库与公开分享里都没有明文。
func TestRealOmpAskAnsweredWithSecret(t *testing.T) {
	r := newStopRig(t)
	const value = "plain-SeCrEt-71c4e0b2f9"
	var meta struct {
		Secret struct{ ID string } `json:"secret"`
	}
	r.rest("POST", "/api/v1/chat-secrets", map[string]any{"value": value, "scope": "global", "name": "deploy-key"}, &meta, 201)
	require.Equal(t, "deploy-key", meta.Secret.ID)

	call := func(name string, args map[string]any) map[string]any {
		b, _ := json.Marshal(args)
		return map[string]any{"name": name, "arguments": string(b)}
	}
	first := r.owner()
	r.llm.mu.Lock()
	r.llm.calls = map[string][]map[string]any{first: {
		call("ask", map[string]any{"html": `<form><fieldset><legend>部署到哪里？</legend><label><input type="radio" name="env" value="prod" checked> 生产</label></fieldset><label>访问令牌 <input type="password" name="token"></label></form>`}),
	}}
	r.llm.mu.Unlock()
	close(r.llm.gate(first))
	require.Eventually(t, func() bool { return len(r.srv.Threads.PendingRequests()[r.id]) == 1 }, 30*time.Second, 20*time.Millisecond, "没有提问")

	const answer = "回答刚才的提问「部署到哪里？」：\n1. 部署到哪里？\n→ 生产\n\n2. 访问令牌\n→ @s:deploy-key"
	frame, _ := json.Marshal(map[string]any{"type": "steer", "message": answer + "\n\nHOLD-withsecret"})
	reply := make(chan json.RawMessage, 1)
	require.NoError(t, r.srv.Threads.Command(context.Background(), r.id, frame, func(b json.RawMessage) { reply <- b }))
	assert.Contains(t, string(<-reply), `"success":true`)
	r.running("withsecret")
	assert.Empty(t, r.srv.Threads.PendingRequests()[r.id], "消息结束了提问")

	r.llm.mu.Lock()
	last := string(r.llm.last)
	r.llm.mu.Unlock()
	assert.Contains(t, last, "Ask interrupted by message")
	assert.Contains(t, last, "部署到哪里？")
	assert.NotContains(t, last, value)
	alias := regexp.MustCompile(`→ (\$\$?[A-Z]+[^\s"\\]*)`).FindStringSubmatch(last)
	require.NotNil(t, alias, "消息里是密钥占位：%s", last)

	out := filepath.Join(t.TempDir(), "used")
	r.llm.mu.Lock()
	r.llm.calls["withsecret"] = []map[string]any{call("bash", map[string]any{"command": "printf %s '" + alias[1] + "' > " + out + "; cat " + out})}
	r.llm.mu.Unlock()
	close(r.llm.gate("withsecret"))
	r.idle()
	used, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.Equal(t, value, string(used), "执行工具时还原成真值")

	// 转录与公开分享
	var entries json.RawMessage
	r.rest("GET", "/api/v1/threads/"+r.id+"/entries?limit=200", nil, &entries, 200)
	assert.Contains(t, string(entries), "@s:deploy-key")
	assert.NotContains(t, string(entries), value)
	var share shareView
	r.rest("POST", "/api/v1/threads/"+r.id+"/shares", map[string]any{"mode": "snapshot", "acknowledgeFindings": true}, &share, 201)
	_, _, public := r.anonGet("/api/v1/public/shares/" + share.Slug + "/entries?limit=50&after=0")
	assert.Contains(t, string(public), "部署到哪里？")
	assert.NotContains(t, string(public), value)
	// 整个数据目录（数据库、WAL、日志）
	require.NoError(t, filepath.WalkDir(r.cfg.DataDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(p)
		if err == nil {
			assert.False(t, bytes.Contains(b, []byte(value)), "%s 里有明文", p)
		}
		return nil
	}))
}
