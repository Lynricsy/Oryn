package coord

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/recap"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 普通助手对话正做到一半时重启、有工具调用被打断：恢复提示当场投（由它接着做），不等下次进入 working，否则续跑时不知道哪些已经生效。
func TestRestartNoticesCutConversationAtOnce(t *testing.T) {
	for _, cut := range []bool{true, false} {
		t.Run(fmt.Sprintf("做到一半=%t", cut), func(t *testing.T) {
			e, _, _ := inboxEnv(t)
			conv := e.assistant()
			e.th.Close()
			_, err := e.st.Q.InsertHostToolIntent(e.ctx, db.InsertHostToolIntentParams{ID: "hti_1", ThreadID: conv.ID, CallKey: "k", ToolName: ToolCreateThread,
				Class: intentVerify, BootID: "old", StartedAt: 1})
			require.NoError(t, err)
			_, err = e.st.Q.UpsertEntry(e.ctx, db.UpsertEntryParams{ThreadID: conv.ID, File: "s.jsonl", EntryID: "u1", Type: "message",
				Payload: []byte(`{"type":"message","id":"u1","parentId":null,"message":{"role":"user","content":"派个活","timestamp":1}}`)})
			require.NoError(t, err)
			if cut {
				require.NoError(t, e.st.Q.SetThreadState(e.ctx, db.SetThreadStateParams{State: threads.StateWorking, StateChangedAt: 1, ID: conv.ID}))
			}
			th := threads.New(threads.Config{DataDir: t.TempDir()}, e.st, e.orbs)
			t.Cleanup(th.Close)
			c2 := New(Config{Now: e.clk.Now, PublicURL: "https://oryn.test/"}, e.st, th, nil, hostStub{}, e.sched)
			sink := &captureDeliver{}
			c2.autoDeliver = sink.deliver
			c2.interruptIntents(e.ctx)
			c2.noticeRecovery(e.ctx)
			got := sink.to(conv.ID)
			if !cut {
				assert.Empty(t, got, "空闲的不唤醒")
				return
			}
			require.Len(t, got, 1)
			assert.False(t, got[0].Steer)
			assert.True(t, strings.HasPrefix(got[0].Tag, threads.RecoveryTagPrefix))
		})
	}
}

// 受限的一段（每日回顾、读外网的研究）被控制面重启打断：它读到的收件放回待投，由受限的 agent 从头做一遍，运行仍是 queued，不算失败
// （失败会再重试一份）。已经写出回顾、已经告诉过主人的不重来；只是普通的一轮被打断时一条也不放回。
func TestRestartRequeuesCutRestrictedInbox(t *testing.T) {
	for _, c := range []struct {
		name, tag    string
		posted, told bool
		want         int
	}{
		{name: "回顾还没写", tag: inboxTagPrefix + "1", want: 1},
		{name: "回顾已写出", tag: inboxTagPrefix + "1", posted: true},
		{name: "已经告诉主人", tag: inboxTagPrefix + "1", told: true},
		{name: "普通的一轮", tag: "itm_1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, _, _ := inboxEnv(t)
			main, err := e.c.EnsureMain(e.ctx, "")
			require.NoError(t, err)
			e.th.Close()

			run, now := e.queuedRecap("#1"), e.c.nowMs()
			for id, at := range map[string]int64{"inb_old": now - 1000, "inb_cut": now + 1} { // 更早那次已经做完
				require.NoError(t, e.st.Q.InsertAssistantInbox(e.ctx, db.InsertAssistantInboxParams{ID: id, Kind: inboxRecap, SourceID: run,
					Outcome: recapOutcome, Body: "回顾", CreatedAt: now - 2000, Restricted: 1, BotID: new(bots.PrimaryID)}))
				require.NoError(t, e.st.Q.MarkAssistantInboxDelivered(e.ctx, db.MarkAssistantInboxDeliveredParams{ID: id, DeliveredAt: &at}))
			}
			if c.posted {
				_, err := e.st.DB.ExecContext(e.ctx, `UPDATE bot_recap_runs SET status = 'delivered' WHERE id = ?`, run)
				require.NoError(t, err)
			}
			if c.told {
				e.clk.Add(time.Second)
				_, _, err := e.c.recordMainMessage(e.ctx, main.ID, db.InsertMainMessageParams{Text: "有结果了", Source: mainMsgTool, ToolCallID: new("c1")}, speech{})
				require.NoError(t, err)
			}
			sum := sha256.Sum256([]byte("读这些"))
			require.NoError(t, e.st.Q.InsertTaggedInput(e.ctx, db.InsertTaggedInputParams{ThreadID: main.ID, Tag: c.tag, Sha: hex.EncodeToString(sum[:]), WrittenAt: now}))
			b, _ := json.Marshal(map[string]any{"type": "message", "id": "u1", "parentId": nil,
				"message": map[string]any{"role": "user", "content": []any{map[string]string{"type": "text", "text": "读这些"}}, "timestamp": now}})
			_, err = e.st.Q.UpsertEntry(e.ctx, db.UpsertEntryParams{ThreadID: main.ID, File: "s.jsonl", EntryID: "u1", Type: "message", Payload: b})
			require.NoError(t, err)
			require.NoError(t, e.st.Q.SetThreadState(e.ctx, db.SetThreadStateParams{State: threads.StateWorking, StateChangedAt: now, ID: main.ID}))

			th := threads.New(threads.Config{DataDir: t.TempDir()}, e.st, e.orbs)
			t.Cleanup(th.Close)
			c2 := New(Config{Now: e.clk.Now, PublicURL: "https://oryn.test/", AfterFunc: (&fakeAfter{}).AfterFunc}, e.st, th, nil, hostStub{}, e.sched)
			c2.requeueCutInbox(e.ctx)
			assert.Equal(t, c.want, e.pendingInbox())
			if !c.posted {
				assert.Equal(t, recap.StatusQueued, e.recapRun(run).Status)
			}
			assert.Equal(t, c.tag == "itm_1", c2.ResumesTurn(c.tag), "两边只由一方接着做")
		})
	}
}
