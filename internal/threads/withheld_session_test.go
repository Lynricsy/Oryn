package threads

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// unreadScene 是一个线程和它环境里的会话：messages 是写进了会话、模型没读过的消息，由 orbd 替身列出与改写。
type unreadScene struct {
	*fixture
	o        *ctlOrbs
	th       *thread
	messages []apigen.LinkCtlUnreadMessage
}

func newUnreadScene(t *testing.T, messages ...apigen.LinkCtlUnreadMessage) *unreadScene {
	f := newFixture(t, Config{})
	o := newCtlOrbs(t, f.orbs)
	o.features[orbs.FeatureSessionUnread] = true
	f.s.orbs = o
	f.s.recallWait = 0
	u := &unreadScene{fixture: f, o: o, th: f.thread(f.orb("ready"), StateIdle), messages: messages}
	for _, id := range []string{attShot, attCat} {
		f.attachment(id, &u.th.id)
	}
	o.unread = func(p apigen.LinkCtlSessionUnreadParams) (apigen.LinkCtlSessionUnreadResult, error) {
		o.mu.Lock()
		defer o.mu.Unlock()
		for _, e := range p.Edits {
			for i, m := range u.messages {
				if m.File == e.File && m.EntryID == e.EntryID {
					left := []string{}
					for _, n := range e.Images {
						left = append(left, m.Images[n])
					}
					u.messages[i].Text, u.messages[i].Images = e.Text, left
				}
			}
		}
		return apigen.LinkCtlSessionUnreadResult{Messages: append([]apigen.LinkCtlUnreadMessage{}, u.messages...)}, nil
	}
	return u
}

func (u *unreadScene) now() []apigen.LinkCtlUnreadMessage {
	u.o.mu.Lock()
	defer u.o.mu.Unlock()
	return append([]apigen.LinkCtlUnreadMessage{}, u.messages...)
}

// sent 是上一个进程收下的一条消息的登记。
func (u *unreadScene) sent(key, text string, refs, sums []string) {
	u.t.Helper()
	_, err := u.st.Q.InsertSentImages(u.ctx, db.InsertSentImagesParams{Key: u.th.id + "/" + key, ThreadID: u.th.id, Proc: "old", Message: text, Refs: jsonList(refs), ImageRefs: jsonList(refs), CreatedAt: 1})
	require.NoError(u.t, err)
	require.NoError(u.t, u.st.Q.BindSentImages(u.ctx, db.BindSentImagesParams{Key: u.th.id + "/" + key, QueueID: "s1", Hashes: jsonList(sums), Refs: jsonList(refs)}))
}

func (u *unreadScene) redact(refs ...string) {
	u.t.Helper()
	_, err := u.setWithheld(u.th.id, false, refs, []string{"m1"})
	require.NoError(u.t, err)
}

// start 执行一次启动，返回 orbd 收到的请求。
func (u *unreadScene) start() (methods []string) {
	u.t.Helper()
	u.s.startAgent(u.ctx, u.th.id)
	for {
		select {
		case c := <-u.o.reqCh:
			m := c.method
			var p apigen.LinkCtlSessionUnreadParams
			if m == "session.unread" && json.Unmarshal(c.params, &p) == nil && len(p.Edits) > 0 {
				m += "+改"
			}
			methods = append(methods, m)
		case <-time.After(100 * time.Millisecond):
			return methods
		}
	}
}

func block(ids ...string) string {
	var d []DeliveredAttachment
	for _, id := range ids {
		d = append(d, DeliveredAttachment{ID: id, Path: "/home/user/.oryn/attachments/T/" + id + "/f.png", Mime: "image/png", Size: 1})
	}
	return attachmentBlock(d)
}

func unreadMsg(id, text string, images ...string) apigen.LinkCtlUnreadMessage {
	return apigen.LinkCtlUnreadMessage{File: "s.jsonl", EntryID: id, Text: text, Images: append([]string{}, images...)}
}

// 启动 agent 之前就从会话里去掉：图、附件路径都不留，正文与无关图在原处；别的消息不动。改完认得出这条已经送达。
func TestUnreadSessionCleanedBeforeStart(t *testing.T) {
	look := "look." + block(attShot, attCat)
	u := newUnreadScene(t, unreadMsg("u1", look, "h-red", "h-green"), unreadMsg("u2", "other"+block(attCat), "h-green"))
	u.sent("k1", strings.TrimSpace(look), []string{attShot, attCat}, []string{"h-red", "h-green"})
	u.sent("k2", strings.TrimSpace("other"+block(attCat)), []string{attCat}, []string{"h-green"})
	other := u.now()[1]
	u.redact(attShot)
	assert.Equal(t, []string{"session.unread", "session.unread+改", "agent.start"}, u.start())
	got := u.now()
	assert.Equal(t, []string{"h-green"}, got[0].Images)
	assert.True(t, strings.HasPrefix(got[0].Text, "look."), got[0].Text)
	assert.NotContains(t, got[0].Text, attShot+"/")
	assert.Contains(t, got[0].Text, attCat)
	assert.Contains(t, got[0].Text, "[Oryn: ")
	assert.Equal(t, other, got[1])
	sent, err := u.s.sentMessages(u.ctx, u.th.id)
	require.NoError(t, err)
	require.Len(t, sent, 1, "改过的那条已经了结，不再报成没撤回")
	assert.Equal(t, u.th.id+"/k2", sent[0].Key)
}

