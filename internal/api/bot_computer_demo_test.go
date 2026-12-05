package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/coord"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/orbsock"
)

// demoMachines 在 computerMachines 之上扮演电脑 orbd 的接管 / 交还与演示录制路由（M47）。
type demoMachines struct {
	*computerMachines
	mux       *http.ServeMux
	dmu       sync.Mutex
	held      bool
	recording bool
	deleted   []string
}

func newDemoMachines(m *computerMachines) *demoMachines {
	d := &demoMachines{computerMachines: m, mux: http.NewServeMux()}
	conflict := func(w http.ResponseWriter, code string) {
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(apigen.Error{Code: code, Message: code})
	}
	d.mux.HandleFunc("GET /desktop/state", func(w http.ResponseWriter, _ *http.Request) {
		d.dmu.Lock()
		held := d.held
		d.dmu.Unlock()
		_ = json.NewEncoder(w).Encode(apigen.LinkCtlDesktopStateParams{DisplayReady: true,
			Control: &apigen.OrbDesktopControl{State: apigen.OrbDesktopControlStateIdle, UserHeld: held}})
	})
	d.mux.HandleFunc("POST /desktop/control/{action}", func(w http.ResponseWriter, r *http.Request) {
		d.dmu.Lock()
		d.held = r.PathValue("action") == "take"
		d.dmu.Unlock()
		_, _ = w.Write([]byte(`{}`))
	})
	d.mux.HandleFunc("POST /desktop/demo/start", func(w http.ResponseWriter, _ *http.Request) {
		d.dmu.Lock()
		defer d.dmu.Unlock()
		if d.recording {
			conflict(w, "already_recording")
			return
		}
		d.recording = true
		_, _ = w.Write([]byte(`{"path":"/home/u/recordings/demos/demo-20261205-101010.mp4"}`))
	})
	d.mux.HandleFunc("POST /desktop/demo/stop", func(w http.ResponseWriter, _ *http.Request) {
		d.dmu.Lock()
		defer d.dmu.Unlock()
		if !d.recording {
			conflict(w, "not_recording")
			return
		}
		d.recording = false
		_ = json.NewEncoder(w).Encode(orbsock.DesktopRecording{Path: "/home/u/recordings/demos/demo-20261205-101010.mp4",
			Bytes: 2048, DurationMs: 5000, StoppedBy: orbsock.RecordStoppedByOwner})
	})
	d.mux.HandleFunc("POST /desktop/demo/delete", func(w http.ResponseWriter, r *http.Request) {
		d.dmu.Lock()
		d.deleted = append(d.deleted, r.URL.Query().Get("path"))
		d.dmu.Unlock()
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	return d
}

func (d *demoMachines) Do(_ context.Context, _ string, req *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	d.mux.ServeHTTP(rec, req)
	return rec.Result(), nil
}

// M47：演示模式的 REST。旧 orbd → 409 orbd_outdated；开始代主人接管并开始录制，重复开始 409 already_recording；
// discard 停下不存、删掉电脑上的文件并交还；再停 409 not_recording；请求体不是 JSON → 400；不用电脑 → 409；Bot 不存在 → 404。
func TestBotComputerDemoREST(t *testing.T) {
	e, c, m := newComputerREST(t)
	dm := newDemoMachines(m)
	c.SetMachines(dm)
	base := "/api/v1/bots/" + bots.PrimaryID + "/computer/demo"

	code, body := e.do("POST", base+"/start", nil)
	assert.Equal(t, http.StatusConflict, code, string(body))
	assert.Equal(t, "orbd_outdated", errCode(body))
	m.mu.Lock()
	m.orb.Features = append(m.orb.Features, orbs.FeatureDesktopDemo)
	m.mu.Unlock()

	code, body = e.do("POST", base+"/start", nil)
	require.Equal(t, http.StatusOK, code, string(body))
	var started apigen.BotComputerDemoStarted
	require.NoError(t, json.Unmarshal(body, &started))
	assert.Equal(t, "orb_comp", started.OrbID)
	assert.Equal(t, orbs.MainScreen, started.Screen)
	assert.True(t, dm.held, "代主人接管")
	code, body = e.do("POST", base+"/start", nil)
	assert.Equal(t, http.StatusConflict, code, string(body))
	assert.Equal(t, "already_recording", errCode(body))
	code, body = e.do("POST", base+"/stop", "not an object")
	assert.Equal(t, http.StatusBadRequest, code, string(body))

	code, body = e.do("POST", base+"/stop", map[string]bool{"discard": true})
	require.Equal(t, http.StatusOK, code, string(body))
	var out apigen.BotComputerDemoResult
	require.NoError(t, json.Unmarshal(body, &out))
	assert.Nil(t, out.FileID)
	assert.Equal(t, int64(5000), out.DurationMs)
	assert.Equal(t, int64(2048), out.SizeBytes)
	assert.Equal(t, []string{"/home/u/recordings/demos/demo-20261205-101010.mp4"}, dm.deleted)
	assert.False(t, dm.held, "停下后交还")

	code, body = e.do("POST", base+"/stop", map[string]bool{"discard": true})
	assert.Equal(t, http.StatusConflict, code, string(body))
	assert.Equal(t, "not_recording", errCode(body))

	b, err := bots.New(bots.Config{}, e.st).Create(context.Background(), bots.CreateParams{Name: new("Scout"), CreatedBy: bots.CreatedByOwner})
	require.NoError(t, err)
	code, _, body = computerCall(e, "PUT", "/api/v1/bots/"+b.Bot.ID+"/computer/binding", map[string]string{"binding": "none"})
	require.Equal(t, http.StatusOK, code, string(body))
	code, body = e.do("POST", "/api/v1/bots/"+b.Bot.ID+"/computer/demo/start", nil)
	assert.Equal(t, http.StatusConflict, code, string(body))
	assert.Equal(t, coord.CodeComputerUnavailable, errCode(body))
	code, body = e.do("POST", "/api/v1/bots/bot_nope/computer/demo/stop", nil)
	assert.Equal(t, http.StatusNotFound, code, string(body))
}
