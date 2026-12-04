package api

import (
	"errors"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 主 Bot 自己写的技能（M41 D4）：设置页列出、查看、看历史版本、删除。写入只经全局助手的 write_skill。

// ListBotSkills 对应 `GET assistant/skills`。
func (s *Server) ListBotSkills(w http.ResponseWriter, r *http.Request) {
	svc, b, ok := s.primaryBot(w, r)
	if !ok {
		return
	}
	rows, err := svc.Skills(r.Context(), b.ID)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	out := apigen.BotSkillList{Skills: make([]apigen.BotSkillSummary, 0, len(rows))}
	for _, sk := range rows {
		out.Skills = append(out.Skills, botSkillSummary(sk))
	}
	WriteJSON(w, http.StatusOK, out)
}

// GetBotSkill 对应 `GET assistant/skills/{name}?version=`。
func (s *Server) GetBotSkill(w http.ResponseWriter, r *http.Request, name string, params apigen.GetBotSkillParams) {
	svc, b, ok := s.primaryBot(w, r)
	if !ok {
		return
	}
	var version int64
	if params.Version != nil {
		version = *params.Version
	}
	sk, err := svc.SkillVersion(r.Context(), b.ID, name, version)
	if err != nil {
		writeBotErr(w, r, err)
		return
	}
	vs, err := svc.SkillVersions(r.Context(), b.ID, name)
	if err != nil {
		writeBotErr(w, r, err)
		return
	}
	out := apigen.BotSkillDetail{Skill: botSkillSummary(sk), Content: sk.Content, Versions: make([]apigen.BotSkillSummary, 0, len(vs))}
	for _, v := range vs {
		out.Versions = append(out.Versions, botSkillSummary(v))
	}
	WriteJSON(w, http.StatusOK, out)
}

// DeleteBotSkill 对应 `DELETE assistant/skills/{name}`。
func (s *Server) DeleteBotSkill(w http.ResponseWriter, r *http.Request, name string) {
	svc, b, ok := s.primaryBot(w, r)
	if !ok {
		return
	}
	if err := svc.DeleteSkill(r.Context(), b.ID, name, bots.ByOwner); err != nil {
		writeBotErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// primaryBot 取 Bot 服务与主 Bot；服务未启用（501）或读取失败时已写出响应。
func (s *Server) primaryBot(w http.ResponseWriter, r *http.Request) (*bots.Service, db.Bot, bool) {
	if s.Bots == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "Bot 服务未启用")
		return nil, db.Bot{}, false
	}
	b, err := s.Bots.Service.Primary(r.Context())
	if err != nil {
		writeErr(w, r, err)
		return nil, db.Bot{}, false
	}
	return s.Bots.Service, b, true
}

// writeBotErr 把技能不存在映射为 404，校验错误按 identityErr。
func writeBotErr(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, bots.ErrSkillNotFound) {
		WriteError(w, http.StatusNotFound, "not_found", "技能不存在")
		return
	}
	writeErr(w, r, identityErr(err))
}

func botSkillSummary(sk db.BotSkill) apigen.BotSkillSummary {
	return apigen.BotSkillSummary{
		Name: sk.Name, Version: sk.Version, Description: sk.Description, CreatedBy: apigen.BotSkillSummaryCreatedBy(sk.CreatedBy),
		CreatedAt: sk.CreatedAt, Deleted: sk.Content == "",
	}
}
