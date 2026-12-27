package coord

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// intentRows 返回对话 threadID 的全部意图行（按开始时间）。
func (e *env) intentRows(threadID string) []db.HostToolIntent {
	e.t.Helper()
	rows, err := e.st.DB.QueryContext(e.ctx, `SELECT id, tool_name, class, state, summary, result_hint, boot_id
		FROM host_tool_intents WHERE thread_id = ? ORDER BY started_at, id`, threadID)
	require.NoError(e.t, err)
	defer rows.Close()
	var out []db.HostToolIntent
	for rows.Next() {
		var r db.HostToolIntent
		require.NoError(e.t, rows.Scan(&r.ID, &r.ToolName, &r.Class, &r.State, &r.Summary, &r.ResultHint, &r.BootID))
		out = append(out, r)
	}
	require.NoError(e.t, rows.Err())
	return out
}

// 每个给全局助手的宿主工具都必须明确归类：要么记意图（toolIntentClass），要么列在这里确认是只读或另有保证。
// 新增写工具忘了归类时这里失败。
var intentFreeTools = map[string]string{
	ToolListThreads: "read", ToolReadThread: "read", ToolListSchedules: "read", ToolListProjects: "read",
	ToolGetStats: "read", ToolListModels: "read", ToolListFiles: "read", ToolRecallMemory: "read",
	ToolReadSpaceNotes: "read", ToolListTodos: "read",
	ToolSearchHistory: "read", ToolRecallEngineering: "read", ToolReadArtifact: "read", ToolListArtifacts: "read",
	ToolListArtifactVersions: "read", ToolReadArtifactGuide: "read", ToolReadArtifactComments: "read",
	ToolReadArtifactData: "read", ToolScreenshotArtifact: "read", ToolCheckArtifact: "read", ToolDesignNotes: "read",
	ToolListThreadFiles: "read", ToolReadThreadFile: "read", ToolGetThreadChanges: "read", ToolComputerStatus: "read",
	computerToolPrefix + "read": "read", computerToolPrefix + "grep": "read", computerToolPrefix + "glob": "read",
	computerToolPrefix + "find": "read", computerToolPrefix + "ast_grep": "read", computerToolPrefix + "lsp": "read",
	computerToolPrefix + "wait": "read",
	ToolTellOwner:               "idempotent per tool call (main_messages)", ToolLoadTools: "tool table only",
	ToolOryn:                    "native ops recorded by name, REST writes in apiOp",
	ToolRequestMCPAuthorization: "confirmation card, at most once via assistant_confirmations CAS",
	ToolRenderUI:                "recorded in toolView only while awaiting an answer", ToolRenderHTML: "recorded in toolView only while awaiting an answer",
	ToolSayInRoom: "idempotent per tool call (room_messages.tool_call_id)", ToolReadRoom: "read",
	ToolUpdateRoomBoard:     "same text is a no-op and every write checks the board version (room_board_versions)",
	ToolCreateRoom:          "confirmation card, at most once via assistant_confirmations CAS",
	ToolSetRoomMembers:      "confirmation card, at most once via assistant_confirmations CAS",
	ToolItemList:            "read",
	ToolListMadeCharacters:  "read",
	ToolMakeCharacter:       "the job's state refuses a second start",
	ToolCharacterJob:        "the job's state refuses repeating an action",
	ToolWalletCard:          "read; the result holds card details and must never be stored",
	ToolAlipayWallet:        "status / open / manage only read or hand out Alipay's entry links; bind takes a one-shot code, and the args must not be stored",
	ToolAlipayPay:           "confirmation card, at most once via assistant_confirmations CAS",
	ToolAlipayPaymentStatus: "read",
}

func TestIntentClassCoversEveryAssistantTool(t *testing.T) {
	var names []string
	for _, d := range ToolDefs(ToolSet{Memory: true, Main: true, Views: true, Alipay: true}) {
		names = append(names, frameName(d))
	}
	for _, d := range skillNativeDefs() {
		names = append(names, frameName(d))
	}
	for _, n := range computerTools {
		names = append(names, computerToolPrefix+n)
	}
	names = append(names, ToolLoadTools)
	var missing []string
	for _, n := range names {
		_, rec := toolIntentClass[n]
		_, free := intentFreeTools[n]
		switch {
		case rec && free:
			t.Errorf("%s 既记意图又列为免记", n)
		case !rec && !free:
			missing = append(missing, n)
		}
	}
	assert.Empty(t, missing, "这些宿主工具没有归类（toolIntentClass 或 intentFreeTools）")
}

