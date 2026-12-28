package coord

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/library"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

const fakePNG = "\x89PNG\r\n\x1a\nsynthetic"

// snapshot 给线程的一条消息登记媒体快照并把字节放进控制面，返回 read_thread 会给出的媒体标识。
func (e *env) snapshot(threadID, entryID, target, mime, body string) string {
	e.t.Helper()
	sum := sha256.Sum256([]byte(body))
	sha := hex.EncodeToString(sum[:])
	p := e.th.BlobPath(sha)
	require.NoError(e.t, os.MkdirAll(filepath.Dir(p), 0o700))
	require.NoError(e.t, os.WriteFile(p, []byte(body), 0o600))
	if _, err := e.st.Q.GetBlob(e.ctx, sha); err != nil {
		require.NoError(e.t, e.st.Q.InsertBlob(e.ctx, db.InsertBlobParams{Sha256: sha, Size: int64(len(body)), Mime: mime, CreatedAt: 1}))
	}
	_, err := e.st.Q.InsertEntryEmbed(e.ctx, db.InsertEntryEmbedParams{ThreadID: threadID, EntryID: entryID, Target: target, Sha256: sha, Size: int64(len(body)), Mime: mime})
	require.NoError(e.t, err)
	return sha[:mediaIDLen]
}

func (e *env) share(who apigen.Thread, threadID string, seq int, media string) threads.HostToolResult {
	e.t.Helper()
	return e.call(who, ToolShareThreadFile, fmt.Sprintf(`{"threadId":%q,"seq":%d,"media":%q}`, threadID, seq, media), true)
}

// 真名里就有 %20 的文件：列出来、取到文件库都用快照记下的真名。
func TestShareThreadSnapshotRealName(t *testing.T) {
	e := newEnv(t, true)
	e.withLibrary()
	chat := e.spaceChat(e.space("Alpha", ""))
	w := e.spaceWork(chat)
	id := e.entry(w.ID, "", "assistant", "![](/tmp/raw%20a.png)", "stop", "", 1)
	name := "raw%20a.png"
	_, err := e.st.Q.InsertEntryEmbed(e.ctx, db.InsertEntryEmbedParams{ThreadID: w.ID, EntryID: id, Target: "/tmp/raw%20a.png",
		Sha256: fmt.Sprintf("%x", sha256.Sum256([]byte(fakePNG))), Size: int64(len(fakePNG)), Mime: "image/png", Name: &name})
	require.NoError(t, err)
	media := e.snapshot(w.ID, id, "/tmp/other.png", "image/png", fakePNG) // 只为把字节放进控制面

	assert.Contains(t, e.call(chat, ToolReadThread, `{"threadId":"`+w.ID+`"}`, true).Text, "· raw%20a.png ·")
	assert.Equal(t, name, details(t, e.share(chat, w.ID, 1, media))["name"])
}

// 线程回复里的截图：read_thread 标出来，share_thread_file 取成本对话的普通附件。没有接 orb（coord 的 machines 为空），
// 所以取到就说明只读了控制面。同一快照只存一份；主人看得到（link），协调者读得到图，能带给别的线程，别的对话读不到。
func TestShareThreadSnapshot(t *testing.T) {
	e := newEnv(t, true)
	lib, _, _ := e.withLibrary()
	chat, other := e.spaceChat(e.space("Alpha", "")), e.spaceChat(e.space("Beta", ""))
	w := e.spaceWork(chat)
	id := e.entry(w.ID, "", "assistant", "看 ![图](/tmp/侧栏 1.png) ![图](</tmp/侧栏 1.png>) ![录屏](/tmp/lost.mp4)", "stop", "", 1)
	media := e.snapshot(w.ID, id, "/tmp/侧栏 1.png", "image/png", fakePNG)

	read := e.call(chat, ToolReadThread, `{"threadId":"`+w.ID+`"}`, true)
	assert.Contains(t, read.Text, fmt.Sprintf("[媒体 %s · 侧栏 1.png · image/png · %d 字节 · 有快照]\n", media, len(fakePNG)))
	assert.Contains(t, read.Text, "[媒体 lost.mp4 · video/mp4 · 没有快照]\n")
	assert.NotContains(t, e.call(e.assistant(), ToolReadThread, `{"threadId":"`+w.ID+`"}`, true).Text, "[媒体", "助手的结果不变")

	got := details(t, e.share(chat, w.ID, 1, media))
	fid := got["id"].(string)
	assert.Equal(t, "侧栏 1.png", got["name"])
	assert.Equal(t, w.ID, got["sourceThreadId"])
	assert.NotContains(t, got, "path")
	assert.True(t, strings.HasPrefix(got["link"].(string), "!["))
	again := details(t, e.share(chat, w.ID, 1, media))
	assert.Equal(t, fid, again["id"])
	list, err := lib.List(e.ctx, library.Filter{ThreadID: chat.ID})
	require.NoError(t, err)
	assert.Len(t, list, 1, "同一快照只占一份")

	img := e.call(chat, ToolReadFile, `{"id":"`+fid+`"}`, true)
	require.False(t, img.IsError, img.Text)
	assert.Len(t, img.Images, 1)
	errText(t, e.call(other, ToolReadFile, `{"id":"`+fid+`"}`, true), CodeNotFound)
	made := e.call(chat, ToolCreateThread, `{"prompt":"go","files":["`+fid+`"]}`, true)
	require.False(t, made.IsError, made.Text)
}

