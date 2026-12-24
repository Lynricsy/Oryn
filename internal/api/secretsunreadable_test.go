package api_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 密钥列表逐条标出解不开的条目（不止第一条），能读的不带标记；响应里没有值、密文与解密错误。
func TestSecretListsFlagUnreadable(t *testing.T) {
	const value = "synthetic-value-4471"
	e := newH2Env(t)
	c := h2DeviceToken(t, e)
	r := e.do("POST", "/api/v1/projects", c, map[string]any{"name": "demo"})
	require.Equal(t, 201, r.status, string(r.body))
	var p struct{ ID string }
	r.json(t, &p)
	for _, n := range []string{"BAD_A", "BAD_B", "GOOD"} {
		r = e.do("PUT", "/api/v1/secrets/"+n, c, map[string]any{"value": value, "mode": "env"})
		require.Less(t, r.status, 300, string(r.body))
		r = e.do("PUT", "/api/v1/projects/"+p.ID+"/secrets/"+n, c, map[string]any{"value": value + n, "mode": "env", "secret": n != "BAD_B"})
		require.Less(t, r.status, 300, string(r.body))
		r = e.do("POST", "/api/v1/chat-secrets", c, map[string]any{"value": value + "c" + n, "scope": "global", "name": n})
		require.Equal(t, 201, r.status, string(r.body))
	}
	lists := map[string]string{"/api/v1/secrets": "name", "/api/v1/projects/" + p.ID + "/secrets": "name", "/api/v1/chat-secrets": "id"}
	flagged := func(path, key string) (bad, all int) {
		t.Helper()
		r := e.do("GET", path, c, nil)
		require.Equal(t, 200, r.status, string(r.body))
		var out struct{ Secrets []map[string]any }
		require.NoError(t, json.Unmarshal(r.body, &out))
		for _, s := range out.Secrets {
			name := s[key].(string)
			_, has := s["unreadable"]
			if has {
				bad++
				assert.Equal(t, true, s["unreadable"])
				assert.NotContains(t, s, "value", name)
			}
			assert.Equal(t, has, bad > 0 && (name[:3] == "BAD" || name[:3] == "bad"), name)
		}
		assert.NotContains(t, string(r.body), "密文")
		assert.NotContains(t, string(r.body), "valueEnc")
		return bad, len(out.Secrets)
	}
	for path, key := range lists {
		bad, all := flagged(path, key)
		assert.Equal(t, [2]int{0, 3}, [2]int{bad, all}, path)
	}
	for _, q := range []string{`UPDATE secrets SET value_enc = x'00' WHERE name = 'BAD_A'`, `UPDATE chat_secrets SET value_enc = x'00' WHERE lower(id) LIKE 'bad%a'`,
		// 长度够、但认证不过（主密钥换过时就是这样）
		`UPDATE secrets SET value_enc = zeroblob(64) WHERE name = 'BAD_B'`, `UPDATE chat_secrets SET value_enc = zeroblob(64) WHERE lower(id) LIKE 'bad%b'`} {
		res, err := e.st.DB.ExecContext(context.Background(), q)
		require.NoError(t, err)
		n, _ := res.RowsAffected()
		require.Positive(t, n, q)
	}
	for path, key := range lists {
		bad, all := flagged(path, key)
		assert.Equal(t, [2]int{2, 3}, [2]int{bad, all}, path)
	}
}

// 会以环境变量进 orb 的模型密钥在列表里标出原因；写上 baseUrl 或限定了主机就不再标。
func TestSecretListMarksKeysInOrb(t *testing.T) {
	e := newH2Env(t)
	c := h2DeviceToken(t, e)
	put := func(models string) map[string]string {
		t.Helper()
		r := e.do("PUT", "/api/v1/agent-config/files/models.yml", c, []byte(models))
		require.Equal(t, 200, r.status, string(r.body))
		r = e.do("GET", "/api/v1/secrets", c, nil)
		require.Equal(t, 200, r.status, string(r.body))
		var out struct {
			Secrets []struct{ Name, SentToOrb string }
		}
		r.json(t, &out)
		got := map[string]string{}
		for _, s := range out.Secrets {
			got[s.Name] = s.SentToOrb
		}
		return got
	}
	got := put("providers:\n  mistral:\n    apiKey: literal-m-0123\n  tavily:\n    apiKey: literal-t-0123\n  typesafe:\n    apiKey: literal-s-0123\n")
	assert.Equal(t, map[string]string{"omp/models/mistral/apiKey": "no_address", "omp/models/tavily/apiKey": "search", "omp/models/typesafe/apiKey": ""}, got)
	got = put("providers:\n  mistral:\n    baseUrl: https://api.mistral.ai/v1\n    apiKey: literal-m-0123\n")
	assert.Empty(t, got["omp/models/mistral/apiKey"])
}
