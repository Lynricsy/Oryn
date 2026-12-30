package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/core/coretest"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 文件库的文件不随对话删除。在某个对话里打过码、再把那个对话删掉，别的对话里没遮住的那份仍不可发送（T28，迁移 0176）。

// doomed 建一个之后要删掉的对话，返回它的 id 与删除它的办法。
func (s *stack) doomed(kind string) (id string, remove func()) {
	s.t.Helper()
	switch kind {
	case "助手":
		var env apigen.ThreadEnvelope
		s.rest("POST", "/api/v1/assistant/conversations", nil, &env, 201)
		id = env.Thread.ID
	case "Space":
		var sp apigen.Space
		s.rest("POST", "/api/v1/spaces", map[string]any{"name": "Doomed", "goal": "x"}, &sp, 201)
		return sp.ThreadID, func() { s.rest("DELETE", "/api/v1/spaces/"+sp.ID, nil, nil, 204) }
	default:
		id = s.newThread(map[string]any{"prompt": "start"}).ID
	}
	return id, func() { s.rest("DELETE", "/api/v1/threads/"+id, nil, nil, 204) }
}

// uploadLibraryItem 把文件传进 owner 的文件库（空 = 还没归属）；key 是它在输入框里的条目，空 = 不是输入框传的。
func (s *stack) uploadLibraryItem(owner, name, key string, data []byte) string {
	s.t.Helper()
	q := url.Values{"name": {name}}
	if owner != "" {
		q.Set("threadId", owner)
	}
	if key != "" {
		q.Set("itemKey", key)
	}
	resp := s.orbReq("POST", "/api/v1/assistant/files?"+q.Encode(), bytes.NewReader(data), map[string]string{"Content-Type": "application/octet-stream"})
	b := readAll(s.t, resp)
	require.Equal(s.t, http.StatusCreated, resp.StatusCode, "%s", b)
	var f struct{ ID string }
	require.NoError(s.t, json.Unmarshal(b, &f))
	return f.ID
}

// redactInLibrary 在 scope 里给 files 传上原图、画一次码、传上打过码的副本。普通线程不能往文件库传：文件由 owner 对话传，设为共享。
func (s *stack) redactInLibrary(scope, owner string, shared bool, original, covered []byte) (orig, redacted string) {
	s.t.Helper()
	put := func(name, key string, data []byte) string {
		if owner != scope {
			key = ""
		}
		id := s.uploadLibraryItem(owner, name, key, data)
		if shared {
			s.rest("PATCH", "/api/v1/assistant/files/"+id, map[string]any{"scope": "shared"}, nil, 200)
		}
		return id
	}
	orig = put("shot.png", "o", original)
	parents := []string{orig}
	if owner == scope {
		parents = []string{"o", orig}
	}
	s.rest("POST", "/api/v1/threads/"+scope+"/composer-draft/derivations", map[string]any{
		"child": "copy", "parents": parents, "redacted": true, "name": "shot-annotated.png", "seenRev": 0, "device": "devA",
	}, nil, 200)
	return orig, put("shot-annotated.png", "copy", covered)
}

func TestE2EWithheldOutlivesConversation(t *testing.T) {
	for _, tc := range []struct {
		kind   string
		shared bool
	}{{"助手", false}, {"助手", true}, {"Space", false}, {"普通线程", true}} {
		t.Run(tc.kind+map[bool]string{true: "/共享", false: "/对话自己的"}[tc.shared], func(t *testing.T) {
			s, _ := newM9Stack(t)
			var env apigen.ThreadEnvelope
			s.rest("POST", "/api/v1/assistant/conversations", nil, &env, 201)
			other := env.Thread.ID
			id, remove := s.doomed(tc.kind)
			owner := id
			if tc.kind == "普通线程" {
				owner = other
			}
			orig, redacted := s.redactInLibrary(id, owner, tc.shared, []byte("\x89PNG\r\n\x1a\noriginal"), []byte("\x89PNG\r\n\x1a\ncovered"))
			remove()
			s.restart()

			send := func(key, file string) map[string]any {
				return map[string]any{"message": "x", "key": "key-gone-" + key, "files": []string{file}}
			}
			path := "/api/v1/threads/" + other
			assert.Equal(t, "attachment_withheld", s.restErr("POST", path+"/messages", send("1", orig), 409))
			s.rest("POST", path+"/messages", send("2", redacted), nil, 202)

			// 别的对话里看得到原因：还缺的是哪一次打码、画完的是哪份副本
			var d apigen.ComposerDraft
			s.rest("GET", path+"/composer-draft", nil, &d, 200)
			if assert.Len(t, d.Withheld.Items, 1) {
				assert.Equal(t, orig, d.Withheld.Items[0].Ref)
				require.Len(t, d.Withheld.Redactions, 1)
				if tc.kind != "普通线程" { // 普通线程里画的副本没有当成它的条目上传，只说有过这次打码
					assert.True(t, d.Withheld.Redactions[0].Done)
					require.NotNil(t, d.Withheld.Redactions[0].Ref)
					assert.Equal(t, redacted, *d.Withheld.Redactions[0].Ref)
				}
			}
			// 又打一次码：来源关系还在，打过码的那份也缺了
			s.rest("POST", path+"/composer-draft/derivations", map[string]any{
				"child": "again", "parents": []string{orig}, "redacted": true, "name": "shot-annotated.png", "seenRev": 0, "device": "devA",
			}, nil, 200)
			if tc.kind != "普通线程" {
				assert.Equal(t, "attachment_withheld", s.restErr("POST", path+"/messages", send("3", redacted), 409))
			}
			// 主人在这里就能恢复
			s.release(other, []string{orig}, []string{"copy:copy", "copy:again"})
			s.rest("POST", path+"/messages", send("4", orig), nil, 202)
		})
	}
}

