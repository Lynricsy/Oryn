package coord

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/library"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/orbsock"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 第二层：助手的电脑（M19 步骤 4.3）。普通 orb（computer = 1），第一次用到时创建，冻结或停机时在调用前唤醒。助手进程仍在
// 协调宿主的沙箱里，经宿主工具遥控 orb 里不调模型的 omp 工具执行器（orbd 的 computer.* ctl）：computer_<name> 原样转发参数，
// 结果（含 image 块）原样透传，流式输出经 host_tool_update 转给 omp，取消传到 orbd。操作只落在助手的电脑上，不写审计（同
// artifact 工具）。
//
// M44：电脑按 Bot 绑定（bots.computer_binding）。shared 用全库至多一台的共享电脑（删了就重建，跨 Bot 用租约互斥，见
// computer_lease.go）；none 不下发 computer_* 工具；orb id 是这个 Bot 的独立电脑，不存在、已删除、失败或唤醒不了时回
// computer_unavailable，不重建也不退回共享。单飞锁、工具定义缓存与租约都按绑定键（compShared 或独立电脑的 orb id）分。

// 工具名与错误码。
const (
	computerToolPrefix   = "computer_"
	ToolComputerStatus   = "computer_status"
	ToolComputerUpload   = "computer_upload"
	ToolComputerDownload = "computer_download"
	ToolComputerRecord   = "computer_record"
	// CodeComputerStarting 是助手的电脑在等待时长内没有就绪（HTTP 409）。
	CodeComputerStarting = "computer_starting"
	// CodeComputerUnavailable 是 Bot 不用电脑，或它绑定的独立电脑不可用（M44，HTTP 409）。
	CodeComputerUnavailable = "computer_unavailable"
)

// 时长与特性。
const (
	// computerReadyWait 是等待电脑就绪（hello 含 computer）的上限。
	computerReadyWait = 90 * time.Second
	// computerPoll 是等待就绪时的复查间隔。
	computerPoll = 500 * time.Millisecond
	// computerCallTimeout 是 computer_* 单次调用的上限（同时作为 computer.call 的 timeoutSec 下发）。
	computerCallTimeout = 30 * time.Minute
	// computerCancelWait 是调用被取消后发 computer.cancel 的应答上限。
	computerCancelWait = 10 * time.Second
	// computerTouchEvery 是长调用期间记 agent 活动的间隔（电脑没有线程，靠它推迟空闲冻结）。
	computerTouchEvery = time.Minute
	// featureComputer 是 orbd 在 hello 里上报的工具执行器特性。
	featureComputer = "computer"
	// computerDescPrefix 是电脑里的工具描述的前缀。
	computerDescPrefix = "[On your computer] "
	// compShared 是共享电脑的绑定键（单飞锁、工具定义缓存与租约）。
	compShared = bots.ComputerShared
	// computerBindingOwn 是 PUT bots/{id}/computer/binding 的「给它一台自己的电脑」。
	computerBindingOwn = "own"
)

// computerTools 是向执行器要定义的内置工具（computer.start 的 names）。
var computerTools = []string{"bash", "read", "write", "edit", "grep", "glob", "find", "ast_grep", "ast_edit", "eval", "lsp", "wait"}

// computerState 是助手的电脑的进程内状态；零值可用。
type computerState struct {
	mu sync.Mutex
	// sems 让创建、唤醒与工具定义刷新按绑定键单飞（容量 1 的信号量，等待可随 ctx 放弃）。
	sems map[string]chan struct{}
	// calls 是在途的 computer.call：callId → 所在 orb 与流式输出的去处。
	calls map[string]computerCall
	// tools 是按绑定键的工具定义缓存。共享电脑的那份启动后第一次读取时取 assistant_settings 的值作初值，更新时一并存库；
	// 独立电脑的只在内存（持久化留到 M45）。
	tools map[string]computerToolCache
	// leases 是屏幕锁（M45 D3）与旧 orbd 上共享电脑的跨 Bot 租约（M44），见 computer_lease.go。
	leases leaseBook
	// wait / poll（仅测试）覆盖 computerReadyWait / computerPoll。
	wait, poll time.Duration
}

// computerToolCache 是一台电脑的工具定义（JSON 数组；空串 = 没有缓存）与其 omp 版本。
type computerToolCache struct {
	tools, version string
}

type computerCall struct {
	orbID  string
	update func(json.RawMessage)
}

func (c *computerState) sem(key string) chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sems == nil {
		c.sems = map[string]chan struct{}{}
	}
	ch := c.sems[key]
	if ch == nil {
		ch = make(chan struct{}, 1)
		c.sems[key] = ch
	}
	return ch
}

func (c *computerState) lock(ctx context.Context, key string) error {
	select {
	case c.sem(key) <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *computerState) unlock(key string) { <-c.sem(key) }

func (c *computerState) register(callID string, cc computerCall) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.calls == nil {
		c.calls = map[string]computerCall{}
	}
	c.calls[callID] = cc
}

func (c *computerState) unregister(callID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.calls, callID)
}

// onComputerUpdate 把 orbd 的 computer.update 转给对应调用的 host_tool_update；不认识的调用或来自别的 orb 的丢弃。
func (s *Service) onComputerUpdate(orbID, callID string, partial json.RawMessage) {
	s.comp.mu.Lock()
	cc, ok := s.comp.calls[callID]
	s.comp.mu.Unlock()
	if !ok || cc.orbID != orbID || cc.update == nil {
		return
	}
	cc.update(partial)
}

// hasComputerTools 报告缓存的工具定义是否非空。
func hasComputerTools(tools string) bool { return tools != "" && tools != "[]" }

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// ---- 绑定解析（M44）----

// compTarget 是一个 Bot 的电脑绑定的解析结果。
type compTarget struct {
	bot db.Bot
	// key 是单飞锁、工具定义缓存与租约的键：共享电脑为 compShared，独立电脑为它的 orb id；不用电脑为空。
	key string
	// screen 是这个 Bot 在电脑上的屏（M45），multi 是电脑的 orbd 是否支持多屏；都在解析出电脑之后由 withScreen 填写。
	screen string
	multi  bool
}

func (t compTarget) none() bool   { return t.key == "" }
func (t compTarget) shared() bool { return t.key == compShared }

// owner 是 Machines 的 botID 参数：共享电脑为空，独立电脑为 Bot id。
func (t compTarget) owner() string {
	if t.shared() {
		return ""
	}
	return t.bot.ID
}

// binding 是 Bot 的绑定原值（空按 shared）。
func (t compTarget) binding() string {
	if t.bot.ComputerBinding == "" {
		return bots.ComputerShared
	}
	return t.bot.ComputerBinding
}

