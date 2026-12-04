package mcpauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// BeginAuthorize 为服务器开始一次授权：发现授权服务器、按 D4 取客户端、生成 PKCE（S256）与一次性 state，
// 返回主人浏览器要打开的授权地址。
func (s *Service) BeginAuthorize(ctx context.Context, spec ServerSpec) (string, error) {
	callback := s.callbackURL()
	if callback == "" {
		return "", errf(http.StatusConflict, "public_url_required", "public_url must be configured to authorize MCP servers")
	}
	serverURL, err := canonical(spec.URL)
	if err != nil {
		return "", err
	}
	d, err := s.discover(ctx, serverURL)
	if err != nil {
		return "", err
	}
	// D5：只有声明了 code_challenge_methods_supported 却不含 S256 才拒绝
	if m := d.as.CodeChallengeMethodsSupported; m != nil && !slices.Contains(*m, "S256") {
		return "", discoveryFailed("authorization server %s does not support PKCE S256", d.issuer)
	}
	row, err := s.ensureCredential(ctx, serverURL)
	if err != nil {
		return "", err
	}
	client, err := s.chooseClient(ctx, row, spec, d.as, callback)
	if err != nil {
		return "", err
	}
	resource := d.resource.Resource
	if resource == "" {
		resource = serverURL
	}
	issuer := d.as.Issuer
	if issuer == "" {
		issuer = d.issuer
	}
	method := client.method
	if err := s.st.Q.SetMcpOAuthDiscovery(ctx, db.SetMcpOAuthDiscoveryParams{
		Resource: &resource, Issuer: &issuer, AuthorizationEndpoint: &d.as.AuthorizationEndpoint,
		TokenEndpoint: &d.as.TokenEndpoint, RevocationEndpoint: strPtr(d.as.RevocationEndpoint),
		TokenAuthMethod: &method, Now: s.nowMs(), ID: row.ID,
	}); err != nil {
		return "", err
	}

	scope := spec.Scope
	if scope == "" {
		scope = d.challenge.scope
	}
	if scope == "" {
		scope = strings.Join(d.resource.ScopesSupported, " ")
	}
	verifier := pkceVerifier()
	state := ids.Token("mos")
	stateHash := ids.Hash(state)
	verifierEnc, err := s.cfg.Box.Seal(aadVerifier(stateHash), []byte(verifier))
	if err != nil {
		return "", err
	}
	expiresAt := s.now().Add(stateTTL).UnixMilli()
	if err := s.st.Q.InsertMcpOAuthState(ctx, db.InsertMcpOAuthStateParams{
		StateHash: stateHash, CredentialID: row.ID, VerifierEnc: verifierEnc,
		ClientID: client.id, RedirectUri: callback, ExpiresAt: expiresAt,
	}); err != nil {
		return "", err
	}
	if scope != "" {
		s.mu.Lock()
		s.scopes[stateHash] = pendingScope{scope: scope, expiresAt: expiresAt}
		s.mu.Unlock()
	}

	au, err := url.Parse(d.as.AuthorizationEndpoint)
	if err != nil {
		return "", discoveryFailed("invalid authorization_endpoint: %v", err)
	}
	q := au.Query()
	q.Set("response_type", "code")
	q.Set("client_id", client.id)
	q.Set("redirect_uri", callback)
	q.Set("state", state)
	q.Set("code_challenge", pkceChallenge(verifier))
	q.Set("code_challenge_method", "S256")
	q.Set("resource", resource)
	if scope != "" {
		q.Set("scope", scope)
	}
	au.RawQuery = q.Encode()
	return au.String(), nil
}

