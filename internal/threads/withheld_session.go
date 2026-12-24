package threads

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 写进了会话、模型却没读过的消息（T28）。agent 被中断时（宿主断线、停机、换模型），omp 会把排着的消息接着投进新的一轮：会话里有了
// 它，模型还没来得及读，下一个进程续上会话时才连同历史一起交出去。排队区里已经撤不到它，所以在启动 agent 之前核对会话：有不可发送的
// 图片就从会话文件里去掉，正文与其余附件留在原处、照旧只有一份，说明少了什么。核对不了时不启动。
//
// orbd 自己重启的 agent、上一个控制面留下的 agent 没经过这一步：就绪后先查，有要去掉的就停掉、改完再启动。空闲时才打的码也一样。

// sessionCheckTimeout 是核对与改写会话的时限：会话文件可能有几百 MB。
const sessionCheckTimeout = 2 * time.Minute

var errSessionUnchecked = errors.New("an image you redacted may still be in this conversation, and the environment runs an older Oryn daemon that can't check it; stop and wake the environment, then try again")

// unreadEdit 是一条要改写的消息：key 是它在 sent_images 里的登记（认不出时为空），note 是写进消息的说明。
type unreadEdit struct {
	apigen.LinkCtlSessionEdit
	key, note string
	was       string // 原来的正文
}

// cleanSession 在启动 agent 之前去掉会话里没读过的、不可发送的图片。
func (s *Service) cleanSession(ctx context.Context, ctl *link.Ctl, t *thread, orbID string) error {
	if !s.hasRedactions(ctx, t.id) {
		return nil
	}
	if !s.orbs.HasFeature(orbID, orbs.FeatureSessionUnread) {
		return s.uncheckedSession(ctx, t)
	}
	ctx, cancel := context.WithTimeout(ctx, sessionCheckTimeout)
	defer cancel()
	edits, err := s.unreadEdits(ctx, ctl, t, false)
	if err != nil || len(edits) == 0 {
		return err
	}
	params := apigen.LinkCtlSessionUnreadParams{ThreadID: t.id, SessionDir: &t.sessionDir}
	list := make([]apigen.LinkCtlSessionEdit, len(edits))
	for i, e := range edits {
		list[i] = e.LinkCtlSessionEdit
		// 先记下改写之后的正文：消息落库按它在会话里认出这条，认不出会当成没送达、退回输入框
		if err := s.rehashSend(ctx, t, e.key, e.Text); err != nil {
			return err
		}
	}
	params.Edits = list
	if err := ctl.Call(ctx, "session.unread", params, nil); err != nil {
		for _, e := range edits {
			err = errors.Join(err, s.rehashSend(context.WithoutCancel(ctx), t, e.key, e.was))
		}
		if ce := (*link.CtlError)(nil); errors.As(err, &ce) && ce.Code == link.CodeBusy {
			return nil // 上一个控制面留下的 agent 还在：agent.start 只是接上它，就绪后再查（recheckSession）
		}
		return err
	}
	for _, e := range edits {
		if e.key != "" {
			s.forgetSent(ctx, t.id, e.key)
		}
		s.warnOwner(t.id, e.note)
	}
	slog.Info("threads: 去掉了会话里没读过的、不可发送的图片", "thread", t.id, "messages", len(edits))
	return nil
}

// uncheckedSession 处理不认识 session.unread 的旧 orbd：有不可发送的图片交给过 agent、又不知道下落的，不启动。
func (s *Service) uncheckedSession(ctx context.Context, t *thread) error {
	sent, err := s.sentMessages(ctx, t.id)
	if err != nil {
		return err
	}
	var refs []string
	for _, m := range sent {
		if m.Taken == 0 {
			refs = append(refs, m.refs...)
		}
	}
	held, err := s.st.Q.ListWithheldAmong(ctx, refs)
	if err == nil && len(held) > 0 {
		err = errSessionUnchecked
	}
	return err
}

func (s *Service) rehashSend(ctx context.Context, t *thread, key, text string) error {
	send, ok := strings.CutPrefix(key, t.id+"/")
	if !ok {
		return nil
	}
	sha := textSha(strings.TrimSpace(text))
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := s.st.Q.RehashThreadSend(ctx, db.RehashThreadSendParams{Sha: sha, ThreadID: t.id, Key: send}); err != nil {
		return err
	}
	for _, r := range t.sends {
		if r.key == send {
			r.sha = sha
		}
	}
	return nil
}

