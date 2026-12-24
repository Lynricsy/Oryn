package threads

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const (
	aflShot = "afl_00000000000000000000000001"
	aflCat  = "afl_00000000000000000000000002"
)

// pathLibrary 给出与真实文件库相同形式的路径（`~/library/…`）。
type pathLibrary struct {
	fakeLibrary
	q    *db.Queries
	disk *orbDisk // 协调宿主上的文件库目录
}

// SyncHost 同 library.Syncer：宿主没连上时什么也不做、不报错；删掉清单以外的之后才记成已删除。
func (l *pathLibrary) SyncHost(ctx context.Context, orbID string) error {
	refs, err := l.q.ListWithheldLibraryFiles(ctx)
	if err != nil || l.disk != nil && l.disk.revoke("", "", refs) != nil {
		return err
	}
	for _, r := range refs {
		if err := l.q.SetHostCopyState(ctx, db.SetHostCopyStateParams{OrbID: orbID, Ref: r, State: copyDeleted}); err != nil {
			return err
		}
	}
	return l.fakeLibrary.SyncHost(ctx, orbID)
}

func (l *pathLibrary) BindTx(_ context.Context, _ *db.Queries, threadID string, ids []string) ([]DeliveredAttachment, error) {
	var out []DeliveredAttachment
	for _, id := range ids {
		out = append(out, DeliveredAttachment{ID: id, Name: "shot.png", Mime: "image/png", Size: 3, Path: "~/library/threads/" + threadID + "/" + id + "/shot.png"})
	}
	return out, nil
}

// 助手与 Space 对话里已经受理、还没被模型读到的消息，之后又打了码：交给 agent 的那一刻、以及从 Core 的排队区里，都只去掉那张图，
// 文字与别的图照旧，并写明少了什么。
func TestCoordinatorRechecksAcceptedMessages(t *testing.T) {
	const byFile, byItem, bare = "文件库文件", "只有内联图", "内联图没写来源"
	setup := func(t *testing.T, kind string) queueScene {
		q := newQueueScene(t)
		q.s.SetLibrary(&pathLibrary{q: q.st.Q})
		q.th.mu.Lock()
		q.th.kind = kind
		q.th.settled = false
		q.th.mu.Unlock()
		_, err := q.st.DB.Exec("UPDATE threads SET kind = ? WHERE id = ?", kind, q.th.id)
		require.NoError(t, err)
		for _, id := range []string{aflShot, aflCat} {
			require.NoError(t, q.st.Q.InsertAssistantFile(q.ctx, db.InsertAssistantFileParams{ID: id, Name: "shot.png", Mime: "image/png", Size: 3, Sha256: id, Scope: "conversation", ThreadID: &q.th.id, Source: "upload", CreatedAt: 1}))
		}
		return q
	}
	refs := func(form string) (shot, cat string) {
		if form == byItem {
			return "k-shot", "k-cat"
		}
		return aflShot, aflCat
	}
	message := func(typ, form string) json.RawMessage {
		shot, cat := refs(form)
		images := []map[string]string{{"type": "image", "mimeType": "image/png", "data": "D-SHOT"}, {"type": "image", "mimeType": "image/png", "data": "D-CAT"}}
		m := map[string]any{"type": typ, "message": "look", "images": images}
		if form != bare {
			images[0]["orynRef"], images[1]["orynRef"] = shot, cat
		}
		if form != byItem {
			m["orynFiles"] = []string{shot, cat}
		}
		b, _ := json.Marshal(m)
		return b
	}
	redact := func(q queueScene, form string) {
		shot, _ := refs(form)
		_, err := q.setWithheld(q.th.id, false, []string{shot}, []string{"m1"})
		require.NoError(q.t, err)
	}
	check := func(t *testing.T, m queueFrame, form string) {
		if form == bare && len(m.Images) != 1 { // 分不清是哪张时都去掉；文件还在
			assert.Empty(t, m.Images)
		} else {
			require.Len(t, m.Images, 1, "%v", m)
			assert.Equal(t, "D-CAT", m.Images[0]["data"])
		}
		assert.Contains(t, m.Message, "look")
		assert.Contains(t, m.Message, "没有随这条消息发送")
		if form != byItem {
			assert.NotContains(t, m.Message, aflShot)
			assert.Contains(t, m.Message, aflCat)
		}
	}
	for _, kind := range []string{KindAssistant, KindSpace} {
		for _, form := range []string{byFile, byItem, bare} {
			name := kind + "/" + form + "/"
			// 发出的人还等着应答：退回给他，内容还原到输入框，不替他改消息
			t.Run(name+"agent 启动中", func(t *testing.T) {
				q := setup(t, kind)
				q.th.mu.Lock()
				q.th.agentStatus = apigen.AgentStatusStarting
				q.th.mu.Unlock()
				require.NoError(t, q.s.Command(q.ctx, q.th.id, message("prompt", form), func(b json.RawMessage) { q.replies <- b }))
				redact(q, form)
				q = q.reconnect(func() {})
				for {
					select {
					case line := <-q.a.out:
						var m queueFrame
						require.NoError(t, json.Unmarshal(line, &m))
						require.NotEqual(t, "prompt", m.Type, "%s", line)
						if m.Type == "get_queue" {
							q.answer(m, map[string]any{"steering": []any{}, "followUp": []any{}})
						}
						continue
					case b := <-q.replies:
						assert.Contains(t, string(b), CodeAttachmentWithheld)
					case <-time.After(5 * time.Second):
						t.Fatal("没有退回")
					}
					break
				}
			})
			for _, away := range []string{"agent 正忙", "断连", "没有登记"} {
				t.Run(name+away, func(t *testing.T) {
					q := setup(t, kind)
					require.NoError(t, q.s.Command(q.ctx, q.th.id, message("steer", form), func(b json.RawMessage) { q.replies <- b }))
					queued := q.recv()
					q.answer(queued, nil)
					<-q.replies
					if away == "agent 正忙" {
						redact(q, form)
					} else {
						q = q.reconnect(func() {
							redact(q, form)
							if away == "没有登记" {
								_, err := q.st.DB.Exec("DELETE FROM sent_images")
								require.NoError(t, err)
							}
						})
					}
					for {
						m := q.recv()
						switch m.Type {
						case "get_queue":
							q.answer(m, q.coreQueue(queued))
							continue
						case "queue_remove":
							q.answer(m, map[string]any{"removed": true})
							continue
						case "prompt":
							if away == "没有登记" {
								// 认不出是哪个附件：都去掉，不按顺序猜
								assert.Empty(t, m.Images)
								assert.Contains(t, m.Message, "没有随这条消息发送")
							} else {
								check(t, m, form)
							}
						default:
							continue
						}
						break
					}
				})
			}
		}
	}
}

