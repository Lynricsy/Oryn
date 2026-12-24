package orbdrt

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
)

const unreadThread = "T-01a2a002-7ccb-711a-9779-002d4d3804f9"

func hexSum(b string) string {
	s := sha256.Sum256([]byte(b))
	return hex.EncodeToString(s[:])
}

// unreadSession 写出一个会话目录：主会话 s.jsonl 与子 agent 的 s/Scout.jsonl，返回 Runtime 与会话目录。
func unreadSession(t *testing.T, main, sub []string) (*Runtime, string) {
	t.Helper()
	r := &Runtime{home: t.TempDir()}
	dir := filepath.Join(r.home, ".oryn", "threads", unreadThread)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "s"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "s.jsonl"), []byte(strings.Join(main, "\n")+"\n"), 0o600))
	if sub != nil {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "s", "Scout.jsonl"), []byte(strings.Join(sub, "\n")+"\n"), 0o600))
	}
	return r, dir
}

func unreadEntry(id, parent string, message map[string]any) string {
	e := map[string]any{"type": "message", "id": id, "timestamp": "2026-12-24T00:00:00.000Z", "message": message}
	if parent != "" {
		e["parentId"] = parent
	}
	b, _ := json.Marshal(e)
	return string(b)
}

func userMessage(text string, images ...string) map[string]any {
	content := []any{map[string]any{"type": "text", "text": text}}
	for _, i := range images {
		if !strings.HasPrefix(i, blobPrefix) {
			i = base64.StdEncoding.EncodeToString([]byte(i))
		}
		content = append(content, map[string]any{"type": "image", "mimeType": "image/webp", "data": i})
	}
	return map[string]any{"role": "user", "content": content, "timestamp": 1}
}

func answer(stop string, text ...string) map[string]any {
	content := []any{}
	for _, t := range text {
		content = append(content, map[string]any{"type": "text", "text": t})
	}
	return map[string]any{"role": "assistant", "content": content, "stopReason": stop}
}

func unread(t *testing.T, r *Runtime, edits ...apigen.LinkCtlSessionEdit) map[string][]string {
	t.Helper()
	res, err := r.sessionUnread(apigen.LinkCtlSessionUnreadParams{ThreadID: unreadThread, Edits: edits})
	require.NoError(t, err)
	out := map[string][]string{}
	for _, m := range res.Messages {
		out[m.File+"#"+m.EntryID] = m.Images
	}
	return out
}

// 只有后面出现过回答的才算读过：中断时补的空回答不算；别的分支、子 agent 的会话也看；没有图、也没有附件的不列。
func TestSessionUnreadMessages(t *testing.T) {
	block := "look.\n\n<oryn-attachments>\n- /a/att_1/f.pdf\n</oryn-attachments>"
	r, _ := unreadSession(t, []string{
		`{"type":"session","id":"s"}`, `not json`,
		unreadEntry("u1", "", userMessage("read", "A")), unreadEntry("a1", "u1", answer("stop", "ok")),
		unreadEntry("u2", "a1", userMessage("cut", "B", blobPrefix+hexSum("big"))), unreadEntry("a2", "u2", answer("aborted")),
		unreadEntry("u3", "a2", userMessage("plain")),
		unreadEntry("u4", "a1", userMessage(block)),
		unreadEntry("u5", "a1", userMessage("partly", "C")), unreadEntry("a5", "u5", answer("aborted", "part")),
	}, []string{unreadEntry("x1", "", userMessage("to scout", "D"))})
	assert.Equal(t, map[string][]string{
		"s.jsonl#u2":       {hexSum("B"), hexSum("big")},
		"s.jsonl#u4":       {},
		"s/Scout.jsonl#x1": {hexSum("D")},
	}, unread(t, r))
}

