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
// 正文从 startup_frames 移到 thread_sends，同一事务，之后与别的已受理消息一样续投、核对（见 outbox.go）。
//
// 控制面重启后 pendingStartup 按标记处理：
//   - 无标记：建线程 / 助手路径的首批命令，规则不变（含 prompt 且主会话已有消息 → 已送达，整批丢弃）；
//   - 暂持中：从未下发过，一律保留；搬迁仍未结束时回到 t.swapHeld，否则立即放出；
//   - 已放出（orynHeld: false）：旧版本留下的，移进 thread_sends（importReleased）。
// threads.startup_after 只在 holdLocked 记下暂持开始时的消息数，送达判定不使用它。

// CodeOrbSwapping 是线程所在 orb 正在搬迁时拒绝命令的错误码（HTTP 409）。
const CodeOrbSwapping = "orb_swapping"

// 暂持帧在 threads.startup_frames 里的 Oryn 扩展字段（下发前全部删除，omp 看不到）：
//   - orynHeld：true = 暂持中（从未下发），false = 旧版本里已放出；
//   - orynHoldId：holdLocked 分配的唯一 id，用来在库里定位这一帧（内容相同的两条也能区分）；
//   - orynSent / orynAcked：旧版本记下的投递凭据与应答，只在 importReleased 里读。
const (
	orynHeldKey   = "orynHeld"
	orynHoldIDKey = "orynHoldId"
	orynSentKey   = "orynSent"
	orynAckedKey  = "orynAcked"
)

// sentMark 是旧版本的投递凭据：Seq 是写出时的 threads.last_seq，Sha 是实际下发的 message 文本的 sha256（十六进制）。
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
			if s.wsa != nil {
				// 删盘尚未结束，查不到或未就绪仍暂持，等解绑后恢复时再判。
				_, err := s.restoreArchive(ctx, *row.WorkspaceArchiveID)
				if te, ok := errors.AsType[*Error](err); ok && te.Code == CodeWorkspaceArchiveCorrupt {
					return false, err
				}
			}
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
		if active, err = s.rebindPendingLocked(ctx, t, row); err != nil {
			return false, err
		}
		if !active {
			// 搬迁失败或取消先落库、再逐个线程放出暂持输入（swapEnded）：其间到来的命令先替它放出，不越过更早受理的消息。
			// 之前放出时写库失败、还留着的也在这里放出。放出不属于这次请求，不随发起方断开而中止
			return false, s.releaseHeldLocked(context.WithoutCancel(ctx), t)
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

// writeStartup 写回 startup_frames 与 startup_after。
func writeStartup(ctx context.Context, q *db.Queries, threadID string, frames []json.RawMessage, after int64) error {
	return q.SetThreadStartupHold(ctx, db.SetThreadStartupHoldParams{StartupFrames: encodeStartup(frames), StartupAfter: after, ID: threadID})
}

// holdLocked 暂持一条消息命令：frame 不带 id（已取下 orynTag / orynAttachments），ids 是它的附件。
// 持久化形态（带唯一的 orynHoldId）追加进 startup_frames（该列为空时 startup_after 记为当前主会话消息数，只作记录），
// 同一事务里 thread_sends 的那一行交出正文；p 挂在 t.swapHeld。调用方持有 t.mu。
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
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		row, err := q.GetThread(ctx, t.id)
		if err != nil {
			return err
		}
		frames := decodeStartup(t.id, row.StartupFrames)
		after := row.StartupAfter
		if len(frames) == 0 {
			if after, err = q.CountThreadMessageEntries(ctx, t.id); err != nil {
				return err
			}
		}
		if key := frameKey(frame); key != "" {
			if _, err := q.SettleThreadSend(ctx, db.SettleThreadSendParams{State: sendHeld, ThreadID: t.id, Key: key}); err != nil {
				return err
			}
		}
		return writeStartup(ctx, q, t.id, append(frames, persisted), after)
	})
	if err != nil {
		slog.Warn("threads: 写入暂持输入失败", "thread", t.id, "err", err)
		return err
	}
	t.swapHeld = append(t.swapHeld, &heldCmd{frame: persisted, p: p})
	return nil
}

// originLocked 是暂持命令的来源；控制面重启过的只能凭投递标签判断。调用方持有 t.mu。
func (h *heldCmd) originLocked() cmdOrigin {
	if h.p != nil {
		return h.p.origin
	}
	if tag, _ := takeTag(h.frame); tag != "" {
		return originAuto
	}
	return originUser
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
				if err := writeStartup(ctx, s.st.Q, t.id, append(frames[:j:j], frames[j+1:]...), row.StartupAfter); err != nil {
					slog.Warn("threads: 撤回暂持输入失败", "thread", t.id, "err", err)
				}
			}
		}
		return true
	}
	return false
}

