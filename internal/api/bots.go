package api

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/bots/importer"
	"github.com/Lynricsy/Oryn/internal/identity"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// Bot 资源（M44）：主人在设置里列出、新建、归档与取消归档专职 Bot，按 Bot 改身份、备忘，看与删技能。
// 旧的单例路径（settings/assistant-identity、assistant/main/notes、assistant/skills*）仍是主 Bot 的别名。
// 助手经 oryn 工具只能读；写操作走它自己的工具（见 coord 的 apiPolicy）。

// ListBots 对应 `GET bots?archived=`。
func (s *Server) ListBots(w http.ResponseWriter, r *http.Request, params apigen.ListBotsParams) {
	svc, ok := s.botsSvc(w)
	if !ok {
		return
	}
	rows, err := svc.List(r.Context(), params.Archived != nil && *params.Archived)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	out := apigen.BotList{Bots: make([]apigen.Bot, 0, len(rows))}
	for _, b := range rows {
		out.Bots = append(out.Bots, s.botJSON(r.Context(), b))
	}
	WriteJSON(w, http.StatusOK, out)
}

// CreateBot 对应 `POST bots`：主人新建专职 Bot，并（协调服务在时）确保它的主线（与 create_bot 同一入口）；超过 20 个
// 未归档的专职 Bot 时照建，响应带 warning。
func (s *Server) CreateBot(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.botsSvc(w)
	if !ok {
		return
	}
	var req apigen.BotCreate
	if !decodeJSON(w, r, &req) {
		return
	}
	// M49：主人在 Web 新建的 Bot 带首轮（create_bot 工具不带）
	p := bots.CreateParams{Name: &req.Name, Title: req.Title, AvatarIcon: req.AvatarIcon, AvatarImage: req.AvatarImage,
		AvatarCharacter: req.AvatarCharacter,
		CreatedBy:       bots.CreatedByOwner, FirstRun: true}
	if req.Duties != nil {
		p.Duties = *req.Duties
	}
	if req.Persona != nil {
		p.Persona = *req.Persona
	}
	var c bots.Created
	var err error
	if s.Coord != nil && s.Coord.Service != nil {
		c, _, err = s.Coord.Service.CreateBot(r.Context(), p)
	} else {
		c, err = svc.Create(r.Context(), p)
	}
	if err != nil {
		writeBotErr(w, r, err)
		return
	}
	out := apigen.BotCreated{Bot: s.botJSON(r.Context(), c.Bot)}
	if c.Crowded() {
		msg := fmt.Sprintf("已有 %d 个未归档的专职 Bot，超过建议的 %d 个；不再用的可以归档", c.Active, bots.MaxSpecialBots)
		out.Warning = &msg
	}
	WriteJSON(w, http.StatusCreated, out)
}

// GetBot 对应 `GET bots/{id}`。
func (s *Server) GetBot(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath) {
	if _, b, ok := s.botByID(w, r, id); ok {
		WriteJSON(w, http.StatusOK, s.botJSON(r.Context(), b))
	}
}

