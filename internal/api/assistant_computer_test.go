package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/coord"
	"github.com/Lynricsy/Oryn/internal/desktop"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/schedule"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/threads/threadstest"
)

// computerMachines 是只扮演助手的电脑的 coord.Machines：创建即就绪，暂停即冻结，删除即消失。own 是 Bot 的独立电脑（M44）。
type computerMachines struct {
	mu         sync.Mutex
	orb        *apigen.Orb
	own        map[string]*apigen.Orb
	ownCreates int
	// stuck 为真时创建出来的电脑一直停在 provisioning。
	stuck bool
	// multi 为真时电脑的 hello 含 desktop-screens（M45）。
	multi bool
}

func (m *computerMachines) ListRunners(context.Context) ([]apigen.Runner, error) { return nil, nil }
func (m *computerMachines) ListOrbs(context.Context) ([]apigen.Orb, error)       { return nil, nil }
func (m *computerMachines) Pause(_ context.Context, _, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.orb.State, m.orb.Features = apigen.OrbStateFrozen, nil
	return nil
}
func (m *computerMachines) Wake(context.Context, string) error { return nil }
func (m *computerMachines) Delete(context.Context, string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.orb = nil
	return nil
}
func (m *computerMachines) EnsureUsable(context.Context, string, string, bool, time.Duration) error {
	return nil
}
func (*computerMachines) BeginThreadWrite(_ context.Context, orbID, id string) (db.Thread, func(), error) {
	return db.Thread{ID: id, OrbID: &orbID}, func() {}, nil
}

func (m *computerMachines) EnsureUsableForAgent(context.Context, string, string, time.Duration, func() error) error {
	return nil
}
func (m *computerMachines) Do(context.Context, string, *http.Request) (*http.Response, error) {
	return nil, http.ErrNotSupported
}
func (m *computerMachines) ScheduleOmpApply(string) {}
func (m *computerMachines) CreateComputer(_ context.Context, botID, provider, orbType string) (apigen.Orb, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o := &apigen.Orb{ID: "orb_comp", State: apigen.OrbStateReady, Type: "small", ProviderName: &provider,
		Features: []string{"fs", "computer"}, AgentVersion: new("v1")}
	if m.stuck {
		o.State, o.Features = apigen.OrbStateSpawning, nil
	} else if m.multi {
		o.Features = append(o.Features, orbs.FeatureDesktopScreens)
	}
	if botID != "" {
		// M44：Bot 的独立电脑（id 满足绑定的格式）
		m.ownCreates++
		o.ID = fmt.Sprintf("orb-%026d", m.ownCreates)
		if m.own == nil {
			m.own = map[string]*apigen.Orb{}
		}
		m.own[botID] = o
		return *o, nil
	}
	m.orb = o
	return *m.orb, nil
}
func (m *computerMachines) Computer(_ context.Context, botID string) (apigen.Orb, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o := m.orb
	if botID != "" {
		o = m.own[botID]
	}
	if o == nil {
		return apigen.Orb{}, false, nil
	}
	return *o, true, nil
}
func (m *computerMachines) TouchAgent(context.Context, string) {}
func (m *computerMachines) ComputerCall(_ context.Context, _, _ string, _, result any) error {
	b, _ := json.Marshal(apigen.LinkCtlComputerStartResult{AgentVersion: "v1",
		Tools: []apigen.OmpFrame{{"name": "bash", "description": "Run.", "parameters": map[string]any{}}}})
	return json.Unmarshal(b, result)
}
func (m *computerMachines) OnComputerUpdate(func(string, string, json.RawMessage)) {}

// newComputerREST 起一套带假电脑的 REST（协调服务、线程服务与路由）。
func newComputerREST(t *testing.T) (*threadsEnv, *coord.Service, *computerMachines) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "data"))
	require.NoError(t, err)
	o, err := threadstest.NewOrbs(st, fakeomp(t), filepath.Join(dir, "orbs"), "FAKEOMP_DELAY_MS=1")
	require.NoError(t, err)
	o.Hold(true)
	svc := threads.New(threads.Config{DataDir: filepath.Join(dir, "data")}, st, o)
	sched := schedule.New(schedule.Config{}, st, svc, nopCoordOrbs{}, nopCoordNotifier{})
	c := coord.New(coord.Config{PublicURL: h2PublicURL}, st, svc, nil, &coordHost{}, sched)
	m := &computerMachines{}
	c.SetMachines(m)
	cfg := config.DefaultOrynd()
	cfg.PublicURL, cfg.DataDir = h2PublicURL, filepath.Join(dir, "data")
	s := &api.Server{Deps: api.Deps{Config: cfg, Store: st}}
	s.Threads = &api.ThreadsDeps{Service: svc}
	s.Coord = &api.CoordDeps{Service: c, Host: &coordHost{}}
	srv := httptest.NewServer(api.NewRouter(s))
	t.Cleanup(func() {
		srv.Close()
		o.Close()
		svc.Close()
		_ = st.Close()
	})
	return &threadsEnv{t: t, st: st, svc: svc, srv: srv, dir: dir, apiSrv: s}, c, m
}

