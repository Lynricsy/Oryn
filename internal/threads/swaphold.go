package threads

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/Lynricsy/Oryn/internal/omprpc"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 搬迁期间的暂持输入（M37 热换；M39 恢复复用）。线程所在 orb 有未结束的搬迁（swap_ops）时：
//   - 消息类命令（heldCommands，含带附件的同类）与自动化投递（Deliver）不下发到 agent，按受理顺序追加进
//     threads.startup_frames（帧上带 orynHeld: true，连同 orynTag / orynAttachments），内存里挂在 t.swapHeld；
//     它们不进 t.queue，不挡静止闸门；
//   - steer、abort 与只读查询照常放行（steer 只作用于当前回合，abort 让静止来得更快）；
//   - 其余改变 agent 状态的命令返回 orb_swapping。
//
// 搬迁结束时把暂持帧放出（releaseHeldLocked：改绑后由新 orb 上的 agent 接收；returnHeldLocked：失败或取消，回到原 orb）：
// 库里的 orynHeld 改为 false（「已放出」），startup_after 记为当时的主会话消息数。已放出的帧每得到一次 agent 确认就从
// startup_frames 移除它及之前的帧（advanceHeldLocked）。控制面重启后 pendingStartup 按标记分三类处理：
//   - 无标记：建线程 / 助手路径的首批命令，规则不变（含 prompt 且主会话已有消息 → 已送达，整批丢弃）；
//   - 已放出：含消息帧且消息数 > startup_after → 第一条消息（及其前的帧）已送达，丢弃它并把 startup_after 推进到当前值；
//     其余照常排队；
//   - 暂持中：从未下发过，一律保留；搬迁仍未结束时回到 t.swapHeld，否则立即放出。
// 暂持中的帧不按消息数判断：搬迁受理时线程可能仍在回合中，之后入库的消息不说明暂持的输入已送达。

// CodeOrbSwapping 是线程所在 orb 正在搬迁时拒绝命令的错误码（HTTP 409）。
const CodeOrbSwapping = "orb_swapping"

// orynHeldKey 是暂持帧在 threads.startup_frames 里的 Oryn 扩展字段：true = 暂持中（从未下发），false = 已放出。
// 下发前删除，omp 看不到它。
const orynHeldKey = "orynHeld"

// heldCommands 是搬迁期间暂持的命令（消息命令中会开启或排入回合的那些）。
var heldCommands = map[string]bool{"prompt": true, "follow_up": true, "abort_and_prompt": true}

// swapPassCommands 是搬迁期间照常下发的非只读命令。
var swapPassCommands = map[string]bool{"steer": true, "abort": true}

// heldCmd 是一条暂持的命令：frame 是持久化形态（不带 id，带 orynHeld: true）；p 是发起方的未决命令
// （应答回调、来源、改稿标记），控制面重启后从库里恢复的为 nil。
type heldCmd struct {
	frame json.RawMessage
	p     *pendingCmd
}

// frameHold 是持久化输入帧的暂持状态。
type frameHold int

const (
	holdNone     frameHold = iota // 首批命令（无标记）
	holdPending                   // 暂持中
	holdReleased                  // 已放出
)

func holdOf(f json.RawMessage) frameHold {
	var m map[string]json.RawMessage
	if json.Unmarshal(f, &m) != nil {
		return holdNone
	}
	switch string(m[orynHeldKey]) {
	case "true":
		return holdPending
	case "false":
		return holdReleased
	}
	return holdNone
}

// setFrameKeys 在帧上写入（v 非 nil）或删除（v 为 nil）扩展字段。
func setFrameKeys(f json.RawMessage, kv map[string]any) (json.RawMessage, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(f, &m); err != nil {
		return nil, err
	}
	for k, v := range kv {
		if v == nil {
			delete(m, k)
			continue
		}
		b, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		m[k] = b
	}
	return json.Marshal(m)
}

