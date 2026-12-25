package coord

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/secrets"
)

// handoffValue 是合成的密钥值：带引号、换行与 HTML 字符，JSON 编码后与原文不同。
const handoffValue = "SYNTH-\"q\"\n<&>-0123456789"

// syncBuffer 是可并发写的日志缓冲。
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func captureLogs(t *testing.T) *syncBuffer {
	t.Helper()
	logs, prev := &syncBuffer{}, slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return logs
}

// useChatSecrets 接上真实的对话密钥库。
func (e *env) useChatSecrets() *secrets.ChatSecrets {
	e.t.Helper()
	box, err := secrets.New(bytes.Repeat([]byte{7}, 32))
	require.NoError(e.t, err)
	cs := secrets.NewChatSecrets(e.st, box)
	e.th.SetChatSecrets(cs)
	return cs
}

// refer 建一个密钥并让对话 conv 引用它（等同主人在 conv 里发了带 @s:<id> 的消息），返回 id。
func (e *env) refer(cs *secrets.ChatSecrets, conv apigen.Thread, req secrets.ChatCreate) string {
	e.t.Helper()
	meta, _, err := cs.Create(e.ctx, req)
	require.NoError(e.t, err)
	vals, err := cs.ThreadSecrets(e.ctx, conv.ID, []string{meta.ID})
	require.NoError(e.t, err)
	require.Len(e.t, vals, 1)
	return meta.ID
}

// carriesValue 报告 text 是否含 value 的原文或 JSON 编码形式（含再编码一层）。
func carriesValue(text, value string) bool {
	for range 3 {
		if strings.Contains(text, value) {
			return true
		}
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(value)
		plain := strings.TrimSpace(b.String())
		html, _ := json.Marshal(value)
		if strings.Contains(text, string(html[1:len(html)-1])) {
			return true
		}
		value = plain[1 : len(plain)-1]
	}
	return false
}

// tablesCarrying 扫描整个库，返回出现 value 的「表.列」。
func (e *env) tablesCarrying(value string) []string {
	e.t.Helper()
	names, err := e.st.DB.QueryContext(e.ctx, `SELECT name FROM sqlite_master WHERE type = 'table' AND sql NOT LIKE 'CREATE VIRTUAL%'`)
	require.NoError(e.t, err)
	var tables []string
	for names.Next() {
		var n string
		require.NoError(e.t, names.Scan(&n))
		tables = append(tables, n)
	}
	require.NoError(e.t, names.Err())
	require.NoError(e.t, names.Close())
	seen := map[string]bool{}
	var out []string
	for _, table := range tables {
		rows, err := e.st.DB.QueryContext(e.ctx, `SELECT * FROM "`+table+`"`)
		require.NoError(e.t, err)
		cols, err := rows.Columns()
		require.NoError(e.t, err)
		for rows.Next() {
			cells := make([]any, len(cols))
			for i := range cells {
				cells[i] = new(any)
			}
			require.NoError(e.t, rows.Scan(cells...))
			for i, c := range cells {
				v := *c.(*any)
				if b, ok := v.([]byte); ok {
					v = string(b)
				}
				if at := table + "." + cols[i]; !seen[at] && carriesValue(fmt.Sprint(v), value) {
					seen[at] = true
					out = append(out, at)
				}
			}
		}
		require.NoError(e.t, rows.Err())
		require.NoError(e.t, rows.Close())
	}
	return out
}

