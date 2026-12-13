package api

import (
	"context"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/payments"
)

// PaymentsDeps 是 Bots 付款后端的依赖。
type PaymentsDeps struct {
	Service *payments.Service
}

func (s *Server) paymentsSvc(w http.ResponseWriter) *payments.Service {
	if s.Payments == nil || s.Payments.Service == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "Payments is not configured")
		return nil
	}
	return s.Payments.Service
}

func writePaymentsErr(w http.ResponseWriter, r *http.Request, err error) {
	if e, ok := payments.AsError(err); ok {
		WriteError(w, e.Status, e.Code, e.Message)
		return
	}
	writeErr(w, r, err)
}

// 状态与安装接口也会返回登录进度；授权地址和口令只交给主人的客户端。
func writePaymentsStatus(w http.ResponseWriter, r *http.Request, status int, st apigen.PaymentsStatus) {
	if p, _ := auth.FromContext(r.Context()); !isOwnerClient(p) {
		st.Link.Login = nil
	}
	WriteJSON(w, status, st)
}

// GetPayments 查询两种 CLI、账号与本机服务状态。
func (s *Server) GetPayments(w http.ResponseWriter, r *http.Request) {
	if svc := s.paymentsSvc(w); svc != nil {
		writePaymentsStatus(w, r, http.StatusOK, svc.Status(r.Context()))
	}
}

// PutPaymentsSettings 修改开关；省略的字段不变。
func (s *Server) PutPaymentsSettings(w http.ResponseWriter, r *http.Request) {
	if !requireOwnerClient(w, r) {
		return
	}
	svc := s.paymentsSvc(w)
	var p apigen.PaymentsSettingsPatch
	if svc == nil || !decodeJSON(w, r, &p) {
		return
	}
	if err := svc.UpdateSettings(r.Context(), p.AlipayEnabled, p.LinkEnabled); err != nil {
		writePaymentsErr(w, r, err)
		return
	}
	writePaymentsStatus(w, r, http.StatusOK, svc.Status(r.Context()))
}

// AlipayWallet 只给主人的客户端，业务失败仍返回支付宝的原文和二维码。
func (s *Server) AlipayWallet(w http.ResponseWriter, r *http.Request) {
	if !requireOwnerClient(w, r) {
		return
	}
	svc := s.paymentsSvc(w)
	var p apigen.AlipayWalletRequest
	if svc == nil || !decodeJSON(w, r, &p) {
		return
	}
	var code string
	if p.Code != nil {
		code = *p.Code
	}
	out, err := svc.AlipayWallet(r.Context(), p.Action, code)
	if err != nil {
		writePaymentsErr(w, r, err)
		return
	}
	images := make([]apigen.AlipayWalletImage, len(out.Images))
	for i, img := range out.Images {
		images[i] = apigen.AlipayWalletImage{Mime: apigen.AlipayWalletImageMime(img.Mime), Data: img.Data}
	}
	WriteJSON(w, http.StatusOK, apigen.AlipayWalletResult{Text: out.Text, Failed: out.Failed, Images: images})
}

func (s *Server) paymentAction(w http.ResponseWriter, r *http.Request, status int, fn func(*payments.Service, context.Context) error) {
	svc := s.paymentsSvc(w)
	if svc == nil {
		return
	}
	if err := fn(svc, r.Context()); err != nil {
		writePaymentsErr(w, r, err)
		return
	}
	writePaymentsStatus(w, r, status, svc.Status(r.Context()))
}

// InstallAlipayCli 启动后台安装或更新。
func (s *Server) InstallAlipayCli(w http.ResponseWriter, r *http.Request) {
	s.paymentAction(w, r, http.StatusAccepted, (*payments.Service).InstallAlipay)
}

// InstallLinkCli 启动后台安装或更新。
func (s *Server) InstallLinkCli(w http.ResponseWriter, r *http.Request) {
	s.paymentAction(w, r, http.StatusAccepted, (*payments.Service).InstallLink)
}

// BeginLinkLogin 开始设备码授权。
func (s *Server) BeginLinkLogin(w http.ResponseWriter, r *http.Request) {
	if requireOwnerClient(w, r) {
		s.paymentAction(w, r, http.StatusOK, (*payments.Service).BeginLinkLogin)
	}
}

// CancelLinkLogin 放弃待定授权。
func (s *Server) CancelLinkLogin(w http.ResponseWriter, r *http.Request) {
	if requireOwnerClient(w, r) {
		s.paymentAction(w, r, http.StatusOK, (*payments.Service).CancelLinkLogin)
	}
}

// SignOutLink 退出 Link 账号。
func (s *Server) SignOutLink(w http.ResponseWriter, r *http.Request) {
	if requireOwnerClient(w, r) {
		s.paymentAction(w, r, http.StatusOK, (*payments.Service).SignOutLink)
	}
}