// withHold 返回 f 标为暂持中（pending）或已放出的副本；f 不是 JSON 对象时原样返回。
func withHold(f json.RawMessage, pending bool) json.RawMessage {
	out, err := setFrameKeys(f, map[string]any{orynHeldKey: pending})
	if err != nil {
		return f
	}
	return out
}

// sameFrame 按紧凑形式比较两帧（库里的帧经 json.Marshal 紧凑过）。
func sameFrame(a, b json.RawMessage) bool {
	var ca, cb bytes.Buffer
	if json.Compact(&ca, a) != nil || json.Compact(&cb, b) != nil {
		return bytes.Equal(a, b)
	}
	return bytes.Equal(ca.Bytes(), cb.Bytes())
}

// decodeStartup 解析 threads.startup_frames；无法解析时记录并按空处理。
func decodeStartup(threadID string, b []byte) []json.RawMessage {
	if len(b) == 0 {
		return nil
	}
	var frames []json.RawMessage
	if err := json.Unmarshal(b, &frames); err != nil {
		slog.Warn("threads: 无法解析首批命令，丢弃", "thread", threadID, "err", err)
		return nil
	}
	return frames
}

// encodeStartup 是 decodeStartup 的逆；没有帧时为 nil（清空列）。
func encodeStartup(frames []json.RawMessage) []byte {
	if len(frames) == 0 {
		return nil
	}
	b, _ := json.Marshal(frames)
	return b
}

// firstMessage 返回 frames 里第一条会开启或排入回合的消息帧的下标，没有时为 -1。
func firstMessage(frames []json.RawMessage) int {
	for i, f := range frames {
		if typ, _, ok := frameHeader(f); ok && heldCommands[typ] {
			return i
		}
	}
	return -1
}

// orbSwapping 报告 orb 是否有未结束的搬迁（作为来源或目标）。
func (s *Service) orbSwapping(ctx context.Context, orbID string) (bool, error) {
	if orbID == "" {
		return false, nil
	}
	_, err := s.st.Q.GetActiveSwapOpByOrb(ctx, orbID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		return false, err
	}
	return true, nil
}

// swapGateLocked 判定搬迁期间的命令：hold 为真表示暂持；orb 没在搬迁或命令可放行时返回 (false, nil)。
// 在 t.mu 内判定：与 TryQuiesce 的提交互斥，静止闸门放行之后不会再有命令越过暂持下发到旧 orb。调用方持有 t.mu。
func (s *Service) swapGateLocked(ctx context.Context, t *thread, cmdType string) (hold bool, err error) {
	if passiveCommand(cmdType) || swapPassCommands[cmdType] {
		return false, nil
	}
	active, err := s.orbSwapping(ctx, t.orbID)
	if err != nil || !active {
		return false, err
	}
	if heldCommands[cmdType] {
		return true, nil
	}
	return false, errf(CodeOrbSwapping, cmdType+" is not available while this orb is being swapped; it will be accepted again once the swap finishes")
}

// writeStartupLocked 写回 startup_frames 与 startup_after。调用方持有 t.mu。
func (s *Service) writeStartupLocked(ctx context.Context, t *thread, frames []json.RawMessage, after int64) error {
	err := s.st.Q.SetThreadStartupHold(ctx, db.SetThreadStartupHoldParams{StartupFrames: encodeStartup(frames), StartupAfter: after, ID: t.id})
	if err != nil {
		slog.Warn("threads: 写入暂持输入失败", "thread", t.id, "err", err)
	}
	return err
}

