package threads

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// orbDisk 扮演环境的磁盘：down 时删除请求送不到。
type orbDisk struct {
	mu    sync.Mutex
	down  bool
	files map[string]bool
	asked int
}

func (d *orbDisk) revoke(_, _ string, ids []string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.asked++
	if d.down {
		return errors.New("link lost")
	}
	for _, id := range ids {
		delete(d.files, id)
	}
	return nil
}

func (d *orbDisk) set(down bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.down = down
}

func (d *orbDisk) has(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.files[id]
}

// leftCopies 是页面上写着「环境里还没删掉」的图。
func (q queueScene) leftCopies() []string {
	q.t.Helper()
	list, err := listRecalls(q.ctx, q.st.Q, q.th.id)
	require.NoError(q.t, err)
	for _, r := range list {
		if r.Copy != nil && *r.Copy != apigen.RecallCopyDeleted {
			return r.Images
		}
	}
	return nil
}

// restarted 是控制面重启之后同一个线程；还没连上 agent。
func (q queueScene) restarted() queueScene {
	q.t.Helper()
	f := *q.fixture
	attach, lib := q.s.attach, q.s.lib
	q.s.Close()
	f.s = New(q.s.cfg, q.st, q.orbs)
	q.t.Cleanup(f.s.Close)
	f.s.SetSink(f.sink)
	f.s.recallWait = 0
	f.s.SetAttachments(attach)
	if lib != nil {
		f.s.SetLibrary(lib)
	}
	th, err := f.s.get(f.ctx, q.th.id)
	require.NoError(q.t, err)
	return queueScene{&f, th, q.a, q.replies}
}

// steered 发出一条带图的插话，图已经投递到环境里；之后删除请求送不到。
func steered(t *testing.T) (queueScene, *orbDisk) {
	t.Helper()
	q := newQueueScene(t)
	disk := &orbDisk{down: true, files: map[string]bool{attShot: true, attCat: true}}
	q.s.attach.(*stubAttachments).revoke = disk.revoke
	b, _ := json.Marshal(map[string]any{"type": "steer_subagent", "subagentId": "Scout", "message": "look", "orynAttachments": []string{attShot, attCat}})
	require.NoError(t, q.s.Command(q.ctx, q.th.id, b, func(b json.RawMessage) { q.replies <- b }))
	q.answer(q.recv(), nil)
	<-q.replies
	return q, disk
}

// redactRead 打码，Core 答复那条插话已经被读走。
func (q queueScene) redactRead() {
	q.t.Helper()
	q.redact()
	m := q.recv()
	require.Equal(q.t, "subagent_queue_remove", m.Type)
	q.answer(m, map[string]any{"status": "taken"})
}

// answerAll 扮演 Core，直到收到 until 为止；返回收到它时没遮的副本还在不在。
func (q queueScene) answerAll(until string, disk *orbDisk) (onDisk bool) {
	for {
		m := q.recv()
		if m.Type == until {
			return disk.has(attShot)
		}
		switch m.Type {
		case "get_queue":
			q.answer(m, map[string]any{"steering": []any{}, "followUp": []any{}})
		case "subagent_queue_remove":
			q.answer(m, map[string]any{"status": "taken"})
		}
	}
}

// 打码时环境断着，删除请求没送到：页面写明副本还在；重连后先删掉、再放行新的命令；没打码的图不动。
func TestCopyDeletedBeforeAnythingNewAfterReconnect(t *testing.T) {
	for _, restarted := range []bool{false, true} {
		t.Run(map[bool]string{false: "断线", true: "控制面也重启"}[restarted], func(t *testing.T) {
			q, disk := steered(t)
			q.redactRead()
			require.Eventually(t, func() bool { return len(q.leftCopies()) == 1 }, 10*time.Second, 5*time.Millisecond, "副本没删掉，要告诉主人")
			assert.Equal(t, []string{"shot.png"}, q.leftCopies())
			if restarted {
				q = q.restarted()
			}
			q = q.reconnect(func() {
				disk.set(false)
				require.NoError(t, q.s.Command(q.ctx, q.th.id, json.RawMessage(`{"type":"abort_branch_summary"}`), nil))
			})
			assert.False(t, q.answerAll("abort_branch_summary", disk), "放行新内容时，没遮的副本还在磁盘上")
			assert.True(t, disk.has(attCat))
			assert.Empty(t, q.leftCopies())
		})
	}
}

