package threads

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/omprpc"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 控制面重启不丢已受理的工作（CP5）：
//   - 首批命令（Create 的首条 prompt 及其图片、set_session_name）与线程行在同一事务写入 threads.startup_frames，
//     agent 对 prompt 作出应答后才清除；重启后重新排队。
//   - fork 的后台阶段写入 threads.fork_op，每完成一步推进一次；重启后由 recoverForks / 线程加载续作。

// fork 续作阶段。
const (
	// forkStageSnapshot：fork copy 待对源 orb 做快照（线程尚无 orb）。SnapshotID 在入队快照任务之前就已落库，
	// 重启后续作用同一个 id 加入原任务（orbs.Snapshot 按 id 幂等），不会再拍一份无人引用的快照。
	forkStageSnapshot = "snapshot"
	// forkStageCreateOrb：快照已完成（SnapshotID），待以它新建 orb。
	forkStageCreateOrb = "create_orb"
	// forkStageCopy：orb 已绑定，agent 首次启动前须 fs.copyTree 源线程会话目录（之后若 ForkAt 非空进入 fork）。
	forkStageCopy = "copy"
	// forkStageFork：会话目录已就位，agent 就绪后须发 fork{entryId: ForkAt}（ForkAt 为 forkAtWhole 时发不带 entryId 的 fork）。
	forkStageFork = "fork"
)

// forkAtWhole 是 ForkAt / forkEntry 的特殊值：整条会话 fork（env=copy 且没给 entryId）。复制来的会话目录里是源线程
// 原样的会话文件（同一个 omp 会话 id）；agent 就绪后发不带 entryId 的 fork，omp 把全部条目复制进一个新会话文件、换上
// 新的会话 id，历史不变。不这样做两条线程共用同一个会话 id，上游网关按会话粘性调度会把两边的请求排进同一个槽位串行执行。
const forkAtWhole = "*"

// forkOp 是持久化的 fork 续作（threads.fork_op）。
type forkOp struct {
	Stage string `json:"stage"`
	// Src 是源线程；SrcOrb 是源 orb（快照来源）。
	Src    string `json:"src"`
	SrcOrb string `json:"srcOrb,omitempty"`
	// ForkAt 非空时 agent 就绪后发 fork{entryId}；forkAtWhole 表示整条会话 fork（不带 entryId）。
	ForkAt     string `json:"forkAt,omitempty"`
	SnapshotID string `json:"snapshotId,omitempty"`
	Type       string `json:"type,omitempty"`
	ProjectID  string `json:"projectId,omitempty"`
}

func parseForkOp(b []byte) *forkOp {
	if len(b) == 0 {
		return nil
	}
	var op forkOp
	if json.Unmarshal(b, &op) != nil || op.Stage == "" {
		return nil
	}
	return &op
}

func (op *forkOp) bytes() []byte {
	if op == nil {
		return nil
	}
	b, _ := json.Marshal(op)
	return b
}

// setForkOpLocked 持久化 fork 续作阶段（nil = 已完成）。调用方持有 t.mu。
func (s *Service) setForkOpLocked(ctx context.Context, t *thread, op *forkOp) error {
	if err := s.st.Q.SetThreadForkOp(ctx, db.SetThreadForkOpParams{ForkOp: op.bytes(), ID: t.id}); err != nil {
		slog.Warn("threads: 写入 fork 续作失败", "thread", t.id, "err", err)
		return err
	}
	t.forkOp = op
	return nil
}

// startupFrames 把首批命令编码成 threads.startup_frames。
func startupFrames(frames ...[]byte) []byte {
	raw := make([]json.RawMessage, 0, len(frames))
	for _, f := range frames {
		raw = append(raw, f)
	}
	b, _ := json.Marshal(raw)
	return b
}