// computerCall 发一次电脑 REST 请求并解出 AssistantComputer。
func computerCall(e *threadsEnv, method, path string, body any) (int, apigen.AssistantComputer, []byte) {
	code, b := e.do(method, path, body)
	var out apigen.AssistantComputer
	_ = json.Unmarshal(b, &out)
	return code, out, b
}

// M44：按 Bot 的电脑 REST。own 给它建一台独立电脑并写绑定，再要一次复用；改回 shared 不删那台、附注提示；none 时唤醒
// 409 computer_unavailable；assistant/computer 是主 Bot 的别名。
func TestBotComputerREST(t *testing.T) {
	e, _, m := newComputerREST(t)
	ctx := context.Background()
	b, err := bots.New(bots.Config{}, e.st).Create(ctx, bots.CreateParams{Name: new("Scout"), CreatedBy: bots.CreatedByOwner})
	require.NoError(t, err)
	id := b.Bot.ID
	base := "/api/v1/bots/" + id + "/computer"

	code, out, body := computerCall(e, "GET", base, nil)
	require.Equal(t, 200, code, string(body))
	assert.Equal(t, "shared", deref(out.Binding))
	assert.Nil(t, out.OrbID)

	code, out, body = computerCall(e, "PUT", base+"/binding", map[string]string{"binding": "own"})
	require.Equal(t, 200, code, string(body))
	require.NotNil(t, out.OrbID)
	own := *out.OrbID
	assert.Equal(t, own, deref(out.Binding), "绑定写成新建的 orb id")
	assert.Nil(t, out.Note)
	row, err := e.st.Q.GetBot(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, own, row.ComputerBinding)
	code, out, body = computerCall(e, "PUT", base+"/binding", map[string]string{"binding": "own"})
	require.Equal(t, 200, code, string(body))
	assert.Equal(t, own, deref(out.OrbID), "已有独立电脑时复用")
	assert.Equal(t, 1, m.ownCreates)
	code, out, body = computerCall(e, "POST", base+"/wake", nil)
	require.Equal(t, 200, code, string(body))
	assert.Equal(t, own, deref(out.OrbID))
	assert.True(t, out.ToolsReady)

	// 主 Bot 仍用共享电脑：别名只看主 Bot
	code, out, body = computerCall(e, "GET", "/api/v1/assistant/computer", nil)
	require.Equal(t, 200, code, string(body))
	assert.Equal(t, "shared", deref(out.Binding))
	assert.Nil(t, out.OrbID)

	code, out, body = computerCall(e, "PUT", base+"/binding", map[string]string{"binding": "shared"})
	require.Equal(t, 200, code, string(body))
	assert.Equal(t, "shared", deref(out.Binding))
	require.NotNil(t, out.Note)
	assert.Contains(t, *out.Note, own, "附注提示原来的独立电脑没删")
	m.mu.Lock()
	assert.NotNil(t, m.own[id], "改回共享不删独立电脑")
	m.mu.Unlock()

	code, out, body = computerCall(e, "PUT", base+"/binding", map[string]string{"binding": "none"})
	require.Equal(t, 200, code, string(body))
	assert.Equal(t, "none", deref(out.Binding))
	assert.Nil(t, out.Note)
	code, _, body = computerCall(e, "POST", base+"/wake", nil)
	assert.Equal(t, 409, code, string(body))
	assert.Equal(t, coord.CodeComputerUnavailable, errCode(body))
	code, _, body = computerCall(e, "POST", base+"/pause", nil)
	assert.Equal(t, 404, code, string(body))

	code, _, body = computerCall(e, "PUT", base+"/binding", map[string]string{"binding": "orb-x"})
	assert.Equal(t, 400, code, string(body))
	code, _, body = computerCall(e, "GET", "/api/v1/bots/bot_nope/computer", nil)
	assert.Equal(t, 404, code, string(body))
}

// M19 4.3：助手的电脑的 REST：还没有时 orbId 省略；唤醒即创建并等到就绪；暂停冻结（没有 → 404）；重置删除且幂等。
func TestAssistantComputerREST(t *testing.T) {
	ctx := context.Background()
	e, c, m := newComputerREST(t)
	get := func(method, path string) (int, apigen.AssistantComputer, []byte) {
		return computerCall(e, method, path, nil)
	}

	code, out, body := get("GET", "/api/v1/assistant/computer")
	require.Equal(t, 200, code, string(body))
	assert.Nil(t, out.OrbID)
	assert.False(t, out.ToolsReady)
	code, _, body = get("POST", "/api/v1/assistant/computer/pause")
	assert.Equal(t, 404, code, string(body))
	assert.Equal(t, "not_found", errCode(body))

	code, out, body = get("POST", "/api/v1/assistant/computer/wake")
	require.Equal(t, 200, code, string(body))
	assert.Equal(t, "orb_comp", *out.OrbID)
	assert.Equal(t, apigen.OrbStateReady, *out.State)
	assert.True(t, out.ToolsReady, "唤醒后工具定义已缓存")

	code, out, body = get("POST", "/api/v1/assistant/computer/pause")
	require.Equal(t, 200, code, string(body))
	assert.Equal(t, apigen.OrbStateFrozen, *out.State)

	code, out, body = get("POST", "/api/v1/assistant/computer/reset")
	require.Equal(t, 200, code, string(body))
	assert.Nil(t, out.OrbID)
	code, _, body = get("POST", "/api/v1/assistant/computer/reset")
	assert.Equal(t, 200, code, string(body), "幂等")

	m.mu.Lock()
	m.stuck = true
	m.mu.Unlock()
	ctx2, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	_, err := c.WakeComputer(ctx2, bots.PrimaryID)
	assert.Error(t, err, "迟迟不就绪时不返回成功")
}

