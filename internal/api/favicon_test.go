package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Lynricsy/Oryn/internal/favicon"
)

// 内网、IP 字面量与带端口的主机名在到达抓取器之前就被拒绝（防 SSRF 探测内网）。
func TestGetFaviconRejectsNonPublicHosts(t *testing.T) {
	h := NewRouter(&Server{area: area{Favicon: &FaviconDeps{Service: favicon.New()}}})
	for _, host := range []string{"localhost", "169.254.169.254", "metadata.google.internal", "nas.local", "example.com:8443", "[::1]"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/favicon?host="+url.QueryEscape(host), nil))
		assert.Equal(t, http.StatusBadRequest, rec.Code, host)
		assert.Contains(t, rec.Body.String(), `"invalid_request"`, host)
	}
}
