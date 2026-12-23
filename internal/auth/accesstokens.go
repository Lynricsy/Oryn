package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 访问令牌（M38，`oat_…`）：外部集成调用对外线程 API 的凭据。库里只存哈希；每个请求都查库、不缓存，吊销与到期即时生效。
// 令牌主体由 Middleware 的令牌闸门默认拒绝（tokengate.go），只放行四个对外线程接口。
const (
	// AccessTokenPrefix 是访问令牌明文的前缀（ids.TokenPrefix 的取值）。
	AccessTokenPrefix = "oat"
	// AccessTokenMinTTL / AccessTokenMaxTTL 是有效期的取值范围（D3：1–365 天，不提供永不过期）；AccessTokenDefaultTTL 是缺省值。
	AccessTokenMinTTL     = 24 * time.Hour
	AccessTokenMaxTTL     = 365 * 24 * time.Hour
	AccessTokenDefaultTTL = 90 * 24 * time.Hour
	// MaxActiveAccessTokens 是同时有效（未吊销、未过期）的令牌上限。
	MaxActiveAccessTokens = 50
	// AccessTokenAuditRetention 是审计行的保留期，由 sweep 裁剪。
	AccessTokenAuditRetention = 90 * 24 * time.Hour
	// accessTokenNameMax 是令牌名称的字符上限。
	accessTokenNameMax = 64
	// deniedAuditEvery 是 denied 审计的节流周期：每令牌每个周期最多一条。
	deniedAuditEvery = time.Minute
)

// 审计动作（access_token_audit.action 的 CHECK 取值）。
const (
	AuditTokenCreated = "token_created"
	AuditTokenRevoked = "token_revoked"
	AuditCreateThread = "create_thread"
	AuditSendMessage  = "send_message"
	// AuditDenied 经 last_denied_at 节流，每令牌每分钟最多一条。
	AuditDenied = "denied"
)

// AccessTokenInput 是签发访问令牌的参数。
type AccessTokenInput struct {
	Name   string
	Scopes Scope
	// Scoped 为真时令牌只能用于 ProjectIDs 里的项目（至少一个）；为假时 ProjectIDs 必须为空。
	ProjectIDs []string
	Scoped     bool
	// ExpiresIn 在 AccessTokenMinTTL–AccessTokenMaxTTL 之间。
	ExpiresIn time.Duration
	// IP 记进 token_created 审计。
	IP string
}

// AccessTokenAuditEntry 是一条访问令牌审计。TokenName 为空时按 TokenID 查名称快照；Code 为空且 Status < 400 记为成功。
// Detail 只放摘要（长度、哈希前缀、被拒的 METHOD 路径），从不放正文。
type AccessTokenAuditEntry struct {
	TokenID   string
	TokenName string
	Action    string
	ThreadID  string
	ProjectID string
	IP        string
	Status    int
	Code      string
	Detail    string
}

