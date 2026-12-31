package agy

import (
	"context"
	"maps"
	"time"

	"github.com/Lynricsy/Oryn/internal/agy/acp"
	"github.com/Lynricsy/Oryn/internal/agy/agyapi"
	"github.com/Lynricsy/Oryn/internal/agy/conv"
)

// 模型名单的发现：agy 的 thought_level 只描述会话当前选中的模型，所以要逐个选中才知道每个模型的档位、默认档与窗口。
// 这件事只在登录、点刷新、以及父进程（重）启动后的第一个请求答完之后做，用一个不发 prompt 的探测会话；推理请求从不等它。

const (
	inspectTimeout = 15 * time.Second       // 逐个查看模型的总期限；到期用已经看到的
	windowWait     = 200 * time.Millisecond // 选中模型后等 usage_update（窗口）多久
	refreshWait    = 20 * time.Second       // 点刷新时最多等名单多久；没等到的照常在后台做完
)

// sighting 是从 agy 看到的模型名单：model 的全部可选值，与其中看过的模型的配置（按取值索引）。
type sighting struct {
	values []string
	found  map[string]conv.Discovered
	caps   acp.AgentCapabilities
	full   bool // 逐个看过，不只是会话当前的那个模型
}

// rosterOf 由一次 session/new 的 configOptions 取名单；档位只算在当前选中的模型头上。
func rosterOf(opts []acp.ConfigOption) sighting {
	m := acp.FindOption(opts, acp.ConfigModel)
	if m == nil {
		return sighting{}
	}
	v := sighting{values: m.Values(), found: map[string]conv.Discovered{}}
	if d, ok := selectedModel(opts, m.CurrentValue); ok {
		v.found[m.CurrentValue] = d
	}
	v.settle()
	return v
}

// selectedModel 读选中 value 之后的配置；configOptions 缺失或当前模型不是 value（agy 换成了别的）时 ok 为假。
func selectedModel(opts []acp.ConfigOption, value string) (conv.Discovered, bool) {
	m := acp.FindOption(opts, acp.ConfigModel)
	if m == nil || value == "" || m.CurrentValue != value {
		return conv.Discovered{}, false
	}
	d := conv.Discovered{LevelsKnown: true}
	if lv := acp.FindOption(opts, acp.ConfigThoughtLevel); lv != nil {
		d.Levels, d.Default = lv.Values(), lv.CurrentValue
	}
	return d, true
}

// settle 处理一个档位都没看到的情形：分不清是模型没有档位还是这版 agy 不报 thought_level，一律当作不知道。
func (v sighting) settle() {
	for _, d := range v.found {
		if len(d.Levels) > 0 {
			return
		}
	}
	for k, d := range v.found {
		d.LevelsKnown = false
		v.found[k] = d
	}
}

// inspect 在会话里逐个选中模型，记下各自的档位、默认档与窗口，最后换回原来的。单个模型选不中只跳过它。
func (e *engine) inspect(ctx context.Context, c *acp.Conn, id string, opts []acp.ConfigOption) sighting {
	v := rosterOf(opts)
	v.caps, v.full = c.Capabilities(), true
	mo := acp.FindOption(opts, acp.ConfigModel)
	if mo == nil {
		return v
	}
	ctx, cancel := context.WithTimeout(ctx, inspectTimeout)
	defer cancel()
	sizes := e.watchWindow(id)
	defer e.unwatchWindow(id)
	current, level := mo.CurrentValue, v.found[mo.CurrentValue].Default

	var order []string
	restore := false
	for _, value := range conv.ProbeValues(v.values) {
		if value == current {
			restore = true
			continue
		}
		order = append(order, value)
	}
	if restore {
		order = append(order, current)
	}
	for _, value := range order {
		select {
		case <-sizes: // 上一个模型迟到的重复通知
		default:
		}
		resp, err := c.SetConfigOption(ctx, acp.SetConfigOptionRequest{SessionID: id, ConfigID: mo.ID, Value: value})
		if err != nil {
			e.log.Debug("antigravity: 查看模型配置失败", "model", value, "err", err)
			if ctx.Err() != nil || connDone(c) {
				break
			}
			continue
		}
		d, ok := selectedModel(resp.ConfigOptions, value)
		if !ok {
			continue
		}
		if d.Default != "" {
			d.Inherited = d.Default == level
			level = d.Default
		}
		if first := v.found[value]; first.LevelsKnown {
			d = first // 会话刚建好时的读数没有沿用问题
		}
		if sizes != nil {
			// 等不到就不再收窗口：迟到的通知会算到下一个模型头上
			if d.Window = waitWindow(ctx, sizes); d.Window == 0 {
				sizes = nil
			}
		}
		v.found[value] = d
	}
	v.settle()
	return v
}

func waitWindow(ctx context.Context, sizes <-chan int) int {
	t := time.NewTimer(windowWait)
	defer t.Stop()
	select {
	case n := <-sizes:
		return n
	case <-t.C:
	case <-ctx.Done():
	}
	return 0
}