// screensStub 是 coord.ComputerScreens：记下借用 / 归还（"<orb>/<screen>/<profile>/<mode>"），可注入错误。
type screensStub struct {
	sets []string
	err  error
}

func (s *screensStub) ParkScreen(context.Context, string, string) error { return nil }
func (s *screensStub) SetOrbProfile(_ context.Context, orbID, screen, profileID string, mode apigen.BrowserProfileMode) error {
	s.sets = append(s.sets, orbID+"/"+screen+"/"+profileID+"/"+string(mode))
	return s.err
}

// M45：`PUT|DELETE bots/{id}/computer/profile`。共享电脑作用于 Bot 的屏（新 orbd 上专职 Bot 是它的 short_id），独立电脑
// 作用于 main，不用电脑 → 400；桌面服务的错误（profile_in_use）按其状态与码写出。
func TestBotComputerProfileREST(t *testing.T) {
	e, c, m := newComputerREST(t)
	m.multi = true
	sc := &screensStub{}
	c.SetScreens(sc)
	ctx := context.Background()
	b, err := bots.New(bots.Config{}, e.st).Create(ctx, bots.CreateParams{Name: new("Scout"), CreatedBy: bots.CreatedByOwner})
	require.NoError(t, err)
	short := *b.Bot.ShortID
	base := "/api/v1/bots/" + b.Bot.ID + "/computer/profile"
	const pid = "bpf_01HZZZZZZZZZZZZZZZZZZZZZZZ"

	// 共享电脑：Bot 的屏
	code, out, body := computerCall(e, "PUT", base, map[string]string{"profileId": pid, "mode": "readonly"})
	require.Equal(t, 200, code, string(body))
	assert.Equal(t, short, deref(out.Screen))
	assert.Equal(t, new(true), out.Shared)
	code, _, body = computerCall(e, "DELETE", base, nil)
	require.Equal(t, 200, code, string(body))
	code, _, body = computerCall(e, "PUT", base, map[string]string{"profileId": pid, "mode": "takeover"})
	assert.Equal(t, 400, code, string(body))
	code, _, body = computerCall(e, "PUT", base, map[string]string{"mode": "exclusive"})
	assert.Equal(t, 400, code, string(body))

	// 独立电脑：main
	code, out, body = computerCall(e, "PUT", "/api/v1/bots/"+b.Bot.ID+"/computer/binding", map[string]string{"binding": "own"})
	require.Equal(t, 200, code, string(body))
	own := deref(out.OrbID)
	code, out, body = computerCall(e, "PUT", base, map[string]string{"profileId": pid, "mode": "exclusive"})
	require.Equal(t, 200, code, string(body))
	assert.Equal(t, "main", deref(out.Screen))
	assert.Equal(t, new(false), out.Shared)
	assert.Equal(t, []string{
		"orb_comp/" + short + "/" + pid + "/readonly",
		"orb_comp/" + short + "//exclusive",
		own + "/main/" + pid + "/exclusive",
	}, sc.sets)

	sc.err = &desktop.Error{Code: "profile_in_use", Status: http.StatusConflict, Message: "in use"}
	code, _, body = computerCall(e, "PUT", base, map[string]string{"profileId": pid, "mode": "exclusive"})
	assert.Equal(t, 409, code, string(body))
	assert.Equal(t, "profile_in_use", errCode(body))
	sc.err = nil

	// 不用电脑：400
	code, _, body = computerCall(e, "PUT", "/api/v1/bots/"+b.Bot.ID+"/computer/binding", map[string]string{"binding": "none"})
	require.Equal(t, 200, code, string(body))
	code, _, body = computerCall(e, "PUT", base, map[string]string{"profileId": pid, "mode": "exclusive"})
	assert.Equal(t, 400, code, string(body))
	code, _, body = computerCall(e, "DELETE", base, nil)
	assert.Equal(t, 400, code, string(body))
	code, _, body = computerCall(e, "DELETE", "/api/v1/bots/bot_nope/computer/profile", nil)
	assert.Equal(t, 404, code, string(body))
	assert.Len(t, sc.sets, 4)
}
