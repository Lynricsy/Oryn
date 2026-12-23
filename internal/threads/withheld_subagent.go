package threads

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/omprpc"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 主人给子 agent 的插话（steer_subagent）进的是子 agent 自己的队列，主会话的 get_queue 看不到。每条带附件或图片的插话写出时登记在
// subagent_steers（控制面重启后仍在），并带上自己的名字 orynKey。又有打码时：Core 能查子 agent 的队列就撤回、去掉不可发送的重发；
// 已经读到、子 agent 已结束、Core 不支持的，明确告诉主人发给了谁、收不回来。

const (
	steerKey = "orynKey"
	// 写出之后还没应答、队列里也没有的插话隔这么久再查，超过时限就当作收不回来。
	steerRecheckEvery = 500 * time.Millisecond
	steerSettleWindow = time.Minute
	steerAskTimeout   = 5 * time.Second
)

// noteSteerLocked 登记一条正要写出的插话，返回带着名字的帧。登记不上就不发：之后打码时会漏掉它。调用方持有 t.mu。
func (s *Service) noteSteerLocked(ctx context.Context, t *thread, frame []byte, refs, images []string, p *pendingCmd) ([]byte, error) {
	var h struct {
		SubagentID string `json:"subagentId"`
	}
	_ = json.Unmarshal(frame, &h)
	key := s.newCmdID()
	if images == nil {
		images = []string{}
	}
	r, _ := json.Marshal(refs)
	im, _ := json.Marshal(images)
	if err := s.st.Q.InsertSubagentSteer(ctx, db.InsertSubagentSteerParams{Key: key, ThreadID: t.id, SubagentID: h.SubagentID,
		Message: frameText(frame), Refs: string(r), ImageRefs: string(im), CreatedAt: s.now()}); err != nil {
		return nil, err
	}
	if p != nil {
		p.steerKey = key
	}
	return setFrameKeys(frame, map[string]any{steerKey: key})
}

type steerRecord struct {
	db.SubagentSteer
	refs, images []string
}

// heldSteers 是还没处理、带着不可发送版本的插话。
func (s *Service) heldSteers(ctx context.Context, threadID string) (out []steerRecord, held []string, err error) {
	rows, err := s.st.Q.ListOpenSubagentSteers(ctx, threadID)
	if err != nil || len(rows) == 0 {
		return nil, nil, err
	}
	var all []string
	recs := make([]steerRecord, len(rows))
	for i, r := range rows {
		recs[i].SubagentSteer = r
		_ = json.Unmarshal([]byte(r.Refs), &recs[i].refs)
		_ = json.Unmarshal([]byte(r.ImageRefs), &recs[i].images)
		all = append(all, recs[i].refs...)
	}
	held, err = s.st.Q.ListWithheldAmong(ctx, all)
	if err != nil {
		return nil, nil, err
	}
	for _, r := range recs {
		if slices.ContainsFunc(r.refs, func(x string) bool { return slices.Contains(held, x) }) {
			out = append(out, r)
		}
	}
	return out, held, nil
}

type steerQueued struct {
	coreQueued
	Key string `json:"orynKey"`
}

// recallSteers 撤回子 agent 还没读到的插话。调用方持有 t.recallMu。
func (s *Service) recallSteers(ctx context.Context, t *thread, ready bool) {
	recs, held, err := s.heldSteers(ctx, t.id)
	if err != nil {
		slog.Warn("threads: 重新判定给子 agent 的插话失败", "thread", t.id, "err", err)
		return
	}
	queues := map[string]map[string]coreQueued{}
	waiting := false
	for _, r := range recs {
		mine := slices.DeleteFunc(slices.Clone(held), func(x string) bool { return !slices.Contains(r.refs, x) })
		q, asked := queues[r.SubagentID]
		if !asked && ready { // agent 不在时子 agent 也不在了
			q = s.steerQueue(ctx, t, r.SubagentID)
			queues[r.SubagentID] = q
		}
		if e, ok := q[r.Key]; ok && s.withdrawSteer(ctx, t, r, e.ID) {
			s.resendSteer(ctx, t, r, e, mine)
			continue
		} else if !ok && ready && s.steerUnanswered(t, r.Key) && s.now()-r.CreatedAt < steerSettleWindow.Milliseconds() {
			waiting = true // 还没进子 agent 的队列（在处理图片）
			continue
		}
		t.mu.Lock()
		s.revokeDelivered(t.id, t.orbID, mine)
		t.mu.Unlock()
		s.warnOwner(t.id, s.steerNotice(ctx, r, mine))
		if err := s.st.Q.SettleSubagentSteer(ctx, r.Key); err != nil {
			slog.Warn("threads: 记录给子 agent 的插话失败", "thread", t.id, "err", err)
		}
	}
	if waiting {
		s.go_(func(ctx context.Context) {
			select {
			case <-ctx.Done():
			case <-time.After(steerRecheckEvery):
				s.recallWithheld(t.id)
			}
		})
	}
}