// pendingStartup 返回线程行里仍未被 agent 确认的持久化输入，按暂持标记分成两类（见 swaphold.go）：
//   - startup：首批命令（无标记）。含首轮输入且主会话已有消息条目时，说明它在重启前已被 agent 接收（应答丢在了
//     重启里），此时清除记录而不重发。消息计数不限定 role：guided_goal 的首条消息是 Core 合成的 developer 消息。
//     不含首条消息的幂等模型/档位同步帧（主线离线恢复默认）即使已有消息也保留到下次就绪执行。
//   - held：暂持中的帧，从未下发，原样返回；发起方自己会再投的（AutoRefs）除外。
//
// 缺 orynHoldId 的暂持帧补上 id。结果按原顺序写回库。
func (s *Service) pendingStartup(ctx context.Context, row db.Thread) (startup, held []json.RawMessage) {
	if len(row.StartupFrames) == 0 {
		return nil, nil
	}
	frames := decodeStartup(row.ID, row.StartupFrames)
	for i, f := range frames {
		if m := metaOf(f); m.hold != holdNone && m.id == "" {
			frames[i] = mustSetKeys(f, map[string]any{orynHoldIDKey: newHoldID()})
		}
	}
	frames = s.importReleased(ctx, row, frames)
	frames = slices.DeleteFunc(frames, func(f json.RawMessage) bool {
		if refs, _ := takeAutoRefs(f); refs.Source == "" || holdOf(f) != holdPending {
			return false
		}
		// 没写给 agent 的由发起方再投（同 loadSendsLocked）
		if err := s.st.Q.DeleteThreadSend(ctx, db.DeleteThreadSendParams{ThreadID: row.ID, Key: frameKey(f)}); err != nil {
			slog.Warn("threads: 作废没写出的自动消息失败", "thread", row.ID, "err", err)
		}
		return true
	})
	for _, f := range frames {
		switch holdOf(f) {
		case holdNone:
			startup = append(startup, f)
		case holdPending:
			held = append(held, f)
		}
	}
	if hasFrame(startup, "prompt", "set_goal", "guided_goal", "set_loop_mode") {
		n, err := s.st.Q.CountThreadMessageEntries(ctx, row.ID)
		if err != nil {
			// 读不到消息数：按未送达处理（宁可重发，不丢已受理的输入）
			slog.Warn("threads: 读取消息数失败", "thread", row.ID, "err", err)
		}
		if err == nil && n > 0 {
			startup = nil
			frames = slices.DeleteFunc(frames, func(f json.RawMessage) bool { return holdOf(f) == holdNone })
		}
	}
	if out := encodeStartup(frames); !bytes.Equal(out, row.StartupFrames) {
		_ = s.st.Q.SetThreadStartupHold(ctx, db.SetThreadStartupHoldParams{StartupFrames: out, StartupAfter: row.StartupAfter, ID: row.ID})
	}
	return startup, held
}

// clearStartupBatchLocked 在首批命令得到 agent 确认后从 startup_frames 移除它们（无标记的帧），暂持帧保留。调用方持有 t.mu。
func (s *Service) clearStartupBatchLocked(t *thread) {
	ctx := context.Background()
	row, err := s.st.Q.GetThread(ctx, t.id)
	if err != nil {
		slog.Warn("threads: 清除首批命令失败", "thread", t.id, "err", err)
		return
	}
	frames := decodeStartup(t.id, row.StartupFrames)
	keep := make([]json.RawMessage, 0, len(frames))
	for _, f := range frames {
		if holdOf(f) != holdNone {
			keep = append(keep, f)
		}
	}
	if len(frames) > 0 && len(keep) == len(frames) {
		return
	}
	if err := writeStartup(ctx, s.st.Q, t.id, keep, row.StartupAfter); err != nil {
		slog.Warn("threads: 清除首批命令失败", "thread", t.id, "err", err)
	}
}

func hasFrame(frames []json.RawMessage, types ...string) bool {
	for _, f := range frames {
		if t, _, ok := frameHeader(f); ok && slices.Contains(types, t) {
			return true
		}
	}
	return false
}

// isModelSyncFrames 报告 frames 是否全为幂等的模型/思考档位同步帧（不含 prompt）。
func isModelSyncFrames(frames []json.RawMessage) bool {
	if len(frames) == 0 {
		return false
	}
	for _, f := range frames {
		typ, _, ok := frameHeader(f)
		if !ok || (typ != "oryn_select_model" && typ != "set_thinking_level") {
			return false
		}
	}
	return true
}

// agentExitedReason 是 agent 进程退出时还没应答的命令的失败原因：执行没执行过不知道。
const agentExitedReason = "agent exited"

// undeliveredError 是 orbd 为写进已退出进程的 agent 流的命令合成的失败应答文本（internal/orbdrt）：
// 命令没有到达 agent，不算 agent 的确认。
const undeliveredError = "agent process exited before the command was delivered"

