package mcpauth

import (
	"bytes"
	"context"
	"crypto/subtle"
	"errors"
	"log/slog"
	"net/http"
	"net/url"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// maxRotated 是每份凭据在同一代际里记住的已轮换旧令牌个数。
const maxRotated = 8

// errGenChanged 表示刷新在途期间凭据被重新授权（代际变了）：绝不把新代际的令牌交给旧代际的调用方。
var errGenChanged = errors.New("mcp oauth authorization changed during refresh")

// refreshCall 是一次在途刷新（按凭据合并，结果绑定授权代际）。
type refreshCall struct {
	gen   int64
	done  chan struct{}
	token string
	err   error
}

// rotation 记录一份凭据当前代际里已被刷新换掉的 access token 哈希。
type rotation struct {
	gen    int64
	hashes []string
}

func genOf(row db.McpOauthCredential) int64 {
	if row.ConnectedAt == nil {
		return 0
	}
	return *row.ConnectedAt
}

// needsRefresh 报告凭据持有 refresh token 且 access token 已进入提前刷新窗口。
func needsRefresh(row db.McpOauthCredential, nowMs int64) bool {
	return len(row.RefreshEnc) > 0 && row.ExpiresAt != nil && nowMs+refreshSkew.Milliseconds() >= *row.ExpiresAt
}

// errRequired 是未授权或待重新授权的错误（401 mcp_oauth_required）。
func errRequired(serverURL, status string) *Error {
	msg := "MCP server " + serverURL + " is not authorized in Oryn"
	if status == "reauth" {
		msg = "MCP server " + serverURL + " needs to be re-authorized in Oryn"
	}
	return errf(http.StatusUnauthorized, "mcp_oauth_required", msg)
}

// errRefreshFailed 是刷新遇到临时故障或无法归类的拒绝（令牌保留，last_error 已记下）。
func errRefreshFailed(msg string) *Error {
	return errf(http.StatusBadGateway, "refresh_failed", msg)
}

func codeOf(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func (s *Service) openAccess(row db.McpOauthCredential) (string, error) {
	b, err := s.cfg.Box.Open(aadAccess(row.ID), row.AccessEnc)
	return string(b), err
}

// AccessToken 返回路由键对应服务器的当前 access token：进入提前刷新窗口且有 refresh token 时先单飞刷新；
// 未授权或待重新授权时返回 *Error{Code: "mcp_oauth_required"}。刷新遇临时故障且旧令牌尚未过期时返回旧令牌。
func (s *Service) AccessToken(ctx context.Context, key string) (string, error) {
	for attempt := 0; ; attempt++ {
		row, err := s.st.Q.GetMcpOAuthCredentialByKey(ctx, key)
		if isNoRows(err) {
			return "", errf(http.StatusUnauthorized, "mcp_oauth_required", "MCP server "+key+" is not authorized in Oryn")
		}
		if err != nil {
			return "", err
		}
		if row.Status != "ok" || len(row.AccessEnc) == 0 {
			return "", errRequired(row.ServerUrl, row.Status)
		}
		now := s.nowMs()
		if !needsRefresh(row, now) {
			return s.openAccess(row)
		}
		tok, err := s.refresh(ctx, row, false)
		switch {
		case err == nil:
			return tok, nil
		case errors.Is(err, errGenChanged) && attempt == 0:
			// 新的请求不属于任何旧代际：重新读一次凭据（新代际的令牌由新授权发出）
			continue
		case codeOf(err) == "refresh_failed" && *row.ExpiresAt > now:
			return s.openAccess(row)
		}
		return "", err
	}
}

// TokenRejected 在上游对令牌 tok 回 401 之后调用：tok 仍是当前令牌时强制刷新一次；tok 已被同代际的刷新换掉时
// 直接给出当前令牌。只在同一授权代际内返回新令牌；没有 refresh token 或 refresh token 失效时置 reauth。
func (s *Service) TokenRejected(ctx context.Context, key, tok string) (string, bool) {
	if tok == "" {
		return "", false
	}
	row, err := s.st.Q.GetMcpOAuthCredentialByKey(ctx, key)
	if err != nil || row.Status != "ok" || len(row.AccessEnc) == 0 {
		return "", false
	}
	cur, err := s.openAccess(row)
	if err != nil {
		slog.Warn("mcpauth: 解密 access token 失败", "server", row.ServerUrl, "err", err)
		return "", false
	}
	if subtle.ConstantTimeCompare([]byte(cur), []byte(tok)) != 1 {
		if !s.wasRotated(row.ID, genOf(row), tok) {
			return "", false
		}
		if !needsRefresh(row, s.nowMs()) {
			return cur, true
		}
		nt, err := s.refresh(ctx, row, false)
		if err != nil {
			return "", false
		}
		return nt, true
	}
	if len(row.RefreshEnc) == 0 {
		s.markReauth(ctx, row, "access token rejected by the MCP server and no refresh token is available")
		return "", false
	}
	nt, err := s.refresh(ctx, row, true)
	if err != nil || nt == tok {
		return "", false
	}
	return nt, true
}

// refresh 按凭据合并同一授权代际的并发刷新（单飞）：refresh token 往往一次性轮换，并发发两次会让第二次被拒并误标 reauth。
// 在途刷新属于别的代际时不复用其结果，等它结束后重新检查。领跑协程脱离调用方取消，等待者随自己的 ctx 返回。
func (s *Service) refresh(ctx context.Context, row db.McpOauthCredential, force bool) (string, error) {
	gen := genOf(row)
	var call *refreshCall
	for {
		s.mu.Lock()
		existing := s.calls[row.ID]
		if existing != nil {
			s.mu.Unlock()
			select {
			case <-existing.done:
				if existing.gen == gen {
					return existing.token, existing.err
				}
				continue
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		if err := ctx.Err(); err != nil {
			s.mu.Unlock()
			return "", err
		}
		call = &refreshCall{gen: gen, done: make(chan struct{})}
		s.calls[row.ID] = call
		s.mu.Unlock()
		break
	}
	defer func() {
		s.mu.Lock()
		delete(s.calls, row.ID)
		s.mu.Unlock()
		close(call.done)
	}()
	call.token, call.err = s.doRefresh(ctx, row.ID, row.AccessEnc, gen, force)
	return call.token, call.err
}

// doRefresh 在单飞保护下执行一次 refresh_token 轮换与落盘，严格限定在 gen 代际内。
func (s *Service) doRefresh(ctx context.Context, credID string, prevAccessEnc []byte, gen int64, force bool) (string, error) {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), refreshTimeout)
	defer cancel()

	row, err := s.st.Q.GetMcpOAuthCredentialByID(rctx, credID)
	if err != nil {
		return "", err
	}
	if genOf(row) != gen {
		return "", errGenChanged
	}
	if row.Status != "ok" || len(row.AccessEnc) == 0 {
		return "", errRequired(row.ServerUrl, row.Status)
	}
	// 同代际已被前一次刷新换了新令牌（且无需再刷新）：直接复用，避免重复消费 refresh token
	if !bytes.Equal(row.AccessEnc, prevAccessEnc) && (force || !needsRefresh(row, s.nowMs())) {
		return s.openAccess(row)
	}
	if len(row.RefreshEnc) == 0 {
		if force {
			s.markReauth(rctx, row, "access token rejected by the MCP server and no refresh token is available")
			return "", errRequired(row.ServerUrl, "reauth")
		}
		return s.openAccess(row)
	}
	client, err := s.clientAuthOf(row)
	if err != nil {
		s.setLastError(rctx, row.ID, err.Error())
		return "", errRefreshFailed(err.Error())
	}
	refreshPlain, err := s.cfg.Box.Open(aadRefresh(row.ID), row.RefreshEnc)
	if err != nil {
		return "", err
	}
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", string(refreshPlain))
	if r := deref(row.Resource); r != "" {
		form.Set("resource", r)
	}
	status, tok, err := s.postToken(rctx, row.ServerUrl, deref(row.TokenEndpoint), form, client)
	if err != nil {
		// 网络、超时、5xx 等临时故障绝不置 reauth：保留令牌待下次重试
		slog.Warn("mcpauth: 刷新 access token 失败（临时错误，保留令牌）", "server", row.ServerUrl, "err", err)
		s.setLastError(rctx, row.ID, "refresh failed: "+err.Error())
		return "", errRefreshFailed(err.Error())
	}
	if tok.Error != "" || tok.AccessToken == "" {
		msg := tok.describe(status)
		if tok.Error == "invalid_grant" || tok.Error == "invalid_client" {
			s.markReauth(rctx, row, "refresh rejected: "+msg)
			return "", errRequired(row.ServerUrl, "reauth")
		}
		slog.Warn("mcpauth: 刷新 access token 被拒（保留令牌）", "server", row.ServerUrl, "error", msg)
		s.setLastError(rctx, row.ID, "refresh failed: "+msg)
		return "", errRefreshFailed(msg)
	}
	now := s.nowMs()
	accessEnc, refreshEnc, expiresAt, err := s.sealTokens(row.ID, tok, now, row.RefreshEnc)
	if err != nil {
		return "", err
	}
	scope := tok.Scope
	if scope == "" {
		scope = row.Scope
	}
	n, err := s.st.Q.RotateMcpOAuthTokens(rctx, db.RotateMcpOAuthTokensParams{
		AccessEnc: accessEnc, RefreshEnc: refreshEnc, ExpiresAt: expiresAt, Scope: scope, Now: now,
		ID: row.ID, ConnectedAt: row.ConnectedAt, PrevAccessEnc: row.AccessEnc,
	})
	if err != nil {
		return "", err
	}
	if n == 0 {
		// 刷新在途期间被重新授权、断开或置 reauth：只在仍是同一代际时复用当前令牌
		cur, err := s.st.Q.GetMcpOAuthCredentialByID(rctx, credID)
		if err != nil {
			return "", err
		}
		if genOf(cur) != gen {
			return "", errGenChanged
		}
		if cur.Status != "ok" || len(cur.AccessEnc) == 0 {
			return "", errRequired(cur.ServerUrl, cur.Status)
		}
		return s.openAccess(cur)
	}
	if old, err := s.openAccess(row); err == nil {
		s.noteRotated(row.ID, gen, old)
	}
	slog.Info("mcpauth: 已刷新 access token", "server", row.ServerUrl, "expires_in", int64(tok.ExpiresIn))
	return tok.AccessToken, nil
}

// noteRotated 记下 gen 代际里被换掉的旧令牌（只存哈希，最多 maxRotated 个）。
func (s *Service) noteRotated(credID string, gen int64, old string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.rotated[credID]
	if r == nil || r.gen != gen {
		r = &rotation{gen: gen}
		s.rotated[credID] = r
	}
	r.hashes = append(r.hashes, ids.Hash(old))
	if len(r.hashes) > maxRotated {
		r.hashes = r.hashes[len(r.hashes)-maxRotated:]
	}
}

// wasRotated 报告 tok 是否是 gen 代际里被刷新换掉的旧令牌。
func (s *Service) wasRotated(credID string, gen int64, tok string) bool {
	h := ids.Hash(tok)
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.rotated[credID]
	if r == nil || r.gen != gen {
		return false
	}
	for _, v := range r.hashes {
		if v == h {
			return true
		}
	}
	return false
}

// markReauth 以读到的代际与密文为条件把凭据置为 reauth（不误伤在途重新授权换上的新令牌）。失败只记日志。
func (s *Service) markReauth(ctx context.Context, row db.McpOauthCredential, reason string) {
	n, err := s.st.Q.MarkMcpOAuthReauth(ctx, db.MarkMcpOAuthReauthParams{
		LastError: &reason, Now: s.nowMs(), ID: row.ID, ConnectedAt: row.ConnectedAt, PrevAccessEnc: row.AccessEnc,
	})
	if err != nil {
		slog.Warn("mcpauth: 标记需要重新授权失败", "server", row.ServerUrl, "err", err)
		return
	}
	if n > 0 {
		slog.Warn("mcpauth: MCP 服务器需要重新授权", "server", row.ServerUrl, "reason", reason)
	}
}

func (s *Service) setLastError(ctx context.Context, credID, msg string) {
	if err := s.st.Q.SetMcpOAuthLastError(ctx, db.SetMcpOAuthLastErrorParams{LastError: &msg, Now: s.nowMs(), ID: credID}); err != nil {
		slog.Warn("mcpauth: 记录最近错误失败", "err", err)
	}
}

// Disconnect 断开服务器：授权服务器声明了 revocation_endpoint 时先尽力吊销 refresh token（没有则吊销 access token，
// 失败只记日志），然后清空令牌、状态回 pending。key 不存在 → 404 not_found。
func (s *Service) Disconnect(ctx context.Context, key string) error {
	row, err := s.st.Q.GetMcpOAuthCredentialByKey(ctx, key)
	if isNoRows(err) {
		return errf(http.StatusNotFound, "not_found", "MCP OAuth server "+key+" not found")
	}
	if err != nil {
		return err
	}
	if deref(row.RevocationEndpoint) != "" && (len(row.RefreshEnc) > 0 || len(row.AccessEnc) > 0) {
		if err := s.revoke(ctx, row); err != nil {
			slog.Warn("mcpauth: 吊销令牌失败（照常断开）", "server", row.ServerUrl, "err", err)
		}
	}
	if err := s.st.Q.ClearMcpOAuthTokens(ctx, db.ClearMcpOAuthTokensParams{Now: s.nowMs(), ID: row.ID}); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.rotated, row.ID)
	s.mu.Unlock()
	return nil
}

// revoke 按 RFC 7009 吊销凭据的 refresh token（没有时吊销 access token）。
func (s *Service) revoke(ctx context.Context, row db.McpOauthCredential) error {
	client, err := s.clientAuthOf(row)
	if err != nil {
		return err
	}
	form := url.Values{}
	if len(row.RefreshEnc) > 0 {
		rt, err := s.cfg.Box.Open(aadRefresh(row.ID), row.RefreshEnc)
		if err != nil {
			return err
		}
		form.Set("token", string(rt))
		form.Set("token_type_hint", "refresh_token")
	} else {
		at, err := s.openAccess(row)
		if err != nil {
			return err
		}
		form.Set("token", at)
		form.Set("token_type_hint", "access_token")
	}
	status, tok, err := s.postToken(ctx, row.ServerUrl, deref(row.RevocationEndpoint), form, client)
	if err != nil {
		return err
	}
	if status/100 != 2 {
		return errors.New(tok.describe(status))
	}
	return nil
}
