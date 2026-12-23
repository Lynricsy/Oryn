package threads

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/omprpc"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 搬迁期间的暂持输入（M37 热换；M39 恢复复用）。线程所在 orb 有未结束的搬迁（swap_ops）时：
//   - 消息类命令（heldCommands，含带附件的同类）与自动化投递（Deliver）不下发到 agent，按受理顺序追加进
//     threads.startup_frames（帧上带 orynHeld: true、唯一的 orynHoldId，连同 orynTag / orynAttachments），内存里挂在
//     t.swapHeld；它们不进 t.queue，不挡静止闸门；
//   - steer、abort 与只读查询照常放行（steer 只作用于当前回合，abort 让静止来得更快）；
//   - 其余改变 agent 状态的命令返回 orb_swapping。
//
// 搬迁结束时把暂持帧放出（releaseHeldLocked：改绑后由新 orb 上的 agent 接收；returnHeldLocked：失败或取消，回到原 orb）：
// 库里的 orynHeld 改为 false（「已放出」）。送达只凭每一帧自己的持久化凭据判断，不看全线程的消息数：
//   - 写到 agent 流之前（dispatchLocked → markSentLocked）先在库里给这一帧记 orynSent{seq, sha}：seq 是当时的
//     threads.last_seq（条目锚点），sha 是实际下发的 message 文本的 sha256；
//   - 得到 agent 应答（advanceHeldLocked）：有 orynSent 的改记 orynAcked（墓碑，不再下发，只留作内容对应），没有的直接移除；
//     墓碑在它的条目入库、且不会被后面的帧误认时清掉（pruneTombstones）。
//
// 控制面重启后 pendingStartup 按标记处理：
//   - 无标记：建线程 / 助手路径的首批命令，规则不变（含 prompt 且主会话已有消息 → 已送达，整批丢弃）；
//   - 已放出、没有 orynSent：从未写到 agent 流，一律重发；
//   - 已放出、有 orynSent、没有应答：只有找到属于它的确凿证据才跳过——锚点之后主会话里有内容（sha）相同的 user 消息条目，
//     且同一内容按 startup_frames 的顺序一一对应（matchSent，墓碑同样参与对应）；找不到就去掉凭据重发。宁可重复，不能丢；
//   - 暂持中：从未下发过，一律保留；搬迁仍未结束时回到 t.swapHeld，否则立即放出。
// threads.startup_after 只在 holdLocked 记下暂持开始时的消息数，送达判定不再使用它。

// CodeOrbSwapping 是线程所在 orb 正在搬迁时拒绝命令的错误码（HTTP 409）。
const CodeOrbSwapping = "orb_swapping"

// 暂持帧在 threads.startup_frames 里的 Oryn 扩展字段（下发前全部删除，omp 看不到）：
//   - orynHeld：true = 暂持中（从未下发），false = 已放出；
//   - orynHoldId：holdLocked 分配的唯一 id，用来在库里定位这一帧（内容相同的两条也能区分）；
//   - orynSent：写到 agent 流之前记下的投递凭据（sentMark）；
//   - orynAcked：true = 已得到 agent 应答（墓碑：不再下发，只参与内容对应）。
const (
	orynHeldKey   = "orynHeld"
	orynHoldIDKey = "orynHoldId"
	orynSentKey   = "orynSent"
	orynAckedKey  = "orynAcked"
)

// sentMark 是一帧写到 agent 流之前持久化的投递凭据：Seq 是当时的 threads.last_seq（这一帧的条目只会出现在它之后），
// Sha 是实际下发的 message 文本（含附件块、改稿块）的 sha256（十六进制）。
type sentMark struct {
	Seq int64  `json:"seq"`
	Sha string `json:"sha"`
}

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

// heldMeta 是持久化帧上的暂持标记。
type heldMeta struct {
	hold  frameHold
	id    string
	sent  *sentMark
	acked bool
}

func metaOf(f json.RawMessage) heldMeta {
	var m struct {
		Held  *bool     `json:"orynHeld"`
		ID    string    `json:"orynHoldId"`
		Sent  *sentMark `json:"orynSent"`
		Acked bool      `json:"orynAcked"`
	}
	if json.Unmarshal(f, &m) != nil || m.Held == nil {
		return heldMeta{}
	}
	h := heldMeta{hold: holdReleased, id: m.ID, sent: m.Sent, acked: m.Acked}
	if *m.Held {
		h.hold = holdPending
	}
	return h
}

func holdOf(f json.RawMessage) frameHold { return metaOf(f).hold }