// undelivered 报告应答是否是 orbd 合成的「未送达」失败。
func undelivered(env omprpc.Envelope) bool {
	return !env.OK() && env.ErrorText() == undeliveredError
}

// 开场模式（CreateParams.StartMode）。
const (
	StartModePlan       = "plan"
	StartModeVibe       = "vibe"
	StartModePrecise    = "precise"
	StartModeGoal       = "goal"
	StartModeGuidedGoal = "guided-goal"
	StartModeLoop       = "loop"
)

// startModeFrame 是各开场模式在首批命令里的开启命令。
var startModeFrame = map[string]string{
	StartModePlan:       "set_plan_mode",
	StartModeVibe:       "set_vibe_mode",
	StartModePrecise:    "set_precise_mode",
	StartModeGoal:       "set_goal",
	StartModeGuidedGoal: "guided_goal",
	StartModeLoop:       "set_loop_mode",
}

// startModeOf 是开启命令 → 开场模式。
var startModeOf = func() map[string]string {
	modes := make(map[string]string, len(startModeFrame))
	for mode, typ := range startModeFrame {
		modes[typ] = mode
	}
	return modes
}()

// queueStartupLocked 排入首批命令；批里的 prompt（没有 prompt 时是最后一条，如认领备用对话时只改模型）收到 agent 的
// 应答后清除持久化记录。应答是「未送达」时（进程在命令到达前退出）重新排队，等重启后的进程就绪再发。
// 开场模式（Create 的 StartMode）：开启命令之后的命令先不排，等 Core 确认开启再排（见 queueStartGateLocked）。
// 调用方持有 t.mu。
func (s *Service) queueStartupLocked(t *thread, frames []json.RawMessage) {
	if frames = s.trackFirstLocked(t, frames); len(frames) == 0 {
		s.clearStartupBatchLocked(t)
		return
	}
	for i, f := range frames {
		if typ, _, ok := frameHeader(f); ok && startModeOf[typ] != "" {
			for _, g := range frames[:i] {
				s.queueStartupFrameLocked(t, g, false, false, "")
			}
			s.queueStartGateLocked(t, f, frames[i+1:], false)
			return
		}
	}
	last := len(frames) - 1
	for i, f := range frames {
		if typ, _, ok := frameHeader(f); ok && typ == "prompt" {
			last = i
		}
	}
	for i, f := range frames {
		s.queueStartupFrameLocked(t, f, false, i == last, "")
	}
}

// startRefusedNotice 是开场模式被 Core 拒绝时广播的 notice 的 code：客户端据此收回「发送中」的首条任务、放回输入框。
const startRefusedNotice = "start_mode_refused"

// queueStartGateLocked 排入开场命令。plan / vibe / precise 确认开启后才排首条 prompt；goal / guided-goal / loop
// 由 Core 提交首轮，rest 里没有 prompt。访谈受理要求 started 为真，其余模式要求 enabled 为真。
// 被拒绝时不发 prompt：清除持久化记录、带标签的按 error 结算，并向线程广播 error notice；
// rest 里不是 prompt 的命令（set_session_name）照常排。「未送达」时连同 rest 原样重排。调用方持有 t.mu。
func (s *Service) queueStartGateLocked(t *thread, f json.RawMessage, rest []json.RawMessage, hold bool) {
	typ, _, _ := frameHeader(f)
	mode := startModeOf[typ]
	if t.firstReturned { // 重排之前主人取回了首条消息
		return
	}
	p := &pendingCmd{cmdType: typ}
	if t.first != nil {
		if opensWithTask(typ) {
			t.first.p = p
		} else {
			t.first.gate = p
		}
		if t.first.slot == nil {
			// 首条消息要等开场命令有结果才写出（目标等模式由它开始首轮）：先占住位置，准备期间接着发的排在后面
			t.first.slot, _ = s.reserveMsgLocked(t, nil, true)
			t.first.slot.p = &pendingCmd{cmdType: "prompt"}
			if tag, _ := takeTag(t.first.frame); tag != "" {
				t.first.slot.p.origin = originAuto
			}
		}
	}
	p.onSendFailure = func(t *thread, reason string) { s.refuseStartLocked(t, mode, rest, reason) }
	p.after = func(t *thread, env omprpc.Envelope, data json.RawMessage) {
		if undelivered(env) {
			s.unwriteFirstLocked(t)
			s.queueStartGateLocked(t, f, rest, true)
			return
		}
		reason := env.ErrorText()
		if env.OK() {
			var st struct {
				Enabled bool `json:"enabled"`
				Started bool `json:"started"`
			}
			ok := json.Unmarshal(data, &st) == nil
			accepted := st.Enabled
			if mode == StartModeGuidedGoal {
				accepted = st.Started
			}
			if ok && accepted {
				if mode == StartModeGoal || mode == StartModeGuidedGoal || mode == StartModeLoop {
					// 开启命令本身就是首条消息，它被受理即可清除首批命令（暂持帧保留）
					s.clearStartupBatchLocked(t)
				}
				for _, g := range rest {
					kind, _, _ := frameHeader(g)
					s.queueStartupFrameLocked(t, g, false, kind == "prompt", mode)
				}
				s.releaseFirstLocked(t)
				return
			}
			reason = mode + " mode stayed off"
		}
		s.refuseStartLocked(t, mode, rest, reason)
	}
	s.queueStartupCmdLocked(t, f, p, hold)
}

