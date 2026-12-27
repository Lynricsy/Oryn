package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/identity"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 身份有三组：owner 表上的全局 agent（名字 + 头像）与用户（只有头像），以及主 Bot（M41：全局助手的名字、头衔、
// persona、头像，原始值，回落由客户端做）。校验都在 internal/identity。

// saveAvatar 把规范化后的头像写入某一组列，返回受影响行数（0 = 尚无所有者）。
type saveAvatar func(ctx context.Context, icon, image *string) (int64, error)

// saveIdentity 把规范化后的名字与头像写入某一组列，返回受影响行数（0 = 尚无所有者）。
type saveIdentity func(ctx context.Context, name, icon, image *string) (int64, error)

// GetAgentIdentity 返回全局 agent 身份；尚未初始化所有者时视为默认。
func (s *Server) GetAgentIdentity(w http.ResponseWriter, r *http.Request) {
	row, err := s.Store.Q.GetOwnerAgentIdentity(r.Context())
	writeIdentity(w, r, row.AgentName, row.AgentAvatarIcon, row.AgentAvatarImage, err)
}

// PutAgentIdentity 整体替换全局 agent 身份：省略或空串的字段即清除，全都空 = 恢复默认。
func (s *Server) PutAgentIdentity(w http.ResponseWriter, r *http.Request) {
	putIdentity(w, r, func(ctx context.Context, name, icon, image *string) (int64, error) {
		return s.Store.Q.SetOwnerAgentIdentity(ctx, db.SetOwnerAgentIdentityParams{
			AgentName: name, AgentAvatarIcon: icon, AgentAvatarImage: image,
		})
	})
}

// GetAssistantIdentity 返回全局助手（主 Bot，M41）身份的原始值（名字省略 = 由客户端回落；没设过头像时补上缺省角色）。
func (s *Server) GetAssistantIdentity(w http.ResponseWriter, r *http.Request) {
	if s.Bots == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "Bot 服务未启用")
		return
	}
	b, err := s.Bots.Service.Primary(r.Context())
	if err != nil {
		writeErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, assistantIdentityJSON(bots.Profile(b)))
}

// PutAssistantIdentity 整体替换主 Bot 的身份（省略的字段即清除）；写入后广播 assistant.identity.changed。
func (s *Server) PutAssistantIdentity(w http.ResponseWriter, r *http.Request) {
	if s.Bots == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "Bot 服务未启用")
		return
	}
	var req apigen.AssistantIdentity
	if !decodeJSON(w, r, &req) {
		return
	}
	p := identity.Profile{Name: req.Name, Title: req.Title, AvatarIcon: req.AvatarIcon, AvatarImage: req.AvatarImage, AvatarCharacter: req.AvatarCharacter}
	if req.Duties != nil {
		p.Duties = *req.Duties
	}
	if req.Persona != nil {
		p.Persona = *req.Persona
	}
	out, err := s.Bots.Service.SetPrimaryIdentity(r.Context(), p)
	if err != nil {
		writeErr(w, r, identityErr(err))
		return
	}
	WriteJSON(w, http.StatusOK, assistantIdentityJSON(out))
}

func assistantIdentityJSON(p identity.Profile) apigen.AssistantIdentity {
	p = p.WithDefaultAvatar()
	out := apigen.AssistantIdentity{Name: nonEmpty(p.Name), Title: nonEmpty(p.Title), AvatarIcon: nonEmpty(p.AvatarIcon), AvatarImage: nonEmpty(p.AvatarImage),
		AvatarCharacter: nonEmpty(p.AvatarCharacter)}
	if p.Duties != "" {
		out.Duties = &p.Duties
	}
	if p.Persona != "" {
		out.Persona = &p.Persona
	}
	return out
}

// GetUserIdentity 返回用户头像；尚未初始化所有者时视为默认。
func (s *Server) GetUserIdentity(w http.ResponseWriter, r *http.Request) {
	row, err := s.Store.Q.GetOwnerUserIdentity(r.Context())
	writeAvatar(w, r, row.UserAvatarIcon, row.UserAvatarImage, err)
}