// heldIndex 返回 frames 里 orynHoldId 为 id 的暂持帧下标，没有时为 -1。
func heldIndex(frames []json.RawMessage, id string) int {
	if id == "" {
		return -1
	}
	for i, f := range frames {
		if m := metaOf(f); m.hold != holdNone && m.id == id {
			return i
		}
	}
	return -1
}

// stripHeldKeys 删掉帧上的全部暂持扩展字段（下发前）。
func stripHeldKeys(f json.RawMessage) (json.RawMessage, error) {
	return setFrameKeys(f, map[string]any{orynHeldKey: nil, orynHoldIDKey: nil, orynSentKey: nil, orynAckedKey: nil})
}

// textSha 是 message 文本的 sha256（十六进制）。
func textSha(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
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

// mustSetKeys 同 setFrameKeys，f 不是 JSON 对象时原样返回。
func mustSetKeys(f json.RawMessage, kv map[string]any) json.RawMessage {
	out, err := setFrameKeys(f, kv)
	if err != nil {
		return f
	}
	return out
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
// 改绑事务提交（搬迁已是 done）到 rebound 交接内存路由（t.orbID）之间同样按搬迁中处理，见 rebindPendingLocked。
// M39 回收的删盘窗口（reclaimWindow）按「已保存」处理：消息类命令暂持，orb 的 deleted 事件到来、线程与 orb 解绑后
// 启动恢复（restoreHeldAfterDelete），其余命令回 workspace_saved。
func (s *Service) swapGateLocked(ctx context.Context, t *thread, cmdType string) (hold bool, err error) {
	if passiveCommand(cmdType) {
		return false, nil
	}
	row, err := s.st.Q.GetThread(ctx, t.id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		return false, err
	}
	if reclaimWindow(row, t.orbID) {
		if heldCommands[cmdType] {
			return true, nil
		}
		return false, errf(CodeWorkspaceSaved, cmdType+" is not available: this thread's workspace was saved; send a message to restore it")
	}
	if swapPassCommands[cmdType] {
		return false, nil
	}
	active, err := s.orbSwapping(ctx, t.orbID)
	if err != nil {
		return false, err
	}
	if !active {
		if active, err = s.rebindPendingLocked(ctx, t, row); err != nil || !active {
			return false, err
		}
	}
	if heldCommands[cmdType] {
		return true, nil
	}
	return false, errf(CodeOrbSwapping, cmdType+" is not available while this orb is being swapped; it will be accepted again once the swap finishes")
}

// reclaimWindow 报告线程行是否处在 M39 回收的删盘窗口：删盘事务（wsarchive commitCheck，与 orb 进入 deleting 同一
// 事务）已给线程挂上归档，但 orb 的 deleted 事件还没到，内存路由 orbID 仍是被删的 orb（库里 orb_id 要等 handleOrbEvent
// 处理 deleted 时才与内存一起置空）。workspace_archive_id 只由删盘事务写入，恢复改绑与释放归档时清掉，所以它非空而线程
// 仍指着 orbID（或已解绑）就只可能是这个窗口。窗口里 orb 正被删除，命令既不能下发也不能唤醒它。
func reclaimWindow(row db.Thread, orbID string) bool {
	return orbID != "" && row.WorkspaceArchiveID != nil && (row.OrbID == nil || *row.OrbID == orbID)
}

// rebindPendingLocked 报告线程是否处在「库已改绑、内存路由还没交接」的窗口：改绑事务提交后搬迁已是 done、
// GetActiveSwapOpByOrb 查不到，但 rebound 要等 Profile 在新 orb 上装载完才改 t.orbID，其间命令仍会按旧 orb 路由
// （发给旧 orb 的 agent 或唤醒旧 orb）。判定须同时满足：库里该线程（row）的 orb_id 与内存 t.orbID 不同，且一次已完成的
// 搬迁把它从 t.orbID 搬走了（ThreadSwappedAway）。只看后者不行：回滚完成后线程回到旧 orb，那条判定仍为真。
// 调用方持有 t.mu。
func (s *Service) rebindPendingLocked(ctx context.Context, t *thread, row db.Thread) (bool, error) {
	if row.OrbID != nil && *row.OrbID == t.orbID {
		return false, nil
	}
	return s.st.Q.ThreadSwappedAway(ctx, db.ThreadSwappedAwayParams{OrbID: t.orbID, ThreadID: t.id})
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
// 持久化形态（带唯一的 orynHoldId）追加进 startup_frames（该列为空时 startup_after 记为当前主会话消息数，只作记录），
// p 挂在 t.swapHeld。调用方持有 t.mu。
func (s *Service) holdLocked(ctx context.Context, t *thread, frame json.RawMessage, ids []string, p *pendingCmd) error {
	if len(t.swapHeld) >= queueLimit {
		return errf("queue_full", fmt.Sprintf("thread command queue is full (%d)", queueLimit))
	}
	ext := map[string]any{orynHeldKey: true, orynHoldIDKey: newHoldID()}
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

// newHoldID 是暂持帧的唯一 id。
func newHoldID() string { return ids.New("hld") }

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
			if j := heldIndex(frames, metaOf(h.frame).id); j >= 0 && holdOf(frames[j]) == holdPending {
				_ = s.writeStartupLocked(ctx, t, append(frames[:j:j], frames[j+1:]...), row.StartupAfter)
			}
		}
		return true
	}
	return false
}

// releaseHeldLocked 放出全部暂持命令（改绑之后：线程已指向新 orb，由调用方随后重算状态并启动 agent；线程加载时搬迁已结束）：
// 库里改标为已放出，然后按受理顺序排队，发起方的应答回调保留。调用方持有 t.mu。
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
		_ = s.writeStartupLocked(ctx, t, frames, row.StartupAfter)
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
// 写到 agent 流之前 markSentLocked 先持久化投递凭据；agent 应答后 advanceHeldLocked 结算它；应答是「未送达」时
// （进程在命令到达前退出）应答回调随帧转给重排的命令，排到队首等重启后的进程就绪再发（requeue，再次下发时凭据重写）。
// 按受理顺序排在已受理的消息之后。调用方持有 t.mu。
func (s *Service) queueReleasedLocked(t *thread, f json.RawMessage, base *pendingCmd, requeue bool) {
	typ, _, ok := frameHeader(f)
	if !ok {
		return
	}
	stripped, err := stripHeldKeys(f)
	if err != nil {
		return
	}
	holdID := metaOf(f).id
	tag, frame := takeTag(stripped)
	if typ == "abort_and_prompt" {
		if frame, err = asQueuedPrompt(frame); err != nil {
			return
		}
		typ = "prompt"
	}
	p := base
	if p == nil {
		p = &pendingCmd{}
		if tag != "" {
			p.origin = originAuto
		}
	}
	p.cmdType, p.tag, p.sent, p.stop = typ, tag, false, nil
	p.beforeSend = func(t *thread, line []byte) { s.markSentLocked(t, holdID, line) }
	p.after = func(t *thread, env omprpc.Envelope, _ json.RawMessage) {
		if undelivered(env) {
			next := &pendingCmd{reply: p.reply, internal: p.internal, origin: p.origin, drafts: p.drafts, composer: p.composer}
			p.reply, p.internal, p.tag = nil, nil, ""
			s.queueReleasedLocked(t, f, next, true)
			return
		}
		s.advanceHeldLocked(t, holdID)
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
			s.advanceHeldLocked(t, holdID)
			return
		}
		s.readyMsgLocked(t, sl, line, p)
	default:
		if err := s.enqueueLocked(t, line, p); err != nil {
			s.failCmd(t, p, err.Error())
			s.advanceHeldLocked(t, holdID)
		}
	}
}

