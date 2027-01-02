package api

import (
	"net/http"
	"strings"

	"github.com/Lynricsy/Oryn/internal/agy/agyapi"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/quota"
)

// M50：Antigravity 订阅模型供应商的设置、登录与额度。处理器只依赖 agyapi 的 Service 契约，网关（internal/agy）实现它。
// 改设置、登录、提交授权码只接受主人的网页会话或设备（requireOwnerClient）；授权码只交给 Service，不进日志与任何响应。

// maxAntigravityCode 是授权码的长度上限（与规格的 maxLength 一致）。
const maxAntigravityCode = 4096

// AntigravityDeps 是 Antigravity 接口的依赖。
type AntigravityDeps struct {
	Service agyapi.Service
	// Active 在 Antigravity 已启用且账号可用、内置 provider 正被注入时为真；nil = 假。
	Active func() bool
}

func (s *Server) agySvc(w http.ResponseWriter) (agyapi.Service, bool) {
	if s.Antigravity == nil || s.Antigravity.Service == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "Antigravity is not configured")
		return nil, false
	}
	return s.Antigravity.Service, true
}

// writeAgyErr 写出 agyapi 的业务错误（按其状态码与错误码），其余按通用映射。
func writeAgyErr(w http.ResponseWriter, r *http.Request, err error) {
	if e, ok := agyapi.AsError(err); ok {
		status := e.Status
		if status == 0 {
			status = http.StatusBadRequest
		}
		WriteError(w, status, e.Code, e.Message)
		return
	}
	writeErr(w, r, err)
}

// writeAgyStatus 写出状态：规格里必填的数组即使为空也写成 []，不写 null。只在需要时复制，不改 Service 持有的切片。
func writeAgyStatus(w http.ResponseWriter, code int, st agyapi.Status) {
	quota.MarkAntigravity(&st)
	if st.Models == nil {
		st.Models = []agyapi.Model{}
	}
	copied := false
	for i := range st.Models {
		if st.Models[i].Input == nil {
			if !copied {
				st.Models, copied = append([]agyapi.Model(nil), st.Models...), true
			}
			st.Models[i].Input = []string{}
		}
	}
	if st.Settings.CloakRules == nil {
		st.Settings.CloakRules = []agyapi.CloakRule{}
	}
	if st.Settings.BuiltinRules == nil {
		st.Settings.BuiltinRules = []agyapi.CloakRule{}
	}
	if st.Diagnostics.DeniedHosts == nil {
		st.Diagnostics.DeniedHosts = []agyapi.DeniedHost{}
	}
	if q := st.Quota; q != nil {
		nq := *q
		if nq.Groups == nil {
			nq.Groups = []agyapi.QuotaGroup{}
		} else {
			nq.Groups = append([]agyapi.QuotaGroup(nil), q.Groups...)
			for i := range nq.Groups {
				if nq.Groups[i].Buckets == nil {
					nq.Groups[i].Buckets = []agyapi.QuotaBucket{}
				}
			}
		}
		st.Quota = &nq
	}
	WriteJSON(w, code, st)
}

// GetAntigravity 对应 `GET /api/v1/antigravity`。
func (s *Server) GetAntigravity(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.agySvc(w)
	if !ok {
		return
	}
	st, err := svc.Status(r.Context())
	if err != nil {
		writeAgyErr(w, r, err)
		return
	}
	writeAgyStatus(w, http.StatusOK, st)
}

