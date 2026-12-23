package server

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 线程里的图被 agent、协调者或「发布」另存一份之后，主人给线程里的原图打码：另存的那几份也不可发送。之后才存的从一开始就不可发送。
// 每条路径都走真实入口：orb 里的 `oryn library put`、助手的 fetch_thread_file 与 save_file、Space 的 share_thread_file、发布 orb 文件。
func TestE2EWithheldStoredCopies(t *testing.T) {
	s, _ := newM9Stack(t)
	var env apigen.ThreadEnvelope
	s.rest("POST", "/api/v1/assistant/conversations", nil, &env, 201)
	asst := env.Thread.ID
	var sp apigen.Space
	s.rest("POST", "/api/v1/spaces", map[string]any{"name": "Copies", "goal": "x"}, &sp, 201)
	id := s.newThread(map[string]any{"prompt": "start", "spaceId": sp.ID}).ID
	th := s.waitThread(id, 60*time.Second, func(v threadView) bool { return v.State == "idle" && v.OrbID != "" })
	home := s.drv.HomeDir(th.OrbID)
	s.prompt(asst, "hello")
	s.prompt(sp.ThreadID, "hello")

	png := func(tail string) []byte { return []byte("\x89PNG\r\n\x1a\n" + tail) }
	orig := s.upload("shot.png", id, png("original")).ID
	cat := s.upload("shot.png", id, png("cat")).ID
	dir := filepath.Join(home, "workspace")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	paths := map[string]string{orig: filepath.Join(dir, "a.png"), cat: filepath.Join(dir, "b.png")}
	require.NoError(t, os.WriteFile(paths[orig], png("original"), 0o600))
	require.NoError(t, os.WriteFile(paths[cat], png("cat"), 0o600))

	newest := func(table, sum string) (id string) {
		t.Helper()
		require.NoError(t, s.srv.Store.DB.QueryRow(`SELECT id FROM `+table+` WHERE sha256 = (SELECT sha256 FROM attachments WHERE id = ?) ORDER BY created_at DESC, id DESC LIMIT 1`, sum).Scan(&id))
		return id
	}
	tool := func(conv, name string) func(att string) string {
		return func(att string) string {
			args, _ := json.Marshal(map[string]string{"threadId": id, "path": paths[att]})
			s.prompt(conv, "hosttool "+name+" "+string(args))
			require.NotContains(t, lastAssistant(t, s, conv), ":error:", name)
			return newest("assistant_files", att)
		}
	}
	entries := []struct {
		name, thread, field string
		store               func(att string) string
	}{
		{"orb 存库", asst, "files", func(att string) string {
			cmd := exec.Command(filepath.Join(binDir, "oryn"), "library", "put", paths[att])
			cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "ORYN_ORB=1", "ORYN_THREAD_ID=" + id}
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", out)
			return newest("assistant_files", att)
		}},
		{"助手取线程文件", asst, "files", tool(asst, "fetch_thread_file")},
		{"Space 取线程文件", sp.ThreadID, "files", tool(sp.ThreadID, "share_thread_file")},
		{"发布 orb 文件", id, "attachments", func(att string) string {
			s.rest("POST", "/api/v1/orbs/"+th.OrbID+"/fs/publish", map[string]any{"threadId": id, "path": paths[att]}, nil, 201)
			return newest("attachments", att)
		}},
	}
	n := 0
	send := func(name, thread, field, file string, held bool) {
		t.Helper()
		n++
		body := map[string]any{"message": "x", "key": "key-stored-" + string(rune('a'+n)), field: []string{file}}
		var got struct{ Code string }
		s.rest("POST", "/api/v1/threads/"+thread+"/messages", body, &got, map[bool]int{true: 409, false: 202}[held])
		if held {
			assert.Equal(t, "attachment_withheld", got.Code, name)
		}
	}
	type stored struct{ orig, cat string }
	before := make([]stored, len(entries))
	for i, e := range entries {
		before[i] = stored{e.store(orig), e.store(cat)}
		require.NotContains(t, []string{orig, cat}, before[i].orig)
	}
	s.withhold(id, []string{orig}, []string{"m1"})
	after := make([]string, len(entries))
	for i, e := range entries {
		after[i] = e.store(orig)
	}
	// 收下带附件的消息之后假 agent 会停下来提问，取文件都要在这之前做完
	for i, e := range entries {
		send(e.name+"/先存后打码", e.thread, e.field, before[i].orig, true)
		send(e.name+"/先打码后存", e.thread, e.field, after[i], true)
		send(e.name+"/无关的图", e.thread, e.field, before[i].cat, false)
	}
	// 主人自己重新上传同一张图算新附件
	send("重新上传", id, "attachments", s.upload("again.png", id, png("original")).ID, false)
	send("重新上传到文件库", asst, "files", s.uploadLibraryItem(asst, "again.png", "", png("original")), false)
}
