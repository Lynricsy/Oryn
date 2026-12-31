package providerlogin

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestProviderGateway(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer scoped-secret" || r.Header.Get("Cookie") != "" || r.Header.Get("X-Api-Key") != "" || r.URL.RawQuery != "" {
			http.Error(w, "invalid headers", 400)
			return
		}
		w.Header().Set("Set-Cookie", "hidden")
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: example scoped-secret\n\n")
	}))
	defer srv.Close()
	rt := &runtime{gateway: srv.URL, gatewayTokens: map[string]string{"openai-codex": "scoped-secret"}}
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/v1/pi/models", 200}, {"POST", "/v1/pi/stream", 200}, {"GET", "/v1/snapshot", 404}, {"POST", "/v1/search", 404}, {"GET", "/v1/usage", 404}, {"POST", "/v1/spotlight", 404}, {"POST", "/v1/pi/models", 404}, {"GET", "/v1/tunnel", 404},
	} {
		r := httptest.NewRequest(tc.method, tc.path+"?trace=yes", strings.NewReader(`{"modelId":"openai-codex/test","context":{"messages":[]}}`))
		r.Header.Set("Authorization", "Bearer client")
		r.Header.Set("Cookie", "hidden")
		r.Header.Set("X-Api-Key", "bad")
		w := httptest.NewRecorder()
		serveProvider(w, r, rt, "openai-codex")
		require.Equal(t, tc.status, w.Code, tc.path)
		require.Empty(t, w.Header().Get("Set-Cookie"))
		require.NotContains(t, w.Body.String(), "secret")
		if tc.status == 200 {
			require.Contains(t, w.Body.String(), "data: example")
		}
	}
}

func TestStencilMediaRoutes(t *testing.T) {
	for _, route := range []string{
		"GET /v1/media/models", "GET /v1/media/models/fal/veo3.1/image-to-video",
		"POST /v1/media/uploads", "POST /v1/media/jobs", "GET /v1/media/jobs/job_1",
		"POST /v1/media/jobs/job_1/cancel",
	} {
		method, path, _ := strings.Cut(route, " ")
		require.True(t, stencilMediaRoute(method, path), route)
		w := httptest.NewRecorder()
		serveProvider(w, httptest.NewRequest(method, path, nil), &runtime{}, "anthropic")
		require.Equal(t, http.StatusNotFound, w.Code, route)
	}
	for _, route := range []string{
		"GET /v1/media/jobs", "POST /v1/media/models", "GET /v1/media/jobs/job_1/cancel",
		"POST /v1/media/jobs/job_1/delete", "GET /v1/media/models/../usage",
		"GET /v1/media/models//foo", "GET /v1/media/jobs/.", "GET /v1/media/account",
	} {
		method, path, _ := strings.Cut(route, " ")
		w := httptest.NewRecorder()
		serveProvider(w, httptest.NewRequest(method, path, nil), &runtime{}, "stencil")
		require.Equal(t, http.StatusNotFound, w.Code, route)
	}
}

func TestStencilMediaRequests(t *testing.T) {
	broker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"credentials":[{"id":1,"provider":"stencil","credential":{"type":"api_key","key":"managed"}}]}`)
	}))
	defer broker.Close()
	rt := &runtime{broker: broker.URL}
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer managed" || r.Header.Get("Cookie") != "" {
			http.Error(w, "wrong identity", 403)
			return
		}
		body, _ := io.ReadAll(r.Body)
		io.WriteString(w, r.Method+" "+r.URL.RequestURI()+"|"+r.Header.Get("Idempotency-Key")+"|"+string(body))
	}))
	defer cloud.Close()
	for _, tc := range []struct{ method, target, body, want string }{
		{"GET", "/v1/media/models?limit=20&q=a%26b&kind=image&category=edit&cursor=x%2By&token=bad", "", "GET /v1/media/models?category=edit&cursor=x%2By&kind=image&limit=20&q=a%26b||"},
		{"GET", "/v1/media/models/fal/veo3.1?token=bad", "", "GET /v1/media/models/fal/veo3.1||"},
		{"POST", "/v1/media/jobs?token=bad", `{"model":"fal/veo3.1"}`, `POST /v1/media/jobs|request-1|{"model":"fal/veo3.1"}`},
		{"POST", "/v1/media/jobs/job_1/cancel", "", "POST /v1/media/jobs/job_1/cancel||"},
	} {
		r := httptest.NewRequest(tc.method, tc.target, strings.NewReader(tc.body))
		r.Header.Set("Cookie", "client")
		r.Header.Set("Authorization", "Bearer client")
		r.Header.Set("Idempotency-Key", "request-1")
		w := httptest.NewRecorder()
		serveCloudTool(w, r, rt, cloud.URL)
		require.Equal(t, tc.want, w.Body.String())
	}
}

func TestCloudToolRespectsProviderAndRefresh(t *testing.T) {
	broker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/snapshot":
			io.WriteString(w, `{"credentials":[{"id":1,"provider":"anthropic","credential":{"access":"other"}},{"id":2,"provider":"stencil","credential":{"type":"oauth","access":"expired"}}]}`)
		case "/v1/credential/2/refresh":
			io.WriteString(w, `{"entry":{"id":2,"provider":"stencil","credential":{"type":"oauth","access":"refreshed"}}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer broker.Close()
	rt := &runtime{broker: broker.URL}
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil || string(b) != "query" {
			http.Error(w, "body", 400)
			return
		}
		switch r.Header.Get("Authorization") {
		case "Bearer expired":
			w.WriteHeader(401)
		case "Bearer refreshed":
			io.WriteString(w, "ok refreshed")
		default:
			w.WriteHeader(403)
		}
	}))
	defer cloud.Close()
	for _, path := range []string{"/v1/search", "/v1/systemone"} {
		r := httptest.NewRequestWithContext(context.Background(), "POST", path, strings.NewReader("query"))
		w := httptest.NewRecorder()
		serveCloudTool(w, r, rt, cloud.URL)
		require.Equal(t, 200, w.Code)
		require.Equal(t, "ok [redacted]", w.Body.String())
	}
}
