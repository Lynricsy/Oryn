package coord

import (
	"encoding/json"
	"net/http"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/library"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/orbsock"
)

// M47 演示模式：控制面让 orbd 代主人接管 Bot 的屏并开始演示录制（一次 demo/start）；停下后取回视频存进文件库（来源为主人、
// 作用域为 Bot 主线）、交还控制并删掉电脑上的文件；discard 不存；超过上限报 too_large 并留在电脑上；旧 orbd → orbd_outdated。

// fakeDemo 在 compMachines 的 mux 上扮演 orbd 的交还与演示录制路由（按 ?screen= 分屏）。demo/start 照 orbd 的语义：
// 已在录回 already_recording 且不碰控制，否则代主人接管并开录（开录失败时 orbd 自己收回本次新接管的控制，这里不模拟接管）。
type fakeDemo struct {
	mu        sync.Mutex
	held      map[string]bool
	recording map[string]bool
	next      orbsock.DesktopRecording
	video     string
	deleted   []string
	// startErr 非空时 demo/start 回 500 该错误码（模拟 orbd 开录失败）
	startErr string
}

func (f *fakeDemo) install(m *compMachines) {
	f.held, f.recording = map[string]bool{}, map[string]bool{}
	conflict := func(w http.ResponseWriter, code string) {
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(apigen.Error{Code: code, Message: code})
	}
	screen := func(r *http.Request) string { return orbs.ScreenOr(r.URL.Query().Get("screen")) }
	m.mux.HandleFunc("POST /desktop/screens/{id}/ensure", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	})
	m.mux.HandleFunc("POST /desktop/control/{action}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.held[screen(r)] = r.PathValue("action") == "take"
		f.mu.Unlock()
		_, _ = w.Write([]byte(`{}`))
	})
	m.mux.HandleFunc("POST /desktop/demo/start", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch s := screen(r); {
		case f.recording[s]:
			conflict(w, "already_recording")
		case f.startErr != "":
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(apigen.Error{Code: f.startErr, Message: "ffmpeg failed to start"})
		default:
			f.held[s], f.recording[s] = true, true
			_ = json.NewEncoder(w).Encode(map[string]string{"path": f.next.Path})
		}
	})
	m.mux.HandleFunc("POST /desktop/demo/stop", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if !f.recording[screen(r)] {
			conflict(w, "not_recording")
			return
		}
		f.recording[screen(r)] = false
		m.mu.Lock()
		m.files[f.next.Path] = f.video
		m.mu.Unlock()
		_ = json.NewEncoder(w).Encode(f.next)
	})
	m.mux.HandleFunc("POST /desktop/demo/delete", func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Query().Get("path")
		f.mu.Lock()
		f.deleted = append(f.deleted, p)
		f.mu.Unlock()
		m.mu.Lock()
		delete(m.files, p)
		m.mu.Unlock()
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
}

// withDemoFeature 让电脑的 hello 带 desktop-demo（新 orbd）。
func withDemoFeature(t *testing.T, m *compMachines) {
	t.Helper()
	m.cmu.Lock()
	defer m.cmu.Unlock()
	require.NotNil(t, m.orb)
	m.orb.Features = append(m.orb.Features, orbs.FeatureDesktopDemo)
}

// paths 返回 m 记下的请求（"METHOD path?screen=…"）。
func (m *compMachines) demoPaths() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, r := range m.reqs {
		s := r.method + " " + r.path
		if v := r.query["screen"]; v != "" {
			s += "?screen=" + v
		}
		out = append(out, s)
	}
	return out
}

