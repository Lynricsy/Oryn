package api

import (
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/onepassword"
)

// 1Password 代填登录的设置：状态谁都能看（不含凭据）；连接、断开与安装 op 只接受主人的网页会话或设备。

// OnePasswordDeps 是 1Password 代填登录接口的依赖。
type OnePasswordDeps struct {
	Service *onepassword.Service
}

func (s *Server) onePasswordSvc(w http.ResponseWriter) *onepassword.Service {
	if s.OnePassword == nil || s.OnePassword.Service == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "1Password is not configured")
		return nil
	}
	return s.OnePassword.Service
}

func writeOnePasswordErr(w http.ResponseWriter, r *http.Request, err error) {
	if e, ok := onepassword.AsError(err); ok && e.Status != 0 {
		WriteError(w, e.Status, e.Code, e.Message)
		return
	}
	writeErr(w, r, err)
}

func writeOnePasswordStatus(w http.ResponseWriter, r *http.Request, st apigen.OnePasswordStatus, err error) {
	if err != nil {
		writeOnePasswordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, st)
}

// GetOnePassword 对应 `GET /api/v1/passwords/onepassword`。
func (s *Server) GetOnePassword(w http.ResponseWriter, r *http.Request) {
	if svc := s.onePasswordSvc(w); svc != nil {
		st, err := svc.Status(r.Context())
		writeOnePasswordStatus(w, r, st, err)
	}
}

// PutOnePasswordAccount 对应 `PUT /api/v1/passwords/onepassword`：Secret Key 与主密码只经这里写入专属密文列。
func (s *Server) PutOnePasswordAccount(w http.ResponseWriter, r *http.Request) {
	if !requireOwnerClient(w, r) {
		return
	}
	svc := s.onePasswordSvc(w)
	var in apigen.OnePasswordAccountInput
	if svc == nil || !decodeJSON(w, r, &in) {
		return
	}
	st, err := svc.Connect(r.Context(), in)
	writeOnePasswordStatus(w, r, st, err)
}

// DeleteOnePasswordAccount 对应 `DELETE /api/v1/passwords/onepassword`。
func (s *Server) DeleteOnePasswordAccount(w http.ResponseWriter, r *http.Request) {
	if !requireOwnerClient(w, r) {
		return
	}
	if svc := s.onePasswordSvc(w); svc != nil {
		st, err := svc.Disconnect(r.Context())
		writeOnePasswordStatus(w, r, st, err)
	}
}

// InstallOnePasswordCli 对应 `POST /api/v1/passwords/onepassword/install`：安装完成才应答。
func (s *Server) InstallOnePasswordCli(w http.ResponseWriter, r *http.Request) {
	if !requireOwnerClient(w, r) {
		return
	}
	if svc := s.onePasswordSvc(w); svc != nil {
		st, err := svc.Install(r.Context())
		writeOnePasswordStatus(w, r, st, err)
	}
}