// 没打过码、打码的图不在里面时只看不改；连不可发送的记录都没有就不问。
func TestUnreadSessionLeftAlone(t *testing.T) {
	look := "look." + block(attCat)
	u := newUnreadScene(t, unreadMsg("u1", look, "h-green"))
	u.sent("k1", strings.TrimSpace(look), []string{attCat}, []string{"h-green"})
	assert.Equal(t, []string{"agent.start"}, u.start())
	u.redact(attShot)
	was := u.now()
	assert.Equal(t, []string{"session.unread", "agent.start"}, u.start())
	assert.Equal(t, was, u.now())
}

// 没有登记可对：附件块说得出每张图时照它认，说不出就都去掉。
func TestUnreadSessionWithoutRecord(t *testing.T) {
	u := newUnreadScene(t,
		unreadMsg("u1", "listed"+block(attCat), "h-green"),
		unreadMsg("u2", "unknown", "h-x"),
		unreadMsg("u3", "both"+block(attShot, attCat), "h-red", "h-green"))
	u.redact(attShot)
	u.start()
	got := u.now()
	assert.Equal(t, []string{"h-green"}, got[0].Images)
	assert.Empty(t, got[1].Images)
	assert.Empty(t, got[2].Images, "分不清哪张是哪张")
	assert.Contains(t, got[2].Text, attCat, "无关的文件照旧列着")
	assert.NotContains(t, got[2].Text, attShot+"/")
}

// 核对不了就不启动：读不了、改不了会话，或环境里的 orbd 太旧、又有不知下落的打码图片。没有这样的图时旧 orbd 照常启动。
func TestUnreadSessionUncheckedDoesNotStart(t *testing.T) {
	look := "look." + block(attShot)
	setup := func(t *testing.T) *unreadScene {
		u := newUnreadScene(t, unreadMsg("u1", look, "h-red"))
		u.sent("k1", strings.TrimSpace(look), []string{attShot}, []string{"h-red"})
		return u
	}
	t.Run("改不了", func(t *testing.T) {
		u := setup(t)
		u.redact(attShot)
		list := u.o.unread
		u.o.unread = func(p apigen.LinkCtlSessionUnreadParams) (apigen.LinkCtlSessionUnreadResult, error) {
			if len(p.Edits) > 0 {
				return apigen.LinkCtlSessionUnreadResult{}, &link.CtlError{Code: "failed", Message: "disk"}
			}
			return list(p)
		}
		assert.NotContains(t, u.start(), "agent.start")
		sent, err := u.s.sentMessages(u.ctx, u.th.id)
		require.NoError(t, err)
		assert.Len(t, sent, 1, "没改成，登记留着")
	})
	t.Run("旧 orbd", func(t *testing.T) {
		u := setup(t)
		u.o.features[orbs.FeatureSessionUnread] = false
		assert.Equal(t, []string{"agent.start"}, u.start())
		u.redact(attShot)
		assert.Empty(t, u.start())
	})
	t.Run("agent 还在", func(t *testing.T) { // 上一个控制面留下的：agent.start 只是接上它
		u := setup(t)
		u.redact(attShot)
		list := u.o.unread
		u.o.unread = func(p apigen.LinkCtlSessionUnreadParams) (apigen.LinkCtlSessionUnreadResult, error) {
			if len(p.Edits) > 0 {
				return apigen.LinkCtlSessionUnreadResult{}, &link.CtlError{Code: link.CodeBusy, Message: "the agent is running"}
			}
			return list(p)
		}
		assert.Contains(t, u.start(), "agent.start")
	})
}

// 没经过启动那一步的 agent（环境自己重启的），就绪后先查：有要去掉的就停掉重来，排着的命令不放行；改好了就不再停。
func TestUnreadSessionRecheckedWhenReady(t *testing.T) {
	look := "look." + block(attShot, attCat)
	u := newUnreadScene(t, unreadMsg("u1", look, "h-red", "h-green"))
	u.sent("k1", strings.TrimSpace(look), []string{attShot, attCat}, []string{"h-red", "h-green"})
	a := fakeAgent(16)
	attach(u.th, a, apigen.AgentStatusReady)
	require.NoError(t, u.st.Q.InsertAttachment(u.ctx, db.InsertAttachmentParams{ID: attNotes, ThreadID: &u.th.id, Name: "n", Mime: "text/plain", CreatedAt: 1}))
	u.redact(attShot)
	require.Eventually(t, func() bool {
		select {
		case c := <-u.o.reqCh:
			return c.method == "agent.stop"
		default:
			return false
		}
	}, 5*time.Second, time.Millisecond, "空闲时打码：停掉 agent 再改会话")
	assert.Equal(t, []string{"h-red", "h-green"}, u.now()[0].Images, "agent 还在时不碰会话文件")
	for _, m := range u.start() {
		assert.NotEqual(t, "agent.stop", m)
	}
	assert.Equal(t, []string{"h-green"}, u.now()[0].Images)
}