// targetOf 按 Bot 的 computer_binding 解析电脑：shared（含空）→ 共享电脑，none → 不用电脑，其余是独立电脑的 orb id。
func targetOf(b db.Bot) compTarget {
	switch b.ComputerBinding {
	case bots.ComputerNone:
		return compTarget{bot: b}
	case bots.ComputerShared, "":
		return compTarget{bot: b, key: compShared}
	}
	return compTarget{bot: b, key: b.ComputerBinding}
}

// multiScreen 报告电脑 o 的 orbd 是否支持多屏：有活动 link 时看 hello 的 desktop-screens；离线（Features 为 nil）时按库里
// 是否上报过非 main 屏推断（只有支持多屏的 orbd 才会上报）。
func multiScreen(o apigen.Orb) bool {
	if o.Features != nil {
		return slices.Contains(o.Features, orbs.FeatureDesktopScreens)
	}
	return len(o.Screens) > 0
}

// withScreen 按电脑 o 填写 t 的屏（M45）：共享电脑且 orbd 支持多屏时主 Bot 用 main、专职 Bot 用它的 short_id（小写）；
// 独立电脑与旧 orbd 只有 main。short_id 不是合法的屏幕 id（或撞上 main）→ computer_unavailable 并写明。
func (t compTarget) withScreen(o apigen.Orb) (compTarget, error) {
	t.multi, t.screen = multiScreen(o), orbs.MainScreen
	if !t.multi || !t.shared() || bots.IsPrimary(t.bot) {
		return t, nil
	}
	id := strings.ToLower(bots.ShortID(t.bot))
	if !orbs.ValidScreenID(id) || id == orbs.MainScreen {
		return t, errf(CodeComputerUnavailable, "this bot's short id %q cannot name its own screen on the shared computer "+
			"(it must match ^[a-z0-9]{1,16}$ and not be %q); ask the owner to give it its own computer in Settings → Bots", id, orbs.MainScreen)
	}
	t.screen = id
	return t, nil
}

// screenParam 是 computer.call / computer.cancel 的 screen：main 省略（旧 orbd 不认识这个字段也照旧工作）。
func (t compTarget) screenParam() *string {
	if t.screen == "" || t.screen == orbs.MainScreen {
		return nil
	}
	return &t.screen
}

// screenQuery 是 orbd 本机 /desktop/* 路由的 ?screen=：main 省略。
func (t compTarget) screenQuery() url.Values {
	if p := t.screenParam(); p != nil {
		return url.Values{"screen": {*p}}
	}
	return nil
}

// isOwnBinding 报告绑定原值是否是独立电脑的 orb id。
func isOwnBinding(binding string) bool {
	return binding != "" && binding != bots.ComputerShared && binding != bots.ComputerNone
}

// botTarget 取 Bot botID 并解析它的电脑；不存在 → not_found。
func (s *Service) botTarget(ctx context.Context, botID string) (compTarget, error) {
	b, err := s.bots.Get(ctx, botID)
	if errors.Is(err, bots.ErrNotFound) {
		return compTarget{}, errf(CodeNotFound, "no bot %q", botID)
	}
	if err != nil {
		return compTarget{}, err
	}
	return targetOf(b), nil
}

// computerKey 返回 Bot botID 的绑定键（工具表用）：不用电脑为空；读取失败按共享电脑（工具照旧下发，调用时再报错）。
func (s *Service) computerKey(ctx context.Context, botID string) string {
	b, err := s.bots.Get(ctx, botID)
	if err != nil {
		slog.Warn("coord: 读取 Bot 的电脑绑定失败", "bot", botID, "err", err)
		return compShared
	}
	return targetOf(b).key
}

// errComputerNone 是 Bot 不用电脑时调用电脑的错误。
func errComputerNone() error {
	return errf(CodeComputerUnavailable, "This bot does not use a computer; ask the owner to change it in Settings → Bots")
}

// errComputerUnavailable 是 Bot 绑定的独立电脑不可用的错误（不重建、不退回共享）。
func errComputerUnavailable() error {
	return errf(CodeComputerUnavailable, "The computer bound to this bot is unavailable; ask the owner to fix it in Settings → Bots")
}

// computerGone 报告电脑是否已删除或删除中。
func computerGone(o apigen.Orb) bool {
	return string(o.State) == orbs.StateDeleting || string(o.State) == orbs.StateDeleted
}

// wakeUnavailable 报告唤醒独立电脑的错误是否说明它不可用（provider 没了、orb 没了、状态不允许）。
func wakeUnavailable(err error) bool {
	return errors.Is(err, orbs.ErrNoProvider) || errors.Is(err, orbs.ErrNotFound) || errors.Is(err, orbs.ErrInvalidState) ||
		errors.Is(err, orbs.ErrOrbGone) || errors.Is(err, orbs.ErrOrbLost)
}

// leaseName 是 Bot 在 computer_busy 里的称呼。
func leaseName(b db.Bot) string {
	if name := botName(b); name != "" {
		return name
	}
	if bots.IsPrimary(b) {
		return "The main assistant"
	}
	return "Another bot"
}

// createComputer 按助手设置的 provider 与类型建电脑（botID 为空 = 共享的那台）；provider 或类型不对回 invalid_request。
func (s *Service) createComputer(ctx context.Context, m Machines, botID string) (apigen.Orb, error) {
	a, err := s.loadSettings(ctx)
	if err != nil {
		return apigen.Orb{}, err
	}
	o, err := m.CreateComputer(ctx, botID, derefStr(a.provider), derefStr(a.orbTyp))
	if errors.Is(err, orbs.ErrNoProvider) || errors.Is(err, orbs.ErrBadType) {
		return apigen.Orb{}, errf(CodeInvalid, "cannot create the computer: %s", err.Error())
	}
	return o, err
}

// useComputer 返回 Bot botID 可用的电脑（按绑定解析，见 useTarget）。
func (s *Service) useComputer(ctx context.Context, botID string) (string, error) {
	t, err := s.botTarget(ctx, botID)
	if err != nil {
		return "", err
	}
	return s.useTarget(ctx, t)
}

// useTarget 返回 t 可用的电脑的 orb id（见 useOrb）。
func (s *Service) useTarget(ctx context.Context, t compTarget) (string, error) {
	o, err := s.useOrb(ctx, t)
	return o.ID, err
}

// useScreen 返回 t 可用的电脑，以及填好了屏（withScreen）的 t。
func (s *Service) useScreen(ctx context.Context, t compTarget) (compTarget, string, error) {
	o, err := s.useOrb(ctx, t)
	if err != nil {
		return t, "", err
	}
	t, err = t.withScreen(o)
	return t, o.ID, err
}