func TestComputerDemo(t *testing.T) {
	e := newEnv(t, true)
	lib, _, host := e.withLibrary()
	m := newCompMachines()
	e.c.SetMachines(m)
	_, err := e.c.useComputer(e.ctx, bots.PrimaryID)
	require.NoError(t, err)
	video := "\x00\x00\x00\x18ftypisom-demo"
	f := &fakeDemo{video: video, next: orbsock.DesktopRecording{Path: "/home/u/recordings/demos/demo-20261205-101010.mp4",
		Bytes: int64(len(video)), DurationMs: 42_000, Width: 1280, Height: 800, StoppedBy: orbsock.RecordStoppedByOwner}}
	f.install(m)

	// 旧 orbd：不碰电脑
	_, err = e.c.StartComputerDemo(e.ctx, bots.PrimaryID)
	assert.Equal(t, "orbd_outdated", errCode(err))
	_, err = e.c.StopComputerDemo(e.ctx, bots.PrimaryID, false)
	assert.Equal(t, "orbd_outdated", errCode(err))
	assert.Empty(t, m.demoPaths())
	withDemoFeature(t, m)

	started, err := e.c.StartComputerDemo(e.ctx, bots.PrimaryID)
	require.NoError(t, err)
	assert.Equal(t, apigen.BotComputerDemoStarted{OrbID: "orb_comp", Screen: orbs.MainScreen, StartedAt: started.StartedAt}, started)
	assert.Positive(t, started.StartedAt)
	assert.Equal(t, []string{"POST /desktop/demo/start"}, m.demoPaths(), "接管与开录由 orbd 的 demo/start 一次完成")
	f.mu.Lock()
	assert.True(t, f.held[orbs.MainScreen], "代主人接管")
	f.mu.Unlock()
	m.reqs = nil
	_, err = e.c.StartComputerDemo(e.ctx, bots.PrimaryID)
	assert.Equal(t, "already_recording", errCode(err))
	assert.Equal(t, []string{"POST /desktop/demo/start"}, m.demoPaths(), "已在录：不读状态、不交还")

	t.Run("stop saves into the bot's main conversation", func(t *testing.T) {
		mainTh, err := e.c.EnsureMain(e.ctx, bots.PrimaryID)
		require.NoError(t, err)
		m.reqs = nil
		out, err := e.c.StopComputerDemo(e.ctx, bots.PrimaryID, false)
		require.NoError(t, err)
		require.NotNil(t, out.FileID)
		assert.Equal(t, int64(42_000), out.DurationMs)
		assert.Equal(t, int64(len(video)), out.SizeBytes)
		assert.Equal(t, orbsock.RecordStoppedByOwner, out.StoppedBy)
		assert.Nil(t, out.Truncated)
		file, err := lib.Get(e.ctx, *out.FileID)
		require.NoError(t, err)
		assert.Equal(t, "demo-20261205-101010.mp4", file.Name)
		assert.Equal(t, deref(out.Name), file.Name)
		assert.Equal(t, library.SourceUpload, file.Source, "来源为主人")
		assert.Equal(t, mainTh.ID, file.ThreadID)
		assert.Equal(t, library.ScopeConversation, file.Scope)
		assert.Equal(t, int64(len(video)), file.Size)
		assert.Contains(t, host.syncs, deref(e.row(mainTh.ID).OrbID), "存库后同步到主线所在的协调宿主")
		assert.Equal(t, []string{"POST /desktop/demo/stop", "POST /desktop/control/release", "GET /fs/file", "POST /desktop/demo/delete"},
			m.demoPaths(), "取走、交还、取文件、删掉电脑上的文件")
		assert.NotContains(t, m.files, f.next.Path)

		_, err = e.c.StopComputerDemo(e.ctx, bots.PrimaryID, false)
		assert.Equal(t, "not_recording", errCode(err))
	})

	t.Run("discard", func(t *testing.T) {
		before, err := lib.List(e.ctx, library.Filter{})
		require.NoError(t, err)
		_, err = e.c.StartComputerDemo(e.ctx, bots.PrimaryID)
		require.NoError(t, err)
		m.reqs = nil
		out, err := e.c.StopComputerDemo(e.ctx, bots.PrimaryID, true)
		require.NoError(t, err)
		assert.Nil(t, out.FileID)
		assert.Equal(t, int64(len(video)), out.SizeBytes)
		assert.Equal(t, []string{"POST /desktop/demo/stop", "POST /desktop/control/release", "POST /desktop/demo/delete"}, m.demoPaths())
		after, err := lib.List(e.ctx, library.Filter{})
		require.NoError(t, err)
		assert.Len(t, after, len(before), "丢弃不存")
	})

	t.Run("over transferMax stays on the computer", func(t *testing.T) {
		_, err := e.c.StartComputerDemo(e.ctx, bots.PrimaryID)
		require.NoError(t, err)
		e.c.xferMax = 4
		t.Cleanup(func() { e.c.xferMax = 0 })
		m.reqs = nil
		_, err = e.c.StopComputerDemo(e.ctx, bots.PrimaryID, false)
		assert.Equal(t, CodeTooLarge, errCode(err))
		assert.Contains(t, err.Error(), "stays on the computer at "+f.next.Path)
		assert.Equal(t, []string{"POST /desktop/demo/stop", "POST /desktop/control/release"}, m.demoPaths(), "不取文件、不删")
		assert.Contains(t, m.files, f.next.Path)
	})
}