// 对话删掉时还没有打码：之后在别处给原图打码，同一张图里只画了箭头的那份也不可发送。
func TestE2EWithheldFamilyOutlivesConversation(t *testing.T) {
	s, _ := newM9Stack(t)
	var env apigen.ThreadEnvelope
	s.rest("POST", "/api/v1/assistant/conversations", nil, &env, 201)
	other := env.Thread.ID
	id, remove := s.doomed("助手")
	derive := func(scope, child string, redacted bool, parents ...string) {
		s.rest("POST", "/api/v1/threads/"+scope+"/composer-draft/derivations", map[string]any{
			"child": child, "parents": parents, "redacted": redacted, "name": "x.png", "seenRev": 0, "device": "devA",
		}, nil, 200)
	}
	orig := s.uploadLibraryItem(id, "shot.png", "o", []byte("\x89PNG\r\n\x1a\noriginal"))
	derive(id, "arrow", false, "o", orig)
	arrow := s.uploadLibraryItem(id, "arrow.png", "arrow", []byte("\x89PNG\r\n\x1a\narrow"))
	derive(id, "crop", false, "arrow", arrow)
	crop := s.uploadLibraryItem(id, "crop.png", "crop", []byte("\x89PNG\r\n\x1a\ncrop"))
	unrelated := s.uploadLibraryItem(id, "cat.png", "cat", []byte("\x89PNG\r\n\x1a\ncat"))
	remove()

	derive(other, "copy", true, orig)
	covered := s.uploadLibraryItem(other, "shot-annotated.png", "copy", []byte("\x89PNG\r\n\x1a\ncovered"))
	path := "/api/v1/threads/" + other + "/messages"
	for i, f := range []string{orig, arrow, crop} {
		assert.Equal(t, "attachment_withheld", s.restErr("POST", path, map[string]any{"message": "x", "key": "key-family-" + string(rune('a'+i)), "files": []string{f}}, 409))
	}
	s.rest("POST", path, map[string]any{"message": "x", "key": "key-family-cat", "files": []string{unrelated, covered}}, nil, 202)
}

