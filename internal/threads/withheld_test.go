package threads

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const (
	attShot  = "att_0000000000000000000000SHOT"
	attPlain = "att_000000000000000000000PLAIN"
)

func (f *fixture) attachment(id string, threadID *string) {
	f.t.Helper()
	require.NoError(f.t, f.st.Q.InsertAttachment(f.ctx, db.InsertAttachmentParams{ID: id, ThreadID: threadID, Name: id, Mime: "image/png", Size: 1, Sha256: "x", CreatedAt: 1}))
}

func (f *fixture) setWithheld(scope string, release bool, refs, marks []string) (apigen.WithheldAttachments, error) {
	rev, err := f.st.Q.GetWithheldRev(f.ctx)
	if err != nil {
		return apigen.WithheldAttachments{}, err
	}
	return f.s.SetWithheld(f.ctx, scope, WithheldInput{Refs: refs, Marks: marks, SeenRev: rev, Device: "devA", Release: release})
}

func (f *fixture) withheldAmong(ids ...string) []string {
	f.t.Helper()
	hit, err := f.st.Q.ListWithheldAmong(f.ctx, ids)
	require.NoError(f.t, err)
	return hit
}

func shotState(extra string) string {
	return fmt.Sprintf(`{"attachments":[{"attachment":{"id":%q},"key":"k1","name":"shot.png","size":1%s}],"tokens":[]}`, attShot, extra)
}

// 确认与另一台设备的打码同时到：不论谁先到，新的打码都留着。
func TestWithheldConcurrentReleaseAndRedact(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	f.attachment(attShot, &th.id)
	mark := func(i int) []string { return []string{fmt.Sprintf("m%d", i)} }
	_, err := f.setWithheld(th.id, false, []string{attShot}, mark(0))
	require.NoError(t, err)
	for i := range 20 {
		var wg sync.WaitGroup
		wg.Go(func() {
			if _, err := f.setWithheld(th.id, true, []string{attShot}, mark(i)); err != nil {
				requireCode(t, err, CodeWithheldChanged)
			}
		})
		wg.Go(func() { _, err := f.setWithheld(th.id, false, []string{attShot}, mark(i+1)); assert.NoError(t, err) })
		wg.Wait()
		require.Equal(t, []string{attShot}, f.withheldAmong(attShot), "第 %d 轮", i)
	}
}

// 旧客户端保存不带标记的草稿、发送清空、处理冲突副本都不动记录；旧页面写在草稿里的标记并进来，撤销过的除外。
func TestWithheldSurvivesDraftSaves(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	f.attachment(attShot, &th.id)
	rec := &composerSinkRec{}
	f.s.SetSink(rec)
	put := func(base int64, device, state string) ComposerDraft {
		res, err := f.s.PutComposerDraft(f.ctx, th.id, ComposerDraftInput{BaseRev: base, Text: device, State: state, Device: device})
		require.NoError(t, err)
		return res.Draft
	}
	put(0, "devA", shotState(""))
	assert.Empty(t, f.withheldAmong(attShot), "没打过码的照常")
	// 只登记了 key：草稿里同一条目的附件 id 一并记上
	_, err := f.setWithheld(th.id, false, []string{"k1"}, []string{"m1"})
	require.NoError(t, err)
	assert.Equal(t, []string{attShot}, f.withheldAmong(attShot))
	assert.Equal(t, []string{"saved@1", "withheld@1"}, rec.take())

	d := put(1, "devA", "")
	d = put(d.Rev, "devB", shotState(""))
	require.Len(t, put(0, "devC", shotState("")).Conflicts, 1)
	require.NoError(t, f.s.DeleteComposerConflict(f.ctx, th.id, f.composer(th.id).Conflicts[0].ID))
	assert.Equal(t, []string{attShot}, f.withheldAmong(attShot))
	assert.Len(t, f.composer(th.id).Withheld.Items, 2)

	// 旧页面：条目上的标记、打码副本指向的原图（原图只在冲突副本里）
	_, err = f.setWithheld(th.id, true, []string{"k1", attShot}, []string{"m1"})
	require.NoError(t, err)
	d = put(d.Rev, "devB", shotState(`,"withheld":["m1"]`))
	assert.Empty(t, f.withheldAmong(attShot), "撤销过的标记不因旧草稿复活")
	d = put(d.Rev, "devB", shotState(`,"withheld":["old-2"]`))
	assert.Equal(t, []string{attShot}, f.withheldAmong(attShot))
	_, err = f.setWithheld(th.id, true, []string{"k1", attShot}, []string{"old-2"})
	require.NoError(t, err)
	put(0, "devC", shotState(""))
	put(d.Rev, "devB", `{"attachments":[{"key":"copy1","supersedes":["k1"]}],"tokens":[]}`)
	assert.Equal(t, []string{attShot}, f.withheldAmong(attShot))
}

