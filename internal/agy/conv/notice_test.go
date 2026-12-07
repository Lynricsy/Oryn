package conv

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Lynricsy/Oryn/internal/agy/agyapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// feed 把 chunks 依次送进过滤器，返回各步输出与回合末的结果。
func feed(chunks ...string) (steps []string, out string, err *Classified, f *NoticeFilter) {
	f = &NoticeFilter{}
	for _, c := range chunks {
		steps = append(steps, f.Push(c))
	}
	out, err = f.End()
	return steps, out, err, f
}

func TestNoticeFilterStreaming(t *testing.T) {
	t.Parallel()

	t.Run("重试通知跨块到达整行丢弃", func(t *testing.T) {
		t.Parallel()
		steps, out, err, f := feed("Hello ", "world\n⚠ API err", "or (attempt 2): RESOURCE_EXHAUSTED (code 429)", "\nMore text")
		assert.Nil(t, err)
		assert.Equal(t, []string{"Hello ", "world\n", "", "More text"}, steps)
		assert.Empty(t, out)
		assert.Equal(t, 1, f.Retries)
		assert.Equal(t, "⚠ API error (attempt 2): RESOURCE_EXHAUSTED (code 429)", f.LastRetry)
	})

	t.Run("不带警示符的重试通知与 Error: 前缀", func(t *testing.T) {
		t.Parallel()
		steps, out, err, f := feed("API error (attempt 1): x\n", "⚠ Error: API error (attempt 3): y\n", "ok")
		assert.Nil(t, err)
		assert.Equal(t, "ok", strings.Join(steps, "")+out)
		assert.Equal(t, 2, f.Retries)
	})

	t.Run("行尾可能是通知的前缀先扣住", func(t *testing.T) {
		t.Parallel()
		steps, out, err, _ := feed("A", "PI is", " great")
		assert.Nil(t, err)
		assert.Equal(t, []string{"", "API is", " great"}, steps)
		assert.Empty(t, out)
	})

	t.Run("行中的警示符不扣", func(t *testing.T) {
		t.Parallel()
		steps, _, err, _ := feed("note ⚠ careful")
		assert.Nil(t, err)
		assert.Equal(t, []string{"note ⚠ careful"}, steps)
	})

	t.Run("警示行之后回合继续则释放", func(t *testing.T) {
		t.Parallel()
		steps, out, err, _ := feed("Answer\n⚠ careful", " here\nnext")
		assert.Nil(t, err)
		assert.Equal(t, []string{"Answer\n", "⚠ careful here\nnext"}, steps)
		assert.Empty(t, out)
	})

	t.Run("回合以认不出的警示行结束按正文输出", func(t *testing.T) {
		t.Parallel()
		steps, out, err, _ := feed("Done.\n", "⚠ Back up first.\n")
		assert.Nil(t, err)
		assert.Equal(t, "Done.\n⚠ Back up first.\n", strings.Join(steps, "")+out)
	})

	t.Run("回合以额度通知结束转成错误", func(t *testing.T) {
		t.Parallel()
		steps, out, err, _ := feed("Partial answer\n", "⚠ Individual quota reached. Please upgrade your subscription to increase your limits. Resets in 1h2m3s.", "\n")
		require.NotNil(t, err)
		assert.Equal(t, "Partial answer\n", strings.Join(steps, ""))
		assert.Empty(t, out)
		assert.Equal(t, KindQuota, err.Kind)
		assert.Equal(t, 3723, err.RetryAfter)
		assert.Contains(t, err.Detail, "Individual quota reached")
	})

	t.Run("停用通知带附加行", func(t *testing.T) {
		t.Parallel()
		steps, out, err, _ := feed("\n⚠ PERMISSION_DENIED (code 403): This service has been disabled in this account for violation of Terms of Service. Please submit an appeal to continue using this product.\n",
			"Submit Appeal: https://support.google.com/x\nError ID: 3988-1\n")
		require.NotNil(t, err)
		assert.Equal(t, "\n", strings.Join(steps, "")+out)
		assert.Equal(t, KindSuspended, err.Kind)
		assert.Equal(t, agyapi.AccountSuspended, err.Account)
	})

	t.Run("思考打断时释放扣住的正文", func(t *testing.T) {
		t.Parallel()
		f := &NoticeFilter{}
		assert.Equal(t, "x\n", f.Push("x\n⚠ warn"))
		assert.Equal(t, "⚠ warn", f.Flush())
		assert.Equal(t, "\n", f.Push("\nA"))
		assert.Equal(t, "A", f.Flush())
		out, err := f.End()
		assert.Nil(t, err)
		assert.Empty(t, out)
	})
}