func (s *Service) steerNotice(ctx context.Context, r steerRecord, held []string) string {
	names := make([]string, len(held))
	for i, ref := range held {
		names[i] = s.heldName(ctx, ref)
	}
	return fmt.Sprintf("already sent to subagent %s and cannot be taken back: %s", r.SubagentID, strings.Join(names, ", "))
}

// steerUnanswered 报告这条插话写出之后是否还没有应答。
func (s *Service) steerUnanswered(t *thread, key string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, p := range t.pending {
		if p.steerKey == key {
			return true
		}
	}
	return false
}

// onSteerAnswered 处理一条插话的应答：没被受理的不会被读到，删掉登记；受理途中又打了码的现在撤回。调用方持有 t.mu。
func (s *Service) onSteerAnswered(ctx context.Context, t *thread, key string, ok bool) {
	if !ok {
		if err := s.st.Q.DeleteSubagentSteer(ctx, key); err != nil {
			slog.Warn("threads: 删除没受理的插话记录失败", "thread", t.id, "err", err)
		}
		return
	}
	s.go_(func(ctx context.Context) {
		t.recallMu.Lock()
		defer t.recallMu.Unlock()
		s.recallSteers(ctx, t, true)
	})
}

// steerQueue 是子 agent 还没读到的插话，按名字；问不到（Core 不支持、它已经结束）时为空。
func (s *Service) steerQueue(ctx context.Context, t *thread, subagentID string) map[string]coreQueued {
	frame, _ := json.Marshal(map[string]string{"type": "get_subagent_queue", "subagentId": subagentID})
	data, err := s.ask(ctx, t, frame)
	if err != nil {
		slog.Info("threads: 读不到子 agent 的队列", "thread", t.id, "subagent", subagentID, "err", err)
		return nil
	}
	var q struct {
		Steering []steerQueued `json:"steering"`
		FollowUp []steerQueued `json:"followUp"`
	}
	_ = json.Unmarshal(data, &q)
	out := map[string]coreQueued{}
	for _, e := range slices.Concat(q.Steering, q.FollowUp) {
		if e.Key != "" {
			out[e.Key] = e.coreQueued
		}
	}
	return out
}

func (s *Service) withdrawSteer(ctx context.Context, t *thread, r steerRecord, queueID string) bool {
	frame, _ := json.Marshal(map[string]string{"type": "subagent_queue_remove", "subagentId": r.SubagentID, "queueId": queueID})
	data, err := s.ask(ctx, t, frame)
	if err != nil {
		slog.Warn("threads: 给子 agent 的插话没能撤回", "thread", t.id, "subagent", r.SubagentID, "err", err)
		return false
	}
	var d struct {
		Status string `json:"status"`
	}
	_ = json.Unmarshal(data, &d)
	return d.Status == "removed"
}

// ask 问 Core 一次，应答丢失时原样再问：查询与按 id 撤回重复执行结果相同。每次只等一小会儿，子 agent 随时会读到。
func (s *Service) ask(ctx context.Context, t *thread, frame []byte) (data json.RawMessage, err error) {
	for range 3 {
		cctx, cancel := context.WithTimeout(ctx, steerAskTimeout)
		_, data, err = s.call(cctx, t, frame)
		cancel()
		var e *Error
		if !errors.As(err, &e) || e.Code != "timeout" {
			break
		}
	}
	return data, err
}

// resendSteer 把撤回的插话去掉不可发送的内容后重新发给同一个子 agent。
func (s *Service) resendSteer(ctx context.Context, t *thread, r steerRecord, e coreQueued, held []string) {
	m := map[string]any{"type": "steer_subagent", "subagentId": r.SubagentID, "message": r.Message}
	unclear := len(e.Images) != len(r.images)
	if len(e.Images) > 0 {
		imgs := make([]map[string]json.RawMessage, 0, len(e.Images))
		for i, raw := range e.Images {
			var img map[string]json.RawMessage
			if json.Unmarshal(raw, &img) != nil {
				img = map[string]json.RawMessage{}
			}
			ref := ""
			if !unclear {
				ref = r.images[i]
			}
			img[imageRefKey], _ = json.Marshal(ref)
			imgs = append(imgs, img)
		}
		m["images"] = imgs
	}
	frame, _ := json.Marshal(m)
	out, note := s.stripHeld(ctx, frame, held, unclear)
	if err := s.st.Q.DeleteSubagentSteer(ctx, r.Key); err != nil {
		slog.Warn("threads: 删除撤回的插话记录失败", "thread", t.id, "err", err)
	}
	lost := func(reason string) {
		s.warnOwner(t.id, fmt.Sprintf("the message to subagent %s was withdrawn to remove an image but could not be sent again: %s", r.SubagentID, reason))
	}
	p := &pendingCmd{cmdType: "steer_subagent", unattended: true, reply: func(resp json.RawMessage) {
		if env, err := omprpc.ParseEnvelope(resp); err != nil || !env.OK() {
			lost(env.ErrorText())
		}
	}}
	t.mu.Lock()
	defer t.mu.Unlock()
	s.revokeDelivered(t.id, t.orbID, held)
	s.warnOwner(t.id, note)
	if err := s.enqueueLocked(t, out, p); err != nil {
		lost(err.Error())
	}
}