// holdLocked 暂持一条消息命令：frame 不带 id（已取下 orynTag / orynAttachments），ids 是它的附件。
// 持久化形态追加进 startup_frames（该列为空时 startup_after 记为当前主会话消息数），p 挂在 t.swapHeld。调用方持有 t.mu。
func (s *Service) holdLocked(ctx context.Context, t *thread, frame json.RawMessage, ids []string, p *pendingCmd) error {
	if len(t.swapHeld) >= queueLimit {
		return errf("queue_full", fmt.Sprintf("thread command queue is full (%d)", queueLimit))
	}
	ext := map[string]any{orynHeldKey: true}
	if p.tag != "" {
		ext[orynTagKey] = p.tag
	}
	if len(ids) > 0 {
		ext[orynAttachmentsKey] = ids
	}
	persisted, err := setFrameKeys(frame, ext)
	if err != nil {
		return errf(RouteInvalidFrame, err.Error())
	}
	row, err := s.st.Q.GetThread(ctx, t.id)
	if err != nil {
		return err
	}
	frames := decodeStartup(t.id, row.StartupFrames)
	after := row.StartupAfter
	if len(frames) == 0 {
		if after, err = s.st.Q.CountThreadMessageEntries(ctx, t.id); err != nil {
			return err
		}
	}
	if err := s.writeStartupLocked(ctx, t, append(frames, persisted), after); err != nil {
		return err
	}
	t.swapHeld = append(t.swapHeld, &heldCmd{frame: persisted, p: p})
	return nil
}

// dropHeldLocked 撤回一条暂持中的命令（Deliver 的 cancel）：从 t.swapHeld 与 startup_frames 里删掉。调用方持有 t.mu。
func (s *Service) dropHeldLocked(t *thread, p *pendingCmd) bool {
	for i, h := range t.swapHeld {
		if h.p != p {
			continue
		}
		t.swapHeld = append(t.swapHeld[:i], t.swapHeld[i+1:]...)
		ctx := context.Background()
		if row, err := s.st.Q.GetThread(ctx, t.id); err == nil {
			frames := decodeStartup(t.id, row.StartupFrames)
			for j, f := range frames {
				if holdOf(f) == holdPending && sameFrame(f, h.frame) {
					_ = s.writeStartupLocked(ctx, t, append(frames[:j:j], frames[j+1:]...), row.StartupAfter)
					break
				}
			}
		}
		return true
	}
	return false
}

// releaseHeldLocked 放出全部暂持命令（改绑之后：线程已指向新 orb，由调用方随后重算状态并启动 agent；线程加载时搬迁已结束）：
// 库里改标为已放出并把 startup_after 记为当前消息数，然后按受理顺序排队，发起方的应答回调保留。调用方持有 t.mu。
func (s *Service) releaseHeldLocked(ctx context.Context, t *thread) {
	if len(t.swapHeld) == 0 {
		return
	}
	if row, err := s.st.Q.GetThread(ctx, t.id); err != nil {
		slog.Warn("threads: 读取暂持输入失败", "thread", t.id, "err", err)
	} else {
		frames := decodeStartup(t.id, row.StartupFrames)
		for i, f := range frames {
			if holdOf(f) == holdPending {
				frames[i] = withHold(f, false)
			}
		}
		n, err := s.st.Q.CountThreadMessageEntries(ctx, t.id)
		if err != nil {
			slog.Warn("threads: 读取消息数失败", "thread", t.id, "err", err)
			n = row.StartupAfter
		}
		_ = s.writeStartupLocked(ctx, t, frames, n)
	}
	held := t.swapHeld
	t.swapHeld = nil
	for _, h := range held {
		s.queueReleasedLocked(t, withHold(h.frame, false), h.p, false)
	}
}

// returnHeldLocked 把暂持命令放回线程现在的 orb（搬迁失败或取消，线程仍在原 orb）：同 releaseHeldLocked，
// 之后 agent 或 orb 未就绪时唤醒。调用方持有 t.mu。
func (s *Service) returnHeldLocked(ctx context.Context, t *thread) {
	if len(t.swapHeld) == 0 {
		return
	}
	s.releaseHeldLocked(ctx, t)
	s.recompute(ctx, t)
	st := s.orbState(t.orbID)
	if t.orbID == "" || t.stopping || orbGoingDown(st) || (t.agentReady() && !orbSuspended(st)) {
		return
	}
	if t.queueNeedsWake() || len(t.msgOrder) > 0 {
		s.wake(t.id, t.orbID)
	}
}