// useOrb 返回 t 可用的电脑（按绑定键单飞）。共享电脑没有则按助手设置的 provider 与类型创建；独立电脑不存在、已删除、
// 失败或唤醒不了 → computer_unavailable。非 ready 则唤醒并等到 ready 且 hello 含 computer，至多 computerReadyWait（超时
// computer_starting）。随后记一次 agent 活动，并在需要时刷新工具定义缓存。
func (s *Service) useOrb(ctx context.Context, t compTarget) (apigen.Orb, error) {
	if t.none() {
		return apigen.Orb{}, errComputerNone()
	}
	m, err := s.machinesOr()
	if err != nil {
		return apigen.Orb{}, err
	}
	if err := s.comp.lock(ctx, t.key); err != nil {
		return apigen.Orb{}, err
	}
	defer s.comp.unlock(t.key)
	o, ok, err := m.Computer(ctx, t.owner())
	if err != nil {
		return apigen.Orb{}, err
	}
	if t.shared() {
		if !ok || computerGone(o) {
			if o, err = s.createComputer(ctx, m, ""); err != nil {
				return apigen.Orb{}, err
			}
			slog.Info("coord: 已创建共享的助手电脑", "orb", o.ID)
		}
	} else if !ok || o.ID != t.key || computerGone(o) || string(o.State) == orbs.StateFailed {
		return apigen.Orb{}, errComputerUnavailable()
	}
	wait, poll := computerReadyWait, computerPoll
	if s.comp.wait > 0 {
		wait = s.comp.wait
	}
	if s.comp.poll > 0 {
		poll = s.comp.poll
	}
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	tick := time.NewTicker(poll)
	defer tick.Stop()
	woke := false
	for {
		ready, err := computerReady(o)
		if err != nil {
			return apigen.Orb{}, err
		}
		if ready {
			break
		}
		switch string(o.State) {
		case orbs.StateFrozen, orbs.StateStopped, orbs.StateFailed, orbs.StateFreezing, orbs.StateStopping:
			if string(o.State) == orbs.StateFailed && !t.shared() {
				return apigen.Orb{}, errComputerUnavailable()
			}
			if !woke {
				if err := m.Wake(ctx, o.ID); err != nil {
					if !t.shared() && wakeUnavailable(err) {
						return apigen.Orb{}, errComputerUnavailable()
					}
					return apigen.Orb{}, err
				}
				woke = true
			}
		case orbs.StateDeleting, orbs.StateDeleted:
			if !t.shared() {
				return apigen.Orb{}, errComputerUnavailable()
			}
			return apigen.Orb{}, orbs.ErrOrbGone
		}
		select {
		case <-ctx.Done():
			return apigen.Orb{}, ctx.Err()
		case <-deadline.C:
			return apigen.Orb{}, errf(CodeComputerStarting, "your computer is still starting; try again in a minute")
		case <-tick.C:
		}
		if o, ok, err = m.Computer(ctx, t.owner()); err != nil {
			return apigen.Orb{}, err
		}
		if !ok || !t.shared() && o.ID != t.key {
			if !t.shared() {
				return apigen.Orb{}, errComputerUnavailable()
			}
			return apigen.Orb{}, orbs.ErrOrbGone
		}
	}
	m.TouchAgent(ctx, o.ID)
	if err := s.refreshComputerTools(ctx, m, o, t.key); err != nil {
		// 工具定义取不到不影响文件传输；computer_* 调用会各自报错
		slog.Warn("coord: 取助手的电脑的工具定义失败", "orb", o.ID, "err", err)
	}
	return o, nil
}

// computerReady 报告电脑是否可用：ready 且已 hello 的 link 上报了 computer。link 在但没有该特性 → orbd_outdated。
func computerReady(o apigen.Orb) (bool, error) {
	if string(o.State) != orbs.StateReady || o.Features == nil {
		return false, nil
	}
	if !slices.Contains(o.Features, featureComputer) {
		return false, orbs.ErrOrbdOutdated
	}
	return true, nil
}

// refreshComputerTools 在 key 的缓存为空或缓存的版本与电脑的 omp 版本不同时，向执行器要一次工具定义并缓存；内容变了就让
// 用这台电脑的 Bot 的未归档助手对话在静止后重启 agent（下一轮带上新的 computer_* 工具）。调用方持有 key 的单飞锁。
func (s *Service) refreshComputerTools(ctx context.Context, m Machines, o apigen.Orb, key string) error {
	tools, version, err := s.cachedComputerTools(ctx, key)
	if err != nil {
		return err
	}
	if hasComputerTools(tools) && (o.AgentVersion == nil || *o.AgentVersion == version) {
		return nil
	}
	var res apigen.LinkCtlComputerStartResult
	if err := m.ComputerCall(ctx, o.ID, string(apigen.MethodComputerStart), apigen.LinkCtlComputerStartParams{Names: computerTools}, &res); err != nil {
		return err
	}
	if res.Tools == nil {
		res.Tools = []apigen.OmpFrame{}
	}
	b, err := json.Marshal(res.Tools)
	if err != nil {
		return err
	}
	fresh := string(b)
	if err := s.storeComputerTools(ctx, key, fresh, res.AgentVersion); err != nil {
		return err
	}
	if fresh != tools {
		slog.Info("coord: 助手的电脑的工具定义已更新", "orb", o.ID, "version", res.AgentVersion, "tools", len(res.Tools))
		s.refreshComputerConversations(ctx, key)
	}
	return nil
}

// cachedComputerTools 返回 key 缓存的工具定义（JSON 数组；空串 = 没有缓存）与其 omp 版本。共享电脑第一次读取时取库里的初值。
func (s *Service) cachedComputerTools(ctx context.Context, key string) (tools, version string, err error) {
	if key == "" {
		return "", "", nil
	}
	s.comp.mu.Lock()
	c, ok := s.comp.tools[key]
	s.comp.mu.Unlock()
	if ok || key != compShared {
		return c.tools, c.version, nil
	}
	row, err := s.st.Q.GetAssistantSettings(ctx)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return "", "", err
	default:
		c = computerToolCache{tools: derefStr(row.ComputerTools), version: derefStr(row.ComputerToolsVersion)}
	}
	s.comp.mu.Lock()
	defer s.comp.mu.Unlock()
	if cur, ok := s.comp.tools[key]; ok {
		return cur.tools, cur.version, nil
	}
	if s.comp.tools == nil {
		s.comp.tools = map[string]computerToolCache{}
	}
	s.comp.tools[key] = c
	return c.tools, c.version, nil
}

// storeComputerTools 缓存 key 的工具定义；共享电脑的一并存进 assistant_settings（下次启动时的初值）。
func (s *Service) storeComputerTools(ctx context.Context, key, tools, version string) error {
	if key == compShared {
		if err := s.st.Q.SetAssistantComputerTools(ctx, db.SetAssistantComputerToolsParams{
			ComputerTools: &tools, ComputerToolsVersion: &version, UpdatedAt: s.nowMs(),
		}); err != nil {
			return err
		}
	}
	s.comp.mu.Lock()
	defer s.comp.mu.Unlock()
	if s.comp.tools == nil {
		s.comp.tools = map[string]computerToolCache{}
	}
	s.comp.tools[key] = computerToolCache{tools: tools, version: version}
	return nil
}

