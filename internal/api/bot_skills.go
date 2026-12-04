package api

import (
	"errors"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// Bot 自己写的技能（M41 D4）：设置页列出、查看、看历史版本、删除。写入只经全局助手的 write_skill。
// `assistant/skills*` 是主 Bot 的别名，`bots/{id}/skills*`（M44）按 Bot，两者共用下面的实现。

// ListBotSkills 对应 `GET assistant/skills`。
func (s *Server) ListBotSkills(w http.ResponseWriter, r *http.Request) {
	if svc, b, ok := s.primaryBot(w, r); ok {
		listSkills(w, r, svc, b.ID)
	}
}

// GetBotSkill 对应 `GET assistant/skills/{name}?version=`。
func (s *Server) GetBotSkill(w http.ResponseWriter, r *http.Request, name string, params apigen.GetBotSkillParams) {
	if svc, b, ok := s.primaryBot(w, r); ok {
		getSkill(w, r, svc, b.ID, name, params.Version)
	}
}

// DeleteBotSkill 对应 `DELETE assistant/skills/{name}`。
func (s *Server) DeleteBotSkill(w http.ResponseWriter, r *http.Request, name string) {
	if svc, b, ok := s.primaryBot(w, r); ok {
		deleteSkill(w, r, svc, b.ID, name)
	}
}

// listSkills 写出 Bot 的现行技能列表。
func listSkills(w http.ResponseWriter, r *http.Request, svc *bots.Service, botID string) {
	rows, err := svc.Skills(r.Context(), botID)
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

// getSkill 写出技能的一版（version 为 nil = 现行版本）与全部保留版本。
func getSkill(w http.ResponseWriter, r *http.Request, svc *bots.Service, botID, name string, version *int64) {
	var v int64
	if version != nil {
		v = *version
	}
	sk, err := svc.SkillVersion(r.Context(), botID, name, v)
	if err != nil {
		writeBotErr(w, r, err)
		return
	}
	vs, err := svc.SkillVersions(r.Context(), botID, name)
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

// deleteSkill 给技能写墓碑版（主人操作）。
func deleteSkill(w http.ResponseWriter, r *http.Request, svc *bots.Service, botID, name string) {
	if err := svc.DeleteSkill(r.Context(), botID, name, bots.ByOwner); err != nil {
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

// writeBotErr 把技能或 Bot 不存在映射为 404、主 Bot 不能归档映射为 400，校验错误按 identityErr。
func writeBotErr(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, bots.ErrSkillNotFound):
		WriteError(w, http.StatusNotFound, "not_found", "技能不存在")
	case errors.Is(err, bots.ErrNotFound):
		WriteError(w, http.StatusNotFound, "not_found", "Bot 不存在")
	case errors.Is(err, bots.ErrPrimary):
		WriteError(w, http.StatusBadRequest, "invalid_request", "主 Bot 不能归档")
	default:
		writeErr(w, r, identityErr(err))
	}
}

func botSkillSummary(sk db.BotSkill) apigen.BotSkillSummary {
	return apigen.BotSkillSummary{
		Name: sk.Name, Version: sk.Version, Description: sk.Description, CreatedBy: apigen.BotSkillSummaryCreatedBy(sk.CreatedBy),
		CreatedAt: sk.CreatedAt, Deleted: sk.Content == "",
	}
}
