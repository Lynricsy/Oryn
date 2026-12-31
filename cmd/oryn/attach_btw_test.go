package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 主任务和两条旁问逐字交替：主行不断，换行时按问题一次写完，已结束的旁问也不能提前插队。
func TestAttachBtwStreamsBetweenMainDeltas(t *testing.T) {
	out := newSyncBuf()
	a := newAttacher(attachOpts{tty: true, out: out})
	a.backfilled = true
	emit := func(f any) { raw, err := json.Marshal(f); require.NoError(t, err); a.frame(raw) }
	main := func(s string) {
		emit(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "text_delta", "delta": s}})
	}
	side := func(id, s string) { emit(map[string]any{"type": "btw_delta", "recordId": id, "delta": s}) }
	a.frame(json.RawMessage(`{"type":"message_start","message":{"role":"assistant"}}`))
	main("正")
	a.frame(json.RawMessage(`{"type":"btw_record","record":{"id":"a","question":"进度？","status":"running"}}`))
	a.frame(json.RawMessage(`{"type":"btw_record","record":{"id":"b","question":"耗时？","status":"running"}}`))
	for i, ch := range []rune("在检查") {
		side("a", string([]rune("过半了")[i]))
		side("b", string([]rune("十秒钟")[i]))
		main(string(ch))
	}
	a.frame(json.RawMessage(`{"type":"btw_record","record":{"id":"b","status":"complete","answer":"十秒钟"}}`))
	assert.Equal(t, "[assistant] 正在检查", out.String())
	main("。\n")
	want := "[assistant] 正在检查。\n[旁问 1] 问：进度？\n[旁问 1] 过半了\n[旁问 2] 问：耗时？\n[旁问 2] 十秒钟\n"
	assert.Equal(t, want, out.String())
	side("a", "，还")
	assert.Equal(t, want+"[旁问 1] ，还", out.String(), "主任务没在写时旁问立即显示")
	main("继续")
	side("a", "差")
	main("核对")
	side("a", "一点")
	a.frame(json.RawMessage(`{"type":"btw_record","record":{"id":"a","status":"complete","answer":"过半了，还差一点。"}}`))
	assert.Equal(t, want+"[旁问 1] ，还\n[assistant] 继续核对", out.String())
	a.frame(json.RawMessage(`{"type":"message_end","messageId":"m"}`))
	a.frame(json.RawMessage(`{"type":"oryn_entry_committed","messageId":"m","entryId":"e"}`))
	var e entriesMsg
	raw, err := json.Marshal(entries(1, msgEntry(1, "e", "", "assistant", "正在检查。\n继续核对", 1, nil)))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &e))
	a.addEntries(e)
	assert.Equal(t, want+"[旁问 1] ，还\n[assistant] 继续核对\n[旁问 1] 差一点。\n", out.String())
}

func TestAttachMultilineCode(t *testing.T) {
	const code = "示例：\n\n```go\nfunc f() {\n\tprintln(42)\n}\n```"
	for _, tc := range []struct {
		name  string
		parts []string
	}{
		{"段内", []string{code}},
		{"正文末尾换行", []string{code, "\n"}},
		{"末尾", []string{"示例：\n", "\n```go\n", "func f() {\n", "\tprintln(42)\n}\n```"}},
		{"开头", []string{"示例：", "\n\n```go", "\nfunc f() {", "\n\tprintln(42)", "\n}\n```"}},
		{"跨增量回车换行", []string{"示例：\r", "\n\r\n```go\r", "\nfunc f() {\r\n\tprintln(42)\r", "\n}\r\n```"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := newSyncBuf()
			a := newAttacher(attachOpts{tty: true, out: out})
			a.backfilled = true
			a.frame(json.RawMessage(`{"type":"message_start","message":{"role":"assistant"}}`))
			for _, part := range tc.parts {
				raw, err := json.Marshal(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "text_delta", "delta": part}})
				require.NoError(t, err)
				a.frame(raw)
			}
			a.frame(json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_end"}}`))
			a.frame(json.RawMessage(`{"type":"message_end","messageId":"m"}`))
			want := "[assistant] " + code + "\n"
			if tc.name == "正文末尾换行" {
				want += "\n"
			}
			assert.Equal(t, want, out.String())
		})
	}
}