// refreshComputerConversations 让绑定键为 key 的 Bot 的未归档助手对话在静止后重启 agent。
func (s *Service) refreshComputerConversations(ctx context.Context, key string) {
	kind, archived := threads.KindAssistant, false
	rows, err := s.st.Q.ListThreads(ctx, db.ListThreadsParams{Kind: &kind, Archived: &archived})
	if err != nil {
		slog.Warn("coord: 列出助手对话失败", "err", err)
		return
	}
	keys := map[string]string{}
	for _, t := range rows {
		botID := bots.PrimaryID
		if t.BotID != nil && *t.BotID != "" {
			botID = *t.BotID
		}
		k, ok := keys[botID]
		if !ok {
			k = s.computerKey(ctx, botID)
			keys[botID] = k
		}
		if k == key {
			s.th.RefreshAgent(ctx, t.ID)
		}
	}
}

// computerToolList 解析 key 缓存的工具定义，只保留 computerTools 里的名字。
func (s *Service) computerToolList(ctx context.Context, key string) []apigen.OmpFrame {
	raw, _, err := s.cachedComputerTools(ctx, key)
	if err != nil {
		slog.Warn("coord: 读取助手的电脑的工具定义失败", "err", err)
		return nil
	}
	if raw == "" {
		return nil
	}
	var defs []apigen.OmpFrame
	if err := json.Unmarshal([]byte(raw), &defs); err != nil {
		slog.Warn("coord: 助手的电脑的工具定义无法解析", "err", err)
		return nil
	}
	out := defs[:0]
	for _, d := range defs {
		if name, _ := d["name"].(string); slices.Contains(computerTools, name) {
			out = append(out, d)
		}
	}
	return out
}

// computerDefs 返回追加到助手工具表的电脑工具（绑定键 key 的缓存）：定义改名为 computer_<name>，描述加前缀。
func (s *Service) computerDefs(ctx context.Context, key string) []apigen.OmpFrame {
	defs := s.computerToolList(ctx, key)
	out := make([]apigen.OmpFrame, 0, len(defs))
	for _, d := range defs {
		c := make(apigen.OmpFrame, len(d))
		for k, v := range d {
			c[k] = v
		}
		desc, _ := d["description"].(string)
		c["name"] = computerToolPrefix + d["name"].(string)
		if d["name"] == "bash" {
			// 审批发生在转发前。用现有标签区分共享电脑和 Bot 绑定的独立电脑，不让模型传机器名。
			c["label"] = "computer_bash · " + key
		}
		c["description"] = computerDescPrefix + desc
		out = append(out, c)
	}
	return out
}

// computerToolDefs 是用电脑的 Bot 始终有的四个电脑工具（其余 computer_* 来自缓存，见 computerDefs）。
func computerToolDefs() []apigen.OmpFrame {
	return []apigen.OmpFrame{
		tool(ToolComputerStatus, "Start or wake your computer (a persistent Linux machine that is yours alone) and report its state. The first time, the other computer_* tools become available from your next turn.", obj{}),
		tool(ToolComputerUpload, "Copy a file onto your computer: a library file (file) or a file under ~/library/out/ or ~/tmp/ (source).", obj{
			"file":      str("Library file id (afl_…)."),
			"source":    str("Path under this conversation's ~/library/out/ or ~/tmp/."),
			"path":      str("Destination path on your computer (absolute, or relative to its home directory)."),
			"overwrite": boolean("Replace an existing file (default false)."),
		}, "path"),
		tool(ToolComputerDownload, "Save a file from your computer into the owner's library (at most 100 MiB).", obj{
			"path":   str("Path of the file on your computer."),
			"name":   str("File name in the library (default: the file's name)."),
			"shared": boolean("Share it with every conversation (default: only this conversation)."),
		}, "path"),
		tool(ToolComputerRecord, "Record your computer's desktop (its screen, not this conversation) as an MP4 video: call it with start, show what you want on the desktop, then call it with stop. "+
			"A recording lasts at most 10 minutes and stops by itself after that. stop saves the video into the owner's library (at most 100 MiB; a larger video stays on your computer). "+
			"Your computer sleeps when idle, which pauses the recording too: keep operating the desktop while recording and call stop as soon as you are done. "+
			"When the owner takes over the desktop the recording ends by itself before their input reaches the screen, and no recording can start while they hold it.", obj{
			"action": enum("start begins a recording; stop ends it and saves the video.", recordStart, recordStop),
		}, "action"),
	}
}

// computerTool 分派电脑工具：只给全局助手，按对话所属 Bot 的绑定取电脑（不用电脑 → computer_unavailable）。上传与下载按
// 文件类工具限速。
func (s *Service) computerTool(ctx context.Context, c toolCtx) threads.HostToolResult {
	if c.Kind != threads.KindAssistant {
		return failResult(errf("unknown_tool", "no tool named %q", c.Name))
	}
	bot, err := s.threadBot(ctx, c.ThreadID)
	if err != nil {
		return failResult(err)
	}
	t := targetOf(bot)
	if t.none() {
		return failResult(errComputerNone())
	}
	var v any
	switch c.Name {
	case ToolComputerStatus:
		v, err = s.toolComputerStatus(ctx, t)
	case ToolComputerUpload, ToolComputerDownload:
		if !s.lim.allow(c.ThreadID+"|file", s.cfg.Now(), fileRules) {
			return failResult(errf(CodeRateLimited, "file tool limit reached (120 per 10 minutes per conversation)"))
		}
		if c.Name == ToolComputerUpload {
			v, err = s.toolComputerUpload(ctx, c, t)
		} else {
			v, err = s.toolComputerDownload(ctx, c, t)
		}
	case ToolComputerRecord:
		return s.toolComputerRecord(ctx, c, t)
	default:
		return s.computerProxy(ctx, c, t)
	}
	if err != nil {
		return failResult(err)
	}
	return threads.HostToolResult{Text: jsonText(v), Details: v}
}

// takeLease 为对话 c 取电脑的锁（t 已经 withScreen），返回调用结束时的放回函数：orbd 支持多屏时取这块屏的屏幕锁
// （持有者是对话，M45 D3）；旧 orbd 上的共享电脑取跨 Bot 的整机租约（M44）；旧 orbd 上的独立电脑不加锁。
func (s *Service) takeLease(ctx context.Context, c toolCtx, t compTarget) (func(), error) {
	switch {
	case t.multi:
		return s.comp.leases.acquire(ctx, t.key+"/"+t.screen, c.ThreadID, "", c.ThreadID, func(holder, _ string) error {
			return errf(CodeScreenBusy, "your screen is in use by another conversation of yours (%q); it is freed when that conversation's turn ends "+
				"or after 2 idle minutes, so do something that does not need the computer and try again later", s.conversationTitle(ctx, holder))
		})
	case t.shared():
		return s.comp.leases.acquire(ctx, t.key, t.bot.ID, leaseName(t.bot), c.ThreadID, computerBusy)
	}
	return func() {}, nil
}

