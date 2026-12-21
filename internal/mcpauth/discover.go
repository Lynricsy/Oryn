package mcpauth

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// challenge 是 MCP 服务器 401 的 Bearer 挑战里与发现相关的参数。
type challenge struct{ resourceMetadata, scope string }

// resourceMeta 是 RFC 9728 受保护资源元数据。
type resourceMeta struct {
	Resource             string   `json:"resource"`
	AuthorizationServers []string `json:"authorization_servers"`
	ScopesSupported      []string `json:"scopes_supported"`
}

// authServerMeta 是 RFC 8414 / OIDC 授权服务器元数据中用到的字段。
type authServerMeta struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	RegistrationEndpoint  string `json:"registration_endpoint"`
	RevocationEndpoint    string `json:"revocation_endpoint"`
	// CodeChallengeMethodsSupported 为 nil 表示元数据没有声明（D5：照常用 S256）。
	CodeChallengeMethodsSupported     *[]string `json:"code_challenge_methods_supported"`
	TokenEndpointAuthMethodsSupported []string  `json:"token_endpoint_auth_methods_supported"`
	// IssParameterSupported 为真时授权响应必须带 iss（RFC 9207）。
	IssParameterSupported bool `json:"authorization_response_iss_parameter_supported"`
}

// discovery 是一次发现的结果。
type discovery struct {
	challenge challenge
	resource  resourceMeta // 没找到受保护资源元数据时为零值
	issuer    string       // 实际使用的授权服务器标识
	as        authServerMeta
}

// discoveryFailed 包装发现阶段的错误为 502 discovery_failed。
func discoveryFailed(format string, args ...any) *Error {
	return errf(http.StatusBadGateway, "discovery_failed", fmt.Sprintf(format, args...))
}

// discover 按计划 Step 1 的 1–3 步发现服务器的授权服务器：匿名 initialize 探测取 Bearer 挑战；
// RFC 9728 元数据（挑战里给的地址 → 插入路径 → 根路径）；对 authorization_servers[0] 依次取 RFC 8414 插入路径、
// 根路径与 OIDC 元数据。没有受保护资源元数据时按 MCP 2025-03-26 的约定把服务器源站当授权服务器。
func (s *Service) discover(ctx context.Context, serverURL string) (discovery, error) {
	var d discovery
	su, err := url.Parse(serverURL)
	if err != nil {
		return d, discoveryFailed("invalid server URL: %v", err)
	}
	d.challenge = s.probe(ctx, serverURL)

	var lastErr error
	found := false
	for _, cand := range prmCandidates(su, d.challenge.resourceMetadata) {
		var meta resourceMeta
		if err := s.getJSON(ctx, serverURL, cand, &meta); err != nil {
			lastErr = err
			continue
		}
		if len(meta.AuthorizationServers) == 0 || meta.AuthorizationServers[0] == "" {
			lastErr = fmt.Errorf("%s: no authorization_servers", cand)
			continue
		}
		d.resource, found = meta, true
		break
	}
	if found {
		d.issuer = d.resource.AuthorizationServers[0]
	} else {
		slog.Info("mcpauth: 没有受保护资源元数据，按服务器源站发现授权服务器", "server", serverURL, "err", lastErr)
		d.issuer = su.Scheme + "://" + su.Host
	}
	iu, err := checkEndpoint(serverURL, d.issuer)
	if err != nil {
		return d, discoveryFailed("authorization server: %v", err)
	}

	lastErr = nil
	found = false
	for _, cand := range asCandidates(iu) {
		var meta authServerMeta
		if err := s.getJSON(ctx, serverURL, cand, &meta); err != nil {
			lastErr = err
			continue
		}
		if meta.AuthorizationEndpoint == "" || meta.TokenEndpoint == "" {
			lastErr = fmt.Errorf("%s: missing authorization_endpoint or token_endpoint", cand)
			continue
		}
		d.as, found = meta, true
		break
	}
	if !found {
		return d, discoveryFailed("authorization server metadata for %s not found: %v", d.issuer, lastErr)
	}
	// 授权端点由主人的浏览器打开，只要求是 http(s)；其余端点由控制面请求，按 R9 校验
	if u, err := url.Parse(d.as.AuthorizationEndpoint); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return d, discoveryFailed("authorization_endpoint %q is not an absolute http(s) URL", d.as.AuthorizationEndpoint)
	}
	for _, ep := range []string{d.as.TokenEndpoint, d.as.RegistrationEndpoint, d.as.RevocationEndpoint} {
		if ep == "" {
			continue
		}
		if _, err := checkEndpoint(serverURL, ep); err != nil {
			return d, discoveryFailed("%v", err)
		}
	}
	return d, nil
}

