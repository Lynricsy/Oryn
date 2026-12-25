package server

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/keep"
)

const keptSecret = "sk-fake-kept-0123456789abcdef"

// artDir 是线程主会话的产物目录：orb 上的绝对路径与相对线程目录的名字。
func (r *copiesRig) artDir(id string) (abs, base string) {
	r.t.Helper()
	m, err := filepath.Glob(filepath.Join(r.drv.HomeDir(r.thread(id).OrbID), ".oryn", "threads", id, "*.jsonl"))
	require.NoError(r.t, err)
	require.Len(r.t, m, 1)
	abs = m[0][:len(m[0])-len(".jsonl")]
	return abs, filepath.Base(abs)
}

func (r *copiesRig) kept(id string) apigen.SessionFiles {
	r.t.Helper()
	var out apigen.SessionFiles
	r.rest("GET", "/api/v1/threads/"+id+"/session-files", nil, &out, 200)
	return out
}

func (r *copiesRig) settled(id string, files int) {
	r.t.Helper()
	require.Eventually(r.t, func() bool { k := r.kept(id); return k.Pending == nil && k.Files == files }, 60*time.Second, 50*time.Millisecond, "%+v", r.kept(id))
}

func (r *copiesRig) bytesOf(p string) (int, []byte) {
	r.t.Helper()
	req, err := http.NewRequest(http.MethodGet, r.http.URL+p, nil)
	require.NoError(r.t, err)
	req.Header.Set("Authorization", "Bearer "+r.token)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(r.t, err)
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	require.NoError(r.t, err)
	return resp.StatusCode, b
}