// PutAntigravitySettings 对应 `PUT /api/v1/antigravity/settings`：启用与风险确认只能由主人本人在自己的客户端上做。
func (s *Server) PutAntigravitySettings(w http.ResponseWriter, r *http.Request) {
	if !requireOwnerClient(w, r) {
		return
	}
	svc, ok := s.agySvc(w)
	if !ok {
		return
	}
	var p agyapi.SettingsPatch
	if !decodeJSON(w, r, &p) {
		return
	}
	if p.SystemPlacement != nil && !apigen.AntigravityPlacement(*p.SystemPlacement).Valid() {
		WriteError(w, http.StatusBadRequest, "invalid_request", "systemPlacement 只能是 user 或 append")
		return
	}
	if p.CloakRules != nil {
		for _, rule := range *p.CloakRules {
			if !apigen.AntigravityCloakRuleScope(rule.Scope).Valid() {
				WriteError(w, http.StatusBadRequest, "invalid_request", "改写规则的 scope 只能是 system 或 all")
				return
			}
		}
	}
	st, err := svc.UpdateSettings(r.Context(), p)
	if err != nil {
		writeAgyErr(w, r, err)
		return
	}
	writeAgyStatus(w, http.StatusOK, st)
}

// InstallAntigravityBinary 对应 `POST /api/v1/antigravity/binary`：开始后台安装，进度经状态接口。
func (s *Server) InstallAntigravityBinary(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.agySvc(w)
	if !ok {
		return
	}
	st, err := svc.InstallBinary(r.Context())
	if err != nil {
		writeAgyErr(w, r, err)
		return
	}
	writeAgyStatus(w, http.StatusAccepted, st)
}

// BeginAntigravityLogin 对应 `POST /api/v1/antigravity/login`：授权地址只给主人的客户端。
func (s *Server) BeginAntigravityLogin(w http.ResponseWriter, r *http.Request) {
	if !requireOwnerClient(w, r) {
		return
	}
	svc, ok := s.agySvc(w)
	if !ok {
		return
	}
	ls, err := svc.BeginLogin(r.Context())
	if err != nil {
		writeAgyErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, ls)
}

// FinishAntigravityLogin 对应 `POST /api/v1/antigravity/login/{id}/code`。
func (s *Server) FinishAntigravityLogin(w http.ResponseWriter, r *http.Request, id string) {
	if !requireOwnerClient(w, r) {
		return
	}
	svc, ok := s.agySvc(w)
	if !ok {
		return
	}
	var in apigen.AntigravityLoginCodeInput
	if !decodeJSON(w, r, &in) {
		return
	}
	code := strings.TrimSpace(in.Code)
	if code == "" || len(code) > maxAntigravityCode {
		WriteError(w, http.StatusBadRequest, "invalid_request", "授权码为空或过长")
		return
	}
	st, err := svc.FinishLogin(r.Context(), id, code)
	if err != nil {
		writeAgyErr(w, r, err)
		return
	}
	if s.Threads != nil && s.Threads.Service != nil {
		s.Threads.Service.RecoveryCredentials("antigravity", false, true)
	}
	writeAgyStatus(w, http.StatusOK, st)
}

// CancelAntigravityLogin 对应 `DELETE /api/v1/antigravity/login/{id}`。
func (s *Server) CancelAntigravityLogin(w http.ResponseWriter, r *http.Request, id string) {
	if !requireOwnerClient(w, r) {
		return
	}
	svc, ok := s.agySvc(w)
	if !ok {
		return
	}
	if err := svc.CancelLogin(r.Context(), id); err != nil {
		writeAgyErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// SignOutAntigravity 对应 `DELETE /api/v1/antigravity/account`。
func (s *Server) SignOutAntigravity(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.agySvc(w)
	if !ok {
		return
	}
	st, err := svc.SignOut(r.Context())
	if err != nil {
		writeAgyErr(w, r, err)
		return
	}
	writeAgyStatus(w, http.StatusOK, st)
}

// RefreshAntigravityQuota 对应 `POST /api/v1/antigravity/quota/refresh`。
func (s *Server) RefreshAntigravityQuota(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.agySvc(w)
	if !ok {
		return
	}
	st, err := svc.RefreshQuota(r.Context())
	if err != nil {
		writeAgyErr(w, r, err)
		return
	}
	writeAgyStatus(w, http.StatusOK, st)
}