// refuseStartLocked 结束被拒绝的开场模式：首条任务不发，其余首批命令照常排。调用方持有 t.mu。
func (s *Service) refuseStartLocked(t *thread, mode string, rest []json.RawMessage, reason string) {
	slog.Warn("threads: 开场模式被拒绝，首条任务未发送", "thread", t.id, "mode", mode, "reason", reason)
	s.clearStartupBatchLocked(t)
	for _, r := range t.sends {
		if r.key == firstSendKey { // 客户端按下面的提示把任务放回输入框
			s.closeSendLocked(t, r, sendReturned)
			break
		}
	}
	defer func() { // 之后接着发的照常送
		s.releaseFirstLocked(t)
		t.first = nil
	}()
	msg := "Could not start in " + mode + " mode (" + reason + "), so the first task was not sent."
	for _, g := range rest {
		if typ, _, ok := frameHeader(g); ok && typ == "prompt" {
			if tag, _ := takeTag(g); tag != "" {
				s.failTagged(t.id, &pendingCmd{cmdType: typ, tag: tag}, msg)
			}
			continue
		}
		s.queueStartupFrameLocked(t, g, false, false, "")
	}
	notice, _ := json.Marshal(map[string]string{"type": "notice", "level": "error", "message": msg, "source": "oryn", "code": startRefusedNotice, "mode": mode})
	s.out().Frame(t.id, notice)
}

// queueStartupFrameLocked 排入一条首批命令；hold 为真时只进队列、不立即写流（「未送达」后的重排：
// 此时 agent 状态可能还没变成 exited，直接写会再次落到已退出的进程上）。clears 为真时这一条的应答清除持久化记录。
func (s *Service) queueStartupFrameLocked(t *thread, f json.RawMessage, hold, clears bool, mode string) {
	typ, _, ok := frameHeader(f)
	if !ok {
		return
	}
	// Create 把投递标签放在持久化帧的 orynTag 上（契约 C1 规则 1）：取出交给未决命令，omp 看不到它；
	// 「未送达」重排时从原帧 f 再取一次，交给新的未决命令。
	tag, frame := takeTag(f)
	// 没有发起方等着应答：里面的图之后又打了码时只去掉那张，不能整条不发
	p := &pendingCmd{cmdType: typ, tag: tag, unattended: true}
	if typ == "prompt" {
		if t.firstReturned { // 开场模式确认之前主人取回了它
			return
		}
		if t.first != nil {
			t.first.p = p
		}
	}
	if typ == "prompt" && mode != "" {
		// 开场已确认，但密钥注册或首条 prompt 本身仍可能被拒绝。标题已独立排队；标签由投递路径结算。
		p.onSendFailure = func(t *thread, reason string) { s.refuseStartLocked(t, mode, nil, reason) }
	}
	if tag != "" {
		// 带投递标签的首条提示词只来自自动化（定时、GitHub 触发规则建的线程）：记为自动化来源，
		// 完成通知据此判断这段活动是否“交给助手”（M19 步骤 3.3）
		p.origin = originAuto
	}
	p.after = func(t *thread, env omprpc.Envelope, _ json.RawMessage) {
		if undelivered(env) {
			// 标签随原帧转给重排的命令：这一条不结算
			p.tag = ""
			if typ == "prompt" {
				s.unwriteFirstLocked(t)
			}
			s.queueStartupFrameLocked(t, f, true, clears, mode)
			return
		}
		if !clears {
			return
		}
		if !env.OK() && mode != "" {
			s.refuseStartLocked(t, mode, nil, env.ErrorText())
			return
		}
		s.clearStartupBatchLocked(t)
	}
	// 带附件的首条提示词（Create 持久化时保留了 orynAttachments）：等 orb 与 agent 就绪、投递后再入队；
	// 「未送达」重排时回到这里重新投递（orbd 侧幂等，已在的附件不重传）。
	if ids, rest, err := takeAttachments(typ, frame); err == nil && len(ids) > 0 {
		// 首条提示词在队首占位、不受队列上限约束，这里不会失败；保险起见仍记录。
		if err := s.startDeliveryLocked(t, rest, ids, p, true, true, s.cfg.ProvisionTimeout); err != nil {
			slog.Warn("threads: 首条提示词附件投递未能开始", "thread", t.id, "err", err)
		}
		return
	}
	s.queueStartupCmdLocked(t, frame, p, hold)
}

