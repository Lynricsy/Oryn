package desktop

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M36 S6：orb 内 agent 经 `oryn profile ls|use|none` 查看与换用 Profile（ctl desktop.profile.list / desktop.profile.use）。

// threadOf 返回 orb 上最早的线程。
func (e *env) threadOf(orbID string) string {
	e.t.Helper()
	ids, err := e.st.Q.ListThreadIDsByOrb(e.ctx, &orbID)
	require.NoError(e.t, err)
	require.NotEmpty(e.t, ids)
	return ids[0]
}

// selectable 新建一个允许 agent 选用的 Profile。
func (e *env) selectable(name string) string {
	e.t.Helper()
	id := e.profile(name)
	_, err := e.svc.Update(e.ctx, id, apigen.BrowserProfilePatch{AgentSelectable: new(true)})
	require.NoError(e.t, err)
	return id
}

// control 把 orb 镜像里的桌面控制状态设为 state。
func (e *env) control(orbID string, state apigen.OrbDesktopControlState) {
	e.t.Helper()
	b, err := json.Marshal(apigen.OrbDesktopControl{State: state, UserHeld: state == apigen.OrbDesktopControlStateUser})
	require.NoError(e.t, err)
	require.NoError(e.t, e.st.Q.UpsertOrbDesktopReply(e.ctx, db.UpsertOrbDesktopReplyParams{
		OrbID: orbID, Screen: "main", DisplayReady: 1, Browser: "stopped", Control: new(string(b)), Now: 3,
	}))
}

func (e *env) use(orbID, threadID, name string, readonly bool) (apigen.LinkCtlProfileUseResult, error) {
	e.t.Helper()
	p := apigen.LinkCtlProfileUseParams{ThreadID: threadID, Name: name}
	if readonly {
		p.Readonly = &readonly
	}
	raw, err := json.Marshal(p)
	require.NoError(e.t, err)
	res, err := e.svc.OnProfileUse(e.ctx, orbID, raw)
	if err != nil {
		return apigen.LinkCtlProfileUseResult{}, err
	}
	return res.(apigen.LinkCtlProfileUseResult), nil
}

func ctlCode(t *testing.T, err error) *link.CtlError {
	t.Helper()
	var ce *link.CtlError
	require.ErrorAs(t, err, &ce)
	return ce
}

// agentEvents 返回 Profile 的 profile.agent_selected 事件（旧在前）。
func (e *env) agentEvents(profileID string) []db.BrowserProfileEvent {
	e.t.Helper()
	evs, err := e.st.Q.ListBrowserProfileEvents(e.ctx, db.ListBrowserProfileEventsParams{ProfileID: profileID, Lim: 100})
	require.NoError(e.t, err)
	var out []db.BrowserProfileEvent
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Event == string(apigen.BrowserProfileEventAgentSelected) {
			out = append(out, evs[i])
		}
	}
	return out
}

func browserStarts(reqs []string) int {
	n := 0
	for _, r := range reqs {
		if strings.HasPrefix(r, "POST /desktop/browser/start") {
			n++
		}
	}
	return n
}

func TestProfileUseNotAllowed(t *testing.T) {
	e := newEnv(t)
	e.selectable("work")
	e.profile("secret")
	a := e.orb("A")
	e.bind(a, "", "")
	tid := e.threadOf(a)

	_, errSecret := e.use(a, tid, "secret", false)
	_, errMissing := e.use(a, tid, "nope", false)
	secret, missing := ctlCode(t, errSecret), ctlCode(t, errMissing)
	assert.Equal(t, "profile_not_allowed", secret.Code)
	assert.Equal(t, *secret, *missing, "不允许与不存在的错误完全相同")
	_, err := e.use(a, tid, "secret", true)
	assert.Equal(t, *secret, *ctlCode(t, err), "只读同样不允许")
	assert.Zero(t, browserStarts(e.fo.orbd(a).requests()), "被拒时不动浏览器")
	assert.Nil(t, e.desk(a).ProfileID)
}

func TestProfileUseControlUser(t *testing.T) {
	for _, state := range []apigen.OrbDesktopControlState{apigen.OrbDesktopControlStateUser, apigen.OrbDesktopControlStateAsk} {
		t.Run(string(state), func(t *testing.T) {
			e := newEnv(t)
			e.selectable("work")
			a := e.orb("A")
			e.bind(a, "", "")
			e.control(a, state)
			tid := e.threadOf(a)
			for _, name := range []string{"work", ""} {
				_, err := e.use(a, tid, name, false)
				assert.Equal(t, "control_user", ctlCode(t, err).Code, "name=%q", name)
			}
			assert.Empty(t, e.fo.orbd(a).requests(), "主人操作桌面时不碰 orbd")

			e.control(a, apigen.OrbDesktopControlStateAgent)
			_, err := e.use(a, tid, "work", false)
			require.NoError(t, err, "agent 状态允许")
		})
	}
}