func toolArgs(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

// Core 执行宿主工具前把密钥别名还原成原值：带着原值的转交一律不执行，原值不进库、不进日志、不到目标线程。
func TestSecretHandoffRefused(t *testing.T) {
	logs := captureLogs(t)
	e := newEnv(t, false)
	cs := e.useChatSecrets()
	sp := e.space("Alpha", "")
	target := e.workIn(sp, "target")
	text := "deploy with token=" + handoffValue + "; then report"
	every := map[string]any{"action": "set", "mode": "new_thread", "name": "nightly", "kind": "every", "every": "1h", "prompt": text}

	for who, conv := range map[string]apigen.Thread{"space": e.spaceChat(sp), "assistant": e.assistant()} {
		e.refer(cs, conv, secrets.ChatCreate{Value: handoffValue, Scope: secrets.ChatScopeGlobal, Name: "deploy-key"})
		calls := []struct {
			name string
			args any
		}{
			{ToolCreateThread, map[string]any{"prompt": text}},
			{ToolCreateThread, map[string]any{"prompt": "x", "title": text}},
			{ToolSendMessage, map[string]any{"threadId": target.ID, "message": text}},
			{ToolSetSchedule, every},
		}
		if who == "space" {
			calls = append(calls, []struct {
				name string
				args any
			}{
				{ToolAskOwner, map[string]any{"question": text}},
				{ToolAskOwner, map[string]any{"question": "x", "options": []map[string]any{{"label": text}, {"label": "b"}}}},
				{ToolWithdrawQuestion, map[string]any{"questionId": "oqs_x", "reason": text}},
				{ToolNotifyOwner, map[string]any{"text": text}},
			}...)
		}
		if who == "assistant" {
			calls = append(calls, []struct {
				name string
				args any
			}{
				{ToolUpdateProfile, map[string]any{"persona": text}},
				{ToolUpdateNotes, map[string]any{"text": text}},
				{ToolItemAdd, map[string]any{"title": text}},
				{ToolOryn, map[string]any{"op": "updateThread", "args": map[string]any{"id": target.ID, "body": map[string]any{"title": text}}}},
			}...)
		}
		for _, c := range calls {
			res := e.call(conv, c.name, toolArgs(t, c.args), true)
			assert.True(t, res.IsError, "%s %s: %s", who, c.name, res.Text)
			assert.False(t, carriesValue(res.Text, handoffValue), "%s %s 的错误文本", who, c.name)
		}
	}
	assert.Empty(t, e.actions(), "被拒的调用不留操作记录")

	// 对照：不带密钥的同一工具照常执行；它走到目标线程并入库之后再扫，前面若有漏网的消息也已入库
	const marker = "plain-handoff-marker"
	details(t, e.call(e.spaceChat(sp), ToolSendMessage, toolArgs(t, map[string]any{"threadId": target.ID, "message": marker}), true))
	require.Eventually(t, func() bool {
		for _, at := range e.tablesCarrying(marker) {
			if at == "entries.payload" {
				return true
			}
		}
		return false
	}, 20*time.Second, 50*time.Millisecond)
	assert.Empty(t, e.tablesCarrying(handoffValue), "明文落库的位置")
	assert.False(t, carriesValue(logs.String(), handoffValue), "服务日志")
}

// 只认本对话引用过的密钥：别的对话的同一文本不受影响；很短的值同样拒绝；线程级密钥不因转交改绑。
func TestSecretHandoffScope(t *testing.T) {
	e := newEnv(t, true)
	cs := e.useChatSecrets()
	conv, other, target := e.assistant(), e.assistant(), e.work("target")
	id := e.refer(cs, conv, secrets.ChatCreate{Value: "7391", ThreadID: conv.ID})

	args := toolArgs(t, map[string]any{"threadId": target.ID, "message": "pin=7391."})
	res := e.call(conv, ToolSendMessage, args, true)
	assert.True(t, strings.HasPrefix(res.Text, CodeForbidden), res.Text)
	vals, err := cs.ThreadSecrets(e.ctx, target.ID, []string{id})
	require.NoError(t, err)
	assert.Empty(t, vals, "目标线程仍解析不到来源对话的线程级密钥")

	details(t, e.call(other, ToolSendMessage, args, true))
}

// computer_* 可以带着密钥执行，但意图摘要不记参数。
func TestSecretComputerIntentMasked(t *testing.T) {
	e := newEnv(t, true)
	cs := e.useChatSecrets()
	conv := e.assistant()
	e.refer(cs, conv, secrets.ChatCreate{Value: handoffValue, ThreadID: conv.ID})

	res := e.call(conv, computerToolPrefix+"bash", toolArgs(t, map[string]any{"command": "login " + handoffValue}), true)
	assert.False(t, strings.HasPrefix(res.Text, CodeForbidden), res.Text)
	var summary string
	require.NoError(t, e.st.DB.QueryRowContext(e.ctx, `SELECT summary FROM host_tool_intents WHERE thread_id = ?`, conv.ID).Scan(&summary))
	assert.Equal(t, chatSecretSummary, summary)
	assert.Empty(t, e.tablesCarrying(handoffValue))
}

// brokenChatSecrets 模拟读库失败。
type brokenChatSecrets struct{}

func (brokenChatSecrets) ThreadSecrets(context.Context, string, []string) ([]secrets.ChatValue, error) {
	return nil, errors.New("db down")
}

func (brokenChatSecrets) ThreadSecretsStrict(context.Context, string) ([]secrets.ChatValue, error) {
	return nil, errors.New("db down")
}

// 每个宿主工具都经过转交核对（computer_* 除外），不靠逐个工具登记：参数在解析之前就被拒绝，所以同一份参数适用于所有工具。
func TestSecretHandoffEveryTool(t *testing.T) {
	e := newEnv(t, true)
	cs := e.useChatSecrets()
	all := ToolSet{Memory: true, BotMemory: true, Main: true, Views: true, Alipay: true, NoComputer: true}
	for who, c := range map[string]struct {
		conv apigen.Thread
		set  ToolSet
	}{
		"space":     {e.spaceChat(e.space("Alpha", "")), ToolSet{InSpace: true, SpaceProject: true}},
		"assistant": {e.assistant(), all},
	} {
		e.refer(cs, c.conv, secrets.ChatCreate{Value: handoffValue, Scope: secrets.ChatScopeGlobal, Name: "deploy-key"})
		args := toolArgs(t, map[string]any{"any": []any{map[string]any{"nested": "x " + handoffValue}}})
		defs := ToolDefs(c.set)
		require.NotEmpty(t, defs)
		for _, def := range defs {
			name := def["name"].(string)
			res := e.call(c.conv, name, args, true)
			assert.Equal(t, CodeForbidden+": "+chatSecretText, res.Text, "%s 的 %s 没有经过转交核对", who, name)
		}
	}
	assert.Empty(t, e.actions())
	assert.Empty(t, e.tablesCarrying(handoffValue))
}

// 引用的密钥解不开时核对不了参数：一律拒绝，说明要找主人处理，而不是跳过它继续执行。
func TestSecretHandoffRefusedOnUnreadableSecret(t *testing.T) {
	e := newEnv(t, true)
	cs := e.useChatSecrets()
	sp := e.space("Alpha", "")
	target := e.workIn(sp, "target")
	for who, conv := range map[string]apigen.Thread{"space": e.spaceChat(sp), "assistant": e.assistant()} {
		e.exec(t, `DELETE FROM chat_secrets`)
		id := e.refer(cs, conv, secrets.ChatCreate{Value: handoffValue, Scope: secrets.ChatScopeGlobal, Name: "deploy-key"})
		e.exec(t, `UPDATE chat_secrets SET value_enc = x'00'`)
		res := e.call(conv, ToolSendMessage, toolArgs(t, map[string]any{"threadId": target.ID, "message": handoffValue}), true)
		assert.True(t, strings.HasPrefix(res.Text, CodeCoordinatorUnavailable+":"), "%s: %s", who, res.Text)
		assert.Contains(t, res.Text, "re-enter or delete the unreadable secret", who)
		assert.NotContains(t, res.Text, id, "错误里不带密钥名")
	}
	assert.Empty(t, e.actions())
	assert.Empty(t, e.tablesCarrying(handoffValue))
}

// 核对不了参数时不执行。
func TestSecretHandoffFailsClosed(t *testing.T) {
	e := newEnv(t, true)
	conv, target := e.assistant(), e.work("target")
	e.th.SetChatSecrets(brokenChatSecrets{})
	res := e.call(conv, ToolSendMessage, toolArgs(t, map[string]any{"threadId": target.ID, "message": "hi"}), true)
	assert.True(t, strings.HasPrefix(res.Text, CodeCoordinatorUnavailable), res.Text)
	assert.Empty(t, e.actions())
}