// queueStartupCmdLocked 登记首批命令的未决记录并下发或排队；hold 见 queueStartupFrameLocked。调用方持有 t.mu。
func (s *Service) queueStartupCmdLocked(t *thread, frame json.RawMessage, p *pendingCmd, hold bool) {
	// 每次排队用新 id：frame 本身不带 id（SetID 只作用于副本）
	if hold {
		line, err := omprpc.SetID(append([]byte(nil), frame...), s.newCmdID())
		if err != nil {
			return
		}
		_, id, _ := frameHeader(line)
		// 不清 settled：排队的命令由 len(t.queue) 阻止静止，prompt 下发时（dispatchLocked）才清
		t.requeueFrontLocked(id, line, p)
		return
	}
	if err := s.enqueueLocked(t, append([]byte(nil), frame...), p); err != nil {
		if p.onSendFailure != nil {
			p.onSendFailure(t, err.Error())
			s.failTagged(t.id, p, err.Error())
		} else {
			slog.Warn("threads: 首批命令排队失败", "thread", t.id, "err", err)
		}
	}
}

// recoverForks 在启动时续作停在快照 / 建 orb 阶段的 fork copy（其余阶段随线程加载与 orb 事件续作）。
func (s *Service) recoverForks(ctx context.Context) {
	rows, err := s.st.Q.ListThreadsWithForkOp(ctx)
	if err != nil {
		slog.Warn("threads: 读取未完成的 fork 失败", "err", err)
		return
	}
	for _, r := range rows {
		t, err := s.get(ctx, r.ID)
		if err != nil {
			continue
		}
		t.mu.Lock()
		op := t.forkOp
		orbID := t.orbID
		t.mu.Unlock()
		if op == nil {
			continue
		}
		switch op.Stage {
		case forkStageSnapshot, forkStageCreateOrb:
			s.runForkCopy(ctx, t, *op)
		default:
			if orbID != "" && s.orbState(orbID) == orbStateReady {
				s.startAgent(ctx, t.id)
			}
		}
	}
}