// CreateAccessToken 签发访问令牌，返回落库的行与明文（明文只在这里出现一次）。行里的 TokenHash 不得外露。
// 校验名称、作用域、有效期与项目（存在且未归档），有效令牌满 MaxActiveAccessTokens 个时回 409 token_limit；
// 令牌行、项目白名单与 token_created 审计在同一事务里写入。
func (s *Service) CreateAccessToken(ctx context.Context, in AccessTokenInput) (db.AccessToken, string, error) {
	name := strings.TrimSpace(in.Name)
	if n := utf8.RuneCountInString(name); n < 1 || n > accessTokenNameMax || strings.ContainsFunc(name, unicode.IsControl) {
		return db.AccessToken{}, "", newErr(http.StatusBadRequest, "invalid_request", "令牌名称须为 1–64 个字符，且不含控制字符")
	}
	if in.Scopes == 0 || in.Scopes&^scopeAll != 0 {
		return db.AccessToken{}, "", newErr(http.StatusBadRequest, "invalid_request", "至少选择一个有效的作用域")
	}
	if in.ExpiresIn < AccessTokenMinTTL || in.ExpiresIn > AccessTokenMaxTTL {
		return db.AccessToken{}, "", newErr(http.StatusBadRequest, "invalid_request", "有效期须在 1–365 天之间")
	}
	projects := slices.Compact(slices.Sorted(slices.Values(in.ProjectIDs)))
	if in.Scoped != (len(projects) > 0) {
		return db.AccessToken{}, "", newErr(http.StatusBadRequest, "invalid_request", "限定项目的令牌必须至少给一个项目，不限项目的令牌不能给项目")
	}

	plain := ids.Token(AccessTokenPrefix)
	now := time.Now()
	tok := db.AccessToken{
		ID: ids.New("tok"), Name: name, TokenHash: ids.Hash(plain), Hint: plain[len(plain)-4:],
		Scopes: strings.Join(in.Scopes.Strings(), " "), ProjectScoped: in.Scoped, CreatedAt: now.UnixMilli(),
	}
	exp := now.Add(in.ExpiresIn).UnixMilli()
	tok.ExpiresAt = &exp
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		n, err := q.CountActiveAccessTokens(ctx, now.UnixMilli())
		if err != nil {
			return err
		}
		if n >= MaxActiveAccessTokens {
			return newErr(http.StatusConflict, "token_limit", fmt.Sprintf("有效的访问令牌最多 %d 个，请先吊销不用的令牌", MaxActiveAccessTokens))
		}
		if err := q.CreateAccessToken(ctx, db.CreateAccessTokenParams{
			ID: tok.ID, Name: tok.Name, TokenHash: tok.TokenHash, Hint: tok.Hint, Scopes: tok.Scopes,
			ProjectScoped: tok.ProjectScoped, CreatedAt: tok.CreatedAt, ExpiresAt: exp,
		}); err != nil {
			return err
		}
		for _, id := range projects {
			p, err := q.GetProject(ctx, id)
			if errors.Is(err, sql.ErrNoRows) || (err == nil && p.ArchivedAt != nil) {
				return newErr(http.StatusBadRequest, "invalid_request", "项目 "+id+" 不存在或已归档")
			}
			if err != nil {
				return err
			}
			if err := q.AddAccessTokenProject(ctx, db.AddAccessTokenProjectParams{TokenID: tok.ID, ProjectID: id}); err != nil {
				return err
			}
		}
		scope := "all"
		if in.Scoped {
			scope = fmt.Sprint(len(projects))
		}
		return insertAccessTokenAudit(ctx, q, now, AccessTokenAuditEntry{
			TokenID: tok.ID, TokenName: tok.Name, Action: AuditTokenCreated, IP: in.IP, Status: http.StatusCreated,
			Detail: fmt.Sprintf("scopes=%s projects=%s ttl=%dh", strings.ReplaceAll(tok.Scopes, " ", ","), scope, int(in.ExpiresIn.Hours())),
		})
	})
	if err != nil {
		return db.AccessToken{}, "", err
	}
	return tok, plain, nil
}

// AccessTokenByToken 校验访问令牌 `oat_…`：哈希存在、未吊销、未过期（expires_at 为空按无效处理），
// 按 deviceTouchEvery 节流更新 last_used_at。每次都查库，不做缓存。ok=false 只表示令牌确实无效；读库失败返回错误。
func AccessTokenByToken(ctx context.Context, st *store.Store, tok string) (p Principal, ok bool, err error) {
	if ids.TokenPrefix(tok) != AccessTokenPrefix {
		return Principal{}, false, nil
	}
	row, err := st.Reader().GetAccessTokenByHash(ctx, ids.Hash(tok))
	now := time.Now()
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !accessTokenLive(row, now)) {
		return Principal{}, false, nil
	}
	if err != nil {
		return Principal{}, false, err
	}
	scopes, err := ParseScopes(strings.Fields(row.Scopes))
	if err != nil || scopes == 0 {
		return Principal{}, false, nil
	}
	if row.LastUsedAt == nil || now.Sub(time.UnixMilli(*row.LastUsedAt)) >= deviceTouchEvery {
		_ = st.Q.TouchAccessToken(ctx, db.TouchAccessTokenParams{LastUsedAt: now.UnixMilli(), ID: row.ID})
	}
	return Principal{Kind: KindToken, ID: row.ID, Scopes: scopes}, true, nil
}

