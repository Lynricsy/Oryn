package coord

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 恢复提示（M40 S5）：orynd 重启后，告诉每个助手对话上次运行被打断的宿主工具调用（host_tool_intents 里 interrupted、
// 还没提示过的行），按「可直接重做 / 先核实」分级。主线在 Run 启动时就投（它常驻）；其它助手对话不为此唤醒，等它下一次
// 进入 working（主人发话或别的自动来料）时以 steer 插进那一回合。投出并被 omp 接受后才记 noticed_at；没被接受的
// 下次重启再提示（至少一次）。

// recoveryTagPrefix 是恢复提示的投递标签前缀。
const recoveryTagPrefix = threads.RecoveryTagPrefix

const recoverySummaryMax = 160 // 每项参数摘要在提示里的字符上限

// noticeRecovery 在 Run 启动时（interruptIntents 之后）安排恢复提示。
func (s *Service) noticeRecovery(ctx context.Context) {
	rows, err := s.st.Q.ListUnnoticedHostToolIntents(ctx)
	if err != nil {
		slog.Warn("coord: 读取中断的宿主工具调用失败", "err", err)
		return
	}
	seen := map[string]bool{}
	for _, r := range rows {
		if seen[r.ThreadID] {
			continue
		}
		seen[r.ThreadID] = true
		in, cut := s.th.CutTurn(ctx, r.ThreadID)
		resumes := cut && s.ResumesTurn(in.Tag) && s.th.AgentAutoResume(ctx, r.ThreadID)
		s.mu.Lock()
		// 每个 Bot 的主线都立即投恢复提示（M44），重启前那一轮还没做完、要接着做的也是；其它对话等下次进入 working
		now := resumes || s.mainOfLocked(r.ThreadID) != nil
		if !now {
			if s.recoverWait == nil {
				s.recoverWait = map[string]bool{}
			}
			s.recoverWait[r.ThreadID] = true
		}
		s.mu.Unlock()
		if now {
			s.sendRecovery(ctx, r.ThreadID, false)
		}
	}
}

// recoveryOnWorking 在助手对话进入 working 时（StateChanged，持线程锁）投出等着的恢复提示：只动内存，投递在别的 goroutine。
func (s *Service) recoveryOnWorking(ev threads.StateEvent) {
	if ev.State != threads.StateWorking || ev.Prev == threads.StateWorking {
		return
	}
	s.mu.Lock()
	wait := s.recoverWait[ev.ThreadID]
	delete(s.recoverWait, ev.ThreadID)
	s.mu.Unlock()
	if wait {
		go s.sendRecovery(context.Background(), ev.ThreadID, true)
	}
}

// sendRecovery 向对话 threadID 投一条恢复提示；steer 为真时插进正在进行的回合。投递失败时重新排到下一次进入 working；
// 对话已不在或已归档时把这些行记为已提示（没有人可告诉了）。
func (s *Service) sendRecovery(ctx context.Context, threadID string, steer bool) {
	all, err := s.st.Q.ListUnnoticedHostToolIntents(ctx)
	if err != nil {
		slog.Warn("coord: 读取中断的宿主工具调用失败", "thread", threadID, "err", err)
		return
	}
	var rows []db.HostToolIntent
	for _, r := range all {
		if r.ThreadID == threadID {
			rows = append(rows, r)
		}
	}
	if len(rows) == 0 {
		return
	}
	text := s.recoveryText(ctx, threadID, rows)
	ack := func(err error) {
		if err == nil {
			go s.markNoticed(context.WithoutCancel(ctx), rows)
		}
	}
	if !steer {
		s.markMainAutoTurn(threadID) // 投给主线（只有主线不带 steer）：它开启的回合不计数、不核查承诺
	}
	_, err = s.autoDeliverFn(ctx, threadID, threads.AutoMessage{Text: text, Steer: steer, Tag: ids.New("rcv")}, ack)
	if err == nil {
		return
	}
	var te *threads.Error
	if errors.As(err, &te) && (te.Code == "not_found" || te.Code == "archived") {
		s.markNoticed(ctx, rows)
		return
	}
	slog.Warn("coord: 投递恢复提示失败", "thread", threadID, "err", err)
	s.mu.Lock()
	if s.recoverWait == nil {
		s.recoverWait = map[string]bool{}
	}
	s.recoverWait[threadID] = true
	s.mu.Unlock()
}