// FinishAuthorize 处理授权回调：消费 state（不存在、过期或客户端已在授权途中被换掉 → 400 state_invalid），
// 用授权码与 PKCE verifier 换令牌并加密落库，授权代际 connected_at 严格递增；成功后调用 OnAuthorized 回调。
func (s *Service) FinishAuthorize(ctx context.Context, code, state string) (string, error) {
	if state == "" {
		return "", errf(http.StatusBadRequest, "state_invalid", "missing state")
	}
	stateHash := ids.Hash(state)
	s.mu.Lock()
	requested := s.scopes[stateHash].scope
	delete(s.scopes, stateHash)
	s.mu.Unlock()
	st, err := s.st.Q.ConsumeMcpOAuthState(ctx, stateHash)
	if isNoRows(err) {
		return "", errf(http.StatusBadRequest, "state_invalid", "state not found or already used")
	}
	if err != nil {
		return "", err
	}
	if st.ExpiresAt < s.nowMs() {
		return "", errf(http.StatusBadRequest, "state_invalid", "state expired")
	}
	row, err := s.st.Q.GetMcpOAuthCredentialByID(ctx, st.CredentialID)
	if isNoRows(err) {
		return "", errf(http.StatusBadRequest, "state_invalid", "credential no longer exists")
	}
	if err != nil {
		return "", err
	}
	if deref(row.ClientID) != st.ClientID {
		return "", errf(http.StatusBadRequest, "state_invalid", "the OAuth client changed during authorization")
	}
	if code == "" {
		return "", errf(http.StatusBadGateway, "token_exchange_failed", "missing authorization code")
	}
	verifier, err := s.cfg.Box.Open(aadVerifier(stateHash), st.VerifierEnc)
	if err != nil {
		return "", err
	}
	client, err := s.clientAuthOf(row)
	if err != nil {
		return "", err
	}
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", st.RedirectUri)
	form.Set("code_verifier", string(verifier))
	if r := deref(row.Resource); r != "" {
		form.Set("resource", r)
	}
	status, tok, err := s.postToken(ctx, row.ServerUrl, deref(row.TokenEndpoint), form, client)
	if err != nil {
		return "", errf(http.StatusBadGateway, "token_exchange_failed", err.Error())
	}
	if tok.Error != "" || tok.AccessToken == "" {
		return "", errf(http.StatusBadGateway, "token_exchange_failed", tok.describe(status))
	}
	now := s.nowMs()
	accessEnc, refreshEnc, expiresAt, err := s.sealTokens(row.ID, tok, now, nil)
	if err != nil {
		return "", err
	}
	scope := tok.Scope
	if scope == "" {
		scope = requested
	}
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		connectedAt, err := s.nextConnectedAt(ctx, q, row.ID, now)
		if err != nil {
			return err
		}
		return q.StoreMcpOAuthAuthorization(ctx, db.StoreMcpOAuthAuthorizationParams{
			AccessEnc: accessEnc, RefreshEnc: refreshEnc, ExpiresAt: expiresAt, Scope: scope,
			ConnectedAt: &connectedAt, Now: now, ID: row.ID,
		})
	})
	if err != nil {
		return "", err
	}
	slog.Info("mcpauth: MCP 服务器已授权", "server", row.ServerUrl, "key", row.RouteKey)
	s.authorized(row.RouteKey)
	return row.RouteKey, nil
}

// nextConnectedAt 保证同一凭据每次授权的 connected_at 严格递增（包括同毫秒内重新授权），作为授权代际。
func (s *Service) nextConnectedAt(ctx context.Context, q *db.Queries, credID string, now int64) (int64, error) {
	connectedAt := now
	prev, err := q.GetMcpOAuthCredentialByID(ctx, credID)
	if err != nil {
		return 0, err
	}
	if prev.ConnectedAt != nil && connectedAt <= *prev.ConnectedAt {
		connectedAt = *prev.ConnectedAt + 1
	}
	s.mu.Lock()
	if last := s.lastConnectedAt[credID]; connectedAt <= last {
		connectedAt = last + 1
	}
	s.lastConnectedAt[credID] = connectedAt
	s.mu.Unlock()
	return connectedAt, nil
}

// SetOwnerClient 登记主人的 OAuth 客户端（D4 的最高优先级）。clientID 为空串时清除主人登记的客户端；
// clientSecret 为 nil 且 clientID 未变时保留原密文（非 nil 的空串表示去掉 secret）；客户端变了就清空令牌、状态回 pending。
func (s *Service) SetOwnerClient(ctx context.Context, rawURL, clientID string, clientSecret *string) error {
	serverURL, err := canonical(rawURL)
	if err != nil {
		return err
	}
	clientID = strings.TrimSpace(clientID)
	row, err := s.ensureCredential(ctx, serverURL)
	if err != nil {
		return err
	}
	now := s.nowMs()
	prevID := deref(row.ClientID)
	if clientID == "" {
		if deref(row.ClientSource) != sourceOwner {
			return nil
		}
		return s.st.Tx(ctx, func(q *db.Queries) error {
			if err := q.SetMcpOAuthClient(ctx, db.SetMcpOAuthClientParams{RedirectUri: row.RedirectUri, Now: now, ID: row.ID}); err != nil {
				return err
			}
			return q.ClearMcpOAuthTokens(ctx, db.ClearMcpOAuthTokensParams{Now: now, ID: row.ID})
		})
	}
	changed := prevID != clientID
	var secretEnc []byte
	switch {
	case clientSecret != nil && *clientSecret != "":
		if secretEnc, err = s.cfg.Box.Seal(aadClientSecret(row.ID), []byte(*clientSecret)); err != nil {
			return err
		}
	case clientSecret == nil && !changed && deref(row.ClientSource) == sourceOwner:
		secretEnc = row.ClientSecretEnc
	}
	source := sourceOwner
	return s.st.Tx(ctx, func(q *db.Queries) error {
		if err := q.SetMcpOAuthClient(ctx, db.SetMcpOAuthClientParams{
			ClientID: &clientID, ClientSecretEnc: secretEnc, ClientSource: &source,
			RedirectUri: row.RedirectUri, Now: now, ID: row.ID,
		}); err != nil {
			return err
		}
		if !changed {
			return nil
		}
		// 令牌绑定在发它的客户端上：换客户端后旧令牌无法刷新
		return q.ClearMcpOAuthTokens(ctx, db.ClearMcpOAuthTokensParams{Now: now, ID: row.ID})
	})
}