// PutUserIdentity 整体替换用户头像：省略或空串的字段即清除，两者都空 = 恢复默认。
func (s *Server) PutUserIdentity(w http.ResponseWriter, r *http.Request) {
	putAvatar(w, r, func(ctx context.Context, icon, image *string) (int64, error) {
		return s.Store.Q.SetOwnerUserIdentity(ctx, db.SetOwnerUserIdentityParams{UserAvatarIcon: icon, UserAvatarImage: image})
	})
}

// nonEmpty 把空串视为未设置。
func nonEmpty(p *string) *string {
	if p == nil || *p == "" {
		return nil
	}
	return p
}

func avatarJSON(icon, image *string) apigen.AvatarIdentity {
	return apigen.AvatarIdentity{AvatarIcon: nonEmpty(icon), AvatarImage: nonEmpty(image)}
}

func identityJSON(name, icon, image *string) apigen.AgentIdentity {
	return apigen.AgentIdentity{Name: nonEmpty(name), AvatarIcon: nonEmpty(icon), AvatarImage: nonEmpty(image)}
}

// writeAvatar 输出读取结果；没有所有者行（sql.ErrNoRows）按默认处理。
func writeAvatar(w http.ResponseWriter, r *http.Request, icon, image *string, err error) {
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		writeErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, avatarJSON(icon, image))
}

// writeIdentity 同 writeAvatar，多一个名字。
func writeIdentity(w http.ResponseWriter, r *http.Request, name, icon, image *string, err error) {
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		writeErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, identityJSON(name, icon, image))
}

func putAvatar(w http.ResponseWriter, r *http.Request, save saveAvatar) {
	var req apigen.AvatarIdentity
	if !decodeJSON(w, r, &req) {
		return
	}
	icon, image, err := validAvatar(req.AvatarIcon, req.AvatarImage)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	n, err := save(r.Context(), icon, image)
	if !savedOwner(w, r, n, err) {
		return
	}
	WriteJSON(w, http.StatusOK, avatarJSON(icon, image))
}

func putIdentity(w http.ResponseWriter, r *http.Request, save saveIdentity) {
	var req apigen.AgentIdentity
	if !decodeJSON(w, r, &req) {
		return
	}
	name, err := validIdentityName(req.Name)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	icon, image, err := validAvatar(req.AvatarIcon, req.AvatarImage)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	n, err := save(r.Context(), name, icon, image)
	if !savedOwner(w, r, n, err) {
		return
	}
	WriteJSON(w, http.StatusOK, identityJSON(name, icon, image))
}

// savedOwner 处理写 owner 行的结果：出错或没有所有者行（409）时已写出响应并返回 false。
func savedOwner(w http.ResponseWriter, r *http.Request, n int64, err error) bool {
	if err != nil {
		writeErr(w, r, err)
		return false
	}
	if n == 0 {
		WriteError(w, http.StatusConflict, "conflict", "尚未完成初始化（没有所有者）")
		return false
	}
	return true
}

// identityErr 把 identity 的校验错误映射为 HTTP 错误（too_large → 413，其余 400）。
func identityErr(err error) error {
	var ie *identity.Error
	if !errors.As(err, &ie) {
		return err
	}
	if ie.Code == identity.CodeTooLarge {
		return &statusError{http.StatusRequestEntityTooLarge, ie.Code, ie.Message}
	}
	return &statusError{http.StatusBadRequest, ie.Code, ie.Message}
}

// validIdentityName 见 identity.Name。
func validIdentityName(p *string) (*string, error) {
	v, err := identity.Name(p)
	return v, identityErr(err)
}

// validAvatar 见 identity.Avatar。
func validAvatar(iconIn, imageIn *string) (icon, image *string, err error) {
	icon, image, err = identity.Avatar(iconIn, imageIn)
	return icon, image, identityErr(err)
}