func TestAttachMultilineAfterBtw(t *testing.T) {
	out := newSyncBuf()
	a := newAttacher(attachOpts{tty: true, out: out})
	a.backfilled = true
	for _, f := range []string{
		`{"type":"message_start","message":{"role":"assistant"}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"第一行\n第二"}}`,
		`{"type":"btw_record","record":{"id":"a","question":"例子？","status":"running"}}`,
		`{"type":"btw_delta","recordId":"a","delta":"示例：\r"}`,
		`{"type":"btw_delta","recordId":"a","delta":"\n\tmake\n"}`,
		`{"type":"btw_record","record":{"id":"a","status":"complete","answer":"示例：\r\n\tmake\n\tgo test"}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"行\n第三行\n\n第四"}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"行\n第五行"}}`,
		`{"type":"message_end","messageId":"m"}`,
	} {
		a.frame(json.RawMessage(f))
	}
	assert.Equal(t, "[assistant] 第一行\n第二行\n[旁问 1] 问：例子？\n[旁问 1] 示例：\n\tmake\n\tgo test\n[assistant] 第三行\n\n第四行\n第五行\n", out.String())
}

func TestAttachMultilineBtwAcrossDeltas(t *testing.T) {
	out := newSyncBuf()
	a := newAttacher(attachOpts{out: out})
	a.frame(json.RawMessage(`{"type":"btw_record","record":{"id":"a","question":"命令？","status":"running"}}`))
	a.frame(json.RawMessage(`{"type":"btw_delta","recordId":"a","delta":"build:\r"}`))
	a.frame(json.RawMessage(`{"type":"btw_delta","recordId":"a","delta":"\n\tgo build\n"}`))
	a.frame(json.RawMessage(`{"type":"btw_delta","recordId":"a","delta":"\tgo test"}`))
	assert.Equal(t, "[旁问 1] 问：命令？\n[旁问 1] build:\n\tgo build\n\tgo test", out.String())
}

func TestAttachMultilineHistory(t *testing.T) {
	ws := newFakeWS(t)
	r := startAttach(t, ws, attachOpts{tail: 1, exitOnIdle: true}, false)
	c := ws.accept()
	c.expectSub()
	c.send(snapshot("working", 1, nil))
	c.send(entries(1, msgEntry(1, "a1", "", "assistant", "build:\r\n\tgo build\x1b[2J\u009b", 1, nil)))
	c.send(patch("idle"))
	_, err := r.wait(t)
	require.NoError(t, err)
	assert.Equal(t, "[assistant] build:\n\tgo build [2J \n", r.out.String())
}

func TestAttachAdjacentTextBlocks(t *testing.T) {
	out := newSyncBuf()
	a := newAttacher(attachOpts{tty: true, out: out})
	a.backfilled = true
	for _, f := range []string{
		`{"type":"message_start","message":{"role":"assistant"}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"示例："}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_end"}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_start"}}`,
		"{\"type\":\"message_update\",\"assistantMessageEvent\":{\"type\":\"text_delta\",\"delta\":\"\\n```go\\n\\tprintln(42)\\n```\"}}",
		`{"type":"message_update","assistantMessageEvent":{"type":"text_end"}}`,
		`{"type":"message_end","messageId":"m"}`,
	} {
		a.frame(json.RawMessage(f))
	}
	assert.Equal(t, "[assistant] 示例：\n```go\n\tprintln(42)\n```\n", out.String())
}

// 同一消息的文本块之间，只有真正打印出来的旁问会打断正文。工具和思考增量不是正文。
func TestAttachBetweenTextBlocks(t *testing.T) {
	const uninterrupted = "[assistant] 检查完成。\n"
	for _, tc := range []struct {
		name    string
		between []string
		want    string
	}{
		{"工具调用", []string{
			`{"type":"message_update","assistantMessageEvent":{"type":"toolcall_start","contentIndex":1}}`,
			`{"type":"message_update","assistantMessageEvent":{"type":"toolcall_delta","contentIndex":1,"delta":"{}"}}`,
			`{"type":"message_update","assistantMessageEvent":{"type":"toolcall_end","contentIndex":1,"toolCall":{"type":"toolCall","id":"c","name":"read","arguments":{}}}}`,
		}, uninterrupted},
		{"思考", []string{
			`{"type":"message_update","assistantMessageEvent":{"type":"thinking_start","contentIndex":1}}`,
			`{"type":"message_update","assistantMessageEvent":{"type":"thinking_delta","contentIndex":1,"delta":"内部过程"}}`,
			`{"type":"message_update","assistantMessageEvent":{"type":"thinking_end","contentIndex":1,"content":"内部过程"}}`,
		}, uninterrupted},
		{"旁问", []string{
			`{"type":"btw_record","record":{"id":"q","question":"进度？","status":"running"}}`,
			`{"type":"btw_delta","recordId":"q","delta":"过半"}`,
			`{"type":"btw_record","record":{"id":"q","question":"进度？","status":"complete","answer":"过半"}}`,
		}, "[assistant] 检查\n[旁问 1] 问：进度？\n[旁问 1] 过半\n[assistant] 完成。\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := newSyncBuf()
			a := newAttacher(attachOpts{tty: true, out: out})
			a.backfilled = true
			a.frame(json.RawMessage(`{"type":"message_start","message":{"role":"assistant"}}`))
			a.frame(json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"检查"}}`))
			a.frame(json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_end"}}`))
			assert.Equal(t, "[assistant] 检查", out.String(), "块结束时还没有别的输出，不应换行")
			for _, f := range tc.between {
				a.frame(json.RawMessage(f))
			}
			a.frame(json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_start"}}`))
			a.frame(json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"完成。"}}`))
			a.frame(json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_end"}}`))
			a.frame(json.RawMessage(`{"type":"message_end","messageId":"m"}`))
			assert.Equal(t, tc.want, out.String())
		})
	}
}

