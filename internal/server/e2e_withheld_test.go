package server

import (
	"bytes"
	"cmp"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/jpeg"
	"image/png"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// T28：打过码的原图登记为不可发送之后，服务端在每个把附件交给 agent 的入口拒绝它（真实控制面 + orbd + fakeomp）。

const withheldState = `{"attachments":[{"attachment":{"createdAt":0,"id":"%ID%","mime":"image/png","name":"shot.png","sha256":"","size":3},"key":"att-old-1","name":"shot.png","size":3}],"tokens":[]}`

func (s *stack) withhold(scope string, ids, marks []string) apigen.WithheldAttachments {
	s.t.Helper()
	return s.setWithheld(scope, "/withheld", ids, marks)
}

func (s *stack) release(scope string, ids, marks []string) apigen.WithheldAttachments {
	s.t.Helper()
	return s.setWithheld(scope, "/withheld/release", ids, marks)
}

func (s *stack) setWithheld(scope, path string, ids, marks []string) (out apigen.WithheldAttachments) {
	s.t.Helper()
	base := "/api/v1/threads/" + scope + "/composer-draft"
	if scope == "home" {
		base = "/api/v1/composer/home-draft"
	}
	var d apigen.ComposerDraft
	s.rest("GET", base, nil, &d, 200)
	s.rest("POST", base+path, map[string]any{"refs": ids, "marks": marks, "device": "devA", "seenRev": d.Withheld.Rev}, &out, 200)
	return out
}

// wsOutcome 等 `cmd` 的结果：受理后的应答，或当即的 error。
func (w *rawWS) wsOutcome(id string) (ok bool, code string, attachments []string) {
	w.t.Helper()
	deadline := time.After(60 * time.Second)
	for {
		select {
		case b, open := <-w.ch:
			require.True(w.t, open, "WS 连接被关闭")
			var m struct {
				Type          string   `json:"type"`
				ID            string   `json:"id"`
				Code          string   `json:"code"`
				AttachmentIDs []string `json:"attachmentIds"`
				Response      struct {
					Success bool   `json:"success"`
					Code    string `json:"code"`
				} `json:"response"`
			}
			if json.Unmarshal(b, &m) != nil || m.ID != id {
				continue
			}
			if m.Type == "error" {
				return false, m.Code, m.AttachmentIDs
			}
			if m.Type == "res" {
				return m.Response.Success, m.Response.Code, nil
			}
		case <-deadline:
			w.t.Fatal("等待命令结果超时")
		}
	}
}

func (s *stack) uploadLibrary(threadID string) string {
	s.t.Helper()
	q := url.Values{"name": {"shot.png"}}
	if threadID != "" {
		q.Set("threadId", threadID)
	}
	resp := s.orbReq("POST", "/api/v1/assistant/files?"+q.Encode(), bytes.NewReader([]byte("\x89PNG\r\n\x1a\noriginal")), map[string]string{"Content-Type": "application/octet-stream"})
	b := readAll(s.t, resp)
	require.Equal(s.t, http.StatusCreated, resp.StatusCode, "%s", b)
	var f struct {
		ID string `json:"id"`
	}
	require.NoError(s.t, json.Unmarshal(b, &f))
	return f.ID
}

func TestE2EWithheldThreadEntrances(t *testing.T) {
	s, _ := newM9Stack(t)
	th := s.newThread(map[string]any{"prompt": "start"})
	ws := s.dialRaw()
	ws.send(map[string]any{"type": "sub", "threadId": th.ID, "afterSeq": 0})
	png := []byte("\x89PNG\r\n\x1a\noriginal")
	shot := s.upload("shot.png", th.ID, png)
	plain := s.upload("plain.png", th.ID, []byte("\x89PNG\r\n\x1a\nplain"))
	inOrb := filepath.Join(s.drv.HomeDir(th.OrbID), ".oryn", "attachments", th.ID, shot.ID)
	s.withhold(th.ID, []string{shot.ID}, []string{"m1"})

	// 首次发送、重新生成、编辑后重发（同一线程里再次引用同一附件 id）、排队、插话、引导子 agent 都是这些帧
	frames := []string{"prompt", "steer", "follow_up", "abort_and_prompt", "steer_subagent"}
	for _, typ := range frames {
		id := "held-" + typ
		ws.send(map[string]any{"type": "cmd", "threadId": th.ID, "id": id, "frame": map[string]any{
			"type": typ, "subagentId": "Scout", "message": "leak " + typ, "orynAttachments": []string{plain.ID, shot.ID},
			"images": []map[string]string{{"type": "image", "mimeType": "image/png", "data": "b3JpZ2luYWw="}},
		}})
		ok, code, atts := ws.wsOutcome(id)
		assert.False(t, ok, typ)
		assert.Equal(t, "attachment_withheld", code, typ)
		assert.Equal(t, []string{shot.ID}, atts, typ)
	}
	// REST 发消息（CLI、快速回复、系统分享）
	var refs apigen.AttachmentRefsError
	s.rest("POST", "/api/v1/threads/"+th.ID+"/messages", map[string]any{"message": "leak rest", "key": "key-rest-1", "attachments": []string{shot.ID}}, &refs, 409)
	assert.Equal(t, "attachment_withheld", refs.Code)
	assert.Equal(t, []string{shot.ID}, refs.AttachmentIds)
	_, err := os.Stat(inOrb)
	assert.True(t, os.IsNotExist(err), "原图没有进 orb")
	for _, text := range s.userTexts(th.ID) {
		assert.NotContains(t, text, "leak")
	}

	// 没打过码的照常发送；主人恢复后原图也可以
	ws.send(map[string]any{"type": "cmd", "threadId": th.ID, "id": "plain", "frame": map[string]any{"type": "prompt", "message": "plain one", "orynAttachments": []string{plain.ID}}})
	ok, code, _ := ws.wsOutcome("plain")
	assert.True(t, ok, code)
	ws.answerAsk(th.ID) // 附件块里有 "asked"：fakeomp 见到 "ask" 就发一个 select 请求
	assert.Empty(t, s.release(th.ID, []string{shot.ID}, []string{"m1"}).Items)
	for _, typ := range frames[:3] { // 假 omp 不认 abort_and_prompt
		s.idle(th.ID)
		ws.send(map[string]any{"type": "cmd", "threadId": th.ID, "id": "ok-" + typ, "frame": map[string]any{"type": typ, "message": "fine", "orynAttachments": []string{shot.ID}}})
		ok, code, _ := ws.wsOutcome("ok-" + typ)
		assert.True(t, ok, "%s %s", typ, code)
		ws.answerAsk(th.ID)
	}
	got, err := os.ReadFile(filepath.Join(inOrb, "shot.png"))
	require.NoError(t, err)
	assert.Equal(t, png, got)

	// 无关的线程借不走这个附件；登记在原线程里的标记也不向它透露
	s.idle(th.ID)
	s.withhold(th.ID, []string{shot.ID}, []string{"m2"})
	other := s.newThread(map[string]any{"prompt": "other"})
	ws.send(map[string]any{"type": "cmd", "threadId": other.ID, "id": "foreign", "frame": map[string]any{"type": "prompt", "message": "steal", "orynAttachments": []string{shot.ID}}})
	ok, code, atts := ws.wsOutcome("foreign")
	assert.False(t, ok)
	assert.NotEqual(t, "attachment_withheld", code)
	assert.Empty(t, atts)
	// 别的线程既不能登记也不能恢复它
	for _, path := range []string{"/withheld", "/withheld/release"} {
		var e apigen.AttachmentRefsError
		s.rest("POST", "/api/v1/threads/"+other.ID+"/composer-draft"+path, map[string]any{"refs": []string{shot.ID}, "marks": []string{"m2"}, "device": "d", "seenRev": 0}, &e, 404)
		assert.Equal(t, "attachment_not_found", e.Code)
	}
	assert.Equal(t, "attachment_withheld", s.restErr("POST", "/api/v1/threads/"+th.ID+"/messages", map[string]any{"message": "x", "key": "key-rest-2", "attachments": []string{shot.ID}}, 409))
}

// 在早期消息处 fork：分叉点之前的图照常查看、发送，在原线程打码后分支里也不再发送；之后发的、草稿与冲突副本里的图，从分支的每个
// 接口看都与不存在的附件一样。隔一层再测一遍。
func TestE2EWithheldForks(t *testing.T) {
	t.Setenv("FAKEOMP_FORK", "1")
	s, _ := newM9Stack(t)
	src := s.newThread(map[string]any{"prompt": "hello"})
	ws := s.dialRaw()
	ws.send(map[string]any{"type": "sub", "threadId": src.ID, "afterSeq": 0})
	n := 0
	send := func(th string, ids ...string) string {
		n++
		s.idle(th)
		id := fmt.Sprint("send-", n)
		ws.send(map[string]any{"type": "cmd", "threadId": th, "id": id, "frame": map[string]any{"type": "prompt", "message": "look", "orynAttachments": ids}})
		ok, code, _ := ws.wsOutcome(id)
		if !ok {
			return cmp.Or(code, "failed")
		}
		ws.answerAsk(th)
		s.idle(th)
		return ""
	}
	up := func(name string) string {
		return s.upload(name+".png", src.ID, []byte("\x89PNG\r\n\x1a\n"+name)).ID
	}
	shot, plain := up("shot"), up("plain")
	require.Empty(t, send(src.ID, shot, plain))
	var page struct {
		Entries []struct {
			Entry struct {
				ID string `json:"id"`
			} `json:"entry"`
			EntryID string `json:"entryId"`
		} `json:"entries"`
	}
	s.rest("GET", "/api/v1/threads/"+src.ID+"/entries?tail=1", nil, &page, 200)
	require.NotEmpty(t, page.Entries)
	at := page.Entries[len(page.Entries)-1].EntryID

	fork := func(id string, body map[string]any) string {
		var out struct {
			Thread threadView `json:"thread"`
		}
		s.rest("POST", "/api/v1/threads/"+id+"/fork", body, &out, 201)
		s.idle(out.Thread.ID)
		ws.send(map[string]any{"type": "sub", "threadId": out.Thread.ID, "afterSeq": 0})
		return out.Thread.ID
	}
	later, draft, conflict := up("later"), up("draft"), up("conflict")
	require.Empty(t, send(src.ID, later))
	child := fork(src.ID, map[string]any{"env": "share", "entryId": at})
	grand := fork(child, map[string]any{"env": "share"})
	state := func(id string) string {
		return `{"attachments":[{"key":"k-` + id[len(id)-6:] + `","name":"secret-name.png","attachment":{"id":"` + id + `","mime":"image/png"}}],"tokens":[]}`
	}
	put := func(id string) {
		s.rest("PUT", "/api/v1/threads/"+src.ID+"/composer-draft", map[string]any{"baseRev": 0, "text": id, "state": state(id), "device": id[len(id)-6:]}, nil, 200)
	}
	put(draft)
	put(conflict)
	hidden := []string{later, draft, conflict}
	s.withhold(src.ID, []string{shot}, []string{"m1"})
	s.withhold(src.ID, hidden, []string{"m2"})

	nothing := "att_" + strings.Repeat("0", 26)
	for _, th := range []string{child, grand} {
		var list struct {
			Attachments []attachmentView `json:"attachments"`
		}
		s.rest("GET", "/api/v1/threads/"+th+"/attachments", nil, &list, 200)
		var got []string
		for _, a := range list.Attachments {
			got = append(got, a.ID)
		}
		assert.ElementsMatch(t, []string{shot, plain}, got)
		assert.Equal(t, "attachment_withheld", send(th, shot))
		assert.Empty(t, send(th, plain), "分叉点之前的图照常发送")

		var raw json.RawMessage
		s.rest("GET", "/api/v1/threads/"+th+"/composer-draft", nil, &raw, 200)
		assert.Contains(t, string(raw), shot)
		assert.NotContains(t, string(raw), "secret-name")
		// 每个接口对看不到的附件与对不存在的附件给出一样的应答
		ask := func(id string) []string {
			base := "/api/v1/threads/" + th
			var out []string
			for i, body := range []map[string]any{
				{"message": "x", "key": "key-" + th[len(th)-8:] + id[len(id)-8:], "attachments": []string{id}},
				{"refs": []string{id}, "marks": []string{"m2"}, "device": "d", "seenRev": 0},
				{"refs": []string{id}, "marks": []string{"m2"}, "device": "d", "seenRev": 0},
				{"child": "c1", "parents": []string{id}, "redacted": false, "name": "x", "seenRev": 0, "device": "d"},
			} {
				path := []string{"/messages", "/composer-draft/withheld", "/composer-draft/withheld/release", "/composer-draft/derivations"}[i]
				var e json.RawMessage
				s.rest("POST", base+path, body, &e, []int{202, 404, 404, 404}[i]) // 消息先受理，随后以命令失败结束
				out = append(out, strings.ReplaceAll(string(e), id, "ID"))
			}
			return append(out, send(th, id))
		}
		want := ask(nothing)
		for _, id := range hidden {
			assert.NotContains(t, string(raw), id)
			assert.Equal(t, want, ask(id))
			assert.NoDirExists(t, filepath.Join(s.drv.HomeDir(src.OrbID), ".oryn", "attachments", th, id))
		}
	}

	// 原线程删掉：附件跟着没有了，记录还在
	s.rest("DELETE", "/api/v1/threads/"+src.ID, nil, nil, 204)
	s.rest("GET", "/api/v1/attachments/"+shot+"/content", nil, nil, 404)
	assert.Equal(t, "attachment_withheld", send(child, shot))
	assert.Equal(t, "failed", send(child, plain))
}

// 新建线程（首页、快速提问的工作线程）：还没有线程 id，记在首页名下。
func TestE2EWithheldCreateThread(t *testing.T) {
	s, _ := newM9Stack(t)
	shot := s.upload("shot.png", "", []byte("\x89PNG\r\n\x1a\noriginal"))
	s.withhold("home", []string{shot.ID}, []string{"m1"})
	body := map[string]any{"prompt": "look", "attachments": []string{shot.ID}, "executor": map[string]any{"kind": "new_orb", "provider": "local"}}
	var refs apigen.AttachmentRefsError
	s.rest("POST", "/api/v1/threads", body, &refs, 409)
	assert.Equal(t, "attachment_withheld", refs.Code)
	assert.Equal(t, []string{shot.ID}, refs.AttachmentIds)
	var list apigen.ThreadList
	s.rest("GET", "/api/v1/threads", nil, &list, 200)
	assert.Empty(t, list.Threads, "没有留下线程")

	s.release("home", []string{shot.ID}, []string{"m1"})
	var created struct {
		Thread threadView `json:"thread"`
	}
	s.rest("POST", "/api/v1/threads", body, &created, 201)
	th := created.Thread
	ws := s.dialRaw()
	ws.send(map[string]any{"type": "sub", "threadId": th.ID, "afterSeq": 0})
	ws.answerAsk(th.ID)
	s.idle(th.ID)
	assert.Contains(t, s.userTexts(th.ID)[0], shot.ID)
	// 在首页登记的附件随建线程归了这条线程：线程里看得到，也能恢复
	s.withhold(th.ID, []string{shot.ID}, []string{"m2"})
	var d apigen.ComposerDraft
	s.rest("GET", "/api/v1/threads/"+th.ID+"/composer-draft", nil, &d, 200)
	require.Len(t, d.Withheld.Items, 1)
	assert.Equal(t, shot.ID, d.Withheld.Items[0].Ref)
}

// 助手对话用文件库：WS 的 orynFiles、REST 发消息、新建助手对话的首条消息（快速提问小窗）、协调者派线程时带的文件；
// 上传后先不落到宿主，随消息发出后才同步，打码登记后仍须从宿主撤掉。
func TestE2EWithheldLibraryEntrances(t *testing.T) {
	s, _ := newM9Stack(t)
	var asst apigen.ThreadEnvelope
	s.rest("POST", "/api/v1/assistant/conversations", nil, &asst, 201)
	conv := asst.Thread.ID
	s.prompt(conv, "hello")
	ws := s.dialRaw()
	ws.send(map[string]any{"type": "sub", "threadId": conv, "afterSeq": 0})
	file := s.uploadLibrary(conv)
	onHost := func() bool {
		found := false
		_ = filepath.WalkDir(s.cfg.Coordinator.Dir, func(p string, _ os.DirEntry, _ error) error {
			found = found || strings.HasSuffix(p, filepath.Join("library", "threads", conv, file, "shot.png"))
			return nil
		})
		return found
	}
	require.NoError(t, s.srv.LibrarySync.Sync(t.Context(), s.idle(conv).OrbID))
	assert.False(t, onHost(), "没有随消息发出的上传不同步")
	s.rest("POST", "/api/v1/threads/"+conv+"/messages", map[string]any{"message": "before", "key": "key-before-redact", "files": []string{file}}, nil, 202)
	require.Eventually(t, onHost, 30*time.Second, 50*time.Millisecond, "发出后同步进宿主")
	ws.answerAsk(conv)
	s.idle(conv)
	s.withhold(conv, []string{file}, []string{"m1"})
	require.Eventually(t, func() bool { return !onHost() }, 30*time.Second, 50*time.Millisecond, "登记后从宿主撤掉")

	for _, typ := range []string{"prompt", "steer", "follow_up", "abort_and_prompt"} {
		ws.send(map[string]any{"type": "cmd", "threadId": conv, "id": typ, "frame": map[string]any{"type": typ, "message": "leak", "orynFiles": []string{file}}})
		ok, code, atts := ws.wsOutcome(typ)
		assert.False(t, ok, typ)
		assert.Equal(t, "attachment_withheld", code, typ)
		assert.Equal(t, []string{file}, atts, typ)
	}
	assert.Equal(t, "attachment_withheld", s.restErr("POST", "/api/v1/threads/"+conv+"/messages", map[string]any{"message": "leak", "key": "key-rest-4", "files": []string{file}}, 409))
	s.prompt(conv, `hosttool create_thread {"prompt":"leak","files":["`+file+`"]}`)
	assert.True(t, strings.HasPrefix(lastAssistant(t, s, conv), "host:create_thread:error:attachment_withheld"), lastAssistant(t, s, conv))

	fresh := s.uploadLibrary("")
	s.withhold("home", []string{fresh}, []string{"m1"})
	assert.Equal(t, "attachment_withheld", s.restErr("POST", "/api/v1/assistant/conversations", map[string]any{"prompt": "leak", "files": []string{fresh}}, 409))

	s.release("home", []string{fresh}, []string{"m1"})
	s.rest("POST", "/api/v1/assistant/conversations", map[string]any{"prompt": "fine", "files": []string{fresh}}, nil, 201)
	s.release(conv, []string{file}, []string{"m1"})
	require.Eventually(t, onHost, 30*time.Second, 50*time.Millisecond, "恢复后放回宿主")
	s.idle(conv)
	ws.send(map[string]any{"type": "cmd", "threadId": conv, "id": "fine", "frame": map[string]any{"type": "prompt", "message": "fine", "orynFiles": []string{file}}})
	ok, code, _ := ws.wsOutcome("fine")
	assert.True(t, ok, code)
}

// 复现终审给出的路径：原图来自草稿恢复（所以没有被删），另有一份更早、没有标记的冲突副本。打码、发送、移除副本、处理冲突
// 副本、旧设备再保存旧草稿之后，拿着旧草稿的设备直接发原图仍被拒；它发出时认领的草稿与正文都还在。
func TestE2EWithheldSurvivesOldDrafts(t *testing.T) {
	s, _ := newM9Stack(t)
	th := s.newThread(map[string]any{"prompt": "start"})
	a, b := s.dialRaw(), s.dialRaw()
	a.send(map[string]any{"type": "sub", "threadId": th.ID, "afterSeq": 0})
	shot := s.upload("shot.png", th.ID, []byte("\x89PNG\r\n\x1a\noriginal"))
	copied := s.upload("shot-annotated.png", th.ID, []byte("\x89PNG\r\n\x1a\nredacted"))
	state := strings.ReplaceAll(withheldState, "%ID%", shot.ID)
	base := "/api/v1/threads/" + th.ID + "/composer-draft"
	put := func(rev int64, device, text, state string) (r apigen.ComposerDraftSaveResult) {
		s.rest("PUT", base, map[string]any{"baseRev": rev, "text": text, "state": state, "device": device}, &r, 200)
		return r
	}
	put(0, "devA", "", state)
	require.Len(t, put(0, "devB", "旧副本", state).Draft.Conflicts, 1)

	// A 打码（此时可能只知道条目 key）、发出副本
	s.withhold(th.ID, []string{"att-old-1"}, []string{"m1"})
	a.send(map[string]any{"type": "cmd", "threadId": th.ID, "id": "copy", "frame": map[string]any{
		"type": "prompt", "message": "看副本", "orynAttachments": []string{copied.ID}, "orynDraft": map[string]any{"rev": 1, "device": "devA", "edited": true},
	}})
	ok, code, _ := a.wsOutcome("copy")
	require.True(t, ok, code)
	a.answerAsk(th.ID)
	var d apigen.ComposerDraft
	s.rest("GET", base, nil, &d, 200)
	require.Empty(t, d.Text)
	require.Len(t, d.Conflicts, 1)
	s.rest("DELETE", base+"/conflicts/"+d.Conflicts[0].ID, nil, nil, 204)
	s.rest("DELETE", "/api/v1/attachments/"+copied.ID, nil, nil, 204)

	// B 离线期间错过了这一切、也没有冲突副本：联网后直接发旧版本上改过的草稿。重连重发（同一个 key）同样被拒，不会受理
	s.idle(th.ID)
	notes := s.upload("notes.txt", th.ID, []byte("notes"))
	offline := map[string]any{"type": "prompt", "message": "离线写的", "orynAttachments": []string{shot.ID, notes.ID},
		"orynDraft": map[string]any{"rev": 1, "device": "devB", "edited": true}}
	for _, id := range []string{"off-1", "off-2"} {
		b.send(map[string]any{"type": "cmd", "threadId": th.ID, "id": id, "key": "key-offline", "frame": offline})
		ok, code, atts := b.wsOutcome(id)
		assert.False(t, ok)
		assert.Equal(t, "attachment_withheld", code)
		assert.Equal(t, []string{shot.ID}, atts, "只点名打过码的那张")
	}
	assert.NotContains(t, strings.Join(s.userTexts(th.ID), "\n"), "离线写的")
	offline["orynAttachments"] = []string{notes.ID}
	b.send(map[string]any{"type": "cmd", "threadId": th.ID, "id": "off-3", "key": "key-offline-3", "frame": offline})
	ok, code, _ = b.wsOutcome("off-3")
	require.True(t, ok, code)
	a.answerAsk(th.ID)
	s.idle(th.ID)
	texts := s.userTexts(th.ID)
	assert.Contains(t, texts[len(texts)-1], notes.ID)
	assert.NotContains(t, strings.Join(texts, "\n"), shot.ID)
	s.rest("GET", base, nil, &d, 200)

	// B 一直没刷新：保存旧草稿，然后直接发原图
	saved := put(d.Rev, "devB", "旧草稿", state)
	require.True(t, saved.Saved)
	assert.NotEmpty(t, saved.Draft.Withheld.Items)
	s.idle(th.ID)
	b.send(map[string]any{"type": "cmd", "threadId": th.ID, "id": "old", "frame": map[string]any{
		"type": "prompt", "message": "旧草稿", "orynAttachments": []string{shot.ID}, "orynDraft": map[string]any{"rev": saved.Draft.Rev, "device": "devB", "edited": false},
	}})
	ok, code, atts := b.wsOutcome("old")
	assert.False(t, ok)
	assert.Equal(t, "attachment_withheld", code)
	assert.Equal(t, []string{shot.ID}, atts)
	s.rest("GET", base, nil, &d, 200)
	assert.Equal(t, "旧草稿", d.Text, "被拒时草稿没有清空")
	assert.Equal(t, saved.Draft.Rev, d.Rev)

	// 原图文件还在、控制面重启也不影响
	assert.Equal(t, 200, s.status("GET", "/api/v1/attachments/"+shot.ID+"/content"))
	s.restart()
	assert.Equal(t, "attachment_withheld", s.restErr("POST", "/api/v1/threads/"+th.ID+"/messages", map[string]any{"message": "x", "key": "key-rest-2", "attachments": []string{shot.ID}}, 409))
	// 恢复要用看得到的标记（记在 key 上的那个），两处一起撤销
	s.release(th.ID, []string{"att-old-1", shot.ID}, []string{"m1"})
	s.rest("POST", "/api/v1/threads/"+th.ID+"/messages", map[string]any{"message": "x", "key": "key-rest-3", "attachments": []string{shot.ID}}, nil, 202)
}

// 图片版本的来源关系经接口登记之后：给一台设备上的版本打码，另一台设备的副本——包括之后才上传的——在各入口都被拒；
// 文件库里的同源文件也从协调宿主上撤掉。
func TestE2EWithheldLineage(t *testing.T) {
	s, _ := newM9Stack(t)
	uploadItem := func(path, name, threadID, key string) string {
		q := url.Values{"name": {name}, "threadId": {threadID}, "itemKey": {key}}
		resp := s.orbReq("POST", path+"?"+q.Encode(), bytes.NewReader([]byte("\x89PNG\r\n\x1a\n"+key)), map[string]string{"Content-Type": "application/octet-stream"})
		b := readAll(t, resp)
		require.Equal(t, http.StatusCreated, resp.StatusCode, "%s", b)
		var f struct{ ID string }
		require.NoError(t, json.Unmarshal(b, &f))
		return f.ID
	}
	derive := func(threadID, child string, redacted bool, parents ...string) {
		s.rest("POST", "/api/v1/threads/"+threadID+"/composer-draft/derivations", map[string]any{
			"child": child, "parents": parents, "redacted": redacted, "name": "shot-annotated.png", "seenRev": 0, "device": "devA",
		}, nil, 200)
	}
	const att, lib = "/api/v1/attachments", "/api/v1/assistant/files"
	assert.Equal(t, "invalid_request", s.restErr("POST", att+"?name=x&itemKey=att_X", map[string]any{}, 400))

	th := s.newThread(map[string]any{"prompt": "start"})
	send := func(threadID, field, key string, ids ...string) string {
		return s.restErr("POST", "/api/v1/threads/"+threadID+"/messages", map[string]any{"message": "x", "key": "key-" + key, field: ids}, 409)
	}
	orig := uploadItem(att, "shot.png", th.ID, "o")
	derive(th.ID, "b", false, "o", orig)
	arrow := uploadItem(att, "shot-annotated.png", th.ID, "b")
	derive(th.ID, "copy", true, "o", orig)
	redacted := uploadItem(att, "shot-annotated.png", th.ID, "copy")
	derive(th.ID, "late", false, "b", arrow)
	late := uploadItem(att, "shot-annotated-annotated.png", th.ID, "late")
	for i, id := range []string{orig, arrow, late} {
		assert.Equal(t, "attachment_withheld", send(th.ID, "attachments", "lineage-"+string(rune('a'+i)), id, redacted))
	}
	s.rest("POST", "/api/v1/threads/"+th.ID+"/messages", map[string]any{"message": "fine", "key": "key-lineage-ok", "attachments": []string{redacted}}, nil, 202)

	// 又从原图另打了一次码：发得出去的那份也缺一处了。确认必须带上看到的记录版本，之后又打码就不生效
	derive(th.ID, "copy2", true, "o", orig)
	second := uploadItem(att, "shot-annotated.png", th.ID, "copy2")
	for i, id := range []string{redacted, second} {
		assert.Equal(t, "attachment_withheld", send(th.ID, "attachments", "lineage-2"+string(rune('a'+i)), id))
	}
	base := "/api/v1/threads/" + th.ID + "/composer-draft"
	var d apigen.ComposerDraft
	s.rest("GET", base, nil, &d, 200)
	confirm := map[string]any{"refs": []string{"copy", redacted}, "marks": []string{"copy:copy2"}, "device": "devA"}
	assert.Equal(t, "invalid_composer_draft", s.restErr("POST", base+"/withheld/release", confirm, 400))
	confirm["seenRev"] = d.Withheld.Rev
	derive(th.ID, "copy3", true, "o", orig)
	uploadItem(att, "shot-annotated.png", th.ID, "copy3")
	var changed apigen.WithheldChangedError
	for range 2 {
		s.rest("POST", base+"/withheld/release", confirm, &changed, 409)
		assert.Equal(t, "withheld_changed", changed.Code)
		assert.Len(t, changed.Withheld.Redactions, 3)
	}
	confirm["seenRev"], confirm["marks"] = changed.Withheld.Rev, []string{"copy:copy2", "copy:copy3"}
	s.rest("POST", base+"/withheld/release", confirm, nil, 200)
	s.rest("POST", "/api/v1/threads/"+th.ID+"/messages", map[string]any{"message": "fine", "key": "key-lineage-ok2", "attachments": []string{redacted}}, nil, 202)
	assert.Equal(t, "attachment_withheld", send(th.ID, "attachments", "lineage-3", second))

	var asst apigen.ThreadEnvelope
	s.rest("POST", "/api/v1/assistant/conversations", nil, &asst, 201)
	conv := asst.Thread.ID
	s.prompt(conv, "hello")
	file := uploadItem(lib, "shot.png", conv, "lo")
	derive(conv, "lb", false, "lo", file)
	copied := uploadItem(lib, "shot-annotated.png", conv, "lb")
	onHost := func() bool {
		found := false
		_ = filepath.WalkDir(s.cfg.Coordinator.Dir, func(p string, _ os.DirEntry, _ error) error {
			found = found || strings.Contains(p, filepath.Join("library", "threads", conv, copied))
			return nil
		})
		return found
	}
	s.rest("POST", "/api/v1/threads/"+conv+"/messages", map[string]any{"message": "before", "key": "key-before-lineage", "files": []string{copied}}, nil, 202)
	require.Eventually(t, onHost, 30*time.Second, 50*time.Millisecond, "发出后同步进宿主")
	derive(conv, "lcopy", true, "lo", file)
	assert.Equal(t, "attachment_withheld", send(conv, "files", "lineage-lib", copied))
	require.Eventually(t, func() bool { return !onHost() }, 30*time.Second, 50*time.Millisecond, "同源的文件从宿主撤掉")
}

// 新建线程受理之后、orb 还没起来时主人才打码：文字、无关的附件与内联图片照常到 agent，只少了那张图，消息里写明缺了什么。
func TestE2EWithheldAfterAccepted(t *testing.T) {
	s, _ := newM9Stack(t)
	shot := s.upload("shot.png", "", []byte("\x89PNG\r\n\x1a\noriginal"))
	notes := s.upload("notes.txt", "", []byte("notes"))
	cat := s.upload("cat.png", "", []byte("\x89PNG\r\n\x1a\ncat"))
	image := func(data, ref string) map[string]string {
		return map[string]string{"type": "image", "mimeType": "image/png", "data": data, "orynRef": ref}
	}
	var created struct {
		Thread threadView `json:"thread"`
	}
	s.rest("POST", "/api/v1/threads", map[string]any{
		"prompt": "look [Image #1] [Image #2]", "attachments": []string{shot.ID, notes.ID, cat.ID},
		"images":   []map[string]string{image("T1JJR0lOQUw=", shot.ID), image("Q0FU", cat.ID)},
		"executor": map[string]any{"kind": "new_orb", "provider": "local"},
	}, &created, 201)
	th := created.Thread
	s.withhold(th.ID, []string{shot.ID}, []string{"m1"})
	ws := s.dialRaw()
	ws.send(map[string]any{"type": "sub", "threadId": th.ID, "afterSeq": 0})
	ws.answerAsk(th.ID)
	th = s.idle(th.ID)

	home := s.drv.HomeDir(th.OrbID)
	files, err := filepath.Glob(filepath.Join(home, ".oryn", "threads", th.ID, "*.jsonl"))
	require.NoError(t, err)
	require.NotEmpty(t, files)
	var session []byte
	for _, f := range files {
		b, err := os.ReadFile(f)
		require.NoError(t, err)
		session = append(session, b...)
	}
	assert.NotContains(t, string(session), "T1JJR0lOQUw=", "agent 没有收到原图的内联副本")
	assert.Contains(t, string(session), "Q0FU", "无关的内联图片照常")
	text := s.userTexts(th.ID)[0]
	assert.Contains(t, text, "look [未发送的图片：shot.png] [Image #1]")
	assert.Contains(t, text, "- shot.png")
	assert.Contains(t, text, notes.ID)
	assert.NotContains(t, text, shot.ID)
	dir := filepath.Join(home, ".oryn", "attachments", th.ID)
	assert.NoDirExists(t, filepath.Join(dir, shot.ID))
	assert.FileExists(t, filepath.Join(dir, notes.ID, "notes.txt"))
	assert.FileExists(t, filepath.Join(dir, cat.ID, "cat.png"))
}

// 真实 omp：插话与后续消息已经进了 agent 的排队区、模型还没读到时主人才打码，模型收到的只有无关的图；控制面重启过也一样。
// 按模型端实际收到的像素判定。没有钉住的 omp 时跳过（CI 没有）。
func TestE2EWithheldQueuedRealOmp(t *testing.T) {
	r := newStopRig(t)
	solid := func(c color.Color) []byte {
		img := image.NewRGBA(image.Rect(0, 0, 64, 64))
		draw.Draw(img, img.Bounds(), image.NewUniform(c), image.Point{}, draw.Src)
		var b bytes.Buffer
		require.NoError(t, png.Encode(&b, img))
		return b.Bytes()
	}
	red, green := solid(color.RGBA{255, 0, 0, 255}), solid(color.RGBA{0, 160, 0, 255})
	dataURL := regexp.MustCompile(`data:image/[a-z]+;base64,([A-Za-z0-9+/=]+)`)
	// colors 是模型端在最近一次请求里收到的每张图的颜色
	colors := func() (out []string) {
		r.llm.mu.Lock()
		defer r.llm.mu.Unlock()
		for _, m := range dataURL.FindAllSubmatch(r.llm.last, -1) {
			raw, err := base64.StdEncoding.DecodeString(string(m[1]))
			require.NoError(t, err)
			img, _, err := image.Decode(bytes.NewReader(raw))
			require.NoError(t, err)
			rr, gg, _, _ := img.At(32, 32).RGBA()
			out = append(out, map[bool]string{true: "red", false: "green"}[rr > gg])
		}
		return out
	}
	n := 0
	for _, tc := range []struct {
		name, behavior  string
		redact, restart bool
		want            []string
	}{
		{"后续消息", "followUp", true, false, []string{"green"}},
		{"插话", "steer", true, false, []string{"green"}},
		{"控制面重启过", "followUp", true, true, []string{"green"}},
		{"没有打码", "followUp", false, false, []string{"red", "green"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n++
			before := len(colors())
			shot, cat := r.upload("shot.png", r.id, red), r.upload("cat.png", r.id, green)
			current := r.owner()
			r.running(current)
			text, next := r.hold()
			inline := func(b []byte, ref string) map[string]string {
				return map[string]string{"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(b), "orynRef": ref}
			}
			frame, _ := json.Marshal(map[string]any{"type": "prompt", "message": "看 [Image #1] [Image #2] " + text, "streamingBehavior": tc.behavior,
				"images": []any{inline(red, shot.ID), inline(green, cat.ID)}, "orynAttachments": []string{shot.ID, cat.ID}})
			done := make(chan json.RawMessage, 1)
			require.NoError(t, r.srv.Threads.Command(t.Context(), r.id, frame, func(b json.RawMessage) { done <- b }))
			require.Contains(t, string(<-done), `"success":true`)
			queued := func() string {
				ch := make(chan json.RawMessage, 1)
				if r.srv.Threads.Command(t.Context(), r.id, json.RawMessage(`{"type":"get_queue"}`), func(b json.RawMessage) { ch <- b }) != nil {
					return ""
				}
				return string(<-ch)
			}
			require.Contains(t, queued(), shot.ID, "消息在 agent 的排队区里")
			if tc.restart {
				r.restart()
				require.Eventually(t, func() bool { return strings.Contains(queued(), shot.ID) }, 30*time.Second, 50*time.Millisecond)
			}
			if tc.redact {
				r.withhold(r.id, []string{shot.ID}, []string{fmt.Sprintf("m%d", n)})
				require.Eventually(t, func() bool { q := queued(); return !strings.Contains(q, shot.ID) && strings.Contains(q, next) },
					20*time.Second, 20*time.Millisecond, "撤回并重新排队")
			}
			close(r.llm.gate(current))
			r.running(next)
			assert.Equal(t, tc.want, colors()[before:])
			r.llm.mu.Lock()
			body := string(r.llm.last)
			r.llm.mu.Unlock()
			assert.Equal(t, !tc.redact, strings.Contains(body, shot.ID))
			assert.Contains(t, body, cat.ID)
			dir := filepath.Join(r.drv.HomeDir(r.threadRowOrb()), ".oryn", "attachments", r.id)
			if tc.redact {
				assert.Contains(t, body, "没有包含这张图的全部打码")
				assert.Eventually(t, func() bool { _, err := os.Stat(filepath.Join(dir, shot.ID)); return os.IsNotExist(err) }, 5*time.Second, 20*time.Millisecond, "orb 里的副本也删掉")
			}
			assert.FileExists(t, filepath.Join(dir, cat.ID, "cat.png"))
			close(r.llm.gate(next))
			r.idle()
			rows, err := r.srv.Store.Q.ListEntriesAfter(t.Context(), db.ListEntriesAfterParams{ThreadID: r.id, Limit: 1000})
			require.NoError(t, err)
			sent := 0
			for _, e := range rows {
				if bytes.Contains(e.Payload, []byte(`"role":"user"`)) && bytes.Contains(e.Payload, []byte(text)) {
					sent++
				}
			}
			assert.Equal(t, 1, sent, "消息只送到一次")
			if tc.redact {
				return
			}
			// 重新生成：打码之后回到这条消息，用 Core 带回的原文与附件重发，被拒
			entries, err := r.srv.Store.Q.ListEntriesAfter(t.Context(), db.ListEntriesAfterParams{ThreadID: r.id, Limit: 1000})
			require.NoError(t, err)
			i := slices.IndexFunc(entries, func(e db.Entry) bool { return e.Type == "message" && bytes.Contains(e.Payload, []byte(next)) })
			require.GreaterOrEqual(t, i, 0)
			r.withhold(r.id, []string{shot.ID}, []string{"late"})
			var back struct {
				Data struct {
					EditorText   string            `json:"editorText"`
					EditorImages []json.RawMessage `json:"editorImages"`
				}
			}
			ch := make(chan json.RawMessage, 1)
			leaf, _ := json.Marshal(map[string]string{"type": "switch_leaf", "entryId": entries[i].EntryID})
			require.NoError(t, r.srv.Threads.Command(t.Context(), r.id, leaf, func(b json.RawMessage) { ch <- b }))
			require.NoError(t, json.Unmarshal(<-ch, &back))
			require.Contains(t, back.Data.EditorText, shot.ID)
			require.Len(t, back.Data.EditorImages, 2)
			resend, _ := json.Marshal(map[string]any{"type": "prompt", "message": text, "images": back.Data.EditorImages, "orynAttachments": []string{shot.ID, cat.ID}})
			var te *threads.Error
			require.ErrorAs(t, r.srv.Threads.Command(t.Context(), r.id, resend, nil), &te)
			assert.Equal(t, threads.CodeAttachmentWithheld, te.Code)
		})
	}
}
