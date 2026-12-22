package api

import (
	"errors"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/secrets"
)

// 对话密钥（/chat-secrets）：主人在输入框里粘贴的凭据。明文只经 POST 进控制面、加密保存，从不返回；
// 消息里写作 @s:<id>，线程服务在写给 agent 之前向 Core 注册真值（threads.ChatSecrets）。

// chatSecretJSON 映射元数据（不含值）。
func chatSecretJSON(m secrets.ChatMeta) apigen.ChatSecret {
	out := apigen.ChatSecret{
		ID: m.ID, Scope: apigen.ChatSecretScope(m.Scope), Length: int(m.Length), CreatedAt: m.CreatedAt, UpdatedAt: m.UpdatedAt,
		Unreadable: unreadable(m.Unreadable),
	}
	if m.ProjectID != "" {
		out.ProjectID = &m.ProjectID
	}
	if m.ThreadID != "" {
		out.ThreadID = &m.ThreadID
	}
	if m.Label != "" {
		out.Label = &m.Label
	}
	return out
}

func strVal(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// ListChatSecrets 列出命名的对话密钥（全局，加上给定项目的项目密钥；按更新时间降序）。
func (s *Server) ListChatSecrets(w http.ResponseWriter, r *http.Request, params apigen.ListChatSecretsParams) {
	ms, err := s.Auth.ChatSecrets.ListNamed(r.Context(), strVal(params.ProjectID))
	if err != nil {
		writeErr(w, r, err)
		return
	}
	out := apigen.ChatSecretList{Secrets: make([]apigen.ChatSecret, 0, len(ms))}
	for _, m := range ms {
		out.Secrets = append(out.Secrets, chatSecretJSON(m))
	}
	WriteJSON(w, http.StatusOK, out)
}

// CreateChatSecret 保存一个对话密钥，或返回同值的已有密钥（reused）。
func (s *Server) CreateChatSecret(w http.ResponseWriter, r *http.Request) {
	var req apigen.ChatSecretCreate
	if !decodeJSON(w, r, &req) {
		return
	}
	in := secrets.ChatCreate{
		Value: req.Value, Name: strVal(req.Name), ProjectID: strVal(req.ProjectID), ThreadID: strVal(req.ThreadID),
		Label: strVal(req.Label), Overwrite: req.Overwrite != nil && *req.Overwrite,
	}
	if req.Scope != nil {
		in.Scope = string(*req.Scope)
	}
	m, reused, err := s.Auth.ChatSecrets.Create(r.Context(), in)
	switch {
	case errors.Is(err, secrets.ErrChatInvalid):
		WriteError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	case errors.Is(err, secrets.ErrChatExists):
		WriteError(w, http.StatusConflict, "chat_secret_exists", "同名的对话密钥已存在且值不同")
		return
	case errors.Is(err, secrets.ErrNoProject):
		WriteError(w, http.StatusNotFound, "not_found", "项目不存在")
		return
	case errors.Is(err, secrets.ErrNoThread):
		WriteError(w, http.StatusNotFound, "not_found", "线程不存在")
		return
	case err != nil:
		writeErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusCreated, apigen.ChatSecretCreated{Secret: chatSecretJSON(m), Reused: reused})
}

// DeleteChatSecret 删除一个对话密钥（scope 缺省 global；project 须带 projectId），并让引用过它、agent 在线的线程注销它。
func (s *Server) DeleteChatSecret(w http.ResponseWriter, r *http.Request, id apigen.ChatSecretID, params apigen.DeleteChatSecretParams) {
	scope := apigen.ChatSecretScopeGlobal
	if params.Scope != nil {
		scope = *params.Scope
	}
	if !scope.Valid() {
		WriteError(w, http.StatusBadRequest, "invalid_request", "scope 必须是 thread、global 或 project")
		return
	}
	projectID := strVal(params.ProjectID)
	if scope == apigen.ChatSecretScopeProject && projectID == "" {
		WriteError(w, http.StatusBadRequest, "invalid_request", "project 作用域必须给 projectId")
		return
	}
	ok, revoked, err := s.Auth.ChatSecrets.Delete(r.Context(), string(scope), projectID, id)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	if !ok {
		WriteError(w, http.StatusNotFound, "not_found", "对话密钥不存在")
		return
	}
	if len(revoked) > 0 && s.Threads != nil && s.Threads.Service != nil {
		s.Threads.Service.RevokeChatSecret(id, revoked)
	}
	w.WriteHeader(http.StatusNoContent)
}
