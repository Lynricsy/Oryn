package coord

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/gate"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 按 Bot 单独选模型。bots.model 是主人在 Bot 设置里的选择，NULL 时跟随通用设置（全局助手的模型）；主线正在用的模型是
// threads.model，页头临时换的也写在那里。选的模型后来用不了（模型目录里没有）时，主线改用通用设置的模型，恢复后换回来：
// 每次启动主线 agent、每次改全局 omp 配置或供应商登录变化时核对（settleBotModel）。

// modelCheckTimeout 是等模型目录的期限：目录通常有缓存，等不到就按可用处理，不耽误 Bot 启动。
const modelCheckTimeout = 5 * time.Second

// modelMissing 报告模型目录里确实没有 selector（"provider/id"）；没有目录、读不到时为 false。
func (s *Service) modelMissing(ctx context.Context, selector string) bool {
	if s.models == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, modelCheckTimeout)
	defer cancel()
	all, err := s.models.Models(ctx)
	if err != nil || len(all) == 0 {
		return false
	}
	return !slices.ContainsFunc(all, func(m ModelInfo) bool { return m.Provider+"/"+m.ID == selector })
}

// ownModel 返回主人给 Bot 单独选的、现在能用的模型；跟随通用设置或选的模型用不了时 ok 为假。
func (s *Service) ownModel(ctx context.Context, b db.Bot) (model string, ok bool) {
	if b.Model == nil || s.modelMissing(ctx, *b.Model) {
		return "", false
	}
	return *b.Model, true
}

// botDefaults 是 assistantDefaults 换上这个 Bot 单独选的模型。
func (s *Service) botDefaults(ctx context.Context, b db.Bot) (model, thinking string) {
	model, thinking = s.assistantDefaults(ctx)
	if own, ok := s.ownModel(ctx, b); ok {
		model = own
	}
	return model, thinking
}

// generalModel 是通用设置现在指的具体模型；没有显式选时取 config.yml 的 default 角色，解析不出为空。
func (s *Service) generalModel(ctx context.Context) string {
	if m, _ := s.assistantDefaults(ctx); m != "" {
		return m
	}
	if s.home == nil {
		return ""
	}
	raw, _, err := s.home.Get(agentcfg.ConfigFile)
	if err != nil {
		return ""
	}
	refs, err := gate.ResolveModels(raw, "default")
	if err != nil || len(refs) == 0 {
		return ""
	}
	return refs[0].Provider + "/" + refs[0].ID
}

// settleBotModel 让主线的模型与 Bot 单独选的一致：选的模型用不了时改用通用设置，能用了就从通用模型换回来。主人在页头
// 临时换成的别的模型不动。starting 为真表示主线的 agent 正要启动，新模型随这次启动生效。
func (s *Service) settleBotModel(ctx context.Context, b db.Bot, main db.Thread, starting bool) {
	if b.Model == nil {
		return
	}
	current := ""
	if main.Model != nil {
		current = *main.Model
	}
	var to string
	if _, ok := s.ownModel(ctx, b); !ok {
		if current != *b.Model {
			return
		}
		to, _ = s.assistantDefaults(ctx)
		slog.Warn("coord: Bot 单独选的模型用不了，主线改用通用设置", "bot", b.ID, "model", *b.Model)
	} else {
		if current == *b.Model || current != "" && current != s.generalModel(ctx) {
			return
		}
		to = *b.Model
	}
	s.setMainModel(ctx, main.ID, to, starting)
}

func (s *Service) setMainModel(ctx context.Context, threadID, model string, starting bool) {
	u := threads.CoordinatorModelUpdate{SetModel: true, Model: model, WillRestart: starting}
	if err := s.th.SyncCoordinatorModel(ctx, threadID, u); err != nil {
		slog.Warn("coord: 同步主线模型失败", "thread", threadID, "err", err)
	}
}

