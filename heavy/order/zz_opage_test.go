package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func TestZZOPageRealOmp(t *testing.T) {
	out := os.Getenv("ZZ_PAGE")
	if out == "" {
		t.Skip()
	}
	r := newResendRig(t, func(c *config.Orynd) {
		c.PublicURL = "http://" + strings.Replace(c.Listen[0], "127.0.0.1", "localhost", 1)
		c.PortalDomain = "localhost"
	})
	s := r.stack
	require.NoError(t, s.srv.Store.Q.CreateOwner(context.Background(), db.CreateOwnerParams{DisplayName: "probe", UserHandle: []byte("probe"), CreatedAt: 1}))
	var consent apigen.AiDataConsent
	s.rest("GET", "/api/v1/settings/ai-data-consent", nil, &consent, 200)
	ids := []string{}
	for _, p := range consent.Recipients {
		ids = append(ids, p.ID)
	}
	s.rest("PUT", "/api/v1/settings/ai-data-consent", map[string]any{"recipientIds": ids}, nil, 200)
	session, err := auth.CreateWebSession(context.Background(), s.srv.Store, "zz")
	require.NoError(t, err)
	done := make(chan struct{})
	mux := http.NewServeMux()
	js := func(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }
	var th threadView
	mux.HandleFunc("/new", func(w http.ResponseWriter, _ *http.Request) {
		r.create()
		r.idle(r.id)
		th = r.waitThread(r.id, 60*time.Second, func(v threadView) bool { return v.State == "idle" && v.OrbID != "" })
		js(w, r.id)
	})
	mux.HandleFunc("/park", func(w http.ResponseWriter, q *http.Request) {
		mode := q.FormValue("mode")
		s.rest("POST", "/api/v1/orbs/"+th.OrbID+"/pause", map[string]string{"mode": mode}, nil, 202)
		s.waitOrbState(th.OrbID, map[string]string{"stop": "stopped", "freeze": "frozen"}[mode], 60*time.Second)
		js(w, true)
	})
	mux.HandleFunc("/share", func(w http.ResponseWriter, q *http.Request) {
		s.rest("POST", "/api/v1/threads/"+r.id+"/messages", map[string]any{"message": q.FormValue("m"), "key": "share-key-" + q.FormValue("m")}, nil, 202)
		js(w, true)
	})
	mux.HandleFunc("/open", func(w http.ResponseWriter, q *http.Request) { close(r.llm.gate(q.FormValue("m"))); js(w, true) })
	mux.HandleFunc("/state", func(w http.ResponseWriter, _ *http.Request) {
		rows := []string{}
		q, err := s.srv.Store.DB.Query(`SELECT state FROM thread_sends WHERE thread_id = ? ORDER BY seq`, r.id)
		if err == nil {
			for q.Next() {
				var v string
				_ = q.Scan(&v)
				rows = append(rows, v)
			}
			q.Close()
		}
		js(w, map[string]any{"ran": userTexts(t, s, r.id, "PG-"), "copies": copies(t, s, r.id), "rows": rows})
	})
	mux.HandleFunc("/done", func(w http.ResponseWriter, _ *http.Request) { close(done) })
	ctl := httptest.NewServer(mux)
	defer ctl.Close()
	b, _ := json.Marshal(map[string]string{"url": s.cfg.PublicURL, "session": session, "ctl": ctl.URL})
	require.NoError(t, os.WriteFile(out+".tmp", b, 0o600))
	require.NoError(t, os.Rename(out+".tmp", out))
	select {
	case <-done:
	case <-time.After(8 * time.Minute):
	}
}