func (s *Service) markNoticed(ctx context.Context, rows []db.HostToolIntent) {
	now := s.nowMs()
	for _, r := range rows {
		if err := s.st.Q.MarkHostToolIntentNoticed(ctx, db.MarkHostToolIntentNoticedParams{NoticedAt: &now, ID: r.ID}); err != nil {
			slog.Warn("coord: 记录恢复提示失败", "intent", r.ID, "err", err)
		}
	}
}

// recoveryText 是恢复提示的正文。create_thread 按发起对话在调用之后建出的子线程自动核实（依次对应，每个子线程只认一次）；
// 视图等作答的中断写「作答已丢失」；其余按分级给出建议。参数摘要是模型自己的调用参数（已脱敏），按 %q 引用。
func (s *Service) recoveryText(ctx context.Context, threadID string, rows []db.HostToolIntent) string {
	var children []db.ListChildThreadsSinceRow
	for _, r := range rows {
		if r.ToolName == ToolCreateThread {
			var err error
			if children, err = s.st.Q.ListChildThreadsSince(ctx, db.ListChildThreadsSinceParams{ParentThreadID: threadID, Since: r.StartedAt}); err != nil {
				slog.Warn("coord: 核实中断的 create_thread 失败", "thread", threadID, "err", err)
			}
			break
		}
	}
	claimed := map[string]bool{}
	var b strings.Builder
	b.WriteString(threads.RecoveryHead + " Oryn restarted while you were working, cutting off these tool calls. Before continuing:")
	for _, r := range rows {
		at := time.UnixMilli(r.StartedAt).UTC().Format("15:04 UTC")
		fmt.Fprintf(&b, "\n- %s (%s) at %s", r.ToolName, r.Class, at)
		if r.Summary != "" && r.ToolName != ToolRenderUI && r.ToolName != ToolRenderHTML {
			fmt.Fprintf(&b, ": %q", truncRunes(r.Summary, recoverySummaryMax))
		}
		switch {
		case r.ToolName == ToolRenderUI || r.ToolName == ToolRenderHTML:
			b.WriteString(": the owner's answer to this view was lost; ask again if you still need it.")
		case r.ToolName == ToolCreateThread:
			child := ""
			for _, c := range children {
				if c.CreatedAt >= r.StartedAt && !claimed[c.ID] {
					child = c.ID
					claimed[c.ID] = true
					break
				}
			}
			if child != "" {
				fmt.Fprintf(&b, " — it DID take effect: thread %s exists. Do not create it again.", child)
			} else {
				b.WriteString(" — no thread was created; repeat it if it is still needed.")
			}
		case r.Class == intentVerify:
			b.WriteString(" — unknown whether it took effect. Check its result before repeating it.")
		default:
			b.WriteString(" — safe to repeat if still needed.")
		}
	}
	b.WriteString("\nTell the owner only what affects them.")
	return b.String()
}

// ResumesTurn 实现 threads.Coordinator：受限的一段要换成受限的 agent（requeueCutInbox），房间回合按失败处理后重派（resumeRooms）。
func (s *Service) ResumesTurn(tag string) bool {
	return !strings.HasPrefix(tag, inboxTagPrefix) && !strings.HasPrefix(tag, roomTagPrefix)
}

// requeueCutInbox 在启动时把被重启打断的受限一段读到的收件放回待投，由受限的 agent 从头做一遍；已经告诉过主人的不重来。
func (s *Service) requeueCutInbox(ctx context.Context) {
	mains, err := s.st.Q.ListMainThreads(ctx)
	if err != nil {
		slog.Warn("coord: 列出主线失败，被打断的受限一段不重来", "err", err)
		return
	}
	for _, main := range mains {
		botID := mainBotID(main)
		in, cut := s.th.CutTurn(ctx, main.ID)
		if !cut || !strings.HasPrefix(in.Tag, inboxTagPrefix) {
			continue
		}
		told, err := s.st.Q.ListMainMessagesSince(ctx, db.ListMainMessagesSinceParams{ThreadID: main.ID, Since: in.WrittenAt})
		if err != nil || slices.ContainsFunc(told, func(m db.MainMessage) bool { return m.Source == mainMsgTool }) {
			continue
		}
		n, err := s.st.Q.RequeueRestrictedInbox(ctx, db.RequeueRestrictedInboxParams{Since: &in.WrittenAt, BotID: botID})
		if err != nil {
			slog.Warn("coord: 放回被重启打断的受限收件失败", "bot", botID, "err", err)
			continue
		}
		if n > 0 {
			slog.Info("coord: 受限的一段被重启打断，重新投递", "bot", botID, "rows", n)
			s.armInbox(botID)
		}
	}
}