// markSentLocked 在已放出的帧写到 agent 流之前持久化它的投递凭据（sentMark）：line 是实际下发的帧。
// 写库失败只记录：没有凭据的帧重启后一律重发（宁可重复）。调用方持有 t.mu。
func (s *Service) markSentLocked(t *thread, holdID string, line []byte) {
	var m struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(line, &m)
	ctx := context.Background()
	row, err := s.st.Q.GetThread(ctx, t.id)
	if err != nil {
		slog.Warn("threads: 记录暂持消息的投递凭据失败", "thread", t.id, "err", err)
		return
	}
	frames := decodeStartup(t.id, row.StartupFrames)
	i := heldIndex(frames, holdID)
	if i < 0 {
		return
	}
	frames[i] = mustSetKeys(frames[i], map[string]any{orynSentKey: sentMark{Seq: row.LastSeq, Sha: textSha(m.Message)}, orynAckedKey: nil})
	_ = s.writeStartupLocked(ctx, t, frames, row.StartupAfter)
}

// advanceHeldLocked 在已放出的帧得到 agent 应答（或确定失败）后结算它：写到过 agent 流的（有凭据）改记墓碑，留作后续帧的
// 内容对应，从未写出的直接移除；只动这一帧，其余帧各凭自己的凭据结算。随后清掉已可安全移除的墓碑。调用方持有 t.mu。
func (s *Service) advanceHeldLocked(t *thread, holdID string) {
	ctx := context.Background()
	row, err := s.st.Q.GetThread(ctx, t.id)
	if err != nil {
		return
	}
	frames := decodeStartup(t.id, row.StartupFrames)
	i := heldIndex(frames, holdID)
	if i < 0 {
		return
	}
	if metaOf(frames[i]).sent != nil {
		frames[i] = mustSetKeys(frames[i], map[string]any{orynAckedKey: true})
	} else {
		frames = append(frames[:i:i], frames[i+1:]...)
	}
	frames = pruneTombstones(frames, s.matchSent(ctx, t.id, frames))
	_ = s.writeStartupLocked(ctx, t, frames, row.StartupAfter)
}