// computerBusy 是旧 orbd 上共享电脑的整机租约排队超时的错误（M44）。
func computerBusy(_, name string) error {
	return errf(CodeComputerBusy, "%s is using the shared computer", name)
}

// conversationTitle 是 screen_busy 里对持有对话的称呼：标题，没有标题时用 id。
func (s *Service) conversationTitle(ctx context.Context, threadID string) string {
	if t, err := s.st.Q.GetThread(context.WithoutCancel(ctx), threadID); err == nil && t.Title != "" {
		return store.DisplayTitle(t.Title)
	}
	return threadID
}

// CodeScreenUnavailable 是 orbd 拉起这个 Bot 的屏失败（M45；orbd 的同名错误码，换成说给助手听的消息，HTTP 503）。
const CodeScreenUnavailable = "screen_unavailable"

// screenErr 把 orbd 的 screen_unavailable 换成说给助手听的消息（码不变）；其余原样返回。
func screenErr(err error) error {
	if errCode(err) == CodeScreenUnavailable {
		return errf(CodeScreenUnavailable, "Your screen on the computer could not start; try again in a minute, or ask the owner to check the computer in Settings → Bots")
	}
	return err
}

// computerCallParams 是 computer.call 的参数（args 原样转发，不经 map 往返）。
type computerCallParams struct {
	CallID     string          `json:"callId"`
	Tool       string          `json:"tool"`
	Args       json.RawMessage `json:"args"`
	TimeoutSec int             `json:"timeoutSec"`
	// Screen 是执行的屏（M45）；省略 = main。
	Screen *string `json:"screen,omitempty"`
}

// computerProxy 把 computer_<name> 转给电脑里这个 Bot 的屏的执行器：先取锁（takeLease）；结果原样透传，流式输出转成
// host_tool_update，调用被取消（omp 取消或超时）时向 orbd 发 computer.cancel。
func (s *Service) computerProxy(ctx context.Context, c toolCtx, t compTarget) threads.HostToolResult {
	name := strings.TrimPrefix(c.Name, computerToolPrefix)
	if !slices.ContainsFunc(s.computerToolList(ctx, t.key), func(d apigen.OmpFrame) bool { return d["name"] == name }) {
		return failResult(errf("unknown_tool", "no tool named %q (call computer_status first)", c.Name))
	}
	// 先解析电脑：锁的形态（屏幕锁或整机租约）取决于 orbd 是否支持多屏
	t, orbID, err := s.useScreen(ctx, t)
	if err != nil {
		return failResult(err)
	}
	release, err := s.takeLease(ctx, c, t)
	if err != nil {
		return failResult(err)
	}
	defer release()
	m := s.machines
	// callId 由控制面生成：omp 的调用 id 只在一个对话内唯一
	callID := ids.New("ccl")
	s.comp.register(callID, computerCall{orbID: orbID, update: c.Update})
	defer s.comp.unregister(callID)
	args := c.Args
	if len(args) == 0 || string(args) == "null" {
		args = json.RawMessage(`{}`)
	}
	stop := s.touchWhileRunning(ctx, m, orbID)
	var res struct {
		Result json.RawMessage `json:"result"`
	}
	err = m.ComputerCall(ctx, orbID, string(apigen.MethodComputerCall), computerCallParams{
		CallID: callID, Tool: name, Args: args, TimeoutSec: int(computerCallTimeout / time.Second), Screen: t.screenParam(),
	}, &res)
	stop()
	if err != nil {
		if ctx.Err() != nil {
			cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), computerCancelWait)
			if cerr := m.ComputerCall(cctx, orbID, string(apigen.MethodComputerCancel),
				apigen.LinkCtlComputerCancelParams{CallID: callID, Screen: t.screenParam()}, nil); cerr != nil {
				slog.Warn("coord: 取消助手的电脑里的工具失败", "orb", orbID, "call", callID, "err", cerr)
			}
			cancel()
		}
		return failResult(screenErr(err))
	}
	if len(res.Result) == 0 || string(res.Result) == "null" {
		return failResult(errf("orbd_error", "your computer answered without a result"))
	}
	return threads.HostToolResult{Raw: res.Result}
}

// touchWhileRunning 在调用期间每 computerTouchEvery 记一次 agent 活动（电脑没有线程，空闲冻结只看活动时间）；返回停止函数。
func (s *Service) touchWhileRunning(ctx context.Context, m Machines, orbID string) (stop func()) {
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(computerTouchEvery)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-t.C:
				m.TouchAgent(context.WithoutCancel(ctx), orbID)
			}
		}
	}()
	return func() { close(done) }
}

// toolComputerStatus 执行 computer_status：确保电脑可用并返回其状态（含这个 Bot 的屏）。
func (s *Service) toolComputerStatus(ctx context.Context, t compTarget) (any, error) {
	if _, err := s.useTarget(ctx, t); err != nil {
		return nil, err
	}
	st, err := s.computerStatus(ctx, t)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"orbId": st.OrbID, "state": st.State, "type": st.Type, "providerName": st.ProviderName, "toolsReady": st.ToolsReady,
		"screen": st.Screen}
	if st.ToolsReady {
		out["note"] = "Your computer is ready. If the computer_* tools are not in your tool list yet, they become available from your next turn."
	}
	if t.shared() {
		out["shared"] = true
	}
	return out, nil
}

// computerFileArgs 是 computer_upload / computer_download 的参数。
type computerFileArgs struct {
	Path      string `json:"path"`
	File      string `json:"file"`
	Source    string `json:"source"`
	Overwrite bool   `json:"overwrite"`
	Name      string `json:"name"`
	Shared    bool   `json:"shared"`
}

// toolComputerUpload 把文件库文件或协调宿主沙箱里的文件放到电脑上（orbd 的 PUT /fs/file）。
func (s *Service) toolComputerUpload(ctx context.Context, c toolCtx, t compTarget) (any, error) {
	var a computerFileArgs
	if err := decodeArgs(c.Args, &a); err != nil {
		return nil, err
	}
	p := strings.TrimSpace(a.Path)
	file, source := strings.TrimSpace(a.File), strings.TrimSpace(a.Source)
	switch {
	case p == "":
		return nil, errf(CodeInvalid, "path is required")
	case (file == "") == (source == ""):
		return nil, errf(CodeInvalid, "pass exactly one of file and source")
	}
	if err := s.libraryReady(); err != nil {
		return nil, err
	}
	orbID, err := s.useTarget(ctx, t)
	if err != nil {
		return nil, err
	}
	var (
		body io.ReadCloser
		size int64
	)
	if file != "" {
		f, err := s.visibleFile(ctx, c.ThreadID, file)
		if err != nil {
			return nil, err
		}
		rc, _, err := s.lib.Open(ctx, f.ID)
		if err != nil {
			return nil, libErr(err)
		}
		body, size = rc, f.Size
	} else if body, size, err = s.fetchSource(ctx, c.ThreadID, source); err != nil {
		return nil, err
	}
	defer body.Close()
	if size > s.transferMax() {
		return nil, errf(CodeTooLarge, "the file exceeds %d MiB", s.transferMax()>>20)
	}
	res, err := s.orbDoAt(ctx, s.machines, orbID, nil, orbRequest{method: http.MethodPut, path: "/fs/file",
		query: writeQuery(p, a.Overwrite), body: body, size: size})
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var e apigen.FsEntry
	if err := json.NewDecoder(io.LimitReader(res.Body, orbJSONMax)).Decode(&e); err != nil {
		return nil, errf("orbd_error", "your computer answered an invalid response: %s", err.Error())
	}
	return map[string]any{"path": e.Path, "size": e.Size}, nil
}