// 协调者派线程时把文件库的图复制成那个线程的附件：两边是同一份内容，之后打码两边都算数，对话与库文件都删掉也一样。
func TestE2EWithheldCopiedIntoThread(t *testing.T) {
	s, _ := newM9Stack(t)
	id, remove := s.doomed("助手")
	png := func(tail string) []byte { return []byte("\x89PNG\r\n\x1a\n" + tail) }
	derive := func(child, parent string) {
		s.rest("POST", "/api/v1/threads/"+id+"/composer-draft/derivations", map[string]any{
			"child": child, "parents": []string{parent}, "redacted": true, "name": "shot-annotated.png", "seenRev": 0, "device": "devA",
		}, nil, 200)
	}
	orig := s.uploadLibraryItem(id, "shot.png", "o", png("original"))
	cat := s.uploadLibraryItem(id, "shot.png", "cat", png("cat"))
	ws := s.dialRaw()
	ws.send(map[string]any{"type": "sub", "threadId": id, "afterSeq": 0})
	handOff := func(key string, files ...string) {
		t.Helper()
		s.rest("POST", "/api/v1/threads/"+id+"/messages", map[string]any{"message": "hand off", "key": key, "files": files}, nil, 202)
		ws.answerAsk(id)
		s.idle(id)
	}
	handOff("key-give-originals", orig, cat)
	s.prompt(id, `hosttool create_thread {"prompt":"go","files":["`+orig+`","`+cat+`"]}`)
	copies := map[string]string{} // 库文件 -> 线程附件
	var thread string
	for _, f := range []string{orig, cat} {
		var att string
		require.NoError(t, s.srv.Store.DB.QueryRow(`SELECT a.id, a.thread_id FROM attachments AS a JOIN assistant_files AS f ON f.sha256 = a.sha256 WHERE f.id = ?`, f).Scan(&att, &thread))
		copies[f] = att
	}
	send := func(key string, att string, want int) {
		t.Helper()
		body := map[string]any{"message": "x", "key": "key-copied-" + key, "attachments": []string{att}}
		if want == 409 {
			assert.Equal(t, "attachment_withheld", s.restErr("POST", "/api/v1/threads/"+thread+"/messages", body, 409))
		} else {
			s.rest("POST", "/api/v1/threads/"+thread+"/messages", body, nil, 202)
		}
	}
	send("before", copies[orig], 202)
	derive("copy", orig)
	covered := s.uploadLibraryItem(id, "shot-annotated.png", "copy", png("covered"))
	send("orig", copies[orig], 409)
	send("cat", copies[cat], 202)
	// 打过码的那份复制过去照样发得出；又打一次码就缺了
	handOff("key-give-covered", covered)
	s.prompt(id, `hosttool create_thread {"prompt":"go","files":["`+covered+`"]}`)
	assert.Equal(t, "attachment_withheld", s.restErr("POST", "/api/v1/threads/"+id+"/messages", map[string]any{"message": "x", "key": "key-copied-lib", "files": []string{orig}}, 409))
	first := thread
	var second string
	require.NoError(t, s.srv.Store.DB.QueryRow(`SELECT a.id, a.thread_id FROM attachments AS a JOIN assistant_files AS f ON f.sha256 = a.sha256 WHERE f.id = ?`, covered).Scan(&second, &thread))
	send("covered", second, 202)
	derive("copy2", orig)
	send("covered-again", second, 409)
	thread = first

	remove()
	for _, f := range []string{orig, cat, covered} {
		s.rest("DELETE", "/api/v1/assistant/files/"+f, nil, nil, 204)
	}
	s.srv.Attachments.GC(t.Context())
	send("gone", copies[orig], 409)
	send("gone-cat", copies[cat], 202)
}

// 留下的记录等文件都删掉才清理；还剩一份就都留着。
func TestE2EWithheldRecordsGoWithTheFiles(t *testing.T) {
	s, _ := newM9Stack(t)
	id, remove := s.doomed("助手")
	orig, redacted := s.redactInLibrary(id, id, false, []byte("\x89PNG\r\n\x1a\noriginal"), []byte("\x89PNG\r\n\x1a\ncovered"))
	remove()
	left := func() (n int) {
		require.NoError(t, s.srv.Store.DB.QueryRow(`SELECT (SELECT COUNT(*) FROM withheld_attachments) + (SELECT COUNT(*) FROM attachment_lineage)`).Scan(&n))
		return n
	}
	before := left()
	require.Positive(t, before)
	s.rest("DELETE", "/api/v1/assistant/files/"+redacted, nil, nil, 204)
	s.srv.Attachments.GC(t.Context())
	assert.Equal(t, before, left(), "原图还在")
	s.rest("DELETE", "/api/v1/assistant/files/"+orig, nil, nil, 204)
	s.srv.Attachments.GC(t.Context())
	assert.Zero(t, left())
}