// matchSent 把带凭据的帧（含墓碑）与主会话里的 user 消息条目一一对应：按 frames 的顺序，每帧取锚点之后第一条尚未被
// 占用、文本 sha 相同的条目。返回下标 → 条目 seq。读不到条目时返回空（一律按没有证据处理）。
func (s *Service) matchSent(ctx context.Context, threadID string, frames []json.RawMessage) map[int]int64 {
	type want struct {
		i    int
		mark sentMark
	}
	var wants []want
	from := int64(-1)
	for i, f := range frames {
		if m := metaOf(f); m.hold == holdReleased && m.sent != nil {
			wants = append(wants, want{i, *m.sent})
			if from < 0 || m.sent.Seq < from {
				from = m.sent.Seq
			}
		}
	}
	if len(wants) == 0 {
		return nil
	}
	type cand struct {
		seq  int64
		shas []string
	}
	var cands []cand
	const page = 500
	for after := from; ; {
		rows, err := s.st.Q.ListEntriesAfter(ctx, db.ListEntriesAfterParams{ThreadID: threadID, AfterSeq: after, Limit: page})
		if err != nil {
			slog.Warn("threads: 读取条目以核对暂持消息失败，按未送达处理", "thread", threadID, "err", err)
			return nil
		}
		for _, r := range rows {
			if r.Type != "message" || r.Stale || strings.Contains(r.File, "/") {
				continue
			}
			if shas := userTextShas(r.Payload); len(shas) > 0 {
				cands = append(cands, cand{r.Seq, shas})
			}
		}
		if len(rows) < page {
			break
		}
		after = rows[len(rows)-1].Seq
	}
	used := make([]bool, len(cands))
	out := map[int]int64{}
	for _, w := range wants {
		for k, c := range cands {
			if used[k] || c.seq <= w.mark.Seq || !slices.Contains(c.shas, w.mark.Sha) {
				continue
			}
			used[k], out[w.i] = true, c.seq
			break
		}
	}
	return out
}

// userTextShas 返回 user 消息条目文本的候选 sha：整段字符串 content，或各 text 块、text 块按 "\n" 与按 "" 连接。
func userTextShas(payload []byte) []string {
	var p struct {
		Message *struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(payload, &p) != nil || p.Message == nil || p.Message.Role != "user" {
		return nil
	}
	var s string
	if json.Unmarshal(p.Message.Content, &s) == nil {
		return []string{textSha(s)}
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(p.Message.Content, &blocks) != nil {
		return nil
	}
	var texts []string
	for _, b := range blocks {
		if b.Type == "text" {
			texts = append(texts, b.Text)
		}
	}
	if len(texts) == 0 {
		return nil
	}
	out := []string{textSha(strings.Join(texts, "\n")), textSha(strings.Join(texts, ""))}
	for _, t := range texts {
		out = append(out, textSha(t))
	}
	return out
}

// pruneTombstones 移除已可安全丢掉的墓碑：它对应的条目已入库（matched），且没有仍待应答的带凭据帧的锚点早于该条目
// （否则重启后那一帧可能把这条条目误认成自己的）。以后再下发的帧锚点不早于当前 last_seq，同样不会误认。
// 没有凭据的墓碑（不应出现）直接移除；对应不上的墓碑保留，等条目入库。
func pruneTombstones(frames []json.RawMessage, matched map[int]int64) []json.RawMessage {
	minLive := int64(-1)
	for _, f := range frames {
		if m := metaOf(f); m.hold == holdReleased && m.sent != nil && !m.acked && (minLive < 0 || m.sent.Seq < minLive) {
			minLive = m.sent.Seq
		}
	}
	out := frames[:0:0]
	for i, f := range frames {
		m := metaOf(f)
		if m.hold == holdReleased && m.acked {
			if m.sent == nil {
				continue
			}
			if seq, ok := matched[i]; ok && (minLive < 0 || minLive >= seq) {
				continue
			}
		}
		out = append(out, f)
	}
	return out
}