// 受理之后、投递之前主人才打码：命令以带错误码与附件 id 的失败应答结束；没有发起方的首条提示词照样发出，只去掉它（另见 TestDeliveryDropsOnlyWithheld）。
func TestWithheldAfterAcceptance(t *testing.T) {
	for _, startup := range []bool{false, true} {
		for _, down := range []bool{false, true} {
			t.Run(fmt.Sprintf("startup=%t/down=%t", startup, down), func(t *testing.T) {
				f := newFixture(t, Config{})
				th := f.thread(f.orb("ready"), StateIdle)
				a := fakeAgent(8)
				attach(th, a, apigen.AgentStatusReady)
				f.attachment(attShot, &th.id)
				begun, release := make(chan struct{}), make(chan struct{})
				f.s.SetAttachments(&stubAttachments{deliver: func(ctx context.Context, ids []string) ([]DeliveredAttachment, error) {
					close(begun)
					<-release
					if down {
						return nil, errors.New("orbd unreachable")
					}
					return nil, CheckWithheld(ctx, f.st.Q, th.id, ids)
				}})
				frame := json.RawMessage(`{"type":"prompt","message":"look","images":[{"type":"image","data":"SECRET"}],"orynAttachments":["` + attShot + `"]}`)
				reply := make(chan json.RawMessage, 1)
				if startup {
					th.mu.Lock()
					f.s.queueStartupFrameLocked(th, frame, false, true, "")
					th.mu.Unlock()
				} else {
					require.NoError(t, f.s.Command(f.ctx, th.id, frame, func(b json.RawMessage) { reply <- b }))
				}
				<-begun
				_, err := f.setWithheld(th.id, false, []string{attShot}, []string{"m1"})
				require.NoError(t, err)
				close(release)
				if startup {
					got := recvFrame(t, a)
					assert.Equal(t, down, strings.Contains(got, "attachment delivery failed"))
					assert.Contains(t, got, "有图片没有随这条消息发送")
					assert.NotContains(t, got, "SECRET")
					return
				}
				select {
				case b := <-reply:
					assert.Contains(t, string(b), `"success":false`)
					if !down {
						assert.Contains(t, string(b), `"code":"attachment_withheld"`)
						assert.Contains(t, string(b), `"attachmentIds":["`+attShot+`"]`)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("没有失败应答")
				}
				assert.Empty(t, sent(a))
			})
		}
	}
}

// 没打过码的附件投递失败时，降级的首条提示词照旧带着内联图片。
func TestStartupFallbackKeepsPlainImages(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	a := fakeAgent(8)
	attach(th, a, apigen.AgentStatusReady)
	f.s.SetAttachments(&stubAttachments{deliver: func(context.Context, []string) ([]DeliveredAttachment, error) { return nil, errors.New("down") }})
	th.mu.Lock()
	f.s.queueStartupFrameLocked(th, json.RawMessage(`{"type":"prompt","message":"look","images":[{"data":"PLAIN"}],"orynAttachments":["`+attPlain+`"]}`), false, true, "")
	th.mu.Unlock()
	assert.Contains(t, recvFrame(t, a), "PLAIN")
}

func TestSetWithheldRejects(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th, other := f.thread(orb, StateIdle), f.thread(orb, StateIdle)
	f.attachment(attShot, &other.id)
	f.attachment(attPlain, nil)
	missing := "att_00000000000000000000000000"
	for _, scope := range []string{th.id, HomeComposerID} {
		for _, ref := range []string{attShot, missing} {
			_, err := f.setWithheld(scope, false, []string{attPlain, ref}, []string{"m"})
			requireCode(t, err, "attachment_not_found")
			var te *Error
			require.ErrorAs(t, err, &te)
			assert.Equal(t, []string{ref}, te.Body.(apigen.AttachmentRefsError).AttachmentIds)
		}
	}
	assert.Empty(t, f.withheldAmong(attPlain, attShot), "整个请求不生效")
	_, err := f.setWithheld("T-none", false, []string{attPlain}, []string{"m"})
	requireCode(t, err, "not_found")
	for _, in := range []WithheldInput{
		{Marks: []string{"m"}, Device: "d"},
		{Refs: []string{"k"}, Device: "d"},
		{Refs: []string{"k"}, Marks: []string{"m"}},
		{Refs: []string{"a b"}, Marks: []string{"m"}, Device: "d"},
		{Refs: []string{"k"}, Marks: []string{""}, Device: "d"},
		{Refs: make([]string, maxWithheldRefs+1), Marks: []string{"m"}, Device: "d"},
	} {
		_, err := f.s.SetWithheld(f.ctx, th.id, in)
		requireCode(t, err, CodeInvalidComposerDraft)
	}
}

// 首条提示词受理之后、投递之前主人才打码：只去掉不可发送的原图；无关的附件与内联图片照常交给 agent，来源不明的内联图片去掉；
// 编号对到剩下的附件，说明里有文件名、原因与补发办法。
func TestDeliveryDropsOnlyWithheld(t *testing.T) {
	type sentFrame struct {
		Message string              `json:"message"`
		Images  []map[string]string `json:"images"`
	}
	run := func(t *testing.T, deliver func(f *fixture, th *thread, ids []string) error, during func(f *fixture, th *thread)) (sentFrame, [][]string) {
		f := newFixture(t, Config{})
		th := f.thread(f.orb("ready"), StateIdle)
		a := fakeAgent(8)
		attach(th, a, apigen.AgentStatusReady)
		for id, name := range map[string]string{attShot: "shot.png", attCat: "cat.png", attNotes: "notes.txt"} {
			require.NoError(t, f.st.Q.InsertAttachment(f.ctx, db.InsertAttachmentParams{ID: id, ThreadID: &th.id, Name: name, Mime: "image/png", CreatedAt: 1}))
		}
		var calls [][]string
		f.s.SetAttachments(&stubAttachments{deliver: func(_ context.Context, ids []string) ([]DeliveredAttachment, error) {
			calls = append(calls, ids)
			if len(calls) == 1 {
				during(f, th)
			}
			if err := deliver(f, th, ids); err != nil {
				return nil, err
			}
			var out []DeliveredAttachment
			for _, id := range ids {
				out = append(out, DeliveredAttachment{ID: id, Path: "/att/" + id})
			}
			return out, nil
		}})
		frame := `{"type":"prompt","message":"[Image #1] 对比 [Image #2] 与 [Image #3]，见 [Attachment #3: notes.txt]、[Image #9]","images":[` +
			`{"type":"image","mimeType":"image/png","data":"SECRET","orynRef":"` + attShot + `"},` +
			`{"type":"image","mimeType":"image/png","data":"CAT","orynRef":"` + attCat + `"},` +
			`{"type":"image","mimeType":"image/png","data":"UNKNOWN"}],` +
			`"orynAttachments":["` + attShot + `","` + attCat + `","` + attNotes + `"]}`
		th.mu.Lock()
		f.s.queueStartupFrameLocked(th, json.RawMessage(frame), false, true, "")
		th.mu.Unlock()
		var got sentFrame
		require.NoError(t, json.Unmarshal([]byte(recvFrame(t, a)), &got))
		for _, img := range got.Images {
			assert.NotContains(t, img, "orynRef", "不交给 agent")
		}
		return got, calls
	}
	mark := func(f *fixture, th *thread) {
		_, err := f.setWithheld(th.id, false, []string{attShot}, []string{"m1"})
		require.NoError(t, err)
	}
	check := func(f *fixture, th *thread, ids []string) error { return CheckWithheld(f.ctx, f.st.Q, th.id, ids) }

	t.Run("投递途中打码", func(t *testing.T) {
		got, calls := run(t, check, mark)
		assert.Equal(t, [][]string{{attShot, attCat, attNotes}, {attCat, attNotes}}, calls)
		require.Len(t, got.Images, 1)
		assert.Equal(t, "CAT", got.Images[0]["data"])
		assert.True(t, strings.HasPrefix(got.Message, "[未发送的图片：shot.png] 对比 [Image #1] 与 [未发送的图片]，见 [Attachment #2: notes.txt]、[Image #9]"), got.Message)
		assert.Contains(t, got.Message, "- shot.png：没有包含这张图的全部打码")
		assert.Contains(t, got.Message, "- 第 3 张图片：认不出它是哪个附件")
		assert.Contains(t, got.Message, "重新添加图片")
		assert.NotContains(t, got.Message, attShot)
		assert.True(t, strings.HasSuffix(got.Message, "</oryn-attachments>"), "附件块在最后，网页据此显示")
		assert.Contains(t, got.Message, "/att/"+attNotes)
	})
	t.Run("打过码的副本又缺了一次", func(t *testing.T) {
		got, calls := run(t, check, func(f *fixture, th *thread) {
			// shot.png 是遮过一处的副本，本来能发送；投递途中另一台设备从原图另遮了一处
			derive := func(child string) {
				_, err := f.s.RecordDerivation(f.ctx, th.id, DerivationInput{Child: child, Parents: []string{"k-o"}, Redacted: true, Name: "o-annotated.png", Device: "d"})
				require.NoError(t, err)
			}
			derive("k-copy")
			require.NoError(t, f.st.Tx(f.ctx, func(q *db.Queries) error {
				return RecordUpload(f.ctx, q, th.id, "k-copy", attShot, "shot.png", 1)
			}))
			assert.Empty(t, f.withheldAmong(attShot))
			derive("k-other")
		})
		assert.Equal(t, []string{attCat, attNotes}, calls[len(calls)-1])
		require.Len(t, got.Images, 1)
		assert.Equal(t, "CAT", got.Images[0]["data"])
		assert.Contains(t, got.Message, "- shot.png：没有包含这张图的全部打码")
	})
	t.Run("附件刚投递完就打码", func(t *testing.T) {
		got, calls := run(t, func(*fixture, *thread, []string) error { return nil }, mark)
		assert.Len(t, calls, 2)
		assert.Len(t, got.Images, 1)
		assert.NotContains(t, got.Message, attShot)
	})
	t.Run("投递本身也失败", func(t *testing.T) {
		got, _ := run(t, func(*fixture, *thread, []string) error { return errors.New("orbd unreachable") }, mark)
		require.Len(t, got.Images, 1)
		assert.Equal(t, "CAT", got.Images[0]["data"])
		assert.Contains(t, got.Message, "shot.png")
		assert.Contains(t, got.Message, "attachment delivery failed: orbd unreachable")
	})
	t.Run("没有打码", func(t *testing.T) {
		got, _ := run(t, check, func(*fixture, *thread) {})
		assert.Len(t, got.Images, 3, "来源不明的也照常")
		assert.NotContains(t, got.Message, "没有随这条消息发送")
	})
	t.Run("英文界面", func(t *testing.T) {
		got, _ := run(t, check, func(f *fixture, th *thread) {
			_, err := f.st.DB.Exec(`INSERT INTO owner (id, display_name, user_handle, language, created_at) VALUES (1, 'o', x'00', 'en', 1)`)
			require.NoError(t, err)
			mark(f, th)
		})
		assert.Contains(t, got.Message, "[Image not sent: shot.png]")
		assert.Contains(t, got.Message, "- shot.png: doesn't include every redaction")
	})
}

// 内联图片标着自己是哪个附件时，受理也查它：只随消息内联、没带附件 id 的同样拦得住。
func TestWithheldInlineImageRefused(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	a := fakeAgent(8)
	attach(th, a, apigen.AgentStatusReady)
	f.attachment(attShot, &th.id)
	_, err := f.setWithheld(th.id, false, []string{attShot, "k1"}, []string{"m1"})
	require.NoError(t, err)
	send := func(ref string) error {
		return f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"x","images":[{"type":"image","data":"D","orynRef":"`+ref+`"}]}`), nil)
	}
	for _, ref := range []string{attShot, "k1"} {
		requireCode(t, send(ref), CodeAttachmentWithheld)
	}
	require.NoError(t, send("k2"))
	got := recvFrame(t, a)
	assert.Contains(t, got, `"data":"D"`)
	assert.NotContains(t, got, "orynRef")
}

const attCat, attNotes = "att_00000000000000000000000CAT", "att_000000000000000000000NOTES"

type queueScene struct {
	*fixture
	th      *thread
	a       *agentConn
	replies chan json.RawMessage
}

func newQueueScene(t *testing.T) queueScene {
	f := newFixture(t, Config{})
	q := queueScene{f, f.thread(f.orb("ready"), StateIdle), fakeAgent(16), make(chan json.RawMessage, 4)}
	f.s.recallWait = 0 // 用例在登记之后才扮演 Core 应答
	attach(q.th, q.a, apigen.AgentStatusReady)
	for id, name := range map[string]string{attShot: "shot.png", attCat: "cat.png", attNotes: "notes.txt"} {
		require.NoError(t, f.st.Q.InsertAttachment(f.ctx, db.InsertAttachmentParams{ID: id, ThreadID: &q.th.id, Name: name, Mime: "image/png", CreatedAt: 1}))
	}
	f.s.SetAttachments(&stubAttachments{deliver: func(_ context.Context, ids []string) ([]DeliveredAttachment, error) {
		var out []DeliveredAttachment
		for _, id := range ids {
			out = append(out, DeliveredAttachment{ID: id, Path: "/home/user/.oryn/attachments/T/" + id + "/f.png"})
		}
		return out, nil
	}})
	return q
}

type queueFrame struct {
	ID, Type, QueueID, Message, StreamingBehavior string
	Images                                        []map[string]string
}

func (q queueScene) recv() (m queueFrame) {
	q.t.Helper()
	require.NoError(q.t, json.Unmarshal([]byte(recvFrame(q.t, q.a)), &m))
	return m
}

func (q queueScene) answer(m queueFrame, data any) {
	b, _ := json.Marshal(map[string]any{"type": "response", "id": m.ID, "command": m.Type, "success": true, "data": data})
	q.s.onFrame(q.ctx, q.th, q.th.orbID, b)
}

func (q queueScene) send(typ, text string, ids ...string) {
	q.t.Helper()
	images := []map[string]string{}
	for _, id := range ids {
		if id != attNotes {
			images = append(images, map[string]string{"type": "image", "mimeType": "image/png", "data": "D-" + id, "orynRef": id})
		}
	}
	b, _ := json.Marshal(map[string]any{"type": typ, "message": text, "images": images, "orynAttachments": ids})
	require.NoError(q.t, q.s.Command(q.ctx, q.th.id, b, func(b json.RawMessage) { q.replies <- b }))
}

func (q queueScene) redact() {
	q.t.Helper()
	_, err := q.setWithheld(q.th.id, false, []string{attShot}, []string{"m1"})
	require.NoError(q.t, err)
}

// 附件投递完、还在控制面队列里等 agent 的消息：写进流的那一刻重新判定。有发起方的报错，没有的只去掉不可发送的图。
func TestWithheldWhileQueuedForAgent(t *testing.T) {
	q := newQueueScene(t)
	q.th.mu.Lock()
	q.th.stopping = true
	q.th.agentStatus = apigen.AgentStatusStarting
	q.th.mu.Unlock()
	queue := func(id string, unattended bool) {
		p := &pendingCmd{cmdType: "prompt", unattended: unattended, reply: func(b json.RawMessage) { q.replies <- b }}
		frame, err := appendMessage(fmt.Appendf(nil, `{"id":%q,"type":"prompt","message":"看 [Image #1] [Image #2]","images":[{"type":"image","data":"SHOT","orynRef":%q},{"type":"image","data":"CAT","orynRef":%q}]}`,
			id, attShot, attCat), attachmentBlock([]DeliveredAttachment{{ID: attShot, Path: "/a/" + attShot + "/shot.png"}, {ID: attCat, Path: "/a/" + attCat + "/cat.png"}}))
		require.NoError(t, err)
		q.th.mu.Lock()
		defer q.th.mu.Unlock()
		require.NoError(t, q.s.enqueueLocked(q.th, frame, p))
	}
	queue("c1", false)
	queue("c2", true)
	q.redact()
	assert.Empty(t, q.a.out)
	q.th.mu.Lock()
	q.th.stopping, q.th.agentStatus = false, apigen.AgentStatusReady
	q.s.dispatchReadyLocked(q.ctx, q.th)
	q.th.mu.Unlock()

	var m queueFrame
	for m.Type != "prompt" {
		m = q.recv()
	}
	assert.Equal(t, "c2", m.ID, "有发起方的那条没有发出")
	require.Len(t, m.Images, 1)
	assert.Equal(t, "CAT", m.Images[0]["data"])
	assert.True(t, strings.HasPrefix(m.Message, "看 [未发送的图片：shot.png] [Image #1]\n\n[Oryn: "), m.Message)
	assert.NotContains(t, m.Message, attShot)
	assert.Contains(t, m.Message, attCat)
	assert.True(t, strings.HasSuffix(m.Message, "</oryn-attachments>"))
	var failed struct {
		Success       bool
		Code          string
		AttachmentIDs []string `json:"attachmentIds"`
	}
	require.NoError(t, json.Unmarshal(<-q.replies, &failed))
	assert.False(t, failed.Success)
	assert.Equal(t, CodeAttachmentWithheld, failed.Code)
	assert.Equal(t, []string{attShot}, failed.AttachmentIDs)
}

// agent 已经收下、模型还没读到的消息：又打码时撤回，去掉那张图后重新排队；无关的排队消息不动。
func TestWithheldRecallsAgentQueue(t *testing.T) {
	type entry = map[string]any
	run := func(t *testing.T, typ, lane string, forget bool) {
		q := newQueueScene(t)
		q.send("prompt", "先跑着")
		q.answer(q.recv(), nil)
		q.send(typ, "看 [Image #1] [Image #2]", attShot, attCat, attNotes)
		sent := q.recv()
		q.answer(sent, nil)
		q.send(typ, "无关", attCat)
		other := q.recv()
		q.answer(other, nil)
		require.Len(t, sent.Images, 2)
		if forget { // 升级前发出的：没有登记内联图片是哪个附件
			_, err := q.st.DB.Exec("DELETE FROM sent_images")
			require.NoError(t, err)
		}
		q.redact()
		get := q.recv()
		require.Equal(t, "get_queue", get.Type)
		entries := []entry{{"id": "q1", "text": strings.TrimSpace(sent.Message), "images": sent.Images}}
		if !forget {
			entries = append(entries, entry{"id": "q2", "text": strings.TrimSpace(other.Message), "images": other.Images})
		}
		q.answer(get, map[string]any{"steering": []any{}, "followUp": []any{}, lane: entries})
		rm := q.recv()
		require.Equal(t, "queue_remove", rm.Type)
		assert.Equal(t, "q1", rm.QueueID)
		q.answer(rm, map[string]any{"removed": true})
		again := q.recv()
		assert.Equal(t, "prompt", again.Type)
		assert.Equal(t, map[string]string{"steering": "steer", "followUp": "followUp"}[lane], again.StreamingBehavior)
		assert.NotContains(t, again.Message, attShot)
		assert.Contains(t, again.Message, attNotes)
		assert.Contains(t, again.Message, "- shot.png：没有包含这张图的全部打码")
		if forget {
			assert.Empty(t, again.Images, "分不清来源的一并去掉")
			assert.Contains(t, again.Message, attCat, "文件照常")
		} else {
			require.Len(t, again.Images, 1)
			assert.Equal(t, "D-"+attCat, again.Images[0]["data"])
		}
		time.Sleep(50 * time.Millisecond)
		assert.Empty(t, q.a.out, "无关的排队消息不动")
	}
	t.Run("插话", func(t *testing.T) { run(t, "steer", "steering", false) })
	t.Run("后续消息", func(t *testing.T) { run(t, "follow_up", "followUp", false) })
	t.Run("没有写出时的登记", func(t *testing.T) { run(t, "steer", "steering", true) })
	t.Run("上一轮的收尾迟到", func(t *testing.T) {
		q := newQueueScene(t)
		q.send("follow_up", "看", attShot)
		q.recv()
		q.s.onFrame(q.ctx, q.th, q.th.orbID, []byte(`{"type":"session_settled"}`))
		q.redact()
		for m := q.recv(); m.Type != "get_queue"; m = q.recv() {
		}
	})
}

// 两条排队消息正文与图片数都相同、图不同，只有内联图：Core 的队列里分不出哪条是哪张图。其中一张打码后两条都撤回、去掉
// 内联图，不能把无关那张的身份套给被禁的那张；两张都无关时不动。
func TestWithheldRecallsLookalikes(t *testing.T) {
	const attOther = "att_00000000000000000000OTHER"
	run := func(t *testing.T, first, second string, recalled bool) {
		q := newQueueScene(t)
		q.send("prompt", "先跑着")
		q.answer(q.recv(), nil)
		var entries []map[string]any
		for i, ref := range []string{first, second} {
			b, _ := json.Marshal(map[string]any{"type": "steer", "message": "看这张", "images": []any{map[string]string{"type": "image", "data": "D-" + ref, "orynRef": ref}}})
			require.NoError(t, q.s.Command(q.ctx, q.th.id, b, func(b json.RawMessage) { q.replies <- b }))
			m := q.recv()
			q.answer(m, nil)
			entries = append(entries, map[string]any{"id": fmt.Sprintf("q%d", i), "text": m.Message, "images": m.Images})
		}
		q.redact()
		get := q.recv()
		require.Equal(t, "get_queue", get.Type)
		q.answer(get, map[string]any{"steering": entries, "followUp": []any{}})
		if !recalled {
			time.Sleep(50 * time.Millisecond)
			assert.Empty(t, q.a.out)
			return
		}
		for i := range entries {
			rm := q.recv()
			require.Equal(t, "queue_remove", rm.Type)
			assert.Equal(t, fmt.Sprintf("q%d", i), rm.QueueID)
			q.answer(rm, map[string]any{"removed": true})
			again := q.recv()
			assert.Equal(t, "prompt", again.Type)
			assert.Empty(t, again.Images)
			assert.Contains(t, again.Message, "看这张")
			assert.Contains(t, again.Message, "- 第 1 张图片：认不出它是哪个附件")
			assert.NotContains(t, again.Message, "shot.png", "不说成是哪一张")
			q.answer(again, nil)
		}
	}
	t.Run("先无关后被禁", func(t *testing.T) { run(t, attCat, attShot, true) })
	t.Run("先被禁后无关", func(t *testing.T) { run(t, attShot, attCat, true) })
	t.Run("都无关", func(t *testing.T) { run(t, attCat, attOther, false) })
}