// 连上之后头几次仍然失败：等到删成才放行。
func TestCopyDeleteRetriedWhileReady(t *testing.T) {
	q, disk := steered(t)
	q.redactRead()
	require.Eventually(t, func() bool { return len(q.leftCopies()) == 1 }, 10*time.Second, 5*time.Millisecond)
	q = q.reconnect(func() {
		require.NoError(t, q.s.Command(q.ctx, q.th.id, json.RawMessage(`{"type":"abort_branch_summary"}`), nil))
	})
	disk.mu.Lock()
	seen := disk.asked
	disk.mu.Unlock()
	go func() {
		for {
			disk.mu.Lock()
			if disk.asked >= seen+3 {
				disk.down = false
				disk.mu.Unlock()
				return
			}
			disk.mu.Unlock()
			time.Sleep(5 * time.Millisecond)
		}
	}()
	assert.False(t, q.answerAll("abort_branch_summary", disk))
	assert.Empty(t, q.leftCopies())
}

// 环境已经删除：正常结束，不再请求。主人确认可以发送之后，重新投递的那份不能被之前没做完的删除带走。
func TestCopyNoLongerNeedsDeleting(t *testing.T) {
	for _, why := range []string{"环境已删除", "主人确认发送"} {
		t.Run(why, func(t *testing.T) {
			q, disk := steered(t)
			q.redact()
			require.Eventually(t, func() bool { return len(q.leftCopies()) == 1 }, 10*time.Second, 5*time.Millisecond)
			if why == "环境已删除" {
				q.setOrbState(q.th.orbID, orbStateDeleted)
				q.s.applyOrbState(q.th.orbID, orbStateDeleted, 1<<40, false)
			} else {
				q.exec(`UPDATE withheld_attachments SET released = 1`)
			}
			disk.set(false)
			disk.mu.Lock()
			seen := disk.asked
			disk.mu.Unlock()
			assert.False(t, q.s.clearCopies(q.ctx, q.th))
			disk.mu.Lock()
			assert.Equal(t, seen, disk.asked, "不该再发删除请求")
			disk.mu.Unlock()
			assert.True(t, disk.has(attShot))
			assert.Empty(t, q.leftCopies())
		})
	}
}

// 共享文件在别的对话里只随插话发给了子 agent：打码时那个对话也要重新判定。
func TestSharedFileSteeredElsewhereIsRechecked(t *testing.T) {
	f := newFixture(t, Config{})
	a, b := f.scene(), f.scene()
	a.copyOf(libID("s"), attID("x"))
	f.exec(`INSERT INTO subagent_steers (key, thread_id, subagent_id, message, images, refs, created_at) VALUES ('k1', ?, 'Scout', 'look', 1, json_array(?), 1)`, b.scope, libID("s"))
	using, err := f.st.Q.ListThreadsSentRef(f.ctx, libID("s"))
	require.NoError(t, err)
	assert.Equal(t, []string{b.scope}, using)
	f.exec(`UPDATE subagent_steers SET outcome = 'taken'`)
	using, err = f.st.Q.ListThreadsSentRef(f.ctx, libID("s"))
	require.NoError(t, err)
	assert.Empty(t, using)
}