// 取不到的情况各有原因，且什么都不存。
func TestShareThreadSnapshotRefusals(t *testing.T) {
	e := newEnv(t, true)
	lib, _, _ := e.withLibrary()
	chat := e.spaceChat(e.space("Alpha", ""))
	w, w2 := e.spaceWork(chat), e.spaceWork(chat)
	far := e.spaceWork(e.spaceChat(e.space("Beta", "")))
	pic := "![图](/tmp/a.png)"
	first := e.entry(w.ID, "", "assistant", pic, "stop", "", 1)
	good := e.snapshot(w.ID, first, "/tmp/a.png", "image/png", fakePNG)
	farEntry := e.entry(far.ID, "", "assistant", pic, "stop", "", 1)
	e.snapshot(far.ID, farEntry, "/tmp/a.png", "image/png", fakePNG)
	w2Entry := e.entry(w2.ID, "", "assistant", pic, "stop", "", 1)
	w2Media := e.snapshot(w2.ID, w2Entry, "/tmp/a.png", "image/png", fakePNG+"2")

	errText(t, e.share(chat, far.ID, 1, good), CodeForbidden)
	errText(t, e.share(chat, w.ID, 1, w2Media), CodeNotFound)
	for _, media := range []string{"", "/tmp/a.png", "https://example.com/a.png", "../" + good[3:], strings.ToUpper(good)} {
		errText(t, e.share(chat, w.ID, 1, media), CodeInvalid)
	}
	errText(t, e.call(chat, ToolShareThreadFile, `{"threadId":"`+w.ID+`","media":"`+good+`"}`, true), CodeInvalid)
	errText(t, e.share(e.assistant(), w.ID, 1, good), "unknown_tool")

	// 回退：消息不在当前分支上
	second := e.entry(w.ID, "", "assistant", "重来", "stop", "", 2)
	require.NotEqual(t, first, second)
	r := e.share(chat, w.ID, 1, good)
	errText(t, r, CodeNotFound)
	assert.Contains(t, r.Text, "rewound")
	require.NoError(t, e.st.Q.SetThreadLeaf(e.ctx, db.SetThreadLeafParams{LeafEntryID: &first, ID: w.ID}))

	// 取的过程中线程移出 Space
	e.c.SetReadSecrets(hookSecrets{f: func() {
		_, err := e.st.DB.ExecContext(e.ctx, `UPDATE threads SET space_id = NULL WHERE id = ?`, w.ID)
		require.NoError(t, err)
	}}, fakeReadSecrets{})
	errText(t, e.share(chat, w.ID, 1, good), CodeForbidden)
	list, err := lib.List(e.ctx, library.Filter{IncludeUnbound: true})
	require.NoError(t, err)
	assert.Empty(t, list)
}

