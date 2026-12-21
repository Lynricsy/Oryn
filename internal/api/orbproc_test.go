package api

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func TestOrbProcTopReady(t *testing.T) {
	e := newServicesEnv(t)
	id := e.readyOrbWith(func(w http.ResponseWriter, r *http.Request) {
		e.seen <- r.Method + " " + r.URL.RequestURI()
		w.Header().Set("Set-Cookie", "untrusted=1")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"args":"private","processes":[{"pid":42,"name":"node","cpuPct":153.5,"rssBytes":4294967296,"cmdline":"private","owner":{"kind":"background","threadId":"th_1","terminalId":"tty_2","title":"private"}}]}`)
	}, "fs", "proc")
	for _, tc := range []struct{ query, want string }{
		{"", "limit=10&sort=cpu"},
		{"?sort=rss&limit=99&args=1&bg=0", "limit=50&sort=rss"},
		{"?limit=7&thread=th_1", "limit=7&sort=cpu"},
	} {
		res, body := e.do(http.MethodGet, "/api/v1/orbs/"+id+"/proc/top"+tc.query)
		require.Equal(t, http.StatusOK, res.StatusCode, string(body))
		assert.Empty(t, res.Header.Get("Set-Cookie"))
		assert.Equal(t, "no-store", res.Header.Get("Cache-Control"))
		assert.JSONEq(t, `{"processes":[{"pid":42,"name":"node","cpuPct":153.5,"rssBytes":4294967296,"owner":{"kind":"background","threadId":"th_1","terminalId":"tty_2"}}]}`, string(body))
		require.Len(t, e.seen, 1)
		assert.Equal(t, "GET /proc/top?"+tc.want, <-e.seen)
	}
	orb, err := e.svc.Get(t.Context(), id)
	require.NoError(t, err)
	assert.Nil(t, orb.LastUserInteractionAt)
}

func TestOrbProcTopNoWake(t *testing.T) {
	e := newServicesEnv(t)
	id := ids.Orb()
	require.NoError(t, e.st.Q.CreateOrb(t.Context(), db.CreateOrbParams{ID: id, ProviderID: "prov_1", Type: "small", State: orbs.StateFrozen, StateChangedAt: 1, TokenHash: "h-" + id, CreatedAt: 1}))
	path := "/api/v1/orbs/" + id + "/proc/top"
	res, body := e.do(http.MethodGet, path+"?bg=0")
	require.Equal(t, http.StatusConflict, res.StatusCode, string(body))
	assert.Equal(t, "orb_not_ready", errCode(t, body))
	orb, err := e.svc.Get(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, orbs.StateFrozen, orb.State)
	assert.Nil(t, orb.LastUserInteractionAt)

	old := e.readyOrb("fs")
	res, body = e.do(http.MethodGet, "/api/v1/orbs/"+old+"/proc/top")
	require.Equal(t, http.StatusConflict, res.StatusCode, string(body))
	assert.Equal(t, "orbd_outdated", errCode(t, body))
	for _, query := range []string{"limit=0", "limit=-1", "sort=pid", "sort="} {
		res, body = e.do(http.MethodGet, path+"?"+query)
		assert.Equal(t, http.StatusBadRequest, res.StatusCode, query)
		assert.Equal(t, "invalid_request", errCode(t, body), query)
	}
}

func TestOrbProcTopRejectsBadResponse(t *testing.T) {
	e := newServicesEnv(t)
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"upstream error", http.StatusInternalServerError, `{"code":"internal","message":"private"}`},
		{"missing list", http.StatusOK, `{"error":"private"}`},
		{"unknown owner", http.StatusOK, `{"processes":[{"pid":1,"name":"node","cpuPct":0,"rssBytes":1024,"owner":{"kind":"private"}}]}`},
		{"oversized", http.StatusOK, `{"processes":[],"private":"` + strings.Repeat("x", 1<<16) + `"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := e.readyOrbWith(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}, "fs", "proc")
			res, body := e.do(http.MethodGet, "/api/v1/orbs/"+id+"/proc/top")
			require.Equal(t, http.StatusBadGateway, res.StatusCode)
			assert.Equal(t, "orbd_bad_response", errCode(t, body))
			assert.NotContains(t, string(body), "private")
		})
	}
}
