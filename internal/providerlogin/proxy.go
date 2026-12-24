package providerlogin

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/egress"
)

// Handler 只在登录生效时提供模型路由。egress 先按实际主机检查使用者的同意。
func (s *Service) Handler(key string) http.Handler {
	if !slices.Contains(s.Active(), key) {
		return nil
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !slices.Contains(s.Active(), key) {
			egress.WriteModelMissing(w)
			return
		}
		rt, err := s.host.get(r.Context())
		if err != nil {
			gatewayError(w)
			return
		}
		serveProvider(w, r, rt, key)
	})
}
func gatewayError(w http.ResponseWriter) {
	http.Error(w, "provider unavailable", http.StatusBadGateway)
}

func serveProvider(w http.ResponseWriter, r *http.Request, rt *runtime, key string) {
	route := r.Method + " " + r.URL.Path
	switch route {
	case "GET /v1/pi/models", "POST /v1/pi/stream":
	// 只交给按 <provider>/* 限定模型的网关客户端；绝不使用管理员令牌。
	case "GET /v1/spotlight", "POST /v1/spotlight":
		if key != "stencil" {
			http.NotFound(w, r)
			return
		}
	case "POST /v1/search", "POST /v1/systemone":
		if key != "stencil" {
			http.NotFound(w, r)
			return
		}
		serveCloudTool(w, r, rt, "https://"+egress.ProviderHost(key))
		return
	default:
		http.NotFound(w, r)
		return
	}
	token := rt.gatewayTokens[key]
	if token == "" {
		gatewayError(w)
		return
	}
	endpoint, err := url.Parse(rt.gateway + r.URL.Path)
	if err != nil {
		gatewayError(w)
		return
	}
	proxy := httputil.ReverseProxy{
		Transport: localClient.Transport,
		Rewrite: func(p *httputil.ProxyRequest) {
			// 不继承原始 URL、查询、身份头或插件自定义的鉴权信息。
			p.Out.URL = endpoint
			p.Out.Host = endpoint.Host
			p.Out.Header = providerHeaders(p.In, token)
			p.Out.Trailer = nil
		},
		FlushInterval:  -1,
		ModifyResponse: func(resp *http.Response) error { filterResponse(resp, token); return nil },
		ErrorHandler:   func(w http.ResponseWriter, _ *http.Request, _ error) { gatewayError(w) },
	}
	proxy.ServeHTTP(w, r)
}

func providerHeaders(r *http.Request, token string) http.Header {
	h := http.Header{}
	h.Set("Authorization", "Bearer "+token)
	h.Set("Content-Type", "application/json")
	for _, k := range []string{"Accept", "Content-Encoding", "X-Stencil-Client", "X-Session-Id"} {
		if v := r.Header.Get(k); v != "" {
			h.Set(k, v)
		}
	}
	return h
}

func filterResponse(resp *http.Response, token string) {
	h := http.Header{"Cache-Control": {"no-store"}}
	for _, k := range []string{"Content-Type", "Retry-After", "X-Request-ID", "Stencil-Cost-Usd", "Retry-After-Ms", "X-RateLimit-Reset", "X-RateLimit-Reset-Ms"} {
		if v := resp.Header.Get(k); v != "" && !strings.Contains(v, token) {
			h.Set(k, v)
		}
	}
	resp.Header = h
	resp.Trailer = nil
	resp.ContentLength = -1
	resp.Body = egress.RedactCredential(resp.Body, token)
}

// Search 没有对应的网关路由，System One 使用 Stencil Cloud 的题型和响应协议。
// 此处只在本次请求内使用短期令牌，不缓存快照或将令牌交给调用方。
type cloudRow struct {
	ID         int
	Provider   string
	Credential struct{ Type, Key, Access string }
	Blocks     []struct {
		BlockScope     string
		BlockedUntilMs int64
	}
}

func (row cloudRow) token() string {
	if row.Provider != "stencil" {
		return ""
	}
	if row.Credential.Type == "api_key" {
		return row.Credential.Key
	}
	return row.Credential.Access
}
func stencilCredential(ctx context.Context, rt *runtime) (cloudRow, error) {
	var snap struct{ Credentials []cloudRow }
	if err := coreJSON(ctx, "GET", rt.broker+"/v1/snapshot", rt.brokerToken, &snap); err != nil {
		return cloudRow{}, err
	}
	for _, row := range snap.Credentials {
		if row.token() == "" {
			continue
		}
		if (credentialRow{Blocks: row.Blocks}).blockedUntil() != nil {
			continue
		}
		return row, nil
	}
	return cloudRow{}, errors.New("no stencil credential")
}

var cloudClient = &http.Client{CheckRedirect: noRedirect, Timeout: 2 * time.Minute}

func serveCloudTool(w http.ResponseWriter, r *http.Request, rt *runtime, origin string) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 32<<20))
	if err != nil {
		http.Error(w, "invalid request body", http.StatusRequestEntityTooLarge)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	row, err := stencilCredential(ctx, rt)
	if err != nil {
		gatewayError(w)
		return
	}
	for attempt := range 2 {
		token := row.token()
		req, err := http.NewRequestWithContext(ctx, "POST", origin+r.URL.Path, bytes.NewReader(data))
		if err != nil {
			gatewayError(w)
			return
		}
		req.Header = providerHeaders(r, token)
		resp, err := cloudClient.Do(req)
		if err != nil {
			gatewayError(w)
			return
		}
		if attempt == 0 && resp.StatusCode == 401 && row.Credential.Type == "oauth" {
			resp.Body.Close()
			var refreshed struct{ Entry cloudRow }
			endpoint := rt.broker + "/v1/credential/" + strconv.Itoa(row.ID) + "/refresh?reason=auth-recovery"
			if err := coreJSON(ctx, "POST", endpoint, rt.brokerToken, &refreshed); err != nil || refreshed.Entry.ID != row.ID || refreshed.Entry.token() == "" {
				gatewayError(w)
				return
			}
			row = refreshed.Entry
			continue
		}
		filterResponse(resp, token)
		defer resp.Body.Close()
		for k, v := range resp.Header {
			w.Header()[k] = v
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
		return
	}
}