// 真实 omp：对话删掉之后，别的对话的模型只收到打过码的那份。
func TestE2EWithheldDeletedConversationRealOmp(t *testing.T) {
	omp := coretest.PinnedOmp(t, "../..")
	for _, kind := range []string{"助手", "Space", "普通线程"} {
		t.Run(kind, func(t *testing.T) {
			r := newCoordRig(t, omp, "助手")
			s := r.stack
			id, remove := s.doomed(kind)
			owner := id
			if kind == "普通线程" {
				owner = r.id
			}
			orig, redacted := s.redactInLibrary(id, owner, kind == "普通线程", swatch("red"), swatch("green"))
			remove()
			frame := func(message, file, hue string) map[string]any {
				return map[string]any{"type": "steer", "message": message, "orynFiles": []string{file}, "images": []any{map[string]any{
					"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(swatch(hue)), "orynRef": file}}}
			}
			leak, _ := json.Marshal(frame("leak.", orig, "red"))
			err := s.srv.Threads.Command(t.Context(), r.id, leak, func(json.RawMessage) {})
			require.ErrorContains(t, err, "attachment_withheld")
			got := r.cmd(frame("look.", redacted, "green"))
			require.Equal(t, true, got["success"], "%v", got)
			assertOnlyGreen(t, r, orig)
		})
	}
}

// 文件库的图正排在别的对话的 agent 那里，主人在另一个输入框里给它打码：那边的也撤回，只去掉那张图；同名但不同源的图照常。
func TestE2EWithheldSharedFileElsewhereRealOmp(t *testing.T) {
	omp := coretest.PinnedOmp(t, "../..")
	for _, kind := range []string{"助手", "Space", "普通线程", "普通线程/离线时打码", "子 agent"} {
		t.Run(kind, func(t *testing.T) {
			var r *steerRig
			coord := kind == "助手" || kind == "Space"
			if coord {
				r = newCoordRig(t, omp, kind)
			} else {
				r = newSteerRig(t, map[bool]string{true: "Scout", false: "main"}[kind == "子 agent"])
			}
			s := r.stack
			var orig string
			var refs []string
			var images []any
			for _, hue := range []string{"red", "green"} {
				f := s.uploadLibraryItem("", "shot.png", "", swatch(hue))
				s.rest("PATCH", "/api/v1/assistant/files/"+f, map[string]any{"scope": "shared"}, nil, 200)
				if hue == "red" {
					orig = f
				}
				if !coord { // 普通线程只能用复制过去的附件
					var err error
					f, err = s.srv.Library.CopyToAttachment(t.Context(), f, r.id, "home")
					require.NoError(t, err)
				}
				r.att[hue] = f
				refs = append(refs, f)
				images = append(images, map[string]any{"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(swatch(hue)), "orynRef": f})
			}
			if kind == "子 agent" {
				r.steer("Scout", "look.", "red", "green")
				s.withhold("home", []string{orig}, []string{"m1"})
				require.Equal(t, []string{"resent"}, r.outcomes())
				r.steer("Scout", "THE-END")
				got := r.read("Scout", "look.", "THE-END")
				require.Len(t, got, 1)
				assert.Equal(t, []string{"green"}, colours(got))
				return
			}
			got := r.cmd(map[string]any{"type": "steer", "message": "look.", "images": images, map[bool]string{true: "orynFiles", false: "orynAttachments"}[coord]: refs})
			require.Equal(t, true, got["success"], "%v", got)
			if strings.HasSuffix(kind, "离线时打码") {
				r.restart()
				_, online := s.srv.Orbs.Ctl(r.orb)
				require.False(t, online, "打码时 agent 应当还没连上")
			}
			s.withhold("home", []string{orig}, []string{"m1"})
			require.Eventually(t, func() bool {
				rows, err := s.srv.Store.Q.ListSentImages(t.Context(), r.id)
				return err == nil && !slices.ContainsFunc(rows, func(m db.SentImage) bool { return strings.Contains(m.Refs, r.att["red"]) })
			}, 30*time.Second, 20*time.Millisecond, "别的对话里的没有撤回")
			assertOnlyGreen(t, r, r.att["red"])
		})
	}
}

// assertOnlyGreen 放行模型，要求它恰好读到一次「look.」、只带绿图，任何请求里都没有红图。
func assertOnlyGreen(t *testing.T, r *steerRig, withheld string) {
	t.Helper()
	close(r.llm.gate("main"))
	var seen []steerSeen
	require.Eventually(t, func() bool {
		r.llm.mu.Lock()
		defer r.llm.mu.Unlock()
		seen = nil
		for _, m := range r.llm.last["main"] {
			assert.NotContains(t, m.images, "red")
			if strings.Contains(m.text, "look.") {
				seen = append(seen, m)
			}
		}
		return len(seen) > 0
	}, 60*time.Second, 20*time.Millisecond, "模型没有读到")
	r.idle(r.id)
	require.Len(t, seen, 1)
	assert.Equal(t, []string{"green"}, colours(seen))
	assert.NotContains(t, seen[0].text, withheld)
}