// queueReleasedLocked 排入一条已放出的暂持帧 f（持久化形态，orynHeld: false）。base 是发起方的未决命令（重启后恢复的为 nil）。
// agent 确认后 advanceHeldLocked 移除它；应答是「未送达」时（进程在命令到达前退出）应答回调随帧转给重排的命令，
// 排到队首等重启后的进程就绪再发（requeue）。按受理顺序排在已受理的消息之后。调用方持有 t.mu。
func (s *Service) queueReleasedLocked(t *thread, f json.RawMessage, base *pendingCmd, requeue bool) {
	typ, _, ok := frameHeader(f)
	if !ok {
		return
	}
	stripped, err := setFrameKeys(f, map[string]any{orynHeldKey: nil})
	if err != nil {
		return
	}
	tag, frame := takeTag(stripped)
	p := base
	if p == nil {
		p = &pendingCmd{}
		if tag != "" {
			p.origin = originAuto
		}
	}
	p.cmdType, p.tag, p.sent = typ, tag, false
	p.after = func(t *thread, env omprpc.Envelope, _ json.RawMessage) {
		if undelivered(env) {
			next := &pendingCmd{reply: p.reply, internal: p.internal, origin: p.origin, drafts: p.drafts}
			p.reply, p.internal, p.tag = nil, nil, ""
			s.queueReleasedLocked(t, f, next, true)
			return
		}
		s.advanceHeldLocked(t, f)
	}
	if ids, rest, err := takeAttachments(typ, frame); err == nil && len(ids) > 0 {
		// 暂持的消息没有可以同步报错的发起方：投递失败仍发送命令，message 末尾注明原因（同首条提示词）。
		if err := s.startDeliveryLocked(t, rest, ids, p, true, requeue, s.cfg.ProvisionTimeout); err != nil {
			slog.Warn("threads: 暂持消息的附件投递未能开始", "thread", t.id, "err", err)
		}
		return
	}
	p.id = s.newCmdID()
	line, err := omprpc.SetID(append([]byte(nil), frame...), p.id)
	if err != nil {
		return
	}
	switch {
	case requeue:
		t.pending[p.id] = p
		t.queue = append([][]byte{line}, t.queue...)
	case len(t.msgOrder) > 0:
		sl, err := s.reserveMsgLocked(t, false)
		if err != nil {
			s.failCmd(t, p, err.Error())
			s.advanceHeldLocked(t, f)
			return
		}
		s.readyMsgLocked(t, sl, line, p)
	default:
		if err := s.enqueueLocked(t, line, p); err != nil {
			s.failCmd(t, p, err.Error())
			s.advanceHeldLocked(t, f)
		}
	}
}

// advanceHeldLocked 在已放出的帧 f 得到 agent 确认（或确定失败）后，把它及之前已送达的帧从 startup_frames 移除，
// 并把 startup_after 推进到当前主会话消息数：重启后不会重复下发前面的，也不会丢后面的。调用方持有 t.mu。
func (s *Service) advanceHeldLocked(t *thread, f json.RawMessage) {
	ctx := context.Background()
	row, err := s.st.Q.GetThread(ctx, t.id)
	if err != nil {
		return
	}
	frames := decodeStartup(t.id, row.StartupFrames)
	at := -1
	for i, g := range frames {
		if holdOf(g) == holdReleased && sameFrame(g, f) {
			at = i
			break
		}
	}
	if at < 0 {
		return
	}
	rest := make([]json.RawMessage, 0, len(frames)-at-1)
	for _, g := range frames[:at] {
		if holdOf(g) == holdPending { // 防御：暂持中的帧从未下发，不能随前缀移除
			rest = append(rest, g)
		}
	}
	rest = append(rest, frames[at+1:]...)
	n, err := s.st.Q.CountThreadMessageEntries(ctx, t.id)
	if err != nil {
		n = row.StartupAfter
	}
	_ = s.writeStartupLocked(ctx, t, rest, n)
}
