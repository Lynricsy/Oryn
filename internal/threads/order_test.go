package threads

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// lanes 取走写给 agent 的用户消息，按写出的先后列成「正文 → 方式」。
func lanes(a *agentConn) (out []string) {
	for _, fr := range sent(a) {
		var m struct{ Type, Message, StreamingBehavior string }
		if json.Unmarshal([]byte(fr), &m) != nil || m.Message == "" {
			continue
		}
		if m.Type == "prompt" {
			m.Type = m.StreamingBehavior
		}
		out = append(out, m.Message+" "+m.Type)
	}
	return out
}

// Core 先交插话、再交排队的：没写明方式的几条都写成插话才保得住先后。写明排在后面的、定时等自动来源的不变。
func TestLaneOfPlainMessages(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	a := fakeAgent(64)
	attach(th, a, apigen.AgentStatusReady)
	auto := func(m AutoMessage) {
		_, err := f.s.Deliver(f.ctx, th.id, m, nil)
		require.NoError(t, err)
	}

	f.sendKeyed(th.id, "lane-key-1", promptText("主人一"), noReply)
	f.frame(th, `{"type":"agent_start"}`)
	f.sendKeyed(th.id, "lane-key-2", promptText("主人二"), noReply)
	auto(AutoMessage{Text: "派活", Steer: true, InOrder: true})
	auto(AutoMessage{Text: "派活后排", InOrder: true})
	auto(AutoMessage{Text: "定时"})
	auto(AutoMessage{Text: "回报", Steer: true})
	f.sendKeyed(th.id, "lane-key-3", `{"type":"follow_up","message":"主人后排"}`, noReply)
	f.sendKeyed(th.id, "lane-key-4", promptText("主人三"), noReply)
	assert.Equal(t, []string{"主人一 steer", "主人二 steer", "派活 steer", "派活后排 followUp", "定时 followUp", "回报 steer",
		"主人后排 follow_up", "主人三 steer"}, lanes(a))

	// 等主人作答：插话会撤掉那个提问。没写明方式的排在后面，同一方之后再发的也不越过它；主人在页面上忙时发的（steer）照旧
	f.frame(th, `{"type":"extension_ui_request","id":"ui-1","method":"select","title":"t","options":["a","b"]}`)
	auto(AutoMessage{Text: "派活二", Steer: true, InOrder: true})
	f.sendKeyed(th.id, "lane-key-5", promptText("分享"), noReply)
	f.sendKeyed(th.id, "lane-key-6", `{"type":"steer","message":"页面"}`, noReply)
	th.mu.Lock()
	for _, id := range th.live.PendingUIIDs() {
		th.live.ApplyFrame(json.RawMessage(`{"type":"extension_ui_request","method":"cancel","id":"x","targetId":"` + id + `"}`))
	}
	require.Empty(t, th.live.PendingUIIDs())
	f.s.recompute(f.ctx, th)
	require.Equal(t, StateWorking, th.state)
	th.mu.Unlock()
	auto(AutoMessage{Text: "派活三", Steer: true, InOrder: true})
	f.sendKeyed(th.id, "lane-key-7", promptText("分享二"), noReply)
	assert.Equal(t, []string{"派活二 followUp", "分享 followUp", "页面 steer", "派活三 followUp", "分享二 followUp"}, lanes(a))
}

// 线程只因附件还在投递而显示运行中、agent 其实空着：派来的话不写成单独的插话（没有回合可插），写成空闲时会开始新回合的 prompt。
func TestInOrderWhileDelivering(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	a := fakeAgent(64)
	attach(th, a, apigen.AgentStatusReady)
	th.mu.Lock()
	th.deliveries = 1
	f.s.recompute(f.ctx, th)
	require.Equal(t, StateWorking, th.state)
	th.mu.Unlock()
	_, err := f.s.Deliver(f.ctx, th.id, AutoMessage{Text: "派活", Steer: true, InOrder: true}, nil)
	require.NoError(t, err)
	frames := sent(a)
	require.NotEmpty(t, frames)
	assert.Equal(t, "prompt", typesOf(frames)[0])
}

// 控制面自己的确认卡不卡住回合，插话也不会撤掉它：挂着卡时积压的几条照样同一条队。
func TestLaneIgnoresHostCard(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	a := fakeAgent(64)
	attach(th, a, apigen.AgentStatusReady)
	require.NoError(t, f.s.RequestUI(f.ctx, th.id, json.RawMessage(cfmFrame)))
	f.sendKeyed(th.id, "card-key-1", promptText("主人一"), noReply)
	f.frame(th, `{"type":"agent_start"}`)
	_, err := f.s.Deliver(f.ctx, th.id, AutoMessage{Text: "确认结果", Steer: true, InOrder: true}, nil)
	require.NoError(t, err)
	f.sendKeyed(th.id, "card-key-2", promptText("主人二"), noReply)
	assert.Equal(t, []string{"主人一 steer", "确认结果 steer", "主人二 steer"}, lanes(a))
}

// 等作答时排到后面、没到达就换了进程的，在新进程里重新定方式，之后派来的不必再跟着排。
func TestLaneRedecidedForNextProcess(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	a := onProc(th, "bootA.1")
	auto := func(text string) {
		_, err := f.s.Deliver(f.ctx, th.id, AutoMessage{Text: text, Steer: true, InOrder: true}, nil)
		require.NoError(t, err)
	}
	f.frame(th, `{"type":"agent_start"}`)
	f.frame(th, `{"type":"extension_ui_request","id":"ui-1","method":"select","title":"t","options":["a","b"]}`)
	auto("派活一")
	frames := sent(a)
	require.Equal(t, "派活一", frameText([]byte(frames[len(frames)-1])))
	f.respondErr(th, frames[len(frames)-1], undeliveredError)
	f.crashExit(th, 1)
	b := onProc(th, "bootA.2", f.s)
	f.frame(th, `{"type":"agent_start"}`)
	auto("派活二")
	got := lanes(b)
	require.Len(t, got, 2)
	assert.Equal(t, []string{"派活一 steer", "派活二 steer"}, got)
}
