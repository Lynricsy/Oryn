package orbdrt

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// appendedEntry 是 markInterrupted 追加的一行里测试关心的字段。
type appendedEntry struct {
	Type       string          `json:"type"`
	ID         string          `json:"id"`
	ParentID   *string         `json:"parentId"`
	CustomType string          `json:"customType"`
	Display    bool            `json:"display"`
	Details    json.RawMessage `json:"details"`
	Message    struct {
		Role       string `json:"role"`
		ToolCallID string `json:"toolCallId"`
		ToolName   string `json:"toolName"`
		IsError    bool   `json:"isError"`
		Details    struct {
			OrynInterrupted bool `json:"orynInterrupted"`
			ExitCode        int  `json:"exitCode"`
		} `json:"details"`
	} `json:"message"`
}

func TestMarkInterrupted(t *testing.T) {
	head := `{"type":"title","v":1,"title":""}` + "\n" +
		`{"type":"session","version":3,"id":"s1","timestamp":"2026-12-01T00:00:00.000Z","cwd":"/w"}` + "\n" +
		`{"type":"model_change","id":"m0","parentId":null,"timestamp":"2026-12-01T00:00:00.000Z","model":"a/b"}` + "\n" +
		`{"type":"message","id":"u1","parentId":"m0","timestamp":"2026-12-01T00:00:01.000Z","message":{"role":"user","content":"hi"}}` + "\n"
	assistant := `{"type":"message","id":"a1","parentId":"u1","timestamp":"2026-12-01T00:00:02.000Z","message":{"role":"assistant","content":[` +
		`{"type":"text","text":"x"},{"type":"toolCall","id":"tc1","name":"bash","arguments":{}},{"type":"toolCall","id":"tc2","name":"wait","arguments":{}}]}}` + "\n"
	cases := []struct {
		name       string
		content    string
		wantTools  []string // 补了结果的工具调用 id
		wantParent string   // 第一条追加条目的 parentId
	}{
		{
			name: "并行调用里只有一个有结果，末尾半行被截掉",
			content: head + assistant +
				`{"type":"message","id":"r1","parentId":"a1","timestamp":"2026-12-01T00:00:03.000Z","message":{"role":"toolResult","toolCallId":"tc1","toolName":"bash","content":[]}}` + "\n" +
				`{"type":"message","id":"a2","parentId":"r1","message":{"role":"assist`,
			wantTools:  []string{"tc2"},
			wantParent: "r1",
		},
		{
			name:       "叶子是分支外条目记下的 activeLeafId",
			content:    head + assistant + `{"type":"model_usage","id":"mu","parentId":"u1","activeLeafId":"a1","usage":{}}` + "\n",
			wantTools:  []string{"tc1", "tc2"},
			wantParent: "a1",
		},
		{
			name:       "停在 user 消息上：没有悬挂的工具调用",
			content:    head,
			wantParent: "u1",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "s.jsonl")
			require.NoError(t, os.WriteFile(path, []byte(tc.content), 0o644))
			tools, err := markInterrupted(path, 134, "panic: boom\n", time.UnixMilli(1_700_000_000_000))
			require.NoError(t, err)
			var ids []string
			for _, x := range tools {
				ids = append(ids, x.ToolCallID)
			}
			assert.Equal(t, tc.wantTools, ids)

			data, err := os.ReadFile(path)
			require.NoError(t, err)
			kept := tc.content[:strings.LastIndexByte(tc.content, '\n')+1]
			require.True(t, strings.HasPrefix(string(data), kept), "原有完整行保持不变")
			lines := strings.Split(strings.TrimSuffix(strings.TrimPrefix(string(data), kept), "\n"), "\n")
			require.Len(t, lines, len(tc.wantTools)+1)
			parent := tc.wantParent
			for i, l := range lines {
				var e appendedEntry
				require.NoError(t, json.Unmarshal([]byte(l), &e), l)
				require.NotNil(t, e.ParentID)
				assert.Equal(t, parent, *e.ParentID, "第 %d 条追加条目接在前一条之后", i)
				parent = e.ID
				if i < len(tc.wantTools) {
					assert.Equal(t, "message", e.Type)
					assert.Equal(t, "toolResult", e.Message.Role)
					assert.Equal(t, tc.wantTools[i], e.Message.ToolCallID)
					assert.True(t, e.Message.IsError)
					assert.True(t, e.Message.Details.OrynInterrupted)
					assert.Equal(t, 134, e.Message.Details.ExitCode)
					continue
				}
				assert.Equal(t, "custom_message", e.Type)
				assert.Equal(t, crashCustomType, e.CustomType)
				assert.True(t, e.Display)
				var d struct {
					ExitCode         int               `json:"exitCode"`
					StderrTail       string            `json:"stderrTail"`
					InterruptedTools []interruptedTool `json:"interruptedTools"`
				}
				require.NoError(t, json.Unmarshal(e.Details, &d))
				assert.Equal(t, 134, d.ExitCode)
				assert.Equal(t, "panic: boom", d.StderrTail)
				assert.Len(t, d.InterruptedTools, len(tc.wantTools))
			}
		})
	}
}