func TestProfileUseAutomationOrb(t *testing.T) {
	e := newEnv(t)
	p := e.selectable("work")
	a := e.orb("A")
	e.bind(a, p, "")
	e.svc.BeforeReady(e.ctx, a)
	require.NoError(t, e.st.Q.SetOrbAutomation(e.ctx, db.SetOrbAutomationParams{Automation: true, ID: a}))
	tid := e.threadOf(a)

	_, err := e.use(a, tid, "work", false)
	assert.Equal(t, "automation_orb", ctlCode(t, err).Code)
	_, err = e.use(a, tid, "work", true)
	assert.Equal(t, "automation_orb", ctlCode(t, err).Code, "只读也不行")

	res, err := e.use(a, tid, "", false)
	require.NoError(t, err, "none 允许")
	assert.Nil(t, res.Profile)
	assert.Equal(t, apigen.OrbBrowserStatusRunning, res.Browser)
	assert.Nil(t, e.desk(a).ProfileID)
	assert.Nil(t, e.get(p).HolderOrbID, "解除后释放租约")
}

func TestProfileUseInUse(t *testing.T) {
	e := newEnv(t)
	p := e.selectable("work")
	b := e.orb("机密的项目线程")
	e.bind(b, p, "")
	e.svc.BeforeReady(e.ctx, b)
	require.Equal(t, b, *e.get(p).HolderOrbID)
	bThread := e.threadOf(b)
	a := e.orb("A")
	e.bind(a, "", "")
	tid := e.threadOf(a)

	_, err := e.use(a, tid, "work", false)
	ce := ctlCode(t, err)
	assert.Equal(t, "profile_in_use", ce.Code)
	for _, leak := range []string{"机密的项目线程", bThread, b} {
		assert.NotContains(t, ce.Message, leak, "消息不带持有方")
	}
	assert.Equal(t, b, *e.get(p).HolderOrbID, "没有接管")
	assert.Empty(t, e.fo.modes, "没有向原持有者发 profile.mode")
	assert.NotContains(t, e.events(p), string(apigen.BrowserProfileEventTakenOver))
	assert.Zero(t, browserStarts(e.fo.orbd(a).requests()))

	res, err := e.use(a, tid, "work", true)
	require.NoError(t, err, "--readonly 在占用时可用")
	require.NotNil(t, res.Profile)
	assert.Equal(t, apigen.LinkCtlProfileUseProfile{Name: "work", Mode: apigen.BrowserProfileAccessReadonly}, *res.Profile)
	assert.Equal(t, apigen.OrbBrowserStatusRunning, res.Browser)
	assert.Equal(t, b, *e.get(p).HolderOrbID, "只读不影响原持有者")
	assert.Equal(t, accessReadonly, e.desk(a).ProfileMode)
	assert.Empty(t, e.fo.modes)
	evs := e.agentEvents(p)
	require.Len(t, evs, 1)
	assert.JSONEq(t, `{"threadId":"`+tid+`","mode":"readonly"}`, evs[0].Detail)
}

func TestProfileUseSwitchAndNone(t *testing.T) {
	e := newEnv(t)
	work := e.selectable("work")
	a := e.orb("A")
	e.bind(a, "", "")
	tid := e.threadOf(a)
	name, src := "家里", apigen.OrbDesktopProxySourceProfile
	o := e.fo.orbd(a)
	o.mu.Lock()
	o.proxy = &apigen.OrbDesktopProxyState{Mode: apigen.OrbDesktopProxyModeProxy, ProxyName: &name, Source: &src}
	o.mu.Unlock()

	res, err := e.use(a, tid, "work", false)
	require.NoError(t, err)
	assert.Equal(t, apigen.LinkCtlProfileUseResult{
		Profile: &apigen.LinkCtlProfileUseProfile{Name: "work", Mode: apigen.BrowserProfileAccessExclusive},
		Browser: apigen.OrbBrowserStatusRunning, Proxy: new("家里 (via profile)"),
	}, res, "proxy 取 orbd 回包里转发器的状态，格式同 desktop status 的 proxy 行")
	assert.Equal(t, a, *e.get(work).HolderOrbID)
	assert.Equal(t, work, *e.desk(a).ProfileID)
	reqs := e.fo.orbd(a).requests()
	assert.Equal(t, "POST /desktop/browser/start?", last(reqs), "装载之后启动浏览器")
	assert.Equal(t, apigen.OrbBrowserStatusRunning, e.fo.applied[a].Browser, "浏览器状态写进镜像")
	evs := e.agentEvents(work)
	require.Len(t, evs, 1)
	assert.JSONEq(t, `{"threadId":"`+tid+`","mode":"exclusive"}`, evs[0].Detail)
	require.NotNil(t, evs[0].OrbID)
	assert.Equal(t, a, *evs[0].OrbID)

	o.mu.Lock()
	o.proxy = nil
	o.mu.Unlock()
	res, err = e.use(a, tid, "", false)
	require.NoError(t, err)
	assert.Equal(t, apigen.LinkCtlProfileUseResult{Browser: apigen.OrbBrowserStatusRunning, Proxy: new("unsupported")}, res)
	assert.Nil(t, e.desk(a).ProfileID)
	assert.Nil(t, e.get(work).HolderOrbID)
	assert.Equal(t, 2, browserStarts(e.fo.orbd(a).requests()))
	evs = e.agentEvents(work)
	require.Len(t, evs, 2, "none 的事件记在原 Profile 上")
	assert.JSONEq(t, `{"threadId":"`+tid+`","mode":"none"}`, evs[1].Detail)

	// 浏览器没能启动 → browser_failed
	o.mu.Lock()
	o.notReady = true
	o.mu.Unlock()
	_, err = e.use(a, tid, "work", false)
	assert.Equal(t, "browser_failed", ctlCode(t, err).Code)
}

