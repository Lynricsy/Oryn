package threads

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 环境里没有遮住的附件副本（T28）。随消息投递的附件是环境磁盘上的文件，agent 随时能按路径打开它：附件变成不可发送之后，不论那条消息
// 撤回了、已经送达还是无法确认，也不论图片是内联发出的还是只给了路径，文件都要删掉。
//
// 投递时登记磁盘上有哪份（orb_attachment_copies），环境答复删掉了才记成已删除：删除请求可能丢在断线里，重连之后文件还在。
// 环境的磁盘搬到别的环境（换环境、保存后恢复）时登记跟着过去，都重新当作还在：搬过去的可能是删掉之前的磁盘。
// agent 就绪时先删再放行排队的命令（recallFirstLocked）；没删掉的一直列给主人看。删掉了也不说明 agent 没有打开过它。

const (
	// clearFirstTimeout 是就绪后先删副本的时限：一直删不掉时不能把线程永远卡住，之后继续重试，页面照样写着还没删掉。
	clearFirstTimeout = 20 * time.Second
	// recallCopies 是「环境里的副本还没删掉」又没有哪条消息可以写上它时，单独那一条的 key。
	recallCopies = "copies"
)

// orb_attachment_copies.state。
const (
	copyFailed  = 1
	copyDeleted = 2
)

// noteCopies 登记这些附件的副本在环境的磁盘上。写之前、写完之后各登记一次：写到一半时打码，删除可能先于写完。
func (s *Service) noteCopies(threadID, orbID string, refs []string) error {
	for _, r := range refs {
		if err := s.st.Q.NoteOrbCopy(context.Background(), db.NoteOrbCopyParams{ThreadID: threadID, OrbID: orbID, Dir: threadID, Ref: r, DeliveredAt: time.Now().UnixNano()}); err != nil {
			return err
		}
	}
	return nil
}

// clearCopiesLocked 在后台删副本，删不掉的隔一会儿再试，直到删完或 agent 不在线（下次就绪再来）。没有要删的时什么也不做。
// 调用方持有 t.mu。
func (s *Service) clearCopiesLocked(t *thread) {
	t.copyRun++
	run := t.copyRun
	s.go_(func(ctx context.Context) {
		for wait := time.Second; s.clearCopies(ctx, t); wait = min(2*wait, time.Minute) {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			t.mu.Lock()
			again := t.copyRun == run && t.agentReady() && s.orbState(t.orbID) == orbStateReady
			t.mu.Unlock()
			if !again {
				return
			}
		}
	})
}

// clearCopies 逐个删掉不可发送的附件的副本，返回当前环境里是否还有没删掉的。
func (s *Service) clearCopies(ctx context.Context, t *thread) (left bool) {
	t.copyMu.Lock()
	defer t.copyMu.Unlock()
	t.mu.Lock()
	orbID := t.orbID
	t.mu.Unlock()
	if s.usesHostLibrary(t) {
		left = s.clearHost(ctx, orbID, false)
		s.notifyRecalls(ctx, t.id)
		return left
	}
	if s.attach == nil {
		return false
	}
	rows, err := s.st.Q.ListWithheldOrbCopies(ctx, t.id)
	if err != nil {
		slog.Warn("threads: 读取要删除的环境内副本失败", "thread", t.id, "err", err)
		return true
	}
	began := time.Now()
	owners := map[string]bool{}
	for _, r := range rows {
		owners[r.ThreadID] = true
		if ctx.Err() != nil {
			return true
		}
		state := int64(copyDeleted)
		if s.orbState(r.OrbID) != orbStateDeleted {
			if err := s.attach.Revoke(ctx, r.OrbID, r.Dir, []string{r.Ref}); err != nil {
				slog.Warn("threads: 环境里没有遮住的副本还没删掉，稍后再试", "thread", t.id, "orb", r.OrbID, "err", err)
				left = left || r.OrbID == orbID
				state = copyFailed
			}
		}
		if err := s.st.Q.SetOrbCopyState(context.WithoutCancel(ctx), db.SetOrbCopyStateParams{State: state, ThreadID: r.ThreadID, OrbID: r.OrbID, Dir: r.Dir, Ref: r.Ref, DeliveredAt: r.DeliveredAt}); err != nil {
			slog.Warn("threads: 记录环境内副本的状态失败", "thread", t.id, "err", err)
		}
		if state == copyFailed && time.Since(began) > clearFirstTimeout { // 环境不应答：别占着让后来的干等
			break
		}
	}
	for id := range owners {
		s.notifyRecalls(ctx, id)
	}
	return left
}