// toolComputerDownload 把电脑上的文件存进文件库（上限 transferMax），并同步到本对话所在的协调宿主。
func (s *Service) toolComputerDownload(ctx context.Context, c toolCtx, t compTarget) (any, error) {
	if err := s.libraryReady(); err != nil {
		return nil, err
	}
	var a computerFileArgs
	if err := decodeArgs(c.Args, &a); err != nil {
		return nil, err
	}
	p := strings.TrimSpace(a.Path)
	if p == "" {
		return nil, errf(CodeInvalid, "path is required")
	}
	convOrb, err := s.conversationOrb(ctx, c.ThreadID)
	if err != nil {
		return nil, err
	}
	orbID, err := s.useTarget(ctx, t)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(a.Name)
	if name == "" {
		name = path.Base(p)
	}
	scope := library.ScopeConversation
	if a.Shared {
		scope = library.ScopeShared
	}
	f, err := s.saveComputerFile(ctx, c.ThreadID, convOrb, orbID, p, name, scope, library.SourceAssistant)
	if err != nil {
		return nil, err
	}
	return toFileItem(f), nil
}

// saveComputerFile 把电脑 orbID 上的文件 p 以 name 存进文件库（来源 source，上限 transferMax，超过回 too_large），并同步到
// 对话 threadID 所在的协调宿主 convOrb。computer_download 与 computer_record（来源为助手）、演示录制（来源为主人）共用。
func (s *Service) saveComputerFile(ctx context.Context, threadID, convOrb, orbID, p, name, scope, source string) (library.File, error) {
	tooLarge := errf(CodeTooLarge, "the file exceeds %d MiB", s.transferMax()>>20)
	res, err := s.orbDoAt(ctx, s.machines, orbID, nil, orbRequest{method: http.MethodGet, path: "/fs/file", query: url.Values{"path": {p}}})
	if err != nil {
		return library.File{}, err
	}
	defer res.Body.Close()
	if res.ContentLength > s.transferMax() {
		return library.File{}, tooLarge
	}
	f, err := s.lib.Put(ctx, library.PutParams{
		Name: name, ThreadID: threadID, Scope: scope, Source: source,
		R: &capReader{r: res.Body, max: s.transferMax()},
	})
	if errors.Is(err, errTransferTooLarge) || errors.Is(err, library.ErrTooLarge) {
		return library.File{}, tooLarge
	}
	if err != nil {
		return library.File{}, libErr(err)
	}
	s.syncLibrary(ctx, convOrb)
	return f, nil
}

// computer_record 的动作。
const (
	recordStart = "start"
	recordStop  = "stop"
)

// computerRecording 是 computer_record stop 的结果详情：LibraryFileID 只在视频存进了文件库时有。
type computerRecording struct {
	Recording     orbsock.DesktopRecording `json:"recording"`
	LibraryFileID string                   `json:"libraryFileId,omitempty"`
}

// toolComputerRecord 执行 computer_record：经电脑上 orbd 的本机路由开始或结束录屏；结束后视频不超过 transferMax 时存进
// 文件库（本对话可见），否则留在电脑上。录制中电脑空闲冻结会连 ffmpeg 一起暂停，工具描述已提醒及时 stop，不另行保活。
func (s *Service) toolComputerRecord(ctx context.Context, c toolCtx, t compTarget) threads.HostToolResult {
	var a struct {
		Action string `json:"action"`
	}
	if err := decodeArgs(c.Args, &a); err != nil {
		return failResult(err)
	}
	var (
		r   threads.HostToolResult
		err error
	)
	switch strings.TrimSpace(a.Action) {
	case recordStart:
		r, err = s.recordStart(ctx, c, t)
	case recordStop:
		r, err = s.recordStop(ctx, c, t)
	default:
		err = errf(CodeInvalid, "action must be start or stop")
	}
	if err != nil {
		return failResult(recordErr(err))
	}
	return r
}

// recordStart 开始录制这个 Bot 的屏（先取锁），详情为 {path}（录制完成后视频所在的电脑路径）。非 main 屏先让 orbd 拉起
// （已 park 或还没建过时；录屏路由本身不会拉起屏）。
func (s *Service) recordStart(ctx context.Context, c toolCtx, t compTarget) (threads.HostToolResult, error) {
	t, orbID, err := s.useScreen(ctx, t)
	if err != nil {
		return threads.HostToolResult{}, err
	}
	release, err := s.takeLease(ctx, c, t)
	if err != nil {
		return threads.HostToolResult{}, err
	}
	defer release()
	if p := t.screenParam(); p != nil {
		res, err := s.orbDoAt(ctx, s.machines, orbID, nil, orbRequest{method: http.MethodPost, path: "/desktop/screens/" + *p + "/ensure"})
		if err != nil {
			return threads.HostToolResult{}, screenErr(err)
		}
		res.Body.Close()
	}
	res, err := s.orbDoAt(ctx, s.machines, orbID, nil, orbRequest{method: http.MethodPost, path: "/desktop/record/start", query: t.screenQuery()})
	if err != nil {
		return threads.HostToolResult{}, screenErr(err)
	}
	defer res.Body.Close()
	var v struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, orbJSONMax)).Decode(&v); err != nil {
		return threads.HostToolResult{}, errf("orbd_error", "your computer answered an invalid response: %s", err.Error())
	}
	text := fmt.Sprintf("Recording your computer's desktop to %s. Keep operating the desktop (your computer sleeps when idle, which pauses the recording) "+
		"and call computer_record with action stop as soon as you are done; the recording stops by itself after 10 minutes.", v.Path)
	return threads.HostToolResult{Text: text, Details: v}, nil
}

