package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 访问令牌的管理接口（M38，docs/plan-m38.md 第 5 节）。创建只接受完整网页会话加 5 分钟内的重新验证；
// 列出、审计与吊销另放行全局助手（D4：吊销只会收紧权限，确认卡就是主人在场的批准，助手吊销不要求重新验证）。
// 令牌主体在鉴权中间件的令牌闸门就被拒绝，到不了这里；requireTokenAdmin 仍按白名单只认网页与助手。

const (
	accessTokenAuditDefaultLimit = 50
	accessTokenAuditMaxLimit     = 200
)

// accessTokenJSON 组装对外的令牌视图：永远不含哈希与明文。projects 只在令牌限定项目时给出。
func accessTokenJSON(t db.AccessToken, projects []string) apigen.AccessToken {
	scopes := []apigen.AccessTokenScope{}
	for _, s := range strings.Fields(t.Scopes) {
		scopes = append(scopes, apigen.AccessTokenScope(s))
	}
	out := apigen.AccessToken{
		ID: t.ID, Name: t.Name, Hint: t.Hint, Scopes: scopes, ProjectScoped: t.ProjectScoped, CreatedAt: t.CreatedAt,
		LastUsedAt: t.LastUsedAt, RevokedAt: t.RevokedAt,
	}
	if t.ExpiresAt != nil {
		out.ExpiresAt = *t.ExpiresAt
	}
	if t.ProjectScoped {
		out.ProjectIds = projects
	}
	return out
}

// accessTokenView 读令牌的项目白名单并组装视图。
func (s *Server) accessTokenView(ctx context.Context, t db.AccessToken) (apigen.AccessToken, error) {
	var projects []string
	if t.ProjectScoped {
		var err error
		if projects, err = s.Store.Q.ListAccessTokenProjects(ctx, t.ID); err != nil {
			return apigen.AccessToken{}, err
		}
	}
	return accessTokenJSON(t, projects), nil
}

// authService 返回 auth.Service；未装配时写出 501 并返回 nil。
func (s *Server) authService(w http.ResponseWriter) *auth.Service {
	if s.Auth == nil || s.Auth.Service == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "鉴权服务未配置")
		return nil
	}
	return s.Auth.Service
}

// CreateAccessToken 签发访问令牌；明文只在响应里出现这一次。
func (s *Server) CreateAccessToken(w http.ResponseWriter, r *http.Request) {
	p, ok := requireTokenAdmin(w, r, false)
	if !ok {
		return
	}
	if err := auth.RequireRecentAuth(p, time.Now()); err != nil {
		writeErr(w, r, err)
		return
	}
	svc := s.authService(w)
	if svc == nil {
		return
	}
	var req apigen.AccessTokenCreate
	if !decodeJSON(w, r, &req) {
		return
	}
	names := make([]string, 0, len(req.Scopes))
	for _, sc := range req.Scopes {
		names = append(names, string(sc))
	}
	scopes, err := auth.ParseScopes(names)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	days := 90
	if req.ExpiresInDays != nil {
		days = *req.ExpiresInDays
	}
	if days < 1 || days > 365 {
		WriteError(w, http.StatusBadRequest, "invalid_request", "expiresInDays 须在 1–365 之间")
		return
	}
	row, secret, err := svc.CreateAccessToken(r.Context(), auth.AccessTokenInput{
		Name: req.Name, Scopes: scopes, ProjectIDs: req.ProjectIds, Scoped: req.ProjectIds != nil,
		ExpiresIn: time.Duration(days) * 24 * time.Hour, IP: auth.ClientIP(r),
	})
	if err != nil {
		writeErr(w, r, err)
		return
	}
	view, err := s.accessTokenView(r.Context(), row)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusCreated, apigen.AccessTokenCreated{Token: view, Secret: secret})
}

// ListAccessTokens 列出全部访问令牌（含已吊销与已过期），按创建时间倒序。
func (s *Server) ListAccessTokens(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireTokenAdmin(w, r, true); !ok {
		return
	}
	rows, err := s.Store.Q.ListAccessTokens(r.Context())
	if err != nil {
		writeErr(w, r, err)
		return
	}
	out := apigen.AccessTokenList{Tokens: make([]apigen.AccessToken, 0, len(rows))}
	for _, t := range rows {
		view, err := s.accessTokenView(r.Context(), t)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		out.Tokens = append(out.Tokens, view)
	}
	WriteJSON(w, http.StatusOK, out)
}

// RevokeAccessToken 吊销访问令牌（幂等，即时生效）。网页主体要求 5 分钟内的重新验证；助手经确认卡，不要求（D4）。
func (s *Server) RevokeAccessToken(w http.ResponseWriter, r *http.Request, id apigen.AccessTokenIDPath) {
	p, ok := requireTokenAdmin(w, r, true)
	if !ok {
		return
	}
	if p.Kind == auth.KindWeb {
		if err := auth.RequireRecentAuth(p, time.Now()); err != nil {
			writeErr(w, r, err)
			return
		}
	}
	svc := s.authService(w)
	if svc == nil {
		return
	}
	if err := svc.RevokeAccessToken(r.Context(), id, p.Kind); err != nil {
		writeErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ListAccessTokenAudit 按时间倒序列出访问令牌审计，多取一条判断是否还有下一页。
func (s *Server) ListAccessTokenAudit(w http.ResponseWriter, r *http.Request, params apigen.ListAccessTokenAuditParams) {
	if _, ok := requireTokenAdmin(w, r, true); !ok {
		return
	}
	limit := accessTokenAuditDefaultLimit
	if params.Limit != nil {
		limit = *params.Limit
	}
	if limit < 1 || limit > accessTokenAuditMaxLimit {
		WriteError(w, http.StatusBadRequest, "invalid_request", "limit 须在 1–200 之间")
		return
	}
	q := db.ListAccessTokenAuditParams{Before: 1<<63 - 1, Limit: int64(limit) + 1, TokenID: params.Token}
	if params.Before != nil && *params.Before > 0 {
		q.Before = *params.Before
	}
	rows, err := s.Store.Q.ListAccessTokenAudit(r.Context(), q)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	out := apigen.AccessTokenAuditList{Entries: make([]apigen.AccessTokenAuditEntry, 0, min(len(rows), limit))}
	for i, a := range rows {
		if i == limit {
			next := out.Entries[limit-1].ID
			out.NextBefore = &next
			break
		}
		out.Entries = append(out.Entries, apigen.AccessTokenAuditEntry{
			ID: a.ID, At: a.At, TokenID: a.TokenID, TokenName: a.TokenName, Action: apigen.AccessTokenAuditEntryAction(a.Action),
			ThreadID: a.ThreadID, ProjectID: a.ProjectID, IP: a.Ip, Status: int(a.Status), Code: a.Code, Detail: a.Detail, Ok: a.Ok,
		})
	}
	WriteJSON(w, http.StatusOK, out)
}
