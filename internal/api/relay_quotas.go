package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/relayquota"
)

func (s *Server) relayQuotaClient(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cache-Control", "no-store")
	if !requireOwnerClient(w, r) {
		return false
	}
	if s.RelayQuotas == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "未配置反代额度")
		return false
	}
	return true
}

func writeRelayQuota(w http.ResponseWriter, out any, err error) {
	var bad *relayquota.InvalidError
	var refused *relayquota.RefusedError
	switch {
	case err == nil:
		WriteJSON(w, http.StatusOK, out)
	case errors.As(err, &bad):
		WriteError(w, http.StatusBadRequest, "invalid_request", bad.Reason)
	case errors.As(err, &refused):
		WriteError(w, http.StatusBadRequest, "relay_"+string(refused.Code), refused.Error())
	case errors.Is(err, relayquota.ErrNotFound):
		WriteError(w, http.StatusNotFound, "not_found", "models.yml 里没有这个供应商")
	default:
		slog.Error("反代额度", "err", err)
		WriteError(w, http.StatusInternalServerError, "internal", "没能读写反代额度的设置")
	}
}

// markRelays 标上每个账号给哪些模型用。
func (s *Server) markRelays(ctx context.Context, list []apigen.RelayQuota) {
	if s.Quota == nil || len(list) == 0 {
		return
	}
	c := s.Quota.Catalog(ctx)
	for i := range list {
		c.MarkRelay(&list[i])
	}
}

// GetQuotaStatus 对应 `GET /api/v1/quota-status`。
func (s *Server) GetQuotaStatus(w http.ResponseWriter, r *http.Request, params apigen.GetQuotaStatusParams) {
	w.Header().Set("Cache-Control", "no-store")
	if !requireOwnerClient(w, r) {
		return
	}
	if s.Quota == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "未配置订阅额度")
		return
	}
	if params.Provider == "" || params.Model == "" {
		WriteError(w, http.StatusBadRequest, "invalid_request", "要写明供应商和模型")
		return
	}
	out, err := s.Quota.Status(r.Context(), params.Provider, params.Model)
	if err != nil {
		slog.Warn("判断额度", "provider", params.Provider, "err", err)
		WriteError(w, http.StatusServiceUnavailable, "quota_unavailable", "暂时读不到额度")
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

func (s *Server) GetRelayQuotas(w http.ResponseWriter, r *http.Request) {
	if s.relayQuotaClient(w, r) {
		out, err := s.RelayQuotas.List(r.Context(), false)
		s.markRelays(r.Context(), out.Providers)
		writeRelayQuota(w, out, err)
	}
}

func (s *Server) RefreshRelayQuotas(w http.ResponseWriter, r *http.Request) {
	if s.relayQuotaClient(w, r) {
		out, err := s.RelayQuotas.List(r.Context(), true)
		s.markRelays(r.Context(), out.Providers)
		writeRelayQuota(w, out, err)
	}
}

func (s *Server) PutRelayQuota(w http.ResponseWriter, r *http.Request, provider string) {
	var in apigen.RelayQuotaUpdate
	if s.relayQuotaClient(w, r) && decodeJSON(w, r, &in) {
		out, err := s.RelayQuotas.Put(r.Context(), provider, in)
		if err == nil && s.Threads != nil && s.Threads.Service != nil {
			s.Threads.Service.RecoveryCredentials(provider, true, false)
		}
		if err == nil && s.Quota != nil {
			s.Quota.Catalog(r.Context()).MarkRelay(&out)
		}
		writeRelayQuota(w, out, err)
	}
}

func (s *Server) TryRelayQuota(w http.ResponseWriter, r *http.Request, provider string) {
	var in apigen.RelayQuotaTry
	if s.relayQuotaClient(w, r) && decodeJSON(w, r, &in) {
		out, err := s.RelayQuotas.Try(r.Context(), provider, in)
		if err == nil && s.Quota != nil {
			s.Quota.Catalog(r.Context()).MarkReading(provider, &out)
		}
		writeRelayQuota(w, out, err)
	}
}