// 首条消息随建对话落库；控制面重启后从库里装载、agent 就绪时才下发，之前打的码同样生效。
func TestCoordinatorFirstMessageRechecked(t *testing.T) {
	f := newFixture(t, Config{})
	f.s.SetLibrary(&pathLibrary{q: f.st.Q})
	for _, id := range []string{aflShot, aflCat} {
		require.NoError(t, f.st.Q.InsertAssistantFile(f.ctx, db.InsertAssistantFileParams{ID: id, Name: "shot.png", Mime: "image/png", Size: 3, Sha256: id, Scope: "conversation", Source: "upload", CreatedAt: 1}))
	}
	shot, cat := aflShot, aflCat
	out, err := f.s.CreateCoordinator(f.ctx, CoordinatorParams{Kind: KindAssistant, OrbID: f.orb("ready"), Prompt: "look", Files: []string{shot, cat},
		Images: []apigen.ImageContent{{Type: "image", Data: "D-SHOT", MimeType: "image/png", OrynRef: &shot}, {Type: "image", Data: "D-CAT", MimeType: "image/png", OrynRef: &cat}}})
	require.NoError(t, err)
	_, err = f.st.DB.Exec("UPDATE assistant_files SET thread_id = ?", out.ID)
	require.NoError(t, err)
	_, err = f.setWithheld(out.ID, false, []string{shot}, []string{"m1"})
	require.NoError(t, err)
	f.s.mu.Lock()
	delete(f.s.threads, out.ID)
	f.s.mu.Unlock()
	th, err := f.s.get(f.ctx, out.ID)
	require.NoError(t, err)
	q := queueScene{f, th, fakeAgent(16), nil}
	q = q.reconnect(func() {})
	for {
		m := q.recv()
		if m.Type == "get_queue" {
			q.answer(m, map[string]any{"steering": []any{}, "followUp": []any{}})
		}
		if m.Type != "prompt" {
			continue
		}
		require.Len(t, m.Images, 1)
		assert.Equal(t, "D-CAT", m.Images[0]["data"])
		assert.NotContains(t, m.Message, aflShot)
		assert.Contains(t, m.Message, aflCat)
		break
	}
}

// 旁路提问（btw）能带图，不在消息命令里：受理时按内容认图，写进 agent 流时再判一次，都是整条退回；无关的图照常。
func TestWithheldCoversSideQuestions(t *testing.T) {
	q := newQueueScene(t)
	ask := func(typ, data string, ref any) error {
		img := map[string]any{"type": "image", "mimeType": "image/png", "data": data}
		if ref != nil {
			img["orynRef"] = ref
		}
		b, _ := json.Marshal(map[string]any{"type": typ, "question": "?", "images": []any{img}})
		return q.s.Command(q.ctx, q.th.id, b, func(b json.RawMessage) { q.replies <- b })
	}
	shot := base64.StdEncoding.EncodeToString([]byte("shot bytes"))
	cat := base64.StdEncoding.EncodeToString([]byte("cat bytes"))
	sum := sha256.Sum256([]byte("shot bytes"))
	_, err := q.st.DB.Exec("UPDATE attachments SET sha256 = ? WHERE id = ?", hex.EncodeToString(sum[:]), attShot)
	require.NoError(t, err)

	// 排着等 agent 时打码
	q.th.mu.Lock()
	q.th.agentStatus = apigen.AgentStatusStarting
	q.th.mu.Unlock()
	require.NoError(t, ask("btw", shot, attShot))
	q.redact()
	q = q.reconnect(func() {})
	for waiting := true; waiting; {
		select {
		case line := <-q.a.out:
			var m queueFrame
			require.NoError(t, json.Unmarshal(line, &m))
			require.NotEqual(t, "btw", m.Type)
			if m.Type == "get_queue" {
				q.answer(m, map[string]any{"steering": []any{}, "followUp": []any{}})
			}
		case b := <-q.replies:
			assert.Contains(t, string(b), CodeAttachmentWithheld)
			waiting = false
		case <-time.After(5 * time.Second):
			t.Fatal("没有退回")
		}
	}
	for _, typ := range []string{"btw", "btw_aside"} {
		requireCode(t, ask(typ, shot, attShot), CodeAttachmentWithheld)
		requireCode(t, ask(typ, shot, nil), CodeAttachmentWithheld)
		require.NoError(t, ask(typ, cat, nil))
		for q.recv().Type != typ {
		}
	}
}