// 已经送达、只给了文件路径、无法确认是否送达的消息，图之后打了码：环境磁盘上那份都要删掉；断线、控制面重启时先删再放行新内容。普通线程
// 删投递的副本，助手与 Space 对话删协调宿主上的库文件。没打码的图、agent 自己写的文件不动。消息、原图、副本三件事分开写。
func TestCopyDeletedWhateverBecameOfTheMessage(t *testing.T) {
	const read, path, unknown = "已送达", "只给了路径", "无法确认"
	const made = "agent-made.png"
	for _, kind := range []string{KindWork, KindAssistant, KindSpace} {
		for _, fate := range []string{read, path, unknown} {
			for _, when := range []string{"在线", "断线", "控制面重启"} {
				t.Run(kind+"/"+fate+"/"+when, func(t *testing.T) {
					q := newQueueScene(t)
					shot, cat, key := attShot, attCat, "orynAttachments"
					if kind != KindWork {
						shot, cat, key = aflShot, aflCat, "orynFiles"
					}
					disk := &orbDisk{files: map[string]bool{shot: true, cat: true, made: true}}
					q.s.attach.(*stubAttachments).revoke = disk.revoke
					if kind != KindWork {
						q.s.SetLibrary(&pathLibrary{q: q.st.Q, disk: disk})
						q.exec(`UPDATE threads SET kind = ? WHERE id = ?`, kind, q.th.id)
						for _, id := range []string{aflShot, aflCat} {
							require.NoError(t, q.st.Q.InsertAssistantFile(q.ctx, db.InsertAssistantFileParams{ID: id, Name: "shot.png", Mime: "image/png", Size: 3, Sha256: id, Scope: "conversation", ThreadID: &q.th.id, Source: "upload", CreatedAt: 1}))
						}
					}
					q.th.mu.Lock()
					q.th.kind = kind
					q.th.settled = false
					q.th.turnCore, q.th.turn = true, activeTurn{id: "A", core: true}
					q.th.mu.Unlock()

					frame := map[string]any{"type": "steer", "message": "look", key: []string{shot, cat}}
					var images []any
					if fate != path {
						images = []any{map[string]string{"type": "image", "mimeType": "image/png", "data": b64("shot"), "orynRef": shot}}
						frame["images"] = images
					}
					b, _ := json.Marshal(frame)
					require.NoError(t, q.s.Command(q.ctx, q.th.id, b, func(b json.RawMessage) { q.replies <- b }))
					m := q.recv()
					q.answer(m, nil)
					<-q.replies
					event := func(v any) {
						b, _ := json.Marshal(v)
						q.s.onFrame(q.ctx, q.th, q.th.orbID, b)
					}
					if fate != unknown {
						content := append([]any{map[string]any{"type": "text", "text": m.Message}}, images...)
						event(map[string]any{"type": "message_start", "message": map[string]any{"role": "user", "content": content, "timestamp": 1}})
					}
					redact := func() {
						_, err := q.setWithheld(q.th.id, false, []string{shot}, []string{"m1"})
						require.NoError(t, err)
					}
					if when == "在线" {
						redact()
						require.Eventually(t, func() bool { return !disk.has(shot) }, 10*time.Second, time.Millisecond, "没有遮住的图还在环境的磁盘上")
					} else {
						disk.set(true)
						q.th.mu.Lock()
						q.th.agent = nil
						q.th.mu.Unlock()
						redact()
						require.Eventually(t, func() bool { return len(q.leftCopies()) == 1 }, 10*time.Second, time.Millisecond, "还没删掉，要告诉主人")
						require.True(t, disk.has(shot))
						if when == "控制面重启" {
							q = q.restarted()
						}
						q = q.reconnect(func() {
							disk.set(false)
							q.th.mu.Lock()
							defer q.th.mu.Unlock()
							require.NoError(t, q.s.enqueueLocked(q.th, []byte(`{"type":"abort_branch_summary"}`), &pendingCmd{cmdType: "abort_branch_summary"}))
						})
						for m := q.recv(); m.Type != "abort_branch_summary"; m = q.recv() {
							if m.Type == "get_queue" {
								q.answer(m, map[string]any{"steering": []any{}, "followUp": []any{}})
							}
						}
						assert.False(t, disk.has(shot), "放行新内容时，没有遮住的图还在环境的磁盘上")
					}
					if fate == unknown {
						event(map[string]any{"type": "session_settled"})
					}
					require.Eventually(t, func() bool { return len(q.leftCopies()) == 0 }, 10*time.Second, time.Millisecond)
					assert.True(t, disk.has(cat) && disk.has(made), "误删了别的文件")
					list, err := listRecalls(q.ctx, q.st.Q, q.th.id)
					require.NoError(t, err)
					require.Len(t, list, 1)
					assert.Equal(t, map[string]string{read: recallRead, path: recallRead, unknown: recallUnknown}[fate], string(list[0].Status))
					assert.Equal(t, fate != path, list[0].Inline)
					require.NotNil(t, list[0].Copy)
					assert.Equal(t, apigen.RecallCopyDeleted, *list[0].Copy)
				})
			}
		}
	}
}