// probe 匿名 POST 一次 initialize，从 401 的 WWW-Authenticate 取 resource_metadata 与 scope；任何失败都只当没有挑战。
func (s *Service) probe(ctx context.Context, serverURL string) challenge {
	const body = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"Oryn","version":"1.0.0"}}}`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, serverURL, strings.NewReader(body))
	if err != nil {
		return challenge{}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, _, err := s.do(ctx, serverURL, req, false)
	if err != nil {
		slog.Debug("mcpauth: 探测 MCP 服务器失败", "server", serverURL, "err", err)
		return challenge{}
	}
	if resp.StatusCode != http.StatusUnauthorized {
		return challenge{}
	}
	return parseChallenge(resp.Header.Values("WWW-Authenticate"))
}

// authParamRe 匹配挑战里的 resource_metadata / scope 参数（值可为 token 或带转义的 quoted-string）。
var (
	authParamRe = regexp.MustCompile(`(?i)(?:^|[\s,])(resource_metadata|scope)\s*=\s*(?:"((?:[^"\\]|\\.)*)"|([^\s,"]+))`)
	quotedPair  = regexp.MustCompile(`\\(.)`)
)

// parseChallenge 从 WWW-Authenticate 头里的 Bearer 挑战取 resource_metadata 与 scope（首个出现的值）。
func parseChallenge(values []string) challenge {
	var c challenge
	for _, v := range values {
		if !strings.Contains(strings.ToLower(v), "bearer") {
			continue
		}
		for _, m := range authParamRe.FindAllStringSubmatch(v, -1) {
			val := m[3]
			if val == "" {
				val = quotedPair.ReplaceAllString(m[2], "$1")
			}
			switch strings.ToLower(m[1]) {
			case "resource_metadata":
				if c.resourceMetadata == "" {
					c.resourceMetadata = val
				}
			case "scope":
				if c.scope == "" {
					c.scope = val
				}
			}
		}
	}
	return c
}

// prmCandidates 是受保护资源元数据的候选地址：挑战给的地址、插入路径形式、根路径（去重）。
func prmCandidates(server *url.URL, fromHeader string) []string {
	var out []string
	if fromHeader != "" {
		if u, err := server.Parse(fromHeader); err == nil {
			out = append(out, u.String())
		}
	}
	origin := server.Scheme + "://" + server.Host
	if p := strings.TrimRight(server.EscapedPath(), "/"); p != "" {
		out = append(out, origin+"/.well-known/oauth-protected-resource"+p)
	}
	out = append(out, origin+"/.well-known/oauth-protected-resource")
	return compact(out)
}

// asCandidates 是授权服务器元数据的候选地址：RFC 8414 插入路径、根路径，OIDC 插入路径与追加路径（去重）。
func asCandidates(issuer *url.URL) []string {
	origin := issuer.Scheme + "://" + issuer.Host
	p := strings.TrimRight(issuer.EscapedPath(), "/")
	var out []string
	if p != "" {
		out = append(out, origin+"/.well-known/oauth-authorization-server"+p)
	}
	out = append(out, origin+"/.well-known/oauth-authorization-server")
	if p != "" {
		out = append(out, origin+"/.well-known/openid-configuration"+p)
	}
	out = append(out, origin+p+"/.well-known/openid-configuration")
	return compact(out)
}

func compact(in []string) []string {
	out := in[:0]
	for _, v := range in {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// getJSON GET 一个元数据地址，要求 200 且正文是 JSON 对象。
func (s *Service) getJSON(ctx context.Context, serverURL, rawURL string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, body, err := s.do(ctx, serverURL, req, true)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: HTTP %d", rawURL, resp.StatusCode)
	}
	if err := json.Unmarshal(body, v); err != nil {
		return fmt.Errorf("%s: %w", rawURL, err)
	}
	return nil
}
