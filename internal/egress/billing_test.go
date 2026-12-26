package egress

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Lynricsy/Oryn/internal/billing"
)

type billingR struct {
	fakeR
	seen *[]string
	open *int
}

func (b billingR) BuiltinBilling(string) billing.Mode { return billing.Subscription }
func (b billingR) ModelRequest(provider string, mode billing.Mode) func() {
	*b.seen = append(*b.seen, provider+"|"+string(mode))
	*b.open++
	return func() { *b.open-- }
}
func (b billingR) ProviderHandler(string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if *b.open != 1 {
			w.WriteHeader(http.StatusTeapot)
		}
	})
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// 计费方式只看这次请求实际注入的凭据与上游，每个结论都要报（判断不了的会作废先前的结论）。
func TestBillingRecorder(t *testing.T) {
	var seen []string
	var open int
	h := NewHandler("orb-x", billingR{seen: &seen, open: &open, fakeR: fakeR{
		pol: Policy{Routes: map[string]Route{
			"openai":    {Origin: "https://api.openai.com", SecretIDs: []string{"openai"}},
			"my.pool":   {Origin: "https://relay.example.com", SecretIDs: []string{"relay"}},
			"mix.m0":    {Origin: "https://api.anthropic.com", SecretIDs: []string{"claude"}},
			"plan":      {Origin: "https://api.anthropic.com", SecretIDs: []string{"setup"}},
			"anthropic": {Builtin: "anthropic"},
		}},
		secrets: map[string][2]string{
			"openai": {"sk-proj-1", ""}, "relay": {"sk-ant-api03-1", ""}, "claude": {"sk-ant-api03-1", ""}, "setup": {"sk-ant-oat01-1", ""},
		},
	}})
	h.transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPost {
			assert.Equal(t, 1, open, "请求进行中")
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("ok")), Request: r}, nil
	})
	// 客户端读完响应时处理函数可能还没返回：等它收尾再核对。
	done := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() { done <- struct{}{} }()
		h.ServeHTTP(w, r)
	}))
	defer srv.Close()
	for _, c := range [][4]string{
		{"POST", "openai", "oryn-ph-openai", "openai|metered"},
		{"GET", "openai", "oryn-ph-openai", ""}, // 读模型列表不产生用量
		{"POST", "openai", "sk-in-env", "openai|"},
		{"POST", "my.pool", "oryn-ph-relay", "my.pool|"},
		{"POST", "mix.m0", "oryn-ph-claude", "mix|metered"},
		{"POST", "plan", "oryn-ph-setup", "plan|"},
		{"POST", "anthropic", "oryn-managed-anthropic", "anthropic|subscription"},
	} {
		seen = nil
		r := do(t, c[0], srv.URL+"/llm/"+c[1]+"/v1/x", map[string]string{"X-Api-Key": c[2]})
		r.Body.Close()
		<-done
		assert.Equal(t, 200, r.StatusCode, c)
		var want []string
		if c[3] != "" {
			want = []string{c[3]}
		}
		assert.Equal(t, want, seen, c)
		assert.Zero(t, open, c)
	}
}