// recordStop 结束这个 Bot 的屏上的录制（只停自己屏的：?screen= 选屏，别的屏的录制不受影响），并按大小决定是否存进文件库；
// 存库失败时视频仍留在电脑上，结果照常给出（录制已被 orbd 取走，不能丢）。
func (s *Service) recordStop(ctx context.Context, c toolCtx, t compTarget) (threads.HostToolResult, error) {
	if err := s.libraryReady(); err != nil {
		return threads.HostToolResult{}, err
	}
	convOrb, err := s.conversationOrb(ctx, c.ThreadID)
	if err != nil {
		return threads.HostToolResult{}, err
	}
	t, orbID, err := s.useScreen(ctx, t)
	if err != nil {
		return threads.HostToolResult{}, err
	}
	res, err := s.orbDoAt(ctx, s.machines, orbID, nil, orbRequest{method: http.MethodPost, path: "/desktop/record/stop", query: t.screenQuery()})
	if err != nil {
		return threads.HostToolResult{}, err
	}
	defer res.Body.Close()
	var d computerRecording
	if err := json.NewDecoder(io.LimitReader(res.Body, orbJSONMax)).Decode(&d.Recording); err != nil {
		return threads.HostToolResult{}, errf("orbd_error", "your computer answered an invalid response: %s", err.Error())
	}
	rec := d.Recording
	var b strings.Builder
	fmt.Fprintf(&b, "Recorded %s of your computer's desktop (%dx%d, %.1f MiB).", recordDuration(rec.DurationMs), rec.Width, rec.Height, float64(rec.Bytes)/(1<<20))
	switch rec.StoppedBy {
	case orbsock.RecordStoppedByLimit:
		b.WriteString(" It reached the 10-minute limit and stopped by itself.")
	case orbsock.RecordStoppedByError:
		b.WriteString(" It ended early because the recorder exited (for example the screen resolution changed).")
	case orbsock.RecordStoppedByControl:
		b.WriteString(" It ended early because the owner took over the desktop; it only covers what happened before that. Once they hand the desktop back, record again if you still need the rest.")
	}
	if rec.Truncated {
		b.WriteString(" The recorder did not finish cleanly, so the video may be incomplete.")
	}
	if rec.Bytes > s.transferMax() {
		fmt.Fprintf(&b, " The video is larger than %d MiB, so it was not saved into the library; it stays on your computer at %s.", s.transferMax()>>20, rec.Path)
		return threads.HostToolResult{Text: b.String(), Details: d}, nil
	}
	f, err := s.saveComputerFile(ctx, c.ThreadID, convOrb, orbID, rec.Path, path.Base(rec.Path), library.ScopeConversation, library.SourceAssistant)
	if err != nil {
		if ctx.Err() != nil {
			return threads.HostToolResult{}, err
		}
		fmt.Fprintf(&b, " Saving it into the library failed (%s); the video stays on your computer at %s (computer_download can retry).", err.Error(), rec.Path)
		return threads.HostToolResult{Text: b.String(), Details: d}, nil
	}
	d.LibraryFileID = f.ID
	fmt.Fprintf(&b, " Saved it into the library as %s (%s); the owner can play it in this conversation.", f.Name, f.ID)
	return threads.HostToolResult{Text: b.String(), Details: d}, nil
}

// recordDuration 把毫秒格式化成 m:ss。
func recordDuration(ms int64) string {
	sec := (ms + 500) / 1000
	return fmt.Sprintf("%d:%02d", sec/60, sec%60)
}

// recordErr 把 orbd 录屏路由的 409 错误码换成说给助手听的消息（码不变）；其余原样返回。
func recordErr(err error) error {
	var e *Error
	if !errors.As(err, &e) {
		return err
	}
	switch e.Code {
	case "screen_not_found":
		// 这块屏还没建过：上面不可能有录制
		return errf("not_recording", "no recording is running on your computer")
	case "already_recording":
		return errf(e.Code, "a recording is already running on your computer; call computer_record with action stop first")
	case "not_recording":
		return errf(e.Code, "no recording is running on your computer")
	case "not_ready":
		return errf(e.Code, "your computer's desktop is not ready yet; try again in a moment")
	case "control_user":
		return errf(e.Code, "the owner is operating your computer's desktop right now, so recording cannot start (their input must not be recorded); "+
			"do something that does not need the desktop, and record once they hand it back")
	case orbsock.CodeDemoRecording:
		// M47：主人在这块屏上录演示（同样是录制中，只是不归助手停）
		return errf(e.Code, "the owner is recording a demonstration on your computer's screen, so you cannot record now; "+
			"do something that does not need the desktop, and record once they finish")
	}
	return err
}

// ---- REST（M44：按 Bot；/assistant/computer* 是主 Bot 的别名）----

// ComputerStatus 返回 Bot botID 的电脑的状态（还没有、或不用电脑时 orbId 省略）与绑定。
func (s *Service) ComputerStatus(ctx context.Context, botID string) (apigen.AssistantComputer, error) {
	t, err := s.botTarget(ctx, botID)
	if err != nil {
		return apigen.AssistantComputer{}, err
	}
	return s.computerStatus(ctx, t)
}

// computerStatus 返回 t 的电脑的状态。独立电脑只认绑定的那台。M45：带这个 Bot 的屏（short_id 不能作屏幕 id 时省略，
// 调用时报错）、是否共享，以及这块屏借用的 Profile。
func (s *Service) computerStatus(ctx context.Context, t compTarget) (apigen.AssistantComputer, error) {
	out := apigen.AssistantComputer{Binding: new(t.binding()), Shared: new(t.shared())}
	if t.none() {
		return out, nil
	}
	m, err := s.machinesOr()
	if err != nil {
		return apigen.AssistantComputer{}, err
	}
	tools, _, err := s.cachedComputerTools(ctx, t.key)
	if err != nil {
		return apigen.AssistantComputer{}, err
	}
	out.ToolsReady = hasComputerTools(tools)
	o, ok, err := m.Computer(ctx, t.owner())
	if err != nil {
		return apigen.AssistantComputer{}, err
	}
	if !ok || !t.shared() && o.ID != t.key {
		return out, nil
	}
	out.OrbID, out.State, out.ProviderName, out.Type = &o.ID, &o.State, o.ProviderName, &o.Type
	if st, err := t.withScreen(o); err == nil {
		out.Screen = &st.screen
		out.ProfileID, out.ProfileMode, err = s.screenProfile(ctx, o.ID, st.screen)
		if err != nil {
			return apigen.AssistantComputer{}, err
		}
	}
	return out, nil
}

// screenProfile 返回电脑 orbID 上 screen 这块屏借用的 Profile 与使用方式（没有借用时都为 nil）。直接读 orb_desktops：
// 先借 Profile、还没用过的屏 orbd 没上报过，不在 Orb.screens 里，但绑定已经在库里。
func (s *Service) screenProfile(ctx context.Context, orbID, screen string) (*string, *apigen.BrowserProfileAccess, error) {
	d, err := s.st.Q.GetOrbDesktop(ctx, db.GetOrbDesktopParams{OrbID: orbID, Screen: screen})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil || d.ProfileID == nil {
		return nil, nil, err
	}
	return d.ProfileID, new(apigen.BrowserProfileAccess(d.ProfileMode)), nil
}