// local://、大输出全文、旁问记录与改动日志：每轮存一份，只存变了的；环境没了仍能打开，换到新环境后回到原处。
func TestE2ESessionFiles(t *testing.T) {
	r := newCopiesRig(t, "")
	id := r.create()
	orb := r.thread(id).OrbID
	art, base := r.artDir(id)
	raw := make([]byte, 150<<10)
	_, _ = rand.Read(raw)
	big := []byte(keptSecret + hex.EncodeToString(raw))
	journal := []byte(`{"type":"change","path":"a.go"}` + "\n")
	want := map[string][]byte{
		"local/plan.md":  []byte("# plan " + keptSecret),
		"local/3.log":    big,
		"local/empty.md": {},
		"changes.jsonl":  journal,
		"btw-history/entry-b1.json": []byte(`{"id":"b1","leafId":null,"question":"why","answer":"","status":"complete","createdAt":1,"updatedAt":2,` +
			`"followUps":[{"question":"and","answer":"half","status":"running","createdAt":3,"updatedAt":4}]}` + "\n"),
	}
	write := func(name string, b []byte) {
		t.Helper()
		p := filepath.Join(art, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, b, 0o644))
	}
	for name, b := range want {
		write(name, b)
	}
	write("url-search/repo/README.md", []byte("fetched, can be fetched again"))
	r.say(id)
	r.settled(id, len(want))

	content := func(name string) (int, []byte) {
		return r.bytesOf("/api/v1/threads/" + id + "/session-files/content?" + url.Values{"path": {base + "/" + name}}.Encode())
	}
	same := func() {
		t.Helper()
		for name, b := range want {
			code, got := content(name)
			require.Equal(t, 200, code, name)
			assert.True(t, bytes.Equal(b, got), name)
		}
	}
	same()

	blobs := func() (ids []string) {
		rows, err := r.srv.Store.DB.QueryContext(t.Context(), "SELECT id FROM kept_blobs ORDER BY id")
		require.NoError(t, err)
		defer rows.Close()
		for rows.Next() {
			var s string
			require.NoError(t, rows.Scan(&s))
			ids = append(ids, s)
		}
		return ids
	}
	before := blobs()
	require.Len(t, before, len(want)-1, "空文件没有内容块")

	// 没有变化的一轮什么也不存；追加的只存多出来的一段；删掉的不再留着
	r.say(id)
	r.settled(id, len(want))
	assert.Equal(t, before, blobs())
	want["changes.jsonl"] = append(journal, `{"type":"change","path":"b.go"}`+"\n"...)
	write("changes.jsonl", want["changes.jsonl"])
	require.NoError(t, os.Remove(filepath.Join(art, "local/empty.md")))
	delete(want, "local/empty.md")
	r.say(id)
	r.settled(id, len(want))
	after := blobs()
	require.Len(t, after, len(before)+1)
	assert.Equal(t, before, after[:len(before)])
	var size int64
	require.NoError(t, r.srv.Store.DB.QueryRowContext(t.Context(), "SELECT size FROM kept_blobs WHERE id = ?", after[len(after)-1]).Scan(&size))
	assert.EqualValues(t, len(want["changes.jsonl"])-len(journal), size)
	same()

	// 控制面的磁盘上搜不到明文
	require.NoError(t, filepath.WalkDir(r.cfg.DataDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() || strings.HasPrefix(p, r.drv.Root) {
			return err
		}
		b, err := os.ReadFile(p)
		if os.IsNotExist(err) {
			return nil
		}
		assert.NotContains(t, string(b), keptSecret, p)
		return err
	}))
	ents, err := os.ReadDir(filepath.Join(r.cfg.DataDir, keep.DirName))
	require.NoError(t, err)
	assert.Len(t, ents, 1, "大的单独成文件")

	// 环境没了：原来的地址照样打开，旁问记录也读得到
	r.pause(id, "stop", "stopped")
	require.NoError(t, os.RemoveAll(r.drv.HomeDir(orb)))
	orbFile := func(kind, name string) (int, []byte) {
		return r.bytesOf("/api/v1/orbs/" + orb + "/fs/" + kind + "?" + url.Values{"thread": {id}, "offline": {"1"}, "path": {"~/.oryn/threads/" + id + "/" + base + "/" + name}}.Encode())
	}
	code, got := orbFile("file", "local/plan.md")
	assert.Equal(t, 200, code, "停着机、还没人发现它不见了：%s", got)
	assert.Equal(t, string(want["local/plan.md"]), string(got))
	r.rest("POST", "/api/v1/threads/"+id+"/messages", map[string]any{"key": "after-loss", "message": "还在吗"}, nil, 202)
	require.Eventually(t, func() bool { return r.orbState(id) == "failed" }, 60*time.Second, 50*time.Millisecond)
	same()
	code, got = orbFile("file", "local/plan.md")
	assert.Equal(t, 200, code)
	assert.Equal(t, string(want["local/plan.md"]), string(got))
	code, got = orbFile("stat", "local/plan.md")
	assert.Equal(t, 200, code, string(got))
	assert.Contains(t, string(got), `"text":true`)
	code, got = orbFile("file", "local/never-saved.md")
	assert.Equal(t, 404, code)
	assert.Contains(t, string(got), "kept_not_saved")
	var btw apigen.KeptBtwHistory
	r.rest("GET", "/api/v1/threads/"+id+"/session-files/btw", nil, &btw, 200)
	require.Len(t, btw.Records, 1)
	assert.Equal(t, "interrupted", btw.Records[0]["followUps"].([]any)[0].(map[string]any)["status"])

	// 换到新环境：文件回到原处，不会被当成变过再存一遍
	stored := blobs()
	stamps := func() (n int64) {
		require.NoError(t, r.srv.Store.DB.QueryRowContext(t.Context(), "SELECT SUM(mtime_ms) FROM kept_files").Scan(&n))
		return n
	}
	was := stamps()
	r.rest("POST", "/api/v1/orbs/"+orb+"/renew", map[string]any{}, nil, 202)
	require.Eventually(t, func() bool { v := r.thread(id); return v.OrbID != orb && v.State == "idle" }, 90*time.Second, 100*time.Millisecond)
	art, _ = r.artDir(id)
	for name, b := range want {
		got, err := os.ReadFile(filepath.Join(art, name))
		require.NoError(t, err)
		assert.True(t, bytes.Equal(b, got), name)
	}
	r.say(id)
	r.settled(id, len(want))
	assert.Equal(t, stored, blobs())
	assert.Equal(t, was, stamps())
}