func TestIntentRecordsWritesNotReads(t *testing.T) {
	e := newEnv(t, true)
	a := e.assistant()

	r := e.call(a, ToolListThreads, `{}`, true)
	require.False(t, r.IsError, r.Text)
	assert.Empty(t, e.intentRows(a.ID), "只读工具不记意图")

	r = e.call(a, ToolCreateThread, `{"prompt":"修 CI 的超时"}`, true)
	require.False(t, r.IsError, r.Text)
	newID := details(t, r)["threadId"].(string)
	rows := e.intentRows(a.ID)
	require.Len(t, rows, 1)
	assert.Equal(t, ToolCreateThread, rows[0].ToolName)
	assert.Equal(t, intentVerify, rows[0].Class)
	assert.Equal(t, intentDone, rows[0].State)
	assert.Contains(t, rows[0].Summary, "修 CI 的超时")
	assert.Equal(t, newID, deref(rows[0].ResultHint))

	// 失败的写操作记 failed，不带产物
	r = e.call(a, ToolArchiveThread, `{"threadId":"thr_missing"}`, true)
	require.True(t, r.IsError)
	rows = e.intentRows(a.ID)
	require.Len(t, rows, 2)
	assert.Equal(t, intentRedo, rows[1].Class)
	assert.Equal(t, intentFailed, rows[1].State)
	assert.Nil(t, rows[1].ResultHint)
}

func TestIntentRepeatedCallDoesNotRunAgain(t *testing.T) {
	e := newEnv(t, true)
	a := e.assistant()
	call := threads.HostToolCall{ThreadID: a.ID, Kind: threads.KindAssistant, CallID: "h-1", ToolCallID: "tc-same",
		Name: ToolCreateThread, Args: json.RawMessage(`{"prompt":"只建一次"}`), OwnerTurn: true}
	first := e.c.HostToolCall(e.ctx, call)
	require.False(t, first.IsError, first.Text)
	again := e.c.HostToolCall(e.ctx, call)
	require.False(t, again.IsError, again.Text)
	assert.JSONEq(t, first.Text, again.Text, "回放第一次的结果")

	created := 0
	for _, act := range e.actions() {
		if act.Action == string(apigen.ActionCreateThread) {
			created++
		}
	}
	assert.Equal(t, 1, created, "同一工具调用只执行一次")
	assert.Len(t, e.intentRows(a.ID), 1)

	// 第一次仍在执行（行停在 pending）时，再来一次直接拒绝
	_, err := e.st.DB.ExecContext(e.ctx, `UPDATE host_tool_intents SET state = 'pending', result = NULL WHERE thread_id = ?`, a.ID)
	require.NoError(t, err)
	r := e.c.HostToolCall(e.ctx, call)
	require.True(t, r.IsError)
	assert.True(t, strings.HasPrefix(r.Text, CodeCallRepeated), r.Text)
}

func TestIntentUnavailableRefusesToRun(t *testing.T) {
	e := newEnv(t, true)
	a := e.assistant()
	_, err := e.st.DB.ExecContext(e.ctx, `DROP TABLE host_tool_intents`)
	require.NoError(t, err)
	r := e.call(a, ToolCreateThread, `{"prompt":"不该被建出来"}`, true)
	require.True(t, r.IsError)
	assert.True(t, strings.HasPrefix(r.Text, CodeIntentUnavailable), r.Text)
	for _, act := range e.actions() {
		assert.NotEqual(t, string(apigen.ActionCreateThread), act.Action, "意图写不进库时不执行")
	}
}

func TestIntentInterruptedAcrossBoots(t *testing.T) {
	e := newEnv(t, true)
	a := e.assistant()
	insert := func(id, boot string) {
		_, err := e.st.Q.InsertHostToolIntent(e.ctx, db.InsertHostToolIntentParams{
			ID: id, ThreadID: a.ID, CallKey: id, ToolName: ToolCreateThread, Class: intentVerify, BootID: boot, StartedAt: e.c.nowMs(),
		})
		require.NoError(t, err)
	}
	insert("hti_old", "boot_previous")
	insert("hti_now", e.c.bootID)
	e.c.interruptIntents(e.ctx)
	states := map[string]string{}
	for _, r := range e.intentRows(a.ID) {
		states[r.ID] = r.State
	}
	assert.Equal(t, map[string]string{"hti_old": intentInterrupted, "hti_now": intentPending}, states,
		"只有以前的进程留下的 pending 改记 interrupted；本进程在途的不动")
}

func TestIntentSummaryRedactedAndTruncated(t *testing.T) {
	e := newEnv(t, true)
	e.c.SetRedact(func(_ context.Context, s string) (string, int) {
		return strings.ReplaceAll(s, "sk-secret", "[REDACTED]"), 1
	})
	a := e.assistant()
	prompt := "token sk-secret " + strings.Repeat("长", 2000)
	r := e.call(a, ToolCreateThread, `{"prompt":"`+prompt+`"}`, true)
	require.False(t, r.IsError, r.Text)
	rows := e.intentRows(a.ID)
	require.Len(t, rows, 1)
	assert.NotContains(t, rows[0].Summary, "sk-secret")
	assert.Contains(t, rows[0].Summary, "[REDACTED]")
	assert.LessOrEqual(t, utf8.RuneCountInString(rows[0].Summary), intentSummaryMax)
}

func TestIntentNotRecordedOutsideAssistant(t *testing.T) {
	e := newEnv(t, true)
	sp := e.space("ops", "")
	chat := e.spaceChat(sp)
	r := e.call(chat, ToolCreateThread, `{"prompt":"Space 派的线程"}`, true)
	require.False(t, r.IsError, r.Text)
	assert.Empty(t, e.intentRows(chat.ID), "Space 协调者不记意图")
}