func TestClassifyErrorTable(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		got        Classified
		kind       ErrorKind
		status     int
		code       string
		retryAfter int
		account    agyapi.AccountState
		link       string
	}{
		{"ACP -32000", ClassifyACPError(ACPAuthRequired, "Authentication required"), KindLogin, http.StatusUnauthorized, "antigravity_login_required", 0, agyapi.AccountReauth, ""},
		{"UNAUTHENTICATED", ClassifyError("rpc error: code = Unauthenticated desc = UNAUTHENTICATED"), KindLogin, 401, "antigravity_login_required", 0, agyapi.AccountReauth, ""},
		{"登录过期", ClassifyError("⚠ Authentication expired, please sign in again"), KindLogin, 401, "antigravity_login_required", 0, agyapi.AccountReauth, ""},
		{"要求验证", ClassifyError("⚠ Verification Required"), KindVerification, http.StatusForbidden, "antigravity_verification_required", 0, agyapi.AccountVerification, ""},
		{"验证带链接", ClassifyError("Eligibility check failed: Please verify your account in your browser to continue: https://accounts.google.com/signin/continue?a=1\\u0026b=2."),
			KindVerification, 403, "antigravity_verification_required", 0, agyapi.AccountVerification, "https://accounts.google.com/signin/continue?a=1&b=2"},
		{"验证 VALIDATION_REQUIRED 带 validation_url", ClassifyError(`403 {"reason":"VALIDATION_REQUIRED","metadata":{"validation_url":"https://g.co/verify/xyz"}}`),
			KindVerification, 403, "antigravity_verification_required", 0, agyapi.AccountVerification, "https://g.co/verify/xyz"},
		{"账号被停用", ClassifyError("PERMISSION_DENIED (code 403): This service has been disabled in this account for violation of Terms of Service."), KindSuspended, 403, "antigravity_suspended", 0, agyapi.AccountSuspended, ""},
		{"TOS_VIOLATION", ClassifyError(`{"error":{"code":403,"status":"PERMISSION_DENIED","details":[{"reason":"TOS_VIOLATION"}]}}`), KindSuspended, 403, "antigravity_suspended", 0, agyapi.AccountSuspended, ""},
		{"额度用完", ClassifyError("⚠ Third-party quota reached. Please switch to Gemini models or upgrade your subscription to increase your limits. Resets in 6d2h."), KindQuota, http.StatusTooManyRequests, "insufficient_quota", 6*86400 + 2*3600, "", ""},
		{"裸 RESOURCE_EXHAUSTED", ClassifyError("⚠ RESOURCE_EXHAUSTED (code 429): Resource has been exhausted (e.g. check quota)."), KindRateLimit, 429, "rate_limit_exceeded", 0, "", ""},
		{"提示词被拒", NewError(KindPromptRejected, ""), KindPromptRejected, http.StatusBadRequest, "antigravity_prompt_rejected", 0, "", ""},
		{"上游忙", ClassifyError("⚠ Our servers are experiencing high traffic right now, please try again in a minute."), KindOverloaded, http.StatusServiceUnavailable, "overloaded", 60, "", ""},
		{"网络", ClassifyError("⚠ There was a network issue connecting to the server, please try again."), KindUpstream, http.StatusBadGateway, "upstream_unavailable", 0, "", ""},
		{"ACP 断开", ClassifyACPError(-32603, "connection reset by peer"), KindUpstream, 502, "upstream_unavailable", 0, "", ""},
		{"并发满", NewError(KindConcurrency, ""), KindConcurrency, 429, "concurrent_limit", 5, "", ""},
		{"放不下", ClassifyError("Input is too large for this model"), KindContext, 400, "context_length_exceeded", 0, "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := tc.got
			assert.Equal(t, tc.kind, c.Kind)
			assert.Equal(t, tc.status, c.Status)
			assert.Equal(t, tc.code, c.Code)
			assert.Equal(t, tc.retryAfter, c.RetryAfter)
			assert.Equal(t, tc.account, c.Account)
			assert.Equal(t, tc.link, c.Link)
			assert.Contains(t, c.Message, "Antigravity")
			b := c.Body()
			assert.Equal(t, tc.code, b.Error.Code)
			assert.NotEmpty(t, b.Error.Type)
		})
	}
	assert.Equal(t, KindUnknown, ClassifyError("⚠ Back up first.").Kind)
	assert.Equal(t, KindUpstream, NewError(KindUnknown, "x").Kind)
}