// 媒体标注不进校验值：两次读取一致；快照后来没了，正文仍能接着读，取文件则写明原因。
func TestReadThreadMediaKeepsCheck(t *testing.T) {
	e := newEnv(t, true)
	e.withLibrary()
	chat := e.spaceChat(e.space("Alpha", ""))
	w := e.spaceWork(chat)
	id := e.entry(w.ID, "", "assistant", "![图](/tmp/a.png)"+strings.Repeat("字", maxSegmentRunes), "stop", "", 1)
	media := e.snapshot(w.ID, id, "/tmp/a.png", "image/png", fakePNG)
	args := `{"threadId":"` + w.ID + `","seq":1}`
	one := e.call(chat, ToolReadThread, args, true)
	assert.Equal(t, one.Text, e.call(chat, ToolReadThread, args, true).Text)
	m := one.Details.(map[string]any)["messages"].([]textMessage)[0]

	_, err := e.st.DB.ExecContext(e.ctx, `DELETE FROM blobs`)
	require.NoError(t, err)
	next := e.call(chat, ToolReadThread, fmt.Sprintf(`{"threadId":%q,"seq":1,"offset":%d,"check":%q}`, w.ID, m.end(), m.Check), true)
	require.False(t, next.IsError, next.Text)
	assert.NotContains(t, next.Text, "[媒体")
	assert.Contains(t, e.call(chat, ToolReadThread, args, true).Text, "没有快照")
	r := e.share(chat, w.ID, 1, media)
	errText(t, r, CodeNotFound)
	assert.Contains(t, r.Text, "no longer stored")
}

// 工作区里的文件：文本脱敏后存，二进制原样存，都标来源、协调者读得到；工作目录之外与别的 Space 的线程取不到。
func TestShareThreadWorkspaceFile(t *testing.T) {
	o, home := realOrb(t)
	e, chat, w := spaceFilesEnv(t, o)
	lib, _, _ := e.withLibrary()
	ws := filepath.Join(home, "workspace")
	write(t, ws, "out", "shot.png", fakePNG)
	write(t, ws, "log.txt", "第一行\n"+fakeKey+"\n末行\n")
	write(t, home, "outside.txt", "outside-credential")
	take := func(who apigen.Thread, p string) threads.HostToolResult {
		return e.call(who, ToolShareThreadFile, toolArgs(t, map[string]any{"threadId": w.ID, "path": p}), true)
	}
	content := func(v map[string]any) string {
		r, _, err := lib.Open(e.ctx, v["id"].(string))
		require.NoError(t, err)
		defer r.Close()
		b, err := io.ReadAll(r)
		require.NoError(t, err)
		return string(b)
	}

	shot := details(t, take(chat, "out/shot.png"))
	assert.Equal(t, "shot.png", shot["name"])
	assert.Equal(t, w.ID, shot["sourceThreadId"])
	assert.True(t, strings.HasPrefix(shot["link"].(string), "!["))
	assert.Equal(t, fakePNG, content(shot))
	img := e.call(chat, ToolReadFile, `{"id":"`+shot["id"].(string)+`"}`, true)
	require.False(t, img.IsError, img.Text)
	assert.Len(t, img.Images, 1)

	log := content(details(t, take(chat, filepath.Join(ws, "log.txt"))))
	assert.NotContains(t, log, fakeKey)
	assert.Contains(t, log, "第一行\n")
	assert.Contains(t, log, "\n末行\n")

	for _, p := range []string{"../outside.txt", "~/outside.txt"} {
		errText(t, take(chat, p), CodeForbidden)
	}
	errText(t, take(chat, "missing.png"), CodeNotFound)
	errText(t, take(e.spaceChat(e.space("Beta", "")), "out/shot.png"), CodeForbidden)
	errText(t, e.call(chat, ToolShareThreadFile, toolArgs(t, map[string]any{"threadId": w.ID, "path": "log.txt", "seq": 1, "media": "0123456789abcdef"}), true), CodeInvalid)
	errText(t, e.call(chat, ToolShareThreadFile, `{"threadId":"`+w.ID+`"}`, true), CodeInvalid)
	list, err := lib.List(e.ctx, library.Filter{IncludeUnbound: true})
	require.NoError(t, err)
	assert.Len(t, list, 2)
}