func TestProfileUseCaller(t *testing.T) {
	e := newEnv(t)
	e.selectable("work")
	a := e.orb("A")
	b := e.orb("B")
	e.bind(a, "", "")

	_, err := e.use(a, e.threadOf(b), "work", false)
	assert.Equal(t, "forbidden", ctlCode(t, err).Code, "线程不属于本 orb")
	_, err = e.use(a, "thr_missing", "work", false)
	assert.Equal(t, "forbidden", ctlCode(t, err).Code)

	tid := e.threadOf(a)
	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE threads SET archived_at = 5 WHERE id = ?`, tid)
	require.NoError(t, err)
	_, err = e.use(a, tid, "work", false)
	assert.Equal(t, "forbidden", ctlCode(t, err).Code, "已归档")
	_, err = e.svc.OnProfileList(e.ctx, a, json.RawMessage(`{"threadId":"`+tid+`"}`))
	assert.Equal(t, "forbidden", ctlCode(t, err).Code)
	assert.Empty(t, e.fo.orbd(a).requests())

	_, err = e.svc.OnProfileUse(e.ctx, a, json.RawMessage(`{"threadId":1}`))
	assert.Equal(t, link.CodeInvalidParams, ctlCode(t, err).Code)
}

func TestProfileList(t *testing.T) {
	e := newEnv(t)
	work := e.selectable("work")
	home := e.selectable("home")
	bpx := e.proxy("家里")
	_, err := e.svc.Update(e.ctx, home, apigen.BrowserProfilePatch{ProxyID: &bpx})
	require.NoError(t, err)
	secret := e.profile("secret")
	e.profile("hidden")
	b := e.orb("机密的项目线程")
	e.bind(b, work, "")
	e.svc.BeforeReady(e.ctx, b)
	a := e.orb("A")
	e.bind(a, secret, "")
	e.svc.BeforeReady(e.ctx, a)
	n := int64(3)
	rows, err := e.st.Q.SetBrowserProfileSiteCount(e.ctx, db.SetBrowserProfileSiteCountParams{SiteCount: &n, ID: work, OrbID: b, Fence: e.get(work).Fence, Screen: "main"})
	require.NoError(t, err)
	require.EqualValues(t, 1, rows)

	raw, err := e.svc.OnProfileList(e.ctx, a, json.RawMessage(`{"threadId":"`+e.threadOf(a)+`"}`))
	require.NoError(t, err)
	res := raw.(apigen.LinkCtlProfileListResult)
	assert.Equal(t, []apigen.LinkCtlProfileListItem{
		{Name: "home", ProxyName: new("家里")},
		{Name: "secret", Current: true, Mode: new(apigen.BrowserProfileAccessExclusive)},
		{Name: "work", InUse: true, SiteCount: &n},
	}, res.Profiles, "允许的加上当前的；不允许又不是当前的不列")

	b2, err := json.Marshal(res)
	require.NoError(t, err)
	for _, leak := range []string{"机密的项目线程", e.threadOf(b), b, "holder", "thread"} {
		assert.NotContains(t, string(b2), leak, "列表不带持有方信息")
	}

	// 当前 Profile 被持有者自己看到时不算 inUse
	raw, err = e.svc.OnProfileList(e.ctx, b, json.RawMessage(`{"threadId":"`+e.threadOf(b)+`"}`))
	require.NoError(t, err)
	got := raw.(apigen.LinkCtlProfileListResult).Profiles
	require.Len(t, got, 2)
	assert.Equal(t, apigen.LinkCtlProfileListItem{Name: "work", Current: true, Mode: new(apigen.BrowserProfileAccessExclusive), SiteCount: &n}, got[1])
}