// 副本删掉之后主人确认可以发送：再发时重新投递，不再被删；又打一次码则再删。
func TestCopyReturnsAfterConfirm(t *testing.T) {
	q := newQueueScene(t)
	disk := &orbDisk{files: map[string]bool{}}
	stub := q.s.attach.(*stubAttachments)
	stub.revoke = disk.revoke
	deliver := stub.deliver
	stub.deliver = func(ctx context.Context, ids []string) ([]DeliveredAttachment, error) {
		disk.mu.Lock()
		for _, id := range ids {
			disk.files[id] = true
		}
		disk.mu.Unlock()
		return deliver(ctx, ids)
	}
	frame := func() {
		b, _ := json.Marshal(map[string]any{"type": "steer", "message": "look", "orynAttachments": []string{attShot}})
		require.NoError(t, q.s.Command(q.ctx, q.th.id, b, func(b json.RawMessage) { q.replies <- b }))
		for {
			m := q.recv()
			if m.Type == "get_queue" {
				q.answer(m, map[string]any{"steering": []any{}, "followUp": []any{}})
				continue
			}
			q.answer(m, nil)
			break
		}
		<-q.replies
	}
	frame()
	require.True(t, disk.has(attShot))
	_, err := q.setWithheld(q.th.id, false, []string{attShot}, []string{"m1"})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return !disk.has(attShot) }, 10*time.Second, time.Millisecond)
	q.exec(`UPDATE withheld_attachments SET released = 1`)
	frame()
	assert.False(t, q.s.clearCopies(q.ctx, q.th))
	assert.True(t, disk.has(attShot), "确认之后重新投递的那份被删了")
	_, err = q.setWithheld(q.th.id, false, []string{attShot}, []string{"m2"})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return !disk.has(attShot) }, 10*time.Second, time.Millisecond, "又打了码，重新投递的那份要再删")
}

// 助手与 Space 对话共用协调宿主上的同一份库文件：A 里打码时宿主正断着、没删掉，主人随后在 B 里确认可以发送；A 重新就绪时不能再删，
// B 还要用它。之后又打码才删。
func TestSharedHostFileKeptOnceConfirmedElsewhere(t *testing.T) {
	q := newQueueScene(t)
	disk := &orbDisk{down: true, files: map[string]bool{aflShot: true, aflCat: true}}
	q.s.SetLibrary(&pathLibrary{q: q.st.Q, disk: disk})
	a, b := q.coordThread(q.th.orbID, KindAssistant, StateIdle), q.coordThread(q.th.orbID, KindSpace, StateIdle)
	for _, id := range []string{aflShot, aflCat} {
		require.NoError(t, q.st.Q.InsertAssistantFile(q.ctx, db.InsertAssistantFileParams{ID: id, Name: "shot.png", Mime: "image/png", Size: 3, Sha256: id, Scope: "shared", Source: "upload", CreatedAt: 1}))
	}
	mark := func(m string) {
		_, err := q.setWithheld(a.id, false, []string{aflShot}, []string{m})
		require.NoError(t, err)
	}
	mark("m1")
	require.True(t, q.s.clearCopies(q.ctx, a))
	require.True(t, disk.has(aflShot))

	seen := q.composer(b.id).Withheld
	require.NotEmpty(t, seen.Items, "B 看得到这张图不可发送，才能确认")
	_, err := q.s.SetWithheld(q.ctx, b.id, WithheldInput{Refs: []string{aflShot}, Marks: []string{"m1"}, SeenRev: seen.Rev, Device: "devB", Release: true})
	require.NoError(t, err)
	disk.set(false)
	for _, th := range []*thread{a, b} {
		assert.False(t, q.s.clearCopies(q.ctx, th))
	}
	assert.True(t, disk.has(aflShot), "B 里已经确认可以发送，不能删")

	mark("m2")
	require.Eventually(t, func() bool { return !disk.has(aflShot) }, 10*time.Second, time.Millisecond)
	assert.True(t, disk.has(aflCat))
}

