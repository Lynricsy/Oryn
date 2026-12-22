package threads

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	return f.s.SetWithheld(f.ctx, scope, WithheldInput{Refs: refs, Marks: marks, Device: "devA", Release: release})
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

// 恢复只撤销列出的标记：别的设备的新标记不论先到后到都留着；撤销过的标记迟到、重放都不复活。
func TestWithheldReleaseKeepsNewerMarks(t *testing.T) {
	for _, order := range []string{"恢复先到", "打码先到"} {
		t.Run(order, func(t *testing.T) {
			f := newFixture(t, Config{})
			th := f.thread(f.orb("ready"), StateIdle)
			f.attachment(attShot, &th.id)
			refs := []string{"k1", attShot}
			_, err := f.setWithheld(th.id, false, refs, []string{"a1"})
			require.NoError(t, err)
			steps := []func() (apigen.WithheldAttachments, error){
				func() (apigen.WithheldAttachments, error) { return f.setWithheld(th.id, true, refs, []string{"a1"}) },
				func() (apigen.WithheldAttachments, error) {
					return f.setWithheld(th.id, false, refs, []string{"b1"})
				},
			}
			if order == "打码先到" {
				steps[0], steps[1] = steps[1], steps[0]
			}
			var out apigen.WithheldAttachments
			for _, step := range steps {
				prev := out.Rev
				out, err = step()
				require.NoError(t, err)
				assert.Greater(t, out.Rev, prev)
			}
			require.Len(t, out.Items, 2)
			assert.Equal(t, []string{"b1"}, out.Items[0].Marks)
			assert.Equal(t, []string{attShot}, f.withheldAmong(attShot))

			_, err = f.setWithheld(th.id, true, refs, []string{"b1"})
			require.NoError(t, err)
			// 断网重试的登记、恢复先于登记到达的登记
			_, err = f.setWithheld(th.id, false, refs, []string{"a1", "b1"})
			require.NoError(t, err)
			_, err = f.setWithheld(th.id, true, refs, []string{"c1"})
			require.NoError(t, err)
			out, err = f.setWithheld(th.id, false, refs, []string{"c1"})
			require.NoError(t, err)
			assert.Empty(t, out.Items)
			assert.Empty(t, f.withheldAmong(attShot))
		})
	}
}

func TestWithheldConcurrentReleaseAndRedact(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	f.attachment(attShot, &th.id)
	mark := func(i int) []string { return []string{fmt.Sprintf("m%d", i)} }
	_, err := f.setWithheld(th.id, false, []string{attShot}, mark(0))
	require.NoError(t, err)
	for i := range 20 {
		var wg sync.WaitGroup
		wg.Go(func() { _, err := f.setWithheld(th.id, true, []string{attShot}, mark(i)); assert.NoError(t, err) })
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
		_, d, err := f.s.PutComposerDraft(f.ctx, th.id, ComposerDraftInput{BaseRev: base, Text: device, State: state, Device: device})
		require.NoError(t, err)
		return d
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

// 受理之后、投递之前主人才打码：命令以带错误码与附件 id 的失败应答结束；没有发起方的首条提示词降级发出，但不带内联图片。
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
					assert.Contains(t, got, "attachment delivery failed")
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