// usesHostLibrary 报告对话的附件是协调宿主上共用的文件库文件，不是投递到自己环境里的副本。
func (s *Service) usesHostLibrary(t *thread) bool {
	return s.lib != nil && (t.kind == KindAssistant || t.kind == KindSpace)
}

// clearHost 同步文件库，把不可发送的从协调宿主上删掉，返回是否还有没删掉的。没有登记着要删的时不同步；fresh 为真是刚打过码：正在写回
// 宿主的同步可能还没改登记，一律再来一轮。
func (s *Service) clearHost(ctx context.Context, orbID string, fresh bool) (left bool) {
	if refs, err := s.st.Q.ListWithheldOnHost(ctx, orbID); orbID == "" || err == nil && len(refs) == 0 && !fresh {
		return false
	}
	if err := s.lib.SyncHost(ctx, orbID); err != nil {
		slog.Debug("threads: 同步文件库到协调宿主失败", "orb", orbID, "err", err)
	}
	refs, err := s.st.Q.ListWithheldOnHost(ctx, orbID) // 宿主没连上时同步什么也不做，不报错
	if err != nil {
		return true
	}
	for _, r := range refs {
		if err := s.st.Q.SetHostCopyState(context.WithoutCancel(ctx), db.SetHostCopyStateParams{OrbID: orbID, Ref: r, State: copyFailed}); err != nil {
			slog.Warn("threads: 记录协调宿主上副本的状态失败", "orb", orbID, "err", err)
		}
	}
	return len(refs) > 0
}

// copiesLeft 报告对话能读到的磁盘上是否还有没删掉的不可发送的文件；查不出时当作有。
func (s *Service) copiesLeft(ctx context.Context, t *thread) bool {
	if s.usesHostLibrary(t) {
		refs, err := s.st.Q.ListWithheldOnHost(ctx, t.orbID)
		return err != nil || len(refs) > 0
	}
	rows, err := s.st.Q.ListWithheldOrbCopies(ctx, t.id)
	return err != nil || len(rows) > 0
}

// clearCopiesFirst 在放行排队的命令之前删副本：失败的再试几次，最多 clearFirstTimeout。starting 为真是 agent 启动之前。
func (s *Service) clearCopiesFirst(ctx context.Context, t *thread, starting bool) {
	ctx, cancel := context.WithTimeout(ctx, clearFirstTimeout)
	defer cancel()
	for s.clearCopies(ctx, t) {
		t.mu.Lock()
		ready := t.agentReady()
		t.mu.Unlock()
		if !ready && !starting {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// copyStates 是当前环境里不可发送的附件的副本，同一个附件有几份时取最差的。
func copyStates(rows []db.ListOrbCopyStatesRow) map[string]apigen.WithheldRecallCopy {
	out := map[string]apigen.WithheldRecallCopy{}
	for _, r := range rows {
		v := map[int64]apigen.WithheldRecallCopy{0: apigen.RecallCopyClearing, copyFailed: apigen.RecallCopyLeft, copyDeleted: apigen.RecallCopyDeleted}[r.State]
		out[r.Ref] = worseCopy(out[r.Ref], v)
	}
	return out
}

func worseCopy(a, b apigen.WithheldRecallCopy) apigen.WithheldRecallCopy {
	order := []apigen.WithheldRecallCopy{"", apigen.RecallCopyDeleted, apigen.RecallCopyClearing, apigen.RecallCopyLeft}
	return order[max(slices.Index(order, a), slices.Index(order, b))]
}
