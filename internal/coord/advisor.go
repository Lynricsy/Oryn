package coord

import (
	"context"
	"errors"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 按 Bot 开关顾问（omp advisor：第二个模型旁听每个回合并插入建议）。bots.advisor 为 NULL 时跟随全局 config.yml 的
// advisor.enabled（协调宿主拿到的就是这份 config.yml，Core 的 RPC 中立默认只在没有任何层配置时才生效）；主人设过时，这个 Bot
// 的对话启动后以 set_setting（scope runtime）覆盖，只作用于这个进程、不写回 config.yml（见 threads.AgentProfile.Advisor）。

// CodeBotArchived 是改已归档 Bot 的设置时的错误码。
const CodeBotArchived = "bot_archived"

// globalAdvisor 读全局 omp-home/config.yml 的顾问设置（读取失败按缺省：关、无模型）。
func (s *Service) globalAdvisor() agentcfg.AdvisorSettings {
	var b []byte
	if s.home != nil {
		if raw, _, err := s.home.Get(agentcfg.ConfigFile); err == nil {
			b = raw
		}
	}
	return agentcfg.ParseAdvisor(b)
}

// botAdvisorOverride 是 Bot 行上的顾问开关：nil = 跟随全局。
func botAdvisorOverride(b db.Bot) *bool {
	if b.Advisor == nil {
		return nil
	}
	return new(*b.Advisor == 1)
}

// advisorView 按 Bot 行与全局设置拼出 BotAdvisor。
func (s *Service) advisorView(b db.Bot) apigen.BotAdvisor {
	g := s.globalAdvisor()
	out := apigen.BotAdvisor{On: g.Enabled, Global: g.Enabled}
	if v := botAdvisorOverride(b); v != nil {
		out.On, out.Custom = *v, new(true)
	}
	if g.Model != "" {
		out.Model = &g.Model
	}
	return out
}

// BotAdvisor 返回 Bot 的顾问开关（`GET bots/{id}/advisor`）；不存在 → not_found。
func (s *Service) BotAdvisor(ctx context.Context, botID string) (apigen.BotAdvisor, error) {
	b, err := s.botRow(ctx, botID)
	if err != nil {
		return apigen.BotAdvisor{}, err
	}
	return s.advisorView(b), nil
}

// SetBotAdvisor 开关 Bot 的顾问（`PUT bots/{id}/advisor`）：on 为 nil 回到跟随全局。值变了时这个 Bot 的对话在静止后重启，
// 下次启动带上新的覆盖。已归档 → bot_archived。
func (s *Service) SetBotAdvisor(ctx context.Context, botID string, on *bool) (apigen.BotAdvisor, error) {
	b, err := s.botRow(ctx, botID)
	if err != nil {
		return apigen.BotAdvisor{}, err
	}
	if b.ArchivedAt != nil {
		return apigen.BotAdvisor{}, errf(CodeBotArchived, "bot %q is archived", botID)
	}
	var v *int64
	if on != nil {
		v = new(int64(0))
		if *on {
			*v = 1
		}
	}
	same := (v == nil) == (b.Advisor == nil) && (v == nil || *v == *b.Advisor)
	if !same {
		if _, err := s.st.Q.SetBotAdvisor(ctx, db.SetBotAdvisorParams{Advisor: v, UpdatedAt: s.nowMs(), ID: b.ID}); err != nil {
			return apigen.BotAdvisor{}, err
		}
		b.Advisor = v
		s.OnBotChanged(ctx, b.ID)
	}
	return s.advisorView(b), nil
}

// botRow 读 Bot 行（含已归档的）；不存在 → not_found。
func (s *Service) botRow(ctx context.Context, botID string) (db.Bot, error) {
	b, err := s.bots.Get(ctx, botID)
	if errors.Is(err, bots.ErrNotFound) {
		return db.Bot{}, errf(CodeNotFound, "no bot %q", botID)
	}
	return b, err
}