// 共享电脑上的专职 Bot：演示录在它自己的屏上（先拉起），视频存进它自己的主线；不用电脑的 Bot → computer_unavailable。
func TestComputerDemoScreen(t *testing.T) {
	e, m, b, screen := screenEnv(t, true)
	lib, _, _ := e.withLibrary()
	withDemoFeature(t, m)
	f := &fakeDemo{video: "ftyp-demo", next: orbsock.DesktopRecording{Path: "/home/u/recordings/" + screen + "/demos/demo-20261205-101010.mp4",
		Bytes: 9, DurationMs: 1000, StoppedBy: orbsock.RecordStoppedByControl, Truncated: true}}
	f.install(m)
	m.reqs = nil

	started, err := e.c.StartComputerDemo(e.ctx, b.ID)
	require.NoError(t, err)
	assert.Equal(t, screen, started.Screen)
	q := "?screen=" + screen
	assert.Equal(t, []string{"POST /desktop/screens/" + screen + "/ensure", "POST /desktop/demo/start" + q}, m.demoPaths())

	out, err := e.c.StopComputerDemo(e.ctx, b.ID, false)
	require.NoError(t, err)
	assert.Equal(t, orbsock.RecordStoppedByControl, out.StoppedBy)
	assert.Equal(t, new(true), out.Truncated)
	file, err := lib.Get(e.ctx, deref(out.FileID))
	require.NoError(t, err)
	main, err := e.c.EnsureMain(e.ctx, b.ID)
	require.NoError(t, err)
	assert.Equal(t, main.ID, file.ThreadID, "存进这个 Bot 自己的主线")
	f.mu.Lock()
	assert.Equal(t, []string{f.next.Path}, f.deleted)
	assert.False(t, f.held[screen], "停下后交还了这块屏")
	f.mu.Unlock()

	require.NoError(t, e.c.bots.SetComputerBinding(e.ctx, b.ID, bots.ComputerNone))
	_, err = e.c.StartComputerDemo(e.ctx, b.ID)
	assert.Equal(t, CodeComputerUnavailable, errCode(err))
	_, err = e.c.StopComputerDemo(e.ctx, b.ID, true)
	assert.Equal(t, CodeComputerUnavailable, errCode(err))
}

// 开录失败：错误原样返回，控制面不再自己交还（只收回本次新接管的控制由 orbd 在 demo/start 里完成）。
func TestComputerDemoStartFailure(t *testing.T) {
	e := newEnv(t, true)
	m := newCompMachines()
	e.c.SetMachines(m)
	_, err := e.c.useComputer(e.ctx, bots.PrimaryID)
	require.NoError(t, err)
	withDemoFeature(t, m)
	f := &fakeDemo{startErr: "failed"}
	f.install(m)
	m.reqs = nil

	_, err = e.c.StartComputerDemo(e.ctx, bots.PrimaryID)
	assert.Equal(t, "failed", errCode(err))
	assert.Equal(t, []string{"POST /desktop/demo/start"}, m.demoPaths(), "不读状态、不发交还")
}