// tokenResponse 是令牌端点的响应（成功或 RFC 6749 §5.2 错误）。
type tokenResponse struct {
	AccessToken      string  `json:"access_token"`
	TokenType        string  `json:"token_type"`
	ExpiresIn        seconds `json:"expires_in"`
	RefreshToken     string  `json:"refresh_token"`
	Scope            string  `json:"scope"`
	Error            string  `json:"error"`
	ErrorDescription string  `json:"error_description"`
}

// describe 把失败的令牌响应写成一行说明。
func (t tokenResponse) describe(status int) string {
	switch {
	case t.Error != "" && t.ErrorDescription != "":
		return t.Error + ": " + t.ErrorDescription
	case t.Error != "":
		return t.Error
	case status/100 != 2:
		return "HTTP " + strconv.Itoa(status)
	}
	return "empty access_token in token response"
}

// seconds 兼容 expires_in 写成数字或数字字符串的授权服务器。
type seconds int64

func (v *seconds) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" {
		*v = 0
		return nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return fmt.Errorf("expires_in: %w", err)
	}
	*v = seconds(f)
	return nil
}

// postToken 向令牌类端点（令牌、吊销）POST 表单并按客户端认证方式带上凭据。网络错误、超时与无法解析的非 2xx
// 响应返回 err（临时故障）；能解析的 OAuth 错误放在 tokenResponse.Error 里。
func (s *Service) postToken(ctx context.Context, serverURL, endpoint string, form url.Values, c clientAuth) (int, tokenResponse, error) {
	var tok tokenResponse
	if endpoint == "" {
		return 0, tok, fmt.Errorf("no token endpoint for %s", serverURL)
	}
	switch c.method {
	case authPost:
		form.Set("client_id", c.id)
		form.Set("client_secret", c.secret)
	case authBasic:
	default:
		form.Set("client_id", c.id)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, tok, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if c.method == authBasic {
		// RFC 6749 §2.3.1：client_id 与 secret 先做 form-urlencode 再放进 Basic
		req.SetBasicAuth(url.QueryEscape(c.id), url.QueryEscape(c.secret))
	}
	resp, body, err := s.do(ctx, serverURL, req, true)
	if err != nil {
		return 0, tok, err
	}
	jerr := json.Unmarshal(body, &tok)
	if resp.StatusCode/100 != 2 && (jerr != nil || tok.Error == "") {
		return resp.StatusCode, tokenResponse{}, fmt.Errorf("token endpoint returned HTTP %d", resp.StatusCode)
	}
	if jerr != nil && resp.StatusCode/100 == 2 && len(body) > 0 && form.Get("grant_type") != "" {
		return resp.StatusCode, tokenResponse{}, fmt.Errorf("token endpoint returned invalid JSON: %w", jerr)
	}
	return resp.StatusCode, tok, nil
}

// sealTokens 加密令牌响应：access 必加密；有新 refresh token 用新的，否则沿用 prevRefreshEnc（RFC 6749 §6：
// 刷新响应可以不发新 refresh token）；expires_in 换算成毫秒时刻。
func (s *Service) sealTokens(credID string, tok tokenResponse, nowMs int64, prevRefreshEnc []byte) (accessEnc, refreshEnc []byte, expiresAt *int64, err error) {
	if accessEnc, err = s.cfg.Box.Seal(aadAccess(credID), []byte(tok.AccessToken)); err != nil {
		return nil, nil, nil, err
	}
	refreshEnc = prevRefreshEnc
	if tok.RefreshToken != "" {
		if refreshEnc, err = s.cfg.Box.Seal(aadRefresh(credID), []byte(tok.RefreshToken)); err != nil {
			return nil, nil, nil, err
		}
	}
	if tok.ExpiresIn > 0 {
		exp := nowMs + int64(tok.ExpiresIn)*1000
		expiresAt = &exp
	}
	return accessEnc, refreshEnc, expiresAt, nil
}

// pkceVerifier 生成 43 字符的 PKCE code_verifier（32 字节随机数的 base64url）。
func pkceVerifier() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// pkceChallenge 是 S256 的 code_challenge。
func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