// releaseHeldLocked 放出全部暂持命令（改绑之后：线程已指向新 orb，由调用方随后重算状态并启动 agent；线程加载时搬迁已结束）：
// 正文移进 thread_sends，然后按受理顺序排队，发起方的应答回调保留。移不过去时照旧暂持并返回错误，由下一条命令（swapGateLocked）
// 或重启再放。调用方持有 t.mu。
func (s *Service) releaseHeldLocked(ctx context.Context, t *thread) error {
	if len(t.swapHeld) == 0 {
		return nil
	}
	keys := make([]string, len(t.swapHeld))
	frames := make([]json.RawMessage, len(t.swapHeld))
	for i, h := range t.swapHeld {
		frames[i] = h.frame
	}
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		row, err := q.GetThread(ctx, t.id)
		if err != nil {
			return err
		}
		for i, h := range t.swapHeld {
			if keys[i], err = s.moveToSends(ctx, q, t.id, h.frame, h.originLocked()); err != nil {
				return err
			}
		}
		rest := slices.DeleteFunc(decodeStartup(t.id, row.StartupFrames), func(f json.RawMessage) bool { return heldIndex(frames, metaOf(f).id) >= 0 })
		return writeStartup(ctx, q, t.id, rest, row.StartupAfter)
	})
	if err != nil {
		slog.Error("threads: 放出暂持输入失败", "thread", t.id, "err", err)
		return err
	}
	held := t.swapHeld
	t.swapHeld = nil
	for i, h := range held {
		typ, _, _ := frameHeader(h.frame)
		r := &outSend{threadID: t.id, key: keys[i], text: Excerpt(frameText(h.frame)), cmdType: typ, state: sendQueued, origin: h.originLocked(), p: h.p, restored: h.p == nil}
		r.tag, _ = takeTag(h.frame)
		r.asking, r.asideSteer = asideFlags(h.frame)
		t.sends = append(t.sends, r)
		if h.p == nil && s.recheckResumeLocked(ctx, t, r, beforeWake) { // 控制面重启过
			continue
		}
		s.resumeSendLocked(ctx, t, r, false)
	}
	return nil
}

// heldSendKey 是暂持帧在 thread_sends 里的键。
func heldSendKey(f json.RawMessage) string {
	if key := frameKey(f); key != "" {
		return key
	}
	return strings.ReplaceAll(metaOf(f).id, ".", "-")
}

// moveToSends 把 startup_frames 里的一条暂持帧写进 thread_sends，返回它的键（没有键的用暂持 id）。
func (s *Service) moveToSends(ctx context.Context, q *db.Queries, threadID string, f json.RawMessage, origin cmdOrigin) (string, error) {
	key := heldSendKey(f)
	tag, frame := takeTag(f)
	frame, err := setFrameKeys(frame, map[string]any{orynHeldKey: nil, orynHoldIDKey: nil, orynSentKey: nil, orynAckedKey: nil, orynKeyField: key})
	if err != nil {
		return "", err
	}
	typ, _, _ := frameHeader(frame)
	ids, frame, err := takeAttachments(typ, frame)
	if err != nil {
		return "", err
	}
	n, err := q.ReopenThreadSend(ctx, db.ReopenThreadSendParams{Frame: frame, Attachments: jsonList(ids), ThreadID: threadID, Key: key})
	if err != nil || n > 0 {
		return key, err
	}
	return key, s.recordSendTx(ctx, q, threadID, newSend{key: key, frame: frame, attachments: ids, origin: origin, tag: tag}, 0)
}

// importReleased 把旧版本留在 startup_frames 里、已放出的帧移进 thread_sends，返回剩下的帧。有应答的不再要；有投递凭据的按
// 「写给了已经不在的进程」核对，没有的还给主人：不知道放了多久。
func (s *Service) importReleased(ctx context.Context, row db.Thread, frames []json.RawMessage) []json.RawMessage {
	rest := slices.DeleteFunc(slices.Clone(frames), func(f json.RawMessage) bool { return holdOf(f) == holdReleased })
	if len(rest) == len(frames) {
		return frames
	}
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		for _, f := range frames {
			m := metaOf(f)
			if m.hold != holdReleased || m.acked {
				continue
			}
			origin := originUser
			if tag, _ := takeTag(f); tag != "" {
				origin = originAuto
			}
			key, err := s.moveToSends(ctx, q, row.ID, f, origin)
			if err != nil {
				return err
			}
			if err := q.ExpireThreadSend(ctx, db.ExpireThreadSendParams{ThreadID: row.ID, Key: key}); err != nil {
				return err
			}
			if m.sent != nil {
				if err := q.MarkThreadSendWritten(ctx, db.MarkThreadSendWrittenParams{Proc: procGone, WrittenAt: s.now(), Anchor: m.sent.Seq, Sha: m.sent.Sha, ThreadID: row.ID, Key: key}); err != nil {
					return err
				}
			}
		}
		return writeStartup(ctx, q, row.ID, rest, row.StartupAfter)
	})
	if err != nil {
		slog.Error("threads: 移动旧版本的暂持输入失败", "thread", row.ID, "err", err)
		return frames
	}
	return rest
}

// returnHeldLocked 把暂持命令放回线程现在的 orb（搬迁失败或取消，线程仍在原 orb）：同 releaseHeldLocked，
// 之后 agent 或 orb 未就绪时唤醒。调用方持有 t.mu。
func (s *Service) returnHeldLocked(ctx context.Context, t *thread) {
	if len(t.swapHeld) == 0 {
		return
	}
	_ = s.releaseHeldLocked(ctx, t) // 已记日志，仍暂持
	s.recompute(ctx, t)
	st := s.orbState(t.orbID)
	if t.orbID == "" || t.stopping || orbGoingDown(st) || (t.agentReady() && !orbSuspended(st)) {
		return
	}
	if t.queueNeedsWake() || len(t.msgOrder) > 0 {
		s.wake(t.id, t.orbID)
	}
}

// userTextShas 返回 user 消息条目文本（去掉首尾空白）的候选 sha：整段字符串 content，或各 text 块、text 块按 "\n" 与按 "" 连接。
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
		return []string{textSha(strings.TrimSpace(s))}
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
	out := []string{textSha(strings.TrimSpace(strings.Join(texts, "\n"))), textSha(strings.TrimSpace(strings.Join(texts, "")))}
	for _, t := range texts {
		out = append(out, textSha(strings.TrimSpace(t)))
	}
	return out
}
