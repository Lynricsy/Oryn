package threads

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 环境里没有遮住的附件副本（T28）。要删的先落库（orb_withheld_copies），环境答复删掉了才去掉那一行：删除请求可能丢在断线里，
// 重连之后 agent 仍读得到磁盘上的文件。agent 就绪时先删再放行排队的命令（recallFirstLocked）；还没删掉的一直列给主人看。

const (
	// clearFirstTimeout 是就绪后先删副本的时限：一直删不掉时不能把线程永远卡住，之后继续重试，页面照样写着还没删掉。
	clearFirstTimeout = 20 * time.Second
	// recallCopies 是「环境里的副本还没删掉」那一条结果的 key。
	recallCopies = "copies"
)

// revokeDelivered 删掉已经投递到 orb、但没有随消息交出去的副本：不留在 agent 读得到的地方。之后主人确认再发时会重新投递。
// 调用方持有 t.mu。
func (s *Service) revokeDelivered(t *thread, held []string) {
	ids := slices.DeleteFunc(slices.Clone(held), func(r string) bool { return !isAttachmentRef(r) })
	if s.attach == nil || t.orbID == "" || len(ids) == 0 {
		return
	}
	for _, id := range ids {
		if err := s.st.Q.AddOrbWithheldCopy(context.Background(), db.AddOrbWithheldCopyParams{ThreadID: t.id, OrbID: t.orbID, Ref: id, CreatedAt: s.now()}); err != nil {
			slog.Error("threads: 记录要删除的环境内副本失败", "thread", t.id, "err", err)
		}
	}
	s.clearCopiesLocked(t)
}

// clearCopiesLocked 在后台删副本，删不掉的隔一会儿再试，直到删完或 agent 不在线（下次就绪再来）。调用方持有 t.mu。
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

// clearCopies 逐个删掉记下的副本，返回当前环境里是否还有没删掉的。环境已经删除、或主人已经确认可以发送的不必删。
func (s *Service) clearCopies(ctx context.Context, t *thread) (left bool) {
	t.copyMu.Lock()
	defer t.copyMu.Unlock()
	t.mu.Lock()
	orbID := t.orbID
	t.mu.Unlock()
	rows, err := s.st.Q.ListOrbWithheldCopies(ctx, t.id)
	if err != nil {
		slog.Warn("threads: 读取要删除的环境内副本失败", "thread", t.id, "err", err)
		return true
	}
	cleared, began := false, time.Now()
	for _, r := range rows {
		if r.Withheld != 0 && s.orbState(r.OrbID) != orbStateDeleted {
			if err := ctx.Err(); err != nil {
				return true
			}
			if err := s.attach.Revoke(ctx, r.OrbID, t.id, []string{r.Ref}); err != nil {
				slog.Warn("threads: 环境里没有遮住的副本还没删掉，稍后再试", "thread", t.id, "orb", r.OrbID, "err", err)
				left = left || r.OrbID == orbID
				if time.Since(began) > clearFirstTimeout { // 环境不应答：别占着让后来的干等
					break
				}
				continue
			}
		}
		if err := s.st.Q.DeleteOrbWithheldCopy(ctx, db.DeleteOrbWithheldCopyParams{ThreadID: t.id, OrbID: r.OrbID, Ref: r.Ref}); err != nil {
			slog.Warn("threads: 记录环境内副本已删除失败", "thread", t.id, "err", err)
			continue
		}
		cleared = true
	}
	if cleared || left {
		s.notifyRecalls(ctx, t.id)
	}
	return left
}

// clearCopiesFirst 在放行排队的命令之前删副本：连上之后失败的再试几次，最多 clearFirstTimeout。
func (s *Service) clearCopiesFirst(ctx context.Context, t *thread) {
	ctx, cancel := context.WithTimeout(ctx, clearFirstTimeout)
	defer cancel()
	for s.clearCopies(ctx, t) {
		t.mu.Lock()
		ready := t.agentReady()
		t.mu.Unlock()
		if !ready {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// leftCopies 是给主人看的「环境里还有没遮住的副本」；没有时返回空。
func leftCopies(ctx context.Context, q *db.Queries, threadID string) (*apigen.WithheldRecall, error) {
	rows, err := q.ListLeftCopies(ctx, threadID)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	v := &apigen.WithheldRecall{Key: recallCopies, Status: apigen.RecallStatusCopy, Images: []string{}, CreatedAt: rows[0].CreatedAt}
	for _, r := range rows {
		if r.Name != "" && !slices.Contains(v.Images, r.Name) {
			v.Images = append(v.Images, r.Name)
		}
	}
	return v, nil
}
