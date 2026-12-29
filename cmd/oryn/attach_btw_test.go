package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAttachBtwStreamsBetweenMainDeltas(t *testing.T) {
	out := newSyncBuf()
	a := newAttacher(attachOpts{tty: true, out: out})
	a.backfilled = true
	a.frame(json.RawMessage(`{"type":"message_start","message":{"role":"assistant"}}`))
	a.frame(json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"第一步"}}`))
	a.frame(json.RawMessage(`{"type":"btw_record","record":{"id":"a","question":"进度？","status":"running"}}`))
	a.frame(json.RawMessage(`{"type":"btw_delta","recordId":"a","delta":"一半"}`))
	assert.Equal(t, "[assistant] 第一步\n[旁问 1] 问：进度？\n[旁问 1] 一半", out.String(), "回答没结束就能看到")
	a.frame(json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"第二步"}}`))
	a.frame(json.RawMessage(`{"type":"btw_record","record":{"id":"b","question":"耗时？","status":"running"}}`))
	a.frame(json.RawMessage(`{"type":"btw_delta","recordId":"b","delta":"十秒"}`))
	a.frame(json.RawMessage(`{"type":"btw_delta","recordId":"a","delta":"了"}`))
	a.frame(json.RawMessage(`{"type":"btw_record","record":{"id":"a","status":"complete","answer":"一半了。"}}`))
	a.frame(json.RawMessage(`{"type":"message_end","messageId":"m"}`))
	a.frame(json.RawMessage(`{"type":"oryn_entry_committed","messageId":"m","entryId":"e"}`))
	var e entriesMsg
	raw, err := json.Marshal(entries(1, msgEntry(1, "e", "", "assistant", "第一步第二步", 1, nil)))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &e))
	a.addEntries(e)
	a.frame(json.RawMessage(`{"type":"btw_record","record":{"id":"b","status":"complete","answer":"十秒"}}`))
	assert.Equal(t, "[assistant] 第一步\n[旁问 1] 问：进度？\n[旁问 1] 一半\n[assistant] 第二步\n[旁问 2] 问：耗时？\n[旁问 2] 十秒\n[旁问 1] 了。\n", out.String())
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
	assert.Contains(t, s, "[旁问 1] 首 行\n[旁问 1] 次 行\n[旁问 1] 已取消")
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