func TestAttachBtwArrivesAfterTextEnd(t *testing.T) {
	out := newSyncBuf()
	a := newAttacher(attachOpts{tty: true, out: out})
	a.backfilled = true
	a.frame(json.RawMessage(`{"type":"message_start","message":{"role":"assistant"}}`))
	a.frame(json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"检查中"}}`))
	a.frame(json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_end"}}`))
	assert.Equal(t, "[assistant] 检查中", out.String())
	a.frame(json.RawMessage(`{"type":"btw_record","record":{"id":"a","question":"进度？","status":"running"}}`))
	a.frame(json.RawMessage(`{"type":"btw_delta","recordId":"a","delta":"过半"}`))
	want := "[assistant] 检查中\n[旁问 1] 问：进度？\n[旁问 1] 过半"
	assert.Equal(t, want, out.String())
	a.frame(json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"下一步"}}`))
	a.frame(json.RawMessage(`{"type":"btw_delta","recordId":"a","delta":"了"}`))
	assert.Equal(t, want+"\n[assistant] 下一步", out.String(), "下一块正文未结束，旁问继续等待")
	a.frame(json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_end"}}`))
	assert.Equal(t, want+"\n[assistant] 下一步\n[旁问 1] 了", out.String())
}

func TestAttachBtwFlushAtTextEndBeforeTool(t *testing.T) {
	out := newSyncBuf()
	a := newAttacher(attachOpts{tty: true, out: out})
	a.backfilled = true
	a.frame(json.RawMessage(`{"type":"message_start","message":{"role":"assistant"}}`))
	a.frame(json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"开始检查。"}}`))
	a.frame(json.RawMessage(`{"type":"btw_record","record":{"id":"a","status":"running","question":"进度？"}}`))
	a.frame(json.RawMessage(`{"type":"btw_delta","recordId":"a","delta":"已过半"}`))
	assert.Equal(t, "[assistant] 开始检查。", out.String())

	a.frame(json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_end","content":"开始检查。"}}`))
	want := "[assistant] 开始检查。\n[旁问 1] 问：进度？\n[旁问 1] 已过半"
	assert.Equal(t, want, out.String(), "文本段结束就显示已攒的回答，不等 message_end")
	a.frame(json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"toolcall_start"}}`))
	a.frame(json.RawMessage(`{"type":"btw_delta","recordId":"a","delta":"还剩两项"}`))
	assert.Equal(t, want+"还剩两项", out.String(), "工具阶段的增量立即显示，连续旁问不重复标号")
}

func TestAttachBtwFlushOnExit(t *testing.T) {
	for _, stop := range []string{"退出", "断线", "回合结束"} {
		t.Run(stop, func(t *testing.T) {
			ws := newFakeWS(t)
			r := startAttach(t, ws, attachOpts{tty: true}, true)
			c := ws.accept()
			c.expectSub()
			c.send(snapshot("working", 0, nil))
			c.send(frame(map[string]any{"type": "message_start", "message": map[string]any{"role": "assistant"}}))
			c.send(frame(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "text_delta", "delta": "正文"}}))
			c.send(frame(map[string]any{"type": "btw_record", "record": map[string]any{"id": "a", "status": "running", "question": "进度"}}))
			c.send(frame(map[string]any{"type": "btw_delta", "recordId": "a", "delta": "已过半"}))
			c.send(frame(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "text_delta", "delta": "继续"}}))
			r.out.waitFor(t, "继续")
			assert.Equal(t, "[assistant] 正文继续", r.out.String())
			switch stop {
			case "断线":
				c.close()
				ws.accept().expectSub()
			case "回合结束":
				c.send(frame(map[string]any{"type": "agent_end"}))
				r.out.waitFor(t, "已过半\n")
			case "退出":
				r.line(t, "/quit")
				_, err := r.wait(t)
				require.NoError(t, err)
			}
			assert.Equal(t, "[assistant] 正文继续\n[旁问 1] 问：进度\n[旁问 1] 已过半\n", r.out.String())
		})
	}
}

func TestAttachBtwJSONIsRaw(t *testing.T) {
	ws := newFakeWS(t)
	r := startAttach(t, ws, attachOpts{json: true, tty: true, exitOnIdle: true}, false)
	c := ws.accept()
	c.expectSub()
	var want strings.Builder
	for _, m := range []map[string]any{
		snapshot("working", 0, nil),
		frame(map[string]any{"type": "btw_record", "record": map[string]any{"id": "a", "status": "running", "question": "问题"}}),
		frame(map[string]any{"type": "btw_delta", "recordId": "a", "delta": "一\n二"}),
		frame(map[string]any{"type": "btw_record", "record": map[string]any{"id": "a", "status": "complete", "answer": "一\n二"}}),
	} {
		c.send(m)
		raw, err := json.Marshal(m)
		require.NoError(t, err)
		want.Write(raw)
		want.WriteByte('\n')
	}
	c.send(patch("idle"))
	_, err := r.wait(t)
	require.NoError(t, err)
	assert.Equal(t, want.String(), r.out.String())
}

func TestAttachBtwPipeAndStatus(t *testing.T) {
	out := newSyncBuf()
	a := newAttacher(attachOpts{out: out})
	a.backfilled = true
	for _, f := range []string{
		`{"type":"btw_record","branchable":false,"record":{"id":"aside","question":"不要重复","status":"running"}}`,
		`{"type":"btw_record","record":{"id":"a","question":"A\u001b[2J","status":"running"}}`,
		`{"type":"btw_delta","recordId":"a","delta":"首\r行\n次\u009b行"}`,
		`{"type":"btw_record","record":{"id":"a","status":"cancelled"}}`,
		`{"type":"btw_record","record":{"id":"b","question":"B","status":"error","error":"超时\u0007"}}`,
		`{"type":"btw_record","record":{"id":"c","question":"C","status":"interrupted"}}`,
		`{"type":"btw_record","record":{"id":"d","question":"D","status":"complete","answer":"仅终帧"}}`,
		`{"type":"btw_record","record":{"id":"d","question":"D","status":"complete","answer":"仅终帧"}}`,
	} {
		a.frame(json.RawMessage(f))
	}
	s := out.String()
	assert.NotContains(t, s, "不要重复")
	assert.NotContains(t, s, "\x1b")
	assert.Equal(t, -1, strings.IndexFunc(strings.ReplaceAll(s, "\n", ""), isTermControl))
	assert.Contains(t, s, "[旁问 1] 首 行\n次 行\n[旁问 1] 已取消")
	assert.Contains(t, s, "[旁问 2] 失败：超时")
	assert.Contains(t, s, "[旁问 3] 已中断")
	assert.Equal(t, 1, strings.Count(s, "[旁问 4] 仅终帧"))
}

func TestAttachBtwWaitForLastAnswer(t *testing.T) {
	ws := newFakeWS(t)
	r := startAttach(t, ws, attachOpts{exitOnIdle: true}, false)
	c := ws.accept()
	c.expectSub()
	c.send(snapshot("working", 0, nil))
	c.send(frame(map[string]any{"type": "btw_record", "record": map[string]any{"id": "a", "status": "running", "question": "进度"}}))
	c.send(patch("idle"))
	c.send(frame(map[string]any{"type": "btw_delta", "recordId": "a", "delta": "快好"}))
	c.send(frame(map[string]any{"type": "btw_record", "record": map[string]any{"id": "a", "status": "complete", "answer": "快好了"}}))
	code, err := r.wait(t)
	require.NoError(t, err)
	assert.Zero(t, code)
	assert.Contains(t, r.out.String(), "[旁问 1] 快好了\n")
}

func TestAttachBtwDisconnectAndRejected(t *testing.T) {
	ws := newFakeWS(t)
	r := startAttach(t, ws, attachOpts{exitOnIdle: true}, true)
	c := ws.accept()
	c.expectSub()
	c.send(snapshot("working", 0, nil))
	r.line(t, "? 甲")
	cmd := c.next()
	c.send(frame(map[string]any{"type": "btw_record", "record": map[string]any{"id": "a", "status": "running", "question": "甲"}}))
	c.send(map[string]any{"type": "res", "threadId": attachThread, "id": cmd["id"], "response": map[string]any{"success": true}})
	r.line(t, "? 乙")
	c.send(map[string]any{"type": "res", "threadId": attachThread, "id": c.next()["id"], "response": map[string]any{"success": false, "error": "忙\x1b"}})
	r.errb.waitFor(t, "忙")
	c.close()
	c2 := ws.accept()
	c2.expectSub()
	c2.send(snapshot("idle", 0, nil))
	_, err := r.wait(t)
	require.NoError(t, err)
	assert.Contains(t, r.errb.String(), "乙")
	assert.NotContains(t, r.errb.String(), "\x1b")
	assert.Contains(t, r.errb.String(), "[旁问 1] 连接断开")
	assert.Contains(t, r.errb.String(), "重连中")
}