// 回合进行中 agent 被杀：exited 带 interrupted，重启前会话里补上了悬挂工具调用的结果与崩溃提示，复制到控制面。
func TestAgentCrashMidTurnMarksSession(t *testing.T) {
	cp := newFakeCP(t)
	startRuntime(t, cp, nil)
	script := filepath.Join(t.TempDir(), "turn.jsonl")
	require.NoError(t, os.WriteFile(script, []byte(strings.Join([]string{
		`{"entry":{"role":"user","content":"{{prompt}}"}}`,
		`{"emit":{"type":"agent_start"}}`,
		`{"entry":{"role":"assistant","content":[{"type":"toolCall","id":"tc1","name":"bash","arguments":{}}]}}`,
		`{"emit":{"type":"tool_execution_start","toolCallId":"tc1","toolName":"bash","args":{}}}`,
		`{"sleep":600000}`,
	}, "\n")+"\n"), 0o644))
	pid := startAgent(t, cp, thread1, map[string]string{"FAKEOMP_SCRIPT": script})
	st := waitAgentStream(t, cp)
	i, _ := cp.waitNotif(t, 0, "agent.status", statusIs(thread1, "ready"))
	fr := readFrames(st)
	sendCmd(t, st, `{"id":"c1","type":"prompt","message":"go"}`)
	fr.until(t, "tool_execution_start")

	require.NoError(t, killProcess(pid))
	_, raw := cp.waitNotif(t, i, "agent.status", statusIs(thread1, "exited"))
	var s apigen.LinkCtlAgentStatusParams
	require.NoError(t, json.Unmarshal(raw, &s))
	require.NotNil(t, s.Interrupted)
	assert.True(t, *s.Interrupted)

	var crash, result bool
	require.Eventually(t, func() bool {
		for _, l := range cp.mainLines(thread1) {
			var e appendedEntry
			if json.Unmarshal([]byte(l), &e) != nil {
				continue
			}
			crash = crash || e.CustomType == crashCustomType
			result = result || (e.Message.Role == "toolResult" && e.Message.ToolCallID == "tc1" && e.Message.Details.OrynInterrupted)
		}
		return crash && result
	}, 20*time.Second, 20*time.Millisecond, "崩溃收尾条目复制到控制面")
}

// 上一个 orbd 连同 agent 一起被杀，新 orbd 启动时控制面说有一轮没做完：起进程前给会话收尾一次；进程已在时再收到同样的
// agent.start 不再写。
func TestInterruptedStartMarksSessionOnce(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	dir := filepath.Join(rt.home, ".oryn", "threads", thread1)
	require.NoError(t, os.MkdirAll(dir, 0o755))
	file := filepath.Join(dir, "2026-01-01T00-00-00-000Z_s.jsonl")
	require.NoError(t, os.WriteFile(file, []byte(strings.Join([]string{
		`{"type":"session","id":"s","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/"}`,
		`{"type":"message","id":"u1","parentId":null,"message":{"role":"user","content":"go"}}`,
		`{"type":"message","id":"a1","parentId":"u1","message":{"role":"assistant","content":[{"type":"toolCall","id":"tc1","name":"bash","arguments":{}}]}}`,
	}, "\n")+"\n"), 0o600))
	for range 2 {
		require.NoError(t, cp.call(t, "agent.start", apigen.LinkCtlAgentStartParams{ThreadID: thread1, SessionDir: "~/.oryn/threads/" + thread1,
			Env: map[string]string{}, InitFrames: []apigen.OmpFrame{}, Interrupted: new(true)}, nil))
	}
	b, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(b), crashCustomType))
	assert.Equal(t, 1, strings.Count(string(b), `"orynInterrupted":true`))
}
