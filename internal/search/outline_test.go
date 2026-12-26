package search

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

func (f *fixture) talk(thread, id, parent string, message map[string]any) {
	f.t.Helper()
	var p *string
	if parent != "" {
		p = &parent
	}
	payload, err := json.Marshal(map[string]any{"type": "message", "id": id, "message": message})
	require.NoError(f.t, err)
	ts := int64(1000)
	_, err = f.st.Q.UpsertEntry(f.ctx, db.UpsertEntryParams{ThreadID: thread, File: "s.jsonl", EntryID: id, ParentID: p, Type: "message", Ts: &ts, Payload: payload})
	require.NoError(f.t, err)
}

func TestThreadOutline(t *testing.T) {
	f := newFixture(t)
	f.thread("T-a", 1)
	user := func(text string) map[string]any { return map[string]any{"role": "user", "content": text} }
	reply := func(text, stop string) map[string]any {
		return map[string]any{"role": "assistant", "stopReason": stop, "content": []any{
			map[string]any{"type": "thinking", "thinking": "不算正文"}, map[string]any{"type": "text", "text": text},
		}}
	}
	call := func(name, path string) map[string]any {
		return map[string]any{"role": "assistant", "stopReason": "toolUse", "content": []any{
			map[string]any{"type": "toolCall", "id": "c", "name": name, "arguments": map[string]any{"path": path}},
		}}
	}
	f.talk("T-a", "q1", "", user("看下  日志\n<ATT id=\"1\">\n很长\n</ATT>\n\n<oryn-attachments>\n- /a (text/plain, 1 bytes)\n</oryn-attachments>"))
	f.talk("T-a", "q1b", "q1", user("还有这个"))
	f.talk("T-a", "a1", "q1b", reply("出错了", "error"))
	f.talk("T-a", "w1", "a1", call("write", "a.go"))
	f.talk("T-a", "a1b", "w1", reply("好了", "stop"))
	f.talk("T-a", "auto1", "a1b", user("[Oryn message from thread T-x — sent by an agent, not typed by the owner]\n别的线程的话"))
	f.talk("T-a", "notice", "auto1", user("[Oryn] 主人同意了换配置。"))
	f.talk("T-a", "auto2", "notice", map[string]any{"role": "user", "content": "注入的", "synthetic": true})
	f.talk("T-a", "auto3", "auto2", map[string]any{"role": "user", "content": "派的活", "attribution": "agent"})
	f.talk("T-a", "a2", "auto3", reply("知道了", "stop"))
	f.talk("T-a", "gone", "a2", user("舍弃的分支"))
	f.talk("T-a", "q2", "a2", user("[Oryn suggestion · started by owner] 清理依赖\n把没用的依赖删掉"))
	f.talk("T-a", "r2", "q2", map[string]any{"role": "toolResult", "content": "工具输出"})
	f.talk("T-a", "w2", "r2", call("write", "agent://Reviewer"))
	f.talk("T-a", "a3", "w2", reply("", "aborted"))
	f.talk("T-a", "q3", "a3", user("<oryn-view-answer call=\"c1\" block=\"0\">\n选了 A\n\n```json\n{\"x\":1}\n```\n</oryn-view-answer>"))

	res, err := f.svc.ThreadOutline(f.ctx, "T-a")
	require.NoError(t, err)
	type turn struct {
		id, text, stopped string
	}
	var got []turn
	for _, x := range res.Turns {
		s := ""
		if x.Stopped != nil {
			s = string(*x.Stopped)
		}
		got = append(got, turn{x.EntryID, x.Text, s})
	}
	require.Equal(t, []turn{
		{"q1", "看下 日志", ""}, // 中途出错、之后做完的不算没做完
		{"q2", "把没用的依赖删掉", "aborted"},
		{"q3", "选了 A", ""},
	}, got)
	require.Greater(t, res.Turns[0].Chars, int64(20), "自动消息与回复计入那一轮的字数")
	require.NotNil(t, res.Turns[0].At)
	require.True(t, res.Turns[0].Edited)
	require.False(t, res.Turns[1].Edited, "write 发给别的 agent 的消息不算改文件")

	_, err = f.svc.ThreadOutline(f.ctx, "T-none")
	require.ErrorIs(t, err, sql.ErrNoRows)
	f.svc.timeout = time.Nanosecond
	_, err = f.svc.ThreadOutline(context.Background(), "T-a")
	require.ErrorIs(t, err, ErrTimeout)
}