// runForkCopy 推进 fork copy 的后台阶段：快照 → 以快照新建（或复用已建的）orb 并绑定 → orb 就绪后由 startAgent 复制目录。
func (s *Service) runForkCopy(ctx context.Context, t *thread, op forkOp) {
	t.mu.Lock()
	if t.forkRunning {
		t.mu.Unlock()
		return
	}
	t.forkRunning = true
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		t.forkRunning = false
		t.mu.Unlock()
	}()
	if op.Stage == forkStageSnapshot {
		if op.SnapshotID == "" {
			// 升级前落库的续作没有快照 id：先持久化再入队，之后的重启都复用它
			op.SnapshotID = ids.Snapshot()
			t.mu.Lock()
			err := s.setForkOpLocked(ctx, t, &op)
			t.mu.Unlock()
			if err != nil {
				return
			}
		}
		if err := s.orbs.Snapshot(ctx, op.SrcOrb, op.SnapshotID); err != nil {
			if ctx.Err() != nil {
				return // 控制面关闭：保留阶段，重启后续作
			}
			slog.Warn("threads: fork copy 快照失败", "orb", op.SrcOrb, "err", err)
			s.failFork(ctx, t, fmt.Errorf("fork copy: snapshot failed: %w", err))
			return
		}
		op.Stage = forkStageCreateOrb
		t.mu.Lock()
		err := s.setForkOpLocked(ctx, t, &op)
		t.mu.Unlock()
		if err != nil {
			return
		}
	}
	// 重启前可能已建好 orb 但没来得及绑定：复用它，不再建第二台（新 orb 的 snapshot_of 与 image 都是快照 id）
	o, err := s.st.Q.FindUnboundSnapshotOrb(ctx, op.SnapshotID)
	if err != nil {
		req := OrbCreate{Type: op.Type, ProjectID: op.ProjectID, SnapshotOf: op.SrcOrb, SnapshotID: op.SnapshotID}
		// 副本沿用源 orb 的 GitHub 身份（M14）、全自动标记（M18）与不可信标记（M38；orbs.Create 按来源 orb 再置一次）
		if src, gerr := s.st.Q.GetOrb(ctx, op.SrcOrb); gerr == nil {
			req.GithubIdentity = src.GithubIdentity
			req.Automation = src.Automation
			req.Untrusted = src.Untrusted
		}
		o, err = s.orbs.Create(ctx, req)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			slog.Warn("threads: fork copy 新建 orb 失败", "err", err)
			s.failFork(ctx, t, fmt.Errorf("fork copy: create orb failed: %w", err))
			return
		}
	}
	// 新 orb 接替来源的关联仓库挂载（M53）：快照里已有检出，runPhase 下发清单时 orbd 跳过克隆。复用已建 orb 时同样复制（幂等）。
	if err := s.orbs.CopyLinked(ctx, op.SrcOrb, o.ID); err != nil {
		if ctx.Err() == nil {
			slog.Warn("threads: 复制 fork copy 的关联仓库挂载失败", "thread", t.id, "orb", o.ID, "err", err)
		}
		return // 保留阶段：重启后复用这台 orb 再复制
	}
	next := forkOp{Stage: forkStageCopy, Src: op.Src, SrcOrb: op.SrcOrb, ForkAt: op.ForkAt}
	t.mu.Lock()
	n, err := s.st.Q.SetThreadOrbAndForkOp(ctx, db.SetThreadOrbAndForkOpParams{OrbID: &o.ID, ForkOp: next.bytes(), UpdatedAt: s.now(), ID: t.id})
	if err != nil {
		t.mu.Unlock()
		slog.Warn("threads: 绑定 fork copy 的 orb 失败", "thread", t.id, "err", err)
		return
	}
	if n == 0 {
		// 线程在快照 / 建 orb 期间已删除：删除时还没有绑定，orb 由这里回收（删除 orb 时一并释放本次快照）。
		// 快照阶段被删的同样走到这里：快照只能随以它新建的 orb 一起释放，所以照常建 orb 再回收。
		t.mu.Unlock()
		if _, err := s.orbs.DeleteUnused(ctx, o.ID, ""); err != nil {
			slog.Warn("threads: 回收已删除 fork 的 orb 失败", "thread", t.id, "orb", o.ID, "err", err)
		}
		return
	}
	t.orbID, t.forkOp = o.ID, &next
	t.copyFrom, t.forkEntry = next.Src, next.ForkAt
	// 同 Create：绑定前已发生的 orb 状态变化（如 failed）在此补算
	if !s.recompute(ctx, t) {
		s.publish(ctx, t.id)
	}
	t.mu.Unlock()
	if s.orbState(o.ID) == orbStateReady {
		s.startAgent(ctx, t.id)
	}
}

// failFork 结束无法继续的 fork：线程进入 error（cause 为原因），清除续作（不在每次重启时重试注定失败的操作）。
func (s *Service) failFork(ctx context.Context, t *thread, cause error) {
	t.mu.Lock()
	_ = s.setForkOpLocked(ctx, t, nil)
	t.copyFrom, t.forkEntry = "", ""
	t.mu.Unlock()
	s.markFailed(ctx, t, cause)
}
