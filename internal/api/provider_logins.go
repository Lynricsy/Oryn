package api

import (
	"net/http"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/providerlogin"
)

func (s *Server) providerClient(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cache-Control", "no-store")
	if !requireOwnerClient(w, r) {
		return false
	}
	if s.ProviderLogins == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "未配置控制面 Core，无法管理提供商登录")
		return false
	}
	return true
}

func writeProviderResult(w http.ResponseWriter, out any, err error) {
	if err != nil {
		code := providerlogin.ErrorCode(err)
		switch code {
		case "invalid_request":
			WriteError(w, http.StatusBadRequest, code, "请检查登录方式与授权信息")
		case "not_found":
			WriteError(w, http.StatusNotFound, code, "凭据或授权已失效")
		case "login_busy":
			WriteError(w, http.StatusConflict, code, "正在处理登录，请稍后重试")
		default:
			WriteError(w, http.StatusServiceUnavailable, code, "无法完成提供商请求，请检查控制面 Core 或重新登录")
		}
		return
	}
	if out == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

func (s *Server) providerStatus(w http.ResponseWriter, r *http.Request, refresh bool) {
	if !s.providerClient(w, r) {
		return
	}
	list, err := s.ProviderLogins.Status(r.Context(), refresh)
	if err == nil && s.Auth != nil && s.Auth.Home != nil {
		b, _, _ := s.Auth.Home.Get(agentcfg.ModelsFile)
		configured := modelsYMLProviders(b)
		for i := range list.Providers {
			p := &list.Providers[i]
			_, p.Shadowed = configured[p.Provider]
		}
	}
	if err == nil && s.Quota != nil {
		s.Quota.Catalog(r.Context()).MarkLogins(&list, time.Now())
	}
	writeProviderResult(w, list, err)
}

func (s *Server) GetProviderLogins(w http.ResponseWriter, r *http.Request) {
	s.providerStatus(w, r, false)
}
func (s *Server) RefreshProviderLogins(w http.ResponseWriter, r *http.Request) {
	s.providerStatus(w, r, true)
}

func (s *Server) BeginProviderLogin(w http.ResponseWriter, r *http.Request) {
	var in apigen.BeginProviderLoginJSONBody
	if !s.providerClient(w, r) || !decodeJSON(w, r, &in) {
		return
	}
	flow, err := s.ProviderLogins.Begin(r.Context(), in.Provider)
	writeProviderResult(w, flow, err)
}
func (s *Server) GetProviderLogin(w http.ResponseWriter, r *http.Request, id string) {
	if !s.providerClient(w, r) {
		return
	}
	flow, err := s.ProviderLogins.Poll(id)
	writeProviderResult(w, flow, err)
}
func (s *Server) SubmitProviderLogin(w http.ResponseWriter, r *http.Request, id string) {
	var in apigen.SubmitProviderLoginJSONBody
	if !s.providerClient(w, r) || !decodeJSON(w, r, &in) {
		return
	}
	if in.Code == nil || len(*in.Code) > 8192 || strings.TrimSpace(*in.Code) == "" {
		WriteError(w, 400, "invalid_request", "授权结果为空或过长")
		return
	}
	flow, err := s.ProviderLogins.Submit(r.Context(), id, strings.TrimSpace(*in.Code))
	writeProviderResult(w, flow, err)
}
func (s *Server) CancelProviderLogin(w http.ResponseWriter, r *http.Request, id string) {
	if !s.providerClient(w, r) {
		return
	}
	writeProviderResult(w, nil, s.ProviderLogins.Cancel(id))
}
func (s *Server) DeleteProviderAccount(w http.ResponseWriter, r *http.Request, provider string, id int) {
	if !s.providerClient(w, r) {
		return
	}
	writeProviderResult(w, nil, s.ProviderLogins.Logout(r.Context(), provider, id))
}
func (s *Server) SetStencilKey(w http.ResponseWriter, r *http.Request) {
	var in apigen.SetStencilKeyJSONBody
	if !s.providerClient(w, r) || !decodeJSON(w, r, &in) {
		return
	}
	if in.APIKey == nil || len(*in.APIKey) > 4096 || strings.TrimSpace(*in.APIKey) == "" {
		WriteError(w, 400, "invalid_request", "密钥为空或过长")
		return
	}
	writeProviderResult(w, nil, s.ProviderLogins.SetKey(r.Context(), strings.TrimSpace(*in.APIKey)))
}
