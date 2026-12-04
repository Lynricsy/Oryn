// Package bots 管理 Bot（M37）：B1 只有一个主 Bot，即全局助手；主线是它的唯一持久对话。
// REST 与全局助手的自管理工具都经这里读写主 Bot 的身份，写入后通知客户端刷新。
package bots

import (
	"context"
	"time"

	"github.com/Lynricsy/Oryn/internal/identity"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// Config 是 Service 的可选参数。
type Config struct {
	// Now 缺省 time.Now。
	Now func() time.Time
	// IdentityChanged 在主 Bot 的身份写入后调用（广播 assistant.identity.changed）；nil = 不通知。
	IdentityChanged func()
	// SkillsChanged 在主 Bot 的技能写入或删除后调用（让助手对话下次启动时带上新技能）；nil = 不通知。
	SkillsChanged func()
}

// Service 读写 Bot。
type Service struct {
	cfg Config
	st  *store.Store
}

// New 构造 Service。
func New(cfg Config, st *store.Store) *Service {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Service{cfg: cfg, st: st}
}

// Primary 返回主 Bot（迁移保证恰有一行）。
func (s *Service) Primary(ctx context.Context) (db.Bot, error) {
	return s.st.Q.GetPrimaryBot(ctx)
}

// Profile 返回 Bot 的身份。
func Profile(b db.Bot) identity.Profile {
	return identity.Profile{Name: b.Name, Title: b.Title, Persona: b.Persona, AvatarIcon: b.AvatarIcon, AvatarImage: b.AvatarImage}
}

// SetPrimaryIdentity 校验并整体替换主 Bot 的身份，返回规范化后的值。
func (s *Service) SetPrimaryIdentity(ctx context.Context, p identity.Profile) (identity.Profile, error) {
	p, err := p.Normalize()
	if err != nil {
		return identity.Profile{}, err
	}
	b, err := s.Primary(ctx)
	if err != nil {
		return identity.Profile{}, err
	}
	if err := s.st.Q.UpdateBotIdentity(ctx, db.UpdateBotIdentityParams{
		ID: b.ID, Name: p.Name, Title: p.Title, Persona: p.Persona, AvatarIcon: p.AvatarIcon, AvatarImage: p.AvatarImage,
		UpdatedAt: s.cfg.Now().UnixMilli(),
	}); err != nil {
		return identity.Profile{}, err
	}
	if s.cfg.IdentityChanged != nil {
		s.cfg.IdentityChanged()
	}
	return p, nil
}
