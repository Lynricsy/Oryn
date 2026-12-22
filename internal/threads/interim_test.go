package threads

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// replyObserver 另记录中途回复。
type replyObserver struct {
	recObserver
	replies []string
}

func (r *replyObserver) InterimReply(_ string, tags []string, text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.replies = append(r.replies, fmt.Sprint(tags, " ", text))
}

// 工作线程写完最终回复时已有新消息在排队：omp 不为那条回复发 agent_end，帧序列取自真实 omp。前一条的回复作为中途回复
// 交出；终态的 Answers 只含它真正回答的投递。
func TestInterimReply(t *testing.T) {
	const one, two = "[Oryn message] same first line\nONE", "[Oryn message] same first line\nTWO"
	end := func(g *tagFixture, text, stop string) {
		g.assistant()
		g.frame(`{"type":"message_end","message":` + assistantMsg(text, stop, "") + `}`)
	}
	for name, tc := range map[string]struct {
		run     func(g *tagFixture)
		replies []string
		answers []string
	}{
		"最终回复之后读入 steer": {func(g *tagFixture) {
			g.user(one, false)
			end(g, "FIRST", "stop")
			g.user(two, true)
			end(g, "LAST", "stop")
		}, []string{"[rep_1] FIRST"}, []string{"rep_2"}},
		"干活途中读入 steer：一份回复回答两条": {func(g *tagFixture) {
			g.user(one, false)
			end(g, "let me check", "toolUse")
			g.user(two, true)
			end(g, "LAST", "stop")
		}, nil, []string{"rep_1", "rep_2"}},
		"最终回复之后读入主人的消息": {func(g *tagFixture) {
			g.user(one, false)
			end(g, "FIRST", "stop")
			g.user("owner says hi", false)
			end(g, "LAST", "stop")
		}, []string{"[rep_1] FIRST"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, Config{})
			f.s.SetCoordinator(newFakeCoord())
			o := &replyObserver{}
			f.s.AddObserver(o)
			th := f.thread(f.orb("ready"), StateIdle)
			a := fakeAgent(64)
			attach(th, a, apigen.AgentStatusReady)
			g := &tagFixture{fixture: f, t: t, th: th, a: a}
			cmd := g.deliver(one, "rep_1", false)
			g.accept(cmd)
			g.frame(`{"type":"agent_start"}`)
			g.accept(g.deliver(two, "rep_2", true))
			tc.run(g)
			g.frame(agentEnd(true, assistantMsg("LAST", "stop", "")))
			g.frame(fmt.Sprintf(`{"type":"prompt_result","id":%q,"status":"completed","agentInvoked":true}`, frameID(t, cmd)))
			assert.Equal(t, tc.replies, o.replies)
			turns := o.turnEvents()
			require.Len(t, turns, 2)
			for _, ev := range turns {
				assert.Equal(t, "LAST", ev.Text)
				assert.Equal(t, tc.answers, ev.Answers, ev.Tag)
			}
		})
	}
}