// watchWindow 开始收一个探测会话的 usage_update.size，只留最新的一个。
func (e *engine) watchWindow(id string) <-chan int {
	ch := make(chan int, 1)
	e.mu.Lock()
	e.windows[id] = ch
	e.mu.Unlock()
	return ch
}

func (e *engine) unwatchWindow(id string) {
	e.mu.Lock()
	delete(e.windows, id)
	e.mu.Unlock()
}

// sawWindow 在读循环里调用（唯一的发送方，腾空后必定放得下）。
func (e *engine) sawWindow(id string, size int64) {
	e.mu.Lock()
	ch := e.windows[id]
	e.mu.Unlock()
	if ch == nil || size <= 0 {
		return
	}
	select {
	case <-ch:
	default:
	}
	ch <- int(size)
}

// discovery 是一次进行中的名单发现。
type discovery struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// discover 在后台发现一次模型名单，返回它结束时关闭的 channel；已有进行中的就搭那一次。slot 决定怎么占活会话名额。
func (e *engine) discover(slot func(context.Context, *session) error) <-chan struct{} {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.discovery != nil {
		return e.discovery.done
	}
	d := &discovery{done: make(chan struct{})}
	if e.closed {
		close(d.done)
		return d.done
	}
	ctx, cancel := context.WithTimeout(e.life, 2*rpcTimeout)
	d.cancel = cancel
	e.discovery = d
	e.wg.Go(func() {
		defer func() {
			cancel()
			e.mu.Lock()
			e.discovery = nil
			e.mu.Unlock()
			close(d.done)
		}()
		// 登记之后才看账号：登出先改账号状态再停发现（stopDiscovery），两边总有一处拦得住
		gen, ok := e.svc.signedIn()
		if !ok {
			return
		}
		v, err := e.probe(ctx, true, slot)
		if err != nil {
			e.log.Debug("antigravity: 没能更新模型名单", "err", err)
			return
		}
		e.svc.updateRoster(gen, v)
	})
	return d.done
}

// discoverSoon 在父进程（重）启动后还没发现过名单时起一次后台发现。只用现成的父进程与空着的名额：不为它起进程，
// 也不为它回收会话；没有空名额就留到下一个请求答完再试。
func (e *engine) discoverSoon() {
	e.mu.Lock()
	due := e.discoverDue && e.conn != nil && !connDone(e.conn) && len(e.slots)+e.zombieN < e.maxSessions
	e.mu.Unlock()
	if due {
		e.discover(e.freeSlot)
	}
}

// stopDiscovery 取消进行中的发现并等它退出。
func (e *engine) stopDiscovery() {
	e.mu.Lock()
	d := e.discovery
	e.mu.Unlock()
	if d != nil {
		d.cancel()
		<-d.done
	}
}

// freeSlot 只在有空名额时占一个，不排队也不回收别的会话。
func (e *engine) freeSlot(_ context.Context, s *session) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.slots)+e.zombieN >= e.maxSessions {
		return conv.NewError(conv.KindConcurrency, "没有空着的会话名额")
	}
	e.slots[s] = true
	return nil
}

// capabilities 是最近一次握手的能力。
func (e *engine) capabilities() acp.AgentCapabilities {
	e.mu.Lock()
	c := e.conn
	e.mu.Unlock()
	if c == nil {
		return acp.AgentCapabilities{}
	}
	return c.Capabilities()
}

// fillDiscovered 用 old 补上 d 里没看到的部分。
func fillDiscovered(d, old conv.Discovered) conv.Discovered {
	if !d.LevelsKnown {
		d.Levels, d.LevelsKnown, d.Default, d.Inherited = old.Levels, old.LevelsKnown, old.Default, old.Inherited
	}
	if d.Window == 0 {
		d.Window = old.Window
	}
	return d
}

// roster 把看到的名单变成目录。没看到的部分依次取 learned（本进程之前看到的）、prev（库里的名单）：
// 只看了当前模型时照抄 prev，逐个看过之后 prev 只用来补元数据表之外的模型（表里的以表为准，旧版本存的档位不可靠）。
func (v sighting) roster(learned map[string]conv.Discovered, prev []agyapi.Model) []agyapi.Model {
	found := maps.Clone(v.found)
	if found == nil {
		found = map[string]conv.Discovered{}
	}
	fill := func(id string, old conv.Discovered) { found[id] = fillDiscovered(found[id], old) }
	for id, d := range learned {
		fill(id, d)
	}
	for _, m := range prev {
		if !v.full || !conv.InTable(m.ID) {
			fill(m.ID, conv.Discovered{Levels: m.Efforts, LevelsKnown: true, Default: m.DefaultEffort, Window: m.ContextWindow})
		}
	}
	models := conv.Roster(v.values, found)
	audio := v.caps.PromptCapabilities.Audio
	// 视频走内嵌资源；旧版 agy 只有 embeddedContext 而不收媒体，所以两样都要有
	video := audio && v.caps.PromptCapabilities.EmbeddedContext
	for i, m := range models {
		if !conv.MediaInputs(m.ID) {
			continue
		}
		if audio {
			models[i].Input = append(models[i].Input, "audio")
		}
		if video {
			models[i].Input = append(models[i].Input, "video")
		}
	}
	return models
}
