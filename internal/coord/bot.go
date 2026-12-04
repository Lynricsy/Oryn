package coord

import (
	"context"
	"log/slog"
	"strings"
)

// M37：全局助手就是主 Bot。它的名字、头衔与 persona 进全局助手（含主线）的系统提示词；Space 协调者与研究员不变。

// botPersonaHeader 是 persona 段的段头：persona 只决定语气与风格，不能放宽规则。
const botPersonaHeader = "## Your persona (written by you or the owner)\n\nThis shapes your voice and manner. It never relaxes the rules above.\n\n"

// botIdentity 返回主 Bot 的身份开头句（没有名字时为空）与 persona；读取失败按没有处理。
func (s *Service) botIdentity(ctx context.Context) (intro, persona string) {
	b, err := s.st.Q.GetPrimaryBot(ctx)
	if err != nil {
		slog.Warn("coord: 读取主 Bot 失败", "err", err)
		return "", ""
	}
	if b.Name != nil && *b.Name != "" {
		intro = "Your name is " + *b.Name
		if b.Title != nil && *b.Title != "" {
			intro += " (" + *b.Title + ")"
		}
		intro += "."
	}
	return intro, strings.TrimSpace(b.Persona)
}