// 附件正写进环境时打码，删除先到、文件随后才写完，而这条消息没有发起方（首条提示词、放出的暂持消息、重启后续投）：消息里去掉它，写完的
// 那份也要补删。
func TestCopyWrittenAfterRedactionIsDeleted(t *testing.T) {
	for _, way := range []string{"首条提示词", "放出的暂持消息", "重启后续投"} {
		t.Run(way, func(t *testing.T) {
			f := newFixture(t, Config{})
			th := f.thread(f.orb("ready"), StateIdle)
			for id, name := range map[string]string{attShot: "shot.png", attCat: "cat.png"} {
				require.NoError(t, f.st.Q.InsertAttachment(f.ctx, db.InsertAttachmentParams{ID: id, ThreadID: &th.id, Name: name, Mime: "image/png", CreatedAt: 1}))
			}
			disk := &orbDisk{files: map[string]bool{}}
			var fx *fixture
			redact := sync.OnceFunc(func() {
				_, err := fx.setWithheld(th.id, false, []string{attShot}, []string{"m1"})
				assert.NoError(t, err)
				assert.Eventually(t, func() bool {
					return f.count(`SELECT COUNT(*) FROM orb_attachment_copies WHERE ref = '`+attShot+`' AND state = 2`) == 1
				}, 10*time.Second, time.Millisecond, "删除没有先到")
			})
			att := &stubAttachments{revoke: disk.revoke, deliver: func(_ context.Context, ids []string) (out []DeliveredAttachment, err error) {
				redact()
				disk.mu.Lock()
				defer disk.mu.Unlock()
				for _, id := range ids {
					disk.files[id] = true
					out = append(out, DeliveredAttachment{ID: id, Path: "/att/" + id})
				}
				return out, nil
			}}
			f.s.SetAttachments(att)
			frame := `{"type":"prompt","message":"look","orynAttachments":["` + attShot + `","` + attCat + `"]}`
			fx = f
			var a *agentConn
			switch way {
			case "首条提示词":
				a = onProc(th, "bootA.1")
				th.mu.Lock()
				f.s.queueStartupFrameLocked(th, json.RawMessage(frame), false, true, "")
				th.mu.Unlock()
			case "放出的暂持消息":
				a = onProc(th, "bootA.1")
				op := f.startSwap(th.orbID)
				require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(frame), nil))
				f.endSwap(op)
				th.mu.Lock()
				f.s.returnHeldLocked(f.ctx, th)
				th.mu.Unlock()
			case "重启后续投":
				th.mu.Lock()
				th.agentStatus, th.starting = apigen.AgentStatusStarting, true
				th.mu.Unlock()
				f.sendKeyed(th.id, "queued-key-1", frame, noReply)
				fx = f.restart()
				fx.s.SetAttachments(att)
				t2, err := fx.s.get(fx.ctx, th.id)
				require.NoError(t, err)
				a = onProc(t2, "bootA.1", fx.s)
			}
			var got string
			require.Eventually(t, func() bool {
				for _, line := range sent(a) {
					if strings.Contains(line, `"look`) || strings.Contains(line, "look\\n") {
						got = line
					}
				}
				return got != ""
			}, 10*time.Second, time.Millisecond, "消息没有发出")
			assert.NotContains(t, got, attShot)
			assert.Contains(t, got, attCat)
			require.Eventually(t, func() bool { return !disk.has(attShot) }, 10*time.Second, time.Millisecond, "写完的那份没有补删")
			assert.True(t, disk.has(attCat))
		})
	}
}