// unreadEdits 列出会话里没读过的消息，给出其中带着不可发送的图片的该怎么改。live 为真表示 agent 可能正在读：现在这个进程和子 agent 收下的不算。
func (s *Service) unreadEdits(ctx context.Context, ctl *link.Ctl, t *thread, live bool) ([]unreadEdit, error) {
	var res apigen.LinkCtlSessionUnreadResult
	if err := ctl.Call(ctx, "session.unread", apigen.LinkCtlSessionUnreadParams{ThreadID: t.id, SessionDir: &t.sessionDir}, &res); err != nil {
		return nil, err
	}
	if len(res.Messages) == 0 {
		return nil, nil
	}
	sent, err := s.sentMessages(ctx, t.id)
	if err != nil {
		return nil, err
	}
	steers, err := s.st.Q.ListUnrevokedSubagentSteers(ctx, t.id)
	if err != nil {
		return nil, err
	}
	for _, r := range steers {
		m := sentMessage{SentImage: db.SentImage{Message: strings.TrimSpace(r.Message), Agent: r.SubagentID}, refs: steerRefs(r)}
		_ = json.Unmarshal([]byte(r.ImageRefs), &m.imageRefs)
		sent = append(sent, m)
	}
	t.mu.Lock()
	proc := t.rxProc
	t.mu.Unlock()
	var out []unreadEdit
	for _, m := range res.Messages {
		from := sentAs(sent, m)
		if live && slices.ContainsFunc(from, func(f sentMessage) bool { return f.Agent != "" || f.Proc == proc }) {
			continue
		}
		e, err := s.unreadEdit(ctx, t.id, m, from)
		if err != nil {
			return nil, err
		}
		if e != nil {
			out = append(out, *e)
		}
	}
	return out, nil
}

// sentAs 是会话里的这条消息可能对应的登记。结果已定的登记只留着正文开头。
func sentAs(sent []sentMessage, m apigen.LinkCtlUnreadMessage) []sentMessage {
	text := strings.TrimSpace(m.Text)
	brief := messagePreview(text)
	from := slices.DeleteFunc(slices.Clone(sent), func(c sentMessage) bool {
		return c.Message != text && c.Message != brief || len(c.imageRefs) != len(m.Images)
	})
	if same := slices.DeleteFunc(slices.Clone(from), func(c sentMessage) bool { return len(c.hashes) == 0 || !slices.Equal(c.hashes, m.Images) }); len(same) > 0 {
		return same
	}
	return slices.DeleteFunc(from, func(c sentMessage) bool { return len(c.hashes) > 0 && len(m.Images) > 0 })
}

func (s *Service) unreadEdit(ctx context.Context, threadID string, m apigen.LinkCtlUnreadMessage, from []sentMessage) (*unreadEdit, error) {
	files := blockRefs(m.Text)
	images := make([]string, len(m.Images))
	key, matched := "", len(m.Images) == 0
	if len(from) > 0 && !slices.ContainsFunc(from, func(c sentMessage) bool {
		return c.ImageRefs != from[0].ImageRefs && !slices.Equal(c.imageRefs, from[0].imageRefs)
	}) {
		key, matched = from[0].Key, true
		copy(images, from[0].imageRefs)
	}
	for i, ref := range images { // 直接在聊天里给图片打的码按内容记
		if ref == "" && m.Images[i] != "" {
			chat, err := s.chatImageRef(ctx, threadID, m.Images[i])
			if err != nil {
				return nil, err
			}
			images[i] = chat
		}
	}
	held, err := s.st.Q.ListWithheldAmong(ctx, slices.Concat(files, known(images)))
	if err != nil {
		return nil, err
	}
	// 没有登记可对：附件块列出了每张图片的来源、又都可以发送时照旧，否则分不清内联的是哪一份
	unknown := !matched && (len(files) < len(images) || slices.ContainsFunc(files, func(r string) bool { return slices.Contains(held, r) }))
	if len(held) == 0 && !unknown {
		return nil, nil
	}
	type image struct {
		Ref string `json:"orynRef"`
		N   int    `json:"n"`
	}
	in := make([]image, len(images))
	for i, ref := range images {
		in[i] = image{ref, i}
	}
	frame, err := json.Marshal(map[string]any{"message": m.Text, "images": in})
	if err != nil {
		return nil, err
	}
	frame, note := s.stripHeld(ctx, frame, held, unknown)
	var left struct {
		Message string  `json:"message"`
		Images  []image `json:"images"`
	}
	if err := json.Unmarshal(frame, &left); err != nil {
		return nil, err
	}
	e := unreadEdit{LinkCtlSessionEdit: apigen.LinkCtlSessionEdit{File: m.File, EntryID: m.EntryID, Text: left.Message, Images: []int{}}, key: key, note: note, was: m.Text}
	for _, img := range left.Images {
		e.Images = append(e.Images, img.N)
	}
	return &e, nil
}

// recheckSession 在 agent 就绪后、以及空闲时打了码之后，核对会话里没读过的消息；有要去掉的图片时停掉 agent，下次启动前改（cleanSession）。
// 返回真表示正在停：这一次就绪不要放行命令。
func (s *Service) recheckSession(ctx context.Context, t *thread) bool {
	t.mu.Lock()
	orbID, live := t.orbID, !t.settled || t.unsynced
	t.mu.Unlock()
	ctl, ok := s.orbs.Ctl(orbID)
	if !ok || !s.orbs.HasFeature(orbID, orbs.FeatureSessionUnread) || !s.hasRedactions(ctx, t.id) {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, recallFirstTimeout)
	defer cancel()
	edits, err := s.unreadEdits(ctx, ctl, t, live)
	if err != nil {
		slog.Warn("threads: 核对会话里没读过的消息失败", "thread", t.id, "err", err)
		return false
	}
	if len(edits) == 0 {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.agentReady() || t.stopping || t.orbID != orbID {
		return t.stopping
	}
	slog.Info("threads: 会话里有没读过的、不可发送的图片，停掉 agent 再改", "thread", t.id)
	s.stopForRefreshLocked(t)
	return true
}
