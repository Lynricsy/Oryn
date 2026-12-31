package server

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/core/coretest"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 同一宿主上保持一个真实助手回合在途，认领备用并发启动专职 Bot、Space 和新的备用。
func TestCoordinatorSpareRealOmp(t *testing.T) {
	r := newCoordRig(t, coretest.Omp(t, "../.."), "助手")
	ctx := t.Context()
	r.srv.Orbs.FlushOmpApply(ctx)
	orb := *r.threadRow(r.id).OrbID
	ready := func(previous string) string {
		var id string
		require.Eventually(t, func() bool {
			sp, ok, err := r.srv.Threads.FindSpare(ctx, orb)
			if err != nil || !ok || !sp.Ready || sp.ID == previous {
				return false
			}
			id = sp.ID
			return true
		}, 60*time.Second, 30*time.Millisecond)
		return id
	}
	spare := ready("")
	claimed, err := r.srv.Coord.CreateConversation(ctx, threads.CoordinatorParams{Prompt: "ASSIGN-spare"})
	require.NoError(t, err)
	require.Equal(t, spare, claimed.ID)
	var created apigen.BotCreated
	r.rest("POST", "/api/v1/bots", map[string]any{"name": "本机测试员", "title": "核对", "persona": "简短回答。"}, &created, 201)
	var bot apigen.ThreadEnvelope
	r.rest("GET", "/api/v1/bots/"+created.Bot.ID+"/main", nil, &bot, 200)
	var space apigen.Space
	r.rest("POST", "/api/v1/spaces", map[string]any{"name": "本机验证", "goal": "核对"}, &space, 201)
	for id, text := range map[string]string{bot.Thread.ID: "ASSIGN-bot", space.ThreadID: "ASSIGN-space"} {
		frame, err := json.Marshal(map[string]string{"type": "prompt", "message": text})
		require.NoError(t, err)
		require.NoError(t, r.srv.Threads.Command(ctx, id, frame, func(json.RawMessage) {}))
	}
	ids := map[string]string{"main": r.id, "spare": spare, "bot": bot.Thread.ID, "space": space.ThreadID}
	for name := range ids {
		require.Eventually(t, func() bool { return r.llm.started(name) }, 60*time.Second, 20*time.Millisecond, "假模型应收到 %s 的任务", name)
	}
	ready(spare)
	for name, id := range ids {
		close(r.llm.gate(name))
		require.Contains(t, r.settledReply(id), "done")
	}
}