// PutBotIdentity 对应 `PUT bots/{id}/identity`：字段与校验同 PutAssistantIdentity，写入后广播带 botId 的
// assistant.identity.changed。
func (s *Server) PutBotIdentity(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath) {
	svc, ok := s.botsSvc(w)
	if !ok {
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
	if _, err := svc.SetIdentity(r.Context(), id, p); err != nil {
		writeBotErr(w, r, err)
		return
	}
	if _, b, ok := s.botByID(w, r, id); ok {
		WriteJSON(w, http.StatusOK, s.botJSON(r.Context(), b))
	}
}

// ArchiveBot 对应 `POST bots/{id}/archive`：主 Bot → 400。
func (s *Server) ArchiveBot(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath) {
	s.setBotArchived(w, r, id, (*bots.Service).Archive)
}

// UnarchiveBot 对应 `POST bots/{id}/unarchive`：主 Bot → 400。
func (s *Server) UnarchiveBot(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath) {
	s.setBotArchived(w, r, id, (*bots.Service).Unarchive)
}

func (s *Server) setBotArchived(w http.ResponseWriter, r *http.Request, id string, op func(*bots.Service, context.Context, string) (db.Bot, error)) {
	svc, ok := s.botsSvc(w)
	if !ok {
		return
	}
	b, err := op(svc, r.Context(), id)
	if err != nil {
		writeBotErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, s.botJSON(r.Context(), b))
}

// GetBotNotes 对应 `GET bots/{id}/notes`。
func (s *Server) GetBotNotes(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath) {
	svc, ok := s.botsSvc(w)
	if !ok {
		return
	}
	n, err := svc.Notes(r.Context(), id)
	if err != nil {
		writeBotErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.AssistantNotes{Text: n.Text, UpdatedAt: n.UpdatedAt})
}

// PutBotNotes 对应 `PUT bots/{id}/notes`：整体改写，上限 1500 字（超出 400 `invalid_request`）。
func (s *Server) PutBotNotes(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath) {
	svc, ok := s.botsSvc(w)
	if !ok {
		return
	}
	var in apigen.AssistantNotes
	if !decodeJSON(w, r, &in) {
		return
	}
	n, err := svc.SetNotes(r.Context(), id, in.Text, bots.NotesByOwner, "")
	if err != nil {
		writeBotErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.AssistantNotes{Text: n.Text, UpdatedAt: n.UpdatedAt})
}

// ListSkillsOfBot 对应 `GET bots/{id}/skills`。
func (s *Server) ListSkillsOfBot(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath) {
	if svc, b, ok := s.botByID(w, r, id); ok {
		listSkills(w, r, svc, b.ID)
	}
}

// GetSkillOfBot 对应 `GET bots/{id}/skills/{name}?version=`。
func (s *Server) GetSkillOfBot(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath, name string, params apigen.GetSkillOfBotParams) {
	if svc, b, ok := s.botByID(w, r, id); ok {
		getSkill(w, r, svc, b.ID, name, params.Version)
	}
}

// DeleteSkillOfBot 对应 `DELETE bots/{id}/skills/{name}`。
func (s *Server) DeleteSkillOfBot(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath, name string) {
	if svc, b, ok := s.botByID(w, r, id); ok {
		deleteSkill(w, r, svc, b.ID, name)
	}
}

// botsSvc 取 Bot 服务；未启用时已写出 501。
func (s *Server) botsSvc(w http.ResponseWriter) (*bots.Service, bool) {
	if s.Bots == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "Bot 服务未启用")
		return nil, false
	}
	return s.Bots.Service, true
}

// botByID 取 Bot 服务与一个 Bot；服务未启用（501）、不存在（404）或读取失败时已写出响应。
func (s *Server) botByID(w http.ResponseWriter, r *http.Request, id string) (*bots.Service, db.Bot, bool) {
	svc, ok := s.botsSvc(w)
	if !ok {
		return nil, db.Bot{}, false
	}
	b, err := svc.Get(r.Context(), id)
	if err != nil {
		writeBotErr(w, r, err)
		return nil, db.Bot{}, false
	}
	return svc, b, true
}

// botJSON 转成 API 形状；首轮还没结束的 Bot 经导入台账带上模板的上手说明（M49；读失败只记日志、不带）。
func (s *Server) botJSON(ctx context.Context, b db.Bot) apigen.Bot {
	b = bots.WithDefaultAvatar(b)
	out := apigen.Bot{
		ID: b.ID, ShortID: bots.ShortID(b), IsPrimary: bots.IsPrimary(b), CreatedBy: b.CreatedBy,
		ComputerBinding: b.ComputerBinding, Name: nonEmpty(b.Name), Title: nonEmpty(b.Title),
		AvatarIcon: nonEmpty(b.AvatarIcon), AvatarImage: nonEmpty(b.AvatarImage),
		AvatarCharacter: nonEmpty(b.AvatarCharacter), ArchivedAt: b.ArchivedAt, CreatedAt: b.CreatedAt,
	}
	if b.Duties != "" {
		out.Duties = &b.Duties
	}
	if b.Persona != "" {
		out.Persona = &b.Persona
	}
	if b.FirstRun == 1 {
		out.FirstRun = new(true)
		if s.Store != nil {
			o, err := importer.BotOnboarding(ctx, s.Store.Q, b.ID)
			if err != nil {
				slog.Warn("api: 读取 Bot 的模板上手说明失败", "bot", b.ID, "err", err)
			}
			out.Onboarding = o.API()
		}
	}
	return out
}