// WakeComputer 唤醒 Bot botID 的电脑（共享电脑没有则创建），等到就绪。
func (s *Service) WakeComputer(ctx context.Context, botID string) (apigen.AssistantComputer, error) {
	t, err := s.botTarget(ctx, botID)
	if err != nil {
		return apigen.AssistantComputer{}, err
	}
	if _, err := s.useTarget(ctx, t); err != nil {
		return apigen.AssistantComputer{}, codedOrbErr(err)
	}
	return s.computerStatus(ctx, t)
}

// PauseComputer 冻结 Bot botID 的电脑；没有（或不用电脑）→ not_found。
func (s *Service) PauseComputer(ctx context.Context, botID string) (apigen.AssistantComputer, error) {
	t, err := s.botTarget(ctx, botID)
	if err != nil {
		return apigen.AssistantComputer{}, err
	}
	if t.none() {
		return apigen.AssistantComputer{}, errf(CodeNotFound, "this bot does not use a computer")
	}
	m, err := s.machinesOr()
	if err != nil {
		return apigen.AssistantComputer{}, err
	}
	o, ok, err := m.Computer(ctx, t.owner())
	if err != nil {
		return apigen.AssistantComputer{}, err
	}
	if !ok || !t.shared() && o.ID != t.key {
		return apigen.AssistantComputer{}, errf(CodeNotFound, "the bot has no computer yet")
	}
	if err := m.Pause(ctx, o.ID, orbs.PauseFreeze); err != nil {
		return apigen.AssistantComputer{}, codedOrbErr(err)
	}
	return s.computerStatus(ctx, t)
}

// ResetComputer 删除 Bot botID 的电脑。共享电脑下次用到时重新创建（没有时无操作）；独立电脑删除后立即按助手设置建一台
// 新的并改绑（独立电脑不会自动重建）。不用电脑 → invalid_request。
func (s *Service) ResetComputer(ctx context.Context, botID string) (apigen.AssistantComputer, error) {
	t, err := s.botTarget(ctx, botID)
	if err != nil {
		return apigen.AssistantComputer{}, err
	}
	if t.none() {
		return apigen.AssistantComputer{}, errf(CodeInvalid, "this bot does not use a computer")
	}
	m, err := s.machinesOr()
	if err != nil {
		return apigen.AssistantComputer{}, err
	}
	if err := s.comp.lock(ctx, t.key); err != nil {
		return apigen.AssistantComputer{}, err
	}
	defer s.comp.unlock(t.key)
	o, ok, err := m.Computer(ctx, t.owner())
	if err != nil {
		return apigen.AssistantComputer{}, err
	}
	if ok && (t.shared() || o.ID == t.key) && !computerGone(o) {
		if err := m.Delete(ctx, o.ID); err != nil {
			return apigen.AssistantComputer{}, codedOrbErr(err)
		}
		slog.Info("coord: 已重置助手的电脑", "orb", o.ID, "bot", t.bot.ID)
	}
	if t.shared() {
		tools, _, err := s.cachedComputerTools(ctx, t.key)
		if err != nil {
			return apigen.AssistantComputer{}, err
		}
		return apigen.AssistantComputer{Binding: new(t.binding()), Shared: new(true), ToolsReady: hasComputerTools(tools)}, nil
	}
	n, err := s.createComputer(ctx, m, t.bot.ID)
	if err != nil {
		return apigen.AssistantComputer{}, codedOrbErr(err)
	}
	if err := s.rebind(ctx, t.bot.ID, n.ID); err != nil {
		return apigen.AssistantComputer{}, err
	}
	slog.Info("coord: 已为 Bot 新建独立电脑", "orb", n.ID, "bot", t.bot.ID)
	return s.ComputerStatus(ctx, t.bot.ID)
}

// SetComputerBinding 设置 Bot botID 的电脑绑定：shared、none，或 own（给它一台自己的电脑：已有未删除的就用它，没有就按
// 助手设置的 provider 与类型建一台，绑定写成该 orb id）。从独立电脑改成别的不删那台 orb，结果的 note 提示主人可以在
// orb 列表删除。绑定变了让这个 Bot 的对话在静止后重启（工具表随之更新）。
func (s *Service) SetComputerBinding(ctx context.Context, botID, binding string) (apigen.AssistantComputer, error) {
	t, err := s.botTarget(ctx, botID)
	if err != nil {
		return apigen.AssistantComputer{}, err
	}
	prev, next := t.binding(), binding
	switch binding {
	case bots.ComputerShared, bots.ComputerNone:
	case computerBindingOwn:
		if next, err = s.ownComputer(ctx, t.bot.ID); err != nil {
			return apigen.AssistantComputer{}, err
		}
	default:
		return apigen.AssistantComputer{}, errf(CodeInvalid, "binding must be shared, none or own")
	}
	if next != prev {
		if err := s.rebind(ctx, t.bot.ID, next); err != nil {
			return apigen.AssistantComputer{}, err
		}
	}
	out, err := s.ComputerStatus(ctx, t.bot.ID)
	if err != nil {
		return apigen.AssistantComputer{}, err
	}
	if isOwnBinding(prev) && next != prev {
		out.Note = new(fmt.Sprintf("这个 Bot 原来的独立电脑 %s 没有删除；不再需要时可以在 orb 列表里删除。", prev))
	}
	return out, nil
}

// ownComputer 返回 Bot botID 的独立电脑（未删除的；没有就按助手设置建一台），按 Bot 单飞。
func (s *Service) ownComputer(ctx context.Context, botID string) (string, error) {
	m, err := s.machinesOr()
	if err != nil {
		return "", err
	}
	key := "bot:" + botID
	if err := s.comp.lock(ctx, key); err != nil {
		return "", err
	}
	defer s.comp.unlock(key)
	o, ok, err := m.Computer(ctx, botID)
	if err != nil {
		return "", err
	}
	if ok && !computerGone(o) {
		return o.ID, nil
	}
	if o, err = s.createComputer(ctx, m, botID); err != nil {
		return "", codedOrbErr(err)
	}
	slog.Info("coord: 已为 Bot 新建独立电脑", "orb", o.ID, "bot", botID)
	return o.ID, nil
}

// rebind 写 Bot 的电脑绑定，并让它的对话在静止后重启（工具表随绑定变化）。
func (s *Service) rebind(ctx context.Context, botID, binding string) error {
	if err := s.bots.SetComputerBinding(ctx, botID, binding); err != nil {
		if errors.Is(err, bots.ErrNotFound) {
			return errf(CodeNotFound, "no bot %q", botID)
		}
		return err
	}
	s.OnBotChanged(ctx, botID)
	return nil
}

// codedOrbErr 把 orbs 的哨兵错误转成带码的协调层错误（REST 按码映射状态）；其余原样返回。
func codedOrbErr(err error) error {
	if code := orbErrCode(err); code != "" {
		return errf(code, "%s", err.Error())
	}
	return err
}