// accessTokenLive 报告令牌行此刻是否可用：未吊销且未过期。
func accessTokenLive(row db.AccessToken, now time.Time) bool {
	return row.RevokedAt == nil && row.ExpiresAt != nil && *row.ExpiresAt > now.UnixMilli()
}

// AccessTokenAllowsProject 报告令牌能否用于项目 projectID（空串 = 无项目线程）。不限项目的令牌对任何项目与无项目线程都为真；
// 限定项目的令牌只对白名单里的项目为真：白名单被级联删光后对任何项目都为假，也不能建无项目线程（D2）。
// 令牌不存在时为假。
func AccessTokenAllowsProject(ctx context.Context, st *store.Store, tokenID, projectID string) (bool, error) {
	row, err := st.Reader().GetAccessToken(ctx, tokenID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !row.ProjectScoped {
		return true, nil
	}
	if projectID == "" {
		return false, nil
	}
	ps, err := st.Reader().ListAccessTokenProjects(ctx, tokenID)
	if err != nil {
		return false, err
	}
	return slices.Contains(ps, projectID), nil
}

// RevokeAccessToken 吊销访问令牌并发布 ("token", id)。不存在回 404；已吊销时幂等，不重复写审计。
// actor 是发起方的简短描述（如 "web"、"assistant"），记进 token_revoked 审计的 detail。
func (s *Service) RevokeAccessToken(ctx context.Context, id string, actor string) error {
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		row, err := q.GetAccessToken(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return newErr(http.StatusNotFound, "not_found", "访问令牌不存在")
		}
		if err != nil {
			return err
		}
		now := time.Now()
		n, err := q.RevokeAccessToken(ctx, db.RevokeAccessTokenParams{RevokedAt: now.UnixMilli(), ID: id})
		if err != nil || n == 0 {
			return err
		}
		return insertAccessTokenAudit(ctx, q, now, AccessTokenAuditEntry{
			TokenID: id, TokenName: row.Name, Action: AuditTokenRevoked, Status: http.StatusNoContent, Detail: "by=" + actor,
		})
	})
	if err != nil {
		return err
	}
	s.revocations.publish(KindToken, id)
	return nil
}

// AuditAccessToken 写一条访问令牌审计；denied 经 last_denied_at 节流（每令牌每分钟最多一条）。
// 不随请求取消，失败只打日志。
func (s *Service) AuditAccessToken(ctx context.Context, e AccessTokenAuditEntry) {
	auditAccessToken(ctx, s.st, e)
}

func auditAccessToken(ctx context.Context, st *store.Store, e AccessTokenAuditEntry) {
	ctx = context.WithoutCancel(ctx)
	now := time.Now()
	if e.Action == AuditDenied {
		n, err := st.Q.MarkAccessTokenDenied(ctx, db.MarkAccessTokenDeniedParams{
			Now: now.UnixMilli(), ID: e.TokenID, Since: now.Add(-deniedAuditEvery).UnixMilli(),
		})
		if err != nil {
			slog.Warn("访问令牌审计节流失败", "token", e.TokenID, "err", err)
			return
		}
		if n == 0 {
			return
		}
	}
	if e.TokenName == "" {
		if row, err := st.Q.GetAccessToken(ctx, e.TokenID); err == nil {
			e.TokenName = row.Name
		}
	}
	if err := insertAccessTokenAudit(ctx, st.Q, now, e); err != nil {
		slog.Warn("写访问令牌审计失败", "token", e.TokenID, "action", e.Action, "err", err)
	}
}

func insertAccessTokenAudit(ctx context.Context, q *db.Queries, now time.Time, e AccessTokenAuditEntry) error {
	return q.InsertAccessTokenAudit(ctx, db.InsertAccessTokenAuditParams{
		At: now.UnixMilli(), TokenID: e.TokenID, TokenName: e.TokenName, Action: e.Action,
		ThreadID: nonEmpty(e.ThreadID), ProjectID: nonEmpty(e.ProjectID), Ip: e.IP, Status: int64(e.Status),
		Code: nonEmpty(e.Code), Detail: e.Detail, Ok: e.Code == "" && e.Status < http.StatusBadRequest,
	})
}

func nonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
