package mcpauth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 客户端来源（D4 的顺序）。
const (
	sourceOwner  = "owner"
	sourceConfig = "config"
	sourceDCR    = "dcr"
)

// 令牌端点的客户端认证方式。
const (
	authNone  = "none"
	authBasic = "client_secret_basic"
	authPost  = "client_secret_post"
)

// clientAuth 是向令牌类端点认证客户端所需的信息。
type clientAuth struct {
	id, secret, method string
}

// chooseClient 按 D4 取本次授权用的客户端：主人登记的 > mcp.json 的 oauth.clientId > 已存且回调可用的 DCR 注册 >
// 新做一次 DCR；授权服务器没有注册端点时回 409 oauth_client_required，注册失败回 409 oauth_registration_failed。
// 返回的客户端已写进凭据行（主人登记的本来就在），并返回本次授权用的回调地址。
//
// 回调：manual 为真（主人选了手动，或没有 public_url）时只用 loopback；否则用公网回调 public，但 DCR 拒绝公网回调
// （invalid_redirect_uri / invalid_client_metadata）时改用 loopback（已有 loopback 注册就复用）。自动模式每次授权都先试
// 公网回调，授权服务器以后接受了公网回调或主人从手动切回自动，都会回到自动回调。
func (s *Service) chooseClient(ctx context.Context, row db.McpOauthCredential, spec ServerSpec, as authServerMeta, public, loopback string, manual bool) (clientAuth, string, error) {
	callback := public
	if manual {
		callback = loopback
	}
	src, id, redirect := deref(row.ClientSource), deref(row.ClientID), deref(row.RedirectUri)
	switch {
	case src == sourceOwner && id != "":
		if len(row.ClientSecretEnc) == 0 {
			return clientAuth{id: id, method: authNone}, callback, nil
		}
		return clientAuth{id: id, method: secretMethod(as.TokenEndpointAuthMethodsSupported)}, callback, nil
	case spec.ClientID != "":
		if src != sourceConfig || id != spec.ClientID || redirect != callback {
			if err := s.setClient(ctx, row.ID, spec.ClientID, sourceConfig, callback); err != nil {
				return clientAuth{}, "", err
			}
		}
		return clientAuth{id: spec.ClientID, method: authNone}, callback, nil
	case src == sourceDCR && id != "" && redirect == callback:
		return clientAuth{id: id, method: authNone}, callback, nil
	case as.RegistrationEndpoint != "":
		newID, err := s.register(ctx, row.ServerUrl, as.RegistrationEndpoint, callback)
		var re *registrationError
		if err != nil && callback != loopback && errors.As(err, &re) && re.redirectRejected() {
			slog.Info("mcpauth: 动态注册拒绝公网回调，改用 loopback 回调", "server", row.ServerUrl, "err", err)
			callback = loopback
			if src == sourceDCR && id != "" && redirect == loopback {
				return clientAuth{id: id, method: authNone}, callback, nil
			}
			newID, err = s.register(ctx, row.ServerUrl, as.RegistrationEndpoint, callback)
		}
		if err != nil {
			return clientAuth{}, "", errf(http.StatusConflict, "oauth_registration_failed",
				"dynamic client registration failed ("+err.Error()+"); register an OAuth client for this server in Oryn settings")
		}
		if err := s.setClient(ctx, row.ID, newID, sourceDCR, callback); err != nil {
			return clientAuth{}, "", err
		}
		return clientAuth{id: newID, method: authNone}, callback, nil
	}
	return clientAuth{}, "", errf(http.StatusConflict, "oauth_client_required",
		"the authorization server does not support dynamic client registration; register an OAuth client for this server in Oryn settings")
}

// registrationError 是注册端点回的错误（RFC 7591 §3.2.2）。
type registrationError struct {
	status            int
	code, description string
}

func (e *registrationError) Error() string {
	if e.code == "" {
		return fmt.Sprintf("HTTP %d", e.status)
	}
	return fmt.Sprintf("HTTP %d: %s %s", e.status, e.code, e.description)
}

// redirectRejected 报告注册是否因回调地址（或整体客户端元数据）被拒，值得换 loopback 回调再试一次。
func (e *registrationError) redirectRejected() bool {
	return e.code == "invalid_redirect_uri" || e.code == "invalid_client_metadata"
}

// setClient 把 mcp.json 或 DCR 来的公开客户端写进凭据行（不带 secret）。
func (s *Service) setClient(ctx context.Context, credID, clientID, source, callback string) error {
	return s.st.Q.SetMcpOAuthClient(ctx, db.SetMcpOAuthClientParams{
		ClientID: &clientID, ClientSource: &source, RedirectUri: &callback, Now: s.nowMs(), ID: credID,
	})
}

// secretMethod 按授权服务器声明的 token_endpoint_auth_methods_supported 选带 secret 的认证方式：缺省 basic，
// 只声明了 post 时用 post。
func secretMethod(supported []string) string {
	if len(supported) == 0 || slices.Contains(supported, authBasic) || !slices.Contains(supported, authPost) {
		return authBasic
	}
	return authPost
}

// register 按 RFC 7591 注册公开客户端，返回 client_id。
func (s *Service) register(ctx context.Context, serverURL, endpoint, callback string) (string, error) {
	body, err := json.Marshal(map[string]any{
		"client_name":                "Oryn",
		"redirect_uris":              []string{callback},
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": authNone,
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, raw, err := s.do(ctx, serverURL, req, true)
	if err != nil {
		return "", err
	}
	var out struct {
		ClientID         string `json:"client_id"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	_ = json.Unmarshal(raw, &out)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return "", &registrationError{status: resp.StatusCode, code: out.Error, description: out.ErrorDescription}
	}
	if out.ClientID == "" {
		return "", fmt.Errorf("registration response has no client_id")
	}
	slog.Info("mcpauth: 已动态注册 OAuth 客户端", "server", serverURL)
	return out.ClientID, nil
}

// clientAuthOf 从凭据行还原令牌端点的客户端认证：有 secret 时按行里的方式（basic / post，缺省 basic），否则 none。
func (s *Service) clientAuthOf(row db.McpOauthCredential) (clientAuth, error) {
	id := deref(row.ClientID)
	if id == "" {
		return clientAuth{}, errf(http.StatusConflict, "oauth_client_required", "no OAuth client for "+row.ServerUrl)
	}
	if len(row.ClientSecretEnc) == 0 {
		return clientAuth{id: id, method: authNone}, nil
	}
	sec, err := s.cfg.Box.Open(aadClientSecret(row.ID), row.ClientSecretEnc)
	if err != nil {
		return clientAuth{}, err
	}
	method := deref(row.TokenAuthMethod)
	if method != authPost {
		method = authBasic
	}
	return clientAuth{id: id, secret: string(sec), method: method}, nil
}