// OnModelsChanged 在全局 omp 配置（供应商、模型）写入后，在后台核对单独选了模型的 Bot。
func (s *Service) OnModelsChanged() {
	if s.models == nil {
		return
	}
	s.roomGo(func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		// 配置变了，目录要重跑一次 omp：先等它出来，再逐个核对
		if _, err := s.models.Models(ctx); err == nil {
			s.settleBotModels(ctx)
		}
	})
}

func (s *Service) settleBotModels(ctx context.Context) {
	rows, err := s.st.Q.ListMainThreads(ctx)
	if err != nil {
		slog.Warn("coord: 查询主线对话失败", "err", err)
		return
	}
	for _, row := range rows {
		if row.ArchivedAt != nil {
			continue
		}
		if b, err := s.bots.Get(ctx, mainBotID(row)); err == nil {
			s.settleBotModel(ctx, b, row, false)
		}
	}
}

// mainBotID 是主线所属的 Bot；早期的主线没有写，属于主 Bot。
func mainBotID(row db.Thread) string {
	if row.BotID == nil {
		return bots.PrimaryID
	}
	return *row.BotID
}

// BotModel 返回 Bot 单独选的模型与它现在能不能用（`GET bots/{id}/model`）；不存在 → not_found。
func (s *Service) BotModel(ctx context.Context, botID string) (apigen.BotModel, error) {
	b, err := s.botRow(ctx, botID)
	if err != nil {
		return apigen.BotModel{}, err
	}
	return s.botModelView(ctx, b), nil
}

func (s *Service) botModelView(ctx context.Context, b db.Bot) apigen.BotModel {
	var out apigen.BotModel
	out.General, _ = parseModelRef(s.generalModel(ctx))
	if b.Model != nil {
		out.Model, _ = parseModelRef(*b.Model)
		out.Unavailable = s.modelMissing(ctx, *b.Model)
	}
	return out
}

// SetBotModel 给 Bot 单独选模型（`PUT bots/{id}/model`）：ref 为 nil 回到跟随通用设置。主线随即切换（同改通用设置：正在跑的回合从下一次调用模型起换）；
// 已有的其他对话不切换（与改通用设置相同）。已归档 → bot_archived。
func (s *Service) SetBotModel(ctx context.Context, botID string, ref *apigen.ModelRef) (apigen.BotModel, error) {
	model, err := modelSelector(ref)
	if err != nil {
		return apigen.BotModel{}, err
	}
	b, err := s.botRow(ctx, botID)
	if err != nil {
		return apigen.BotModel{}, err
	}
	if b.ArchivedAt != nil {
		return apigen.BotModel{}, errf(CodeBotArchived, "bot %q is archived", botID)
	}
	if _, err := s.st.Q.SetBotModel(ctx, db.SetBotModelParams{Model: model, UpdatedAt: s.nowMs(), ID: b.ID}); err != nil {
		return apigen.BotModel{}, err
	}
	b.Model = model
	if b.ID == bots.PrimaryID {
		s.resetSpare(ctx)
	}
	if main, err := s.st.Q.GetMainThreadByBot(ctx, b.ID); err == nil {
		to, _ := s.botDefaults(ctx, b)
		s.setMainModel(ctx, main.ID, to, false)
	}
	return s.botModelView(ctx, b), nil
}

// modelSelector 校验并拼出 "provider/id"；nil 原样返回。
func modelSelector(ref *apigen.ModelRef) (*string, error) {
	if ref == nil {
		return nil, nil
	}
	p, id := strings.TrimSpace(ref.Provider), strings.TrimSpace(ref.ID)
	if p == "" || id == "" {
		return nil, errf(CodeInvalid, "model must have provider and id")
	}
	if strings.Contains(p, "/") {
		return nil, errf(CodeInvalid, "model provider must not contain '/'")
	}
	if utf8.RuneCountInString(p) > maxModelPart || utf8.RuneCountInString(id) > maxModelPart {
		return nil, errf(CodeInvalid, "model provider and id must be at most %d characters", maxModelPart)
	}
	return new(p + "/" + id), nil
}