// 去掉点名的图、换掉正文：别的行逐字节不变，条目的位置、id 与其余字段不变；没有会话再用的大图连文件一起删，还有人用的留着。
func TestSessionUnreadEdit(t *testing.T) {
	gone, used := blobPrefix+hexSum("gone"), blobPrefix+hexSum("used")
	lines := []string{
		unreadEntry("u1", "", userMessage("before", used)), unreadEntry("a1", "u1", answer("stop", "ok")),
		unreadEntry("u2", "a1", userMessage("look.", gone, "keep", used)), unreadEntry("a2", "u2", answer("aborted")),
	}
	r, dir := unreadSession(t, lines, nil)
	blobs := filepath.Join(r.ompAgentDir(), "blobs")
	require.NoError(t, os.MkdirAll(blobs, 0o755))
	for _, n := range []string{"gone", "used"} {
		require.NoError(t, os.WriteFile(filepath.Join(blobs, hexSum(n)), []byte(n), 0o600))
	}
	before, err := os.Stat(filepath.Join(dir, "s.jsonl"))
	require.NoError(t, err)
	left := unread(t, r, apigen.LinkCtlSessionEdit{File: "s.jsonl", EntryID: "u2", Text: "look.\n\n[Oryn: x]", Images: []int{1}})
	assert.Equal(t, map[string][]string{"s.jsonl#u2": {hexSum("keep")}}, left)

	raw, err := os.ReadFile(filepath.Join(dir, "s.jsonl"))
	require.NoError(t, err)
	got := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	require.Len(t, got, len(lines))
	for i, l := range lines {
		if i != 2 {
			assert.Equal(t, l, got[i])
		}
	}
	want := unreadEntry("u2", "a1", userMessage("look.\n\n[Oryn: x]", "keep"))
	assert.JSONEq(t, want, got[2])
	assert.NoFileExists(t, filepath.Join(blobs, hexSum("gone")))
	assert.FileExists(t, filepath.Join(blobs, hexSum("used")))
	after, err := os.Stat(filepath.Join(dir, "s.jsonl"))
	require.NoError(t, err)
	assert.Equal(t, before.Mode(), after.Mode())
	assert.False(t, os.SameFile(before, after), "换了文件，会话同步才会整份重发")
	ents, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, ents, 2, "不留下临时文件")
}

// 有一处改不了就一处都不改；agent 还在时不改；只能动这个线程会话目录里的文件。
func TestSessionUnreadEditRefused(t *testing.T) {
	r, dir := unreadSession(t, []string{unreadEntry("u1", "", userMessage("look.", "A"))}, []string{unreadEntry("x1", "", userMessage("x", "B"))})
	was, err := os.ReadFile(filepath.Join(dir, "s.jsonl"))
	require.NoError(t, err)
	refuse := func(code string, edits ...apigen.LinkCtlSessionEdit) {
		t.Helper()
		_, err := r.sessionUnread(apigen.LinkCtlSessionUnreadParams{ThreadID: unreadThread, Edits: edits})
		ce := (*link.CtlError)(nil)
		require.ErrorAs(t, err, &ce)
		assert.Equal(t, code, ce.Code)
		now, err := os.ReadFile(filepath.Join(dir, "s.jsonl"))
		require.NoError(t, err)
		assert.Equal(t, string(was), string(now))
	}
	ok := apigen.LinkCtlSessionEdit{File: "s.jsonl", EntryID: "u1", Text: "x", Images: []int{}}
	refuse("failed", ok, apigen.LinkCtlSessionEdit{File: "s/Scout.jsonl", EntryID: "nope", Images: []int{}})
	refuse("failed", ok, apigen.LinkCtlSessionEdit{File: "gone.jsonl", EntryID: "u1", Images: []int{}})
	refuse(link.CodeInvalidParams, apigen.LinkCtlSessionEdit{File: "../../x.jsonl", EntryID: "u1", Images: []int{}})
	refuse(link.CodeInvalidParams, apigen.LinkCtlSessionEdit{File: "s/notes.txt", EntryID: "u1", Images: []int{}})

	th := &thread{r: r, id: unreadThread, sup: &supervisor{done: make(chan struct{})}}
	r.threads = map[string]*thread{unreadThread: th}
	refuse(link.CodeBusy, ok)
	close(th.sup.done)
	assert.Equal(t, map[string][]string{"s.jsonl#u1": {}, "s/Scout.jsonl#x1": {hexSum("B")}}, func() map[string][]string {
		m := unread(t, r, apigen.LinkCtlSessionEdit{File: "s.jsonl", EntryID: "u1", Text: "x\n\n<oryn-attachments>\n</oryn-attachments>", Images: []int{}})
		return m
	}())
}
