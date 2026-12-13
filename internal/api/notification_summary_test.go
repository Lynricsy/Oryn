package api_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

const notificationSummaryPath = "/api/v1/settings/notification-summary"

func TestNotificationSummarySettingsAPI(t *testing.T) {
	e := newH2Env(t)
	c := h2DeviceToken(t, e)

	assert.Equal(t, 401, e.do("GET", notificationSummaryPath, h2Cred{}, nil).status)

	// 尚无所有者：GET 给缺省值（关闭、8 秒），PUT 409
	r := e.do("GET", notificationSummaryPath, c, nil)
	require.Equal(t, 200, r.status, string(r.body))
	assert.JSONEq(t, `{"enabled":false,"timeoutSeconds":8}`, string(r.body))
	assert.Equal(t, 409, e.do("PUT", notificationSummaryPath, c, map[string]any{"enabled": true, "timeoutSeconds": 8}).status)

	require.NoError(t, e.st.Q.CreateOwner(context.Background(), db.CreateOwnerParams{DisplayName: "o", UserHandle: []byte("h"), CreatedAt: 1}))
	r = e.do("GET", notificationSummaryPath, c, nil)
	assert.JSONEq(t, `{"enabled":false,"timeoutSeconds":8}`, string(r.body), "新所有者的缺省值")

	r = e.do("PUT", notificationSummaryPath, c, map[string]any{"enabled": true, "timeoutSeconds": 15})
	require.Equal(t, 200, r.status, string(r.body))
	assert.JSONEq(t, `{"enabled":true,"timeoutSeconds":15}`, string(r.body))
	r = e.do("GET", notificationSummaryPath, c, nil)
	assert.JSONEq(t, `{"enabled":true,"timeoutSeconds":15}`, string(r.body))

	// 独立模型与思考档位：整体替换，省略即清除
	withModel := `{"enabled":true,"timeoutSeconds":15,"model":{"provider":"acme","id":"org/mini"},"thinkingLevel":"low"}`
	r = e.do("PUT", notificationSummaryPath, c, map[string]any{"enabled": true, "timeoutSeconds": 15,
		"model": map[string]any{"provider": "acme", "id": "org/mini"}, "thinkingLevel": "low"})
	require.Equal(t, 200, r.status, string(r.body))
	assert.JSONEq(t, withModel, string(r.body))
	r = e.do("GET", notificationSummaryPath, c, nil)
	assert.JSONEq(t, withModel, string(r.body), "id 里的 / 原样往返")

	// 缺字段、null、越界或类型错误、模型或档位不合法：400 且不写库
	for _, bad := range []map[string]any{
		{}, {"enabled": true}, {"timeoutSeconds": 8}, {"enabled": nil, "timeoutSeconds": 8},
		{"enabled": false, "timeoutSeconds": 0}, {"enabled": false, "timeoutSeconds": 61}, {"enabled": "true", "timeoutSeconds": 8},
		{"enabled": true, "timeoutSeconds": 8, "thinkingLevel": "persistent"},
		{"enabled": true, "timeoutSeconds": 8, "thinkingLevel": "bogus"},
		{"enabled": true, "timeoutSeconds": 8, "model": map[string]any{"provider": "", "id": "x"}},
		{"enabled": true, "timeoutSeconds": 8, "model": map[string]any{"provider": "a/b", "id": "x"}},
	} {
		r = e.do("PUT", notificationSummaryPath, c, bad)
		assert.Equal(t, 400, r.status, "%v: %s", bad, r.body)
		assert.Equal(t, "invalid_request", r.code(t))
	}
	r = e.do("GET", notificationSummaryPath, c, nil)
	assert.JSONEq(t, withModel, string(r.body), "被拒的请求不写库")

	// 空串与 auto 都存为不设（模型缺省）
	for _, unset := range []string{"", "auto"} {
		r = e.do("PUT", notificationSummaryPath, c, map[string]any{"enabled": true, "timeoutSeconds": 15,
			"model": map[string]any{"provider": "acme", "id": "org/mini"}, "thinkingLevel": unset})
		require.Equal(t, 200, r.status, string(r.body))
		r = e.do("GET", notificationSummaryPath, c, nil)
		assert.JSONEq(t, `{"enabled":true,"timeoutSeconds":15,"model":{"provider":"acme","id":"org/mini"}}`, string(r.body), unset)
	}

	r = e.do("PUT", notificationSummaryPath, c, map[string]any{"enabled": true, "timeoutSeconds": 15})
	require.Equal(t, 200, r.status, string(r.body))
	r = e.do("GET", notificationSummaryPath, c, nil)
	assert.JSONEq(t, `{"enabled":true,"timeoutSeconds":15}`, string(r.body), "省略模型与档位 = 清除")
}
