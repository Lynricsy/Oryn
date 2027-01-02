package search

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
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
	if at, ok := message["timestamp"].(int64); ok {
		ts = at
	}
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
	require.False(t, res.Turns[1].Edited, "write 发给别的 agent 的消息不算改文件")

	_, err = f.svc.ThreadOutline(f.ctx, "T-none")
	require.ErrorIs(t, err, sql.ErrNoRows)
	f.svc.outlines.timeout = time.Nanosecond
	_, err = f.svc.ThreadOutline(context.Background(), "T-a")
	require.ErrorIs(t, err, ErrOutlineTimeout)
}

// TestThreadOutlineFilesAndTime：改了哪些文件、干了多久。
func TestThreadOutlineFilesAndTime(t *testing.T) {
	f := newFixture(t)
	f.thread("T-f", 1)
	prev, n, at := "", 0, int64(1_000_000)
	add := func(after int64, message map[string]any) string {
		n++
		at += after
		id := "e" + strconv.Itoa(n)
		message["timestamp"] = at
		f.talk("T-f", id, prev, message)
		prev = id
		return id
	}
	text := func(s string) []any { return []any{map[string]any{"type": "text", "text": s}} }
	// 调用与结果各隔 1 秒
	tool := func(name, path string, failed bool, details map[string]any) {
		id := "c" + strconv.Itoa(n)
		add(1000, map[string]any{"role": "assistant", "stopReason": "toolUse", "content": []any{
			map[string]any{"type": "toolCall", "id": id, "name": name, "arguments": map[string]any{"path": path}},
		}})
		add(1000, map[string]any{"role": "toolResult", "toolCallId": id, "toolName": name, "isError": failed, "details": details, "content": text("ok")})
	}
	changed := func(path string) map[string]any { return map[string]any{"path": path, "diff": "+1|x"} }

	add(0, map[string]any{"role": "user", "content": text("改四个文件")})
	tool("edit", "a.go", false, changed("/repo/a.go"))
	tool("write", "a.go", false, nil) // 只有参数里的相对路径，和上面是同一个
	tool("write", "b.go", false, map[string]any{"resolvedPath": "/repo/b.go"})
	tool("edit", "", true, map[string]any{"perFileResults": []any{
		changed("/repo/c.go"),
		map[string]any{"path": "/repo/no.go", "isError": true},
		map[string]any{"path": "/repo/same.go", "op": "update"},
		map[string]any{"path": "/repo/old.go", "move": "/repo/d.go"},
	}})
	tool("edit", "e.go", true, changed("/repo/e.go")) // 整体失败
	// 正在干活时来的别的线程的消息：前面那段仍算
	add(5000, map[string]any{"role": "user", "attribution": "agent", "content": text("顺便说一句")})
	add(1000, map[string]any{"role": "assistant", "stopReason": "stop", "content": text("好")})
	// 停下来一小时才说下一句：空档不算
	add(3_600_000, map[string]any{"role": "user", "content": text("只是问问")})
	add(2000, map[string]any{"role": "assistant", "stopReason": "stop", "content": text("答")})

	res, err := f.svc.ThreadOutline(f.ctx, "T-f")
	require.NoError(t, err)
	require.Len(t, res.Turns, 2)
	first, second := res.Turns[0], res.Turns[1]
	require.True(t, first.Edited)
	require.Equal(t, new(4), first.Files)
	require.Equal(t, []string{"/repo/a.go", "/repo/b.go", "/repo/c.go"}, first.Paths, "最多三个")
	require.Equal(t, new(int64(16_000)), first.TookMs)
	require.False(t, second.Edited)
	require.Nil(t, second.Files)
	require.Equal(t, new(int64(2000)), second.TookMs)
}

// TestThreadOutlineEdited：「改过文件」看结果，失败、只出预览、放弃的都不算。
func TestThreadOutlineEdited(t *testing.T) {
	f := newFixture(t)
	f.thread("T-e", 1)
	prev, n := "", 0
	add := func(message map[string]any) {
		n++
		id := "e" + strconv.Itoa(n)
		f.talk("T-e", id, prev, message)
		prev = id
	}
	text := func(s string) []any { return []any{map[string]any{"type": "text", "text": s}} }
	tool := func(name, path string, failed bool, details map[string]any) {
		add(map[string]any{"role": "assistant", "stopReason": "toolUse", "content": []any{
			map[string]any{"type": "toolCall", "id": "c" + strconv.Itoa(n), "name": name, "arguments": map[string]any{"path": path}},
		}})
		add(map[string]any{"role": "toolResult", "toolCallId": "c" + strconv.Itoa(n-1), "toolName": name, "isError": failed, "details": details, "content": text("ok")})
	}
	resolved := func(action string) map[string]any {
		return map[string]any{"action": action, "sourceToolName": "ast_edit"}
	}
	command := func(exit int, action string) map[string]any {
		return map[string]any{"toolCommands": []any{
			map[string]any{"tool": "ast_edit", "mode": "execute", "exitCode": 0, "inner": map[string]any{"files": []any{"a.go"}}},
			map[string]any{"tool": "resolve", "mode": "execute", "exitCode": exit, "inner": resolved(action)},
		}}
	}
	cases := []struct {
		name string
		run  func()
		want bool
	}{
		{"改成功", func() { tool("edit", "a.go", false, nil) }, true},
		{"改失败", func() { tool("edit", "a.go", true, nil) }, false},
		{"写到别的 agent", func() { tool("write", "agent://R", false, nil) }, false},
		{"只出预览", func() { tool("ast_edit", "a.go", false, nil) }, false},
		{"放弃预览", func() { tool("ast_edit", "a.go", false, nil); tool("resolve", "", false, resolved("discard")) }, false},
		{"应用预览", func() { tool("ast_edit", "a.go", false, nil); tool("resolve", "", false, resolved("apply")) }, true},
		{"经设备应用预览", func() {
			tool("write", "xd://resolve", false, map[string]any{"xdev": map[string]any{"tool": "resolve", "inner": resolved("apply")}})
		}, true},
		{"经 bash 命令应用预览", func() { tool("bash", "", true, command(0, "apply")) }, true},
		{"经 bash 命令应用失败", func() { tool("bash", "", false, command(1, "apply")) }, false},
		{"经 bash 命令放弃预览", func() { tool("bash", "", false, command(0, "discard")) }, false},
	}
	for _, c := range cases {
		add(map[string]any{"role": "user", "content": text(c.name)})
		c.run()
		add(map[string]any{"role": "assistant", "stopReason": "stop", "content": text("好")})
	}
	res, err := f.svc.ThreadOutline(f.ctx, "T-e")
	require.NoError(t, err)
	require.Len(t, res.Turns, len(cases))
	for i, c := range cases {
		require.Equal(t, c.want, res.Turns[i].Edited, c.name)
	}
}
