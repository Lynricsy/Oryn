package api

import (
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
	switch {
	case err == nil:
		WriteJSON(w, http.StatusOK, out)
	case errors.As(err, &bad):
		WriteError(w, http.StatusBadRequest, "invalid_request", bad.Reason)
	case errors.Is(err, relayquota.ErrNotFound):
		WriteError(w, http.StatusNotFound, "not_found", "models.yml 里没有这个供应商")
	default:
		slog.Error("反代额度", "err", err)
		WriteError(w, http.StatusInternalServerError, "internal", "没能读写反代额度的设置")
	}
}

func (s *Server) GetRelayQuotas(w http.ResponseWriter, r *http.Request) {
	if s.relayQuotaClient(w, r) {
		out, err := s.RelayQuotas.List(r.Context(), false)
		writeRelayQuota(w, out, err)
	}
}

func (s *Server) RefreshRelayQuotas(w http.ResponseWriter, r *http.Request) {
	if s.relayQuotaClient(w, r) {
		out, err := s.RelayQuotas.List(r.Context(), true)
		writeRelayQuota(w, out, err)
	}
}

func (s *Server) PutRelayQuota(w http.ResponseWriter, r *http.Request, provider string) {
	var in apigen.RelayQuotaUpdate
	if s.relayQuotaClient(w, r) && decodeJSON(w, r, &in) {
		out, err := s.RelayQuotas.Put(r.Context(), provider, in)
		writeRelayQuota(w, out, err)
	}
}

func (s *Server) TryRelayQuota(w http.ResponseWriter, r *http.Request, provider string) {
	var in apigen.RelayQuotaTry
	if s.relayQuotaClient(w, r) && decodeJSON(w, r, &in) {
		out, err := s.RelayQuotas.Try(r.Context(), provider, in)
		writeRelayQuota(w, out, err)
	}
}
