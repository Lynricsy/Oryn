package mcpauth

import (
	"bytes"
	"context"
	"encoding/json"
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

// chooseClient 按 D4 取本次授权用的客户端：主人登记的 > mcp.json 的 oauth.clientId > 已存且回调相同的 DCR 注册 >
// 新做一次 DCR；都没有时回 409 oauth_client_required。返回的客户端已写进凭据行（主人登记的本来就在）。
func (s *Service) chooseClient(ctx context.Context, row db.McpOauthCredential, spec ServerSpec, as authServerMeta, callback string) (clientAuth, error) {
	src, id := deref(row.ClientSource), deref(row.ClientID)
	switch {
	case src == sourceOwner && id != "":
		if len(row.ClientSecretEnc) == 0 {
			return clientAuth{id: id, method: authNone}, nil
		}
		return clientAuth{id: id, method: secretMethod(as.TokenEndpointAuthMethodsSupported)}, nil
	case spec.ClientID != "":
		if src != sourceConfig || id != spec.ClientID || deref(row.RedirectUri) != callback {
			if err := s.setClient(ctx, row.ID, spec.ClientID, sourceConfig, callback); err != nil {
				return clientAuth{}, err
			}
		}
		return clientAuth{id: spec.ClientID, method: authNone}, nil
	case src == sourceDCR && id != "" && deref(row.RedirectUri) == callback:
		return clientAuth{id: id, method: authNone}, nil
	case as.RegistrationEndpoint != "":
		newID, err := s.register(ctx, row.ServerUrl, as.RegistrationEndpoint, callback)
		if err != nil {
			return clientAuth{}, errf(http.StatusConflict, "oauth_client_required",
				"dynamic client registration failed ("+err.Error()+"); register an OAuth client for this server in Oryn settings")
		}
		if err := s.setClient(ctx, row.ID, newID, sourceDCR, callback); err != nil {
			return clientAuth{}, err
		}
		return clientAuth{id: newID, method: authNone}, nil
	}
	return clientAuth{}, errf(http.StatusConflict, "oauth_client_required",
		"the authorization server does not support dynamic client registration; register an OAuth client for this server in Oryn settings")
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
		if out.Error != "" {
			return "", fmt.Errorf("HTTP %d: %s %s", resp.StatusCode, out.Error, out.ErrorDescription)
		}
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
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
