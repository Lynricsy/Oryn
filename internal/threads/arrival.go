package threads

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"

	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 按 Key 去重的投递（AutoMessage.Key）到了没有。只认控制面写下的记录：写给 agent 之前按（收件的线程，键）在 tagged_inputs 记下写出位置与
// 整条正文的摘要，之后主会话里出现、归属于这次投递的那条 user 消息才算到了。正文里写着什么编号不参与判断；agent 的入队应答也不算：
// 排着的消息随进程一起消失。

// SendArrival 是一次按 Key 去重的投递的结果。
type SendArrival int

const (
	SendNone    SendArrival = iota // 发送队列没有收过这个键
	SendNo                         // 确定没有执行：可以用同一个键重投
	SendPending                    // 还在路上：排着、写出了，或在 agent 的排队区里
	SendUnsure                     // 收下它的进程没了，或那个会话已经静止，会话里却没有它：不知道执行没有，不能重投
	SendRemoved                    // 还排着时被主人移走了
	SendYes                        // 会话里有它
)

// arrivalScan 是找一次投递时读到了哪里：条目只增不改，下次接着读。
type arrivalScan struct {
	anchor, after int64
	sha           string
	seqs          []int64
}

// SendArrived 报告 threadID 收到 AutoMessage.Key 为 key 的投递没有；控制面重启后也一样。
func (s *Service) SendArrived(ctx context.Context, threadID, key string) (SendArrival, error) {
	rows, err := s.st.Q.ListThreadSends(ctx, db.ListThreadSendsParams{ThreadID: threadID, Key: key, Rev: -1})
	if err != nil || len(rows) == 0 {
		return SendNone, err
	}
	inputs, err := s.st.Q.ListTaggedInputs(ctx, db.ListTaggedInputsParams{ThreadID: threadID, Tag: key})
	if err != nil {
		return SendNone, err
	}
	if i := slices.IndexFunc(inputs, func(r db.TaggedInput) bool { return r.Tag == key }); i >= 0 {
		if own := inputs[i]; own.Failed == nil {
			if found, err := s.inputTaken(ctx, own, inputs); err != nil || found {
				return SendYes, err
			}
		} else if rows[0].State == sendDone && *own.Failed == queueRemovedError {
			return SendRemoved, nil
		} else if rows[0].State == sendReturned || rows[0].State == sendDone {
			return SendNo, nil
		}
	}
	switch m := rows[0]; {
	case m.State == sendReturned && m.Unsure == 0:
		return SendNo, nil
	case m.State == sendReturned, m.State == sendDone:
		return SendUnsure, nil
	}
	return SendPending, nil
}

// SendProgress 是一次自动投递现在走到了哪一步；零值是没收过，或确定没有执行、可以再投。
type SendProgress struct {
	At     int64 // 收下的时间（毫秒）
	Queued bool  // 还没写给 agent
	Unsure bool  // 收下它的进程没了，不知道执行没有，不能重投
}

// KeyedSend 查 threadID 上 AutoMessage.Key 为 key 的投递。
func (s *Service) KeyedSend(ctx context.Context, threadID, key string) (SendProgress, error) {
	return s.sendProgress(ctx, threadID, func(r *outSend) bool { return r.key == key }, func() ([]db.ThreadSend, error) {
		return s.st.Q.ListThreadSends(ctx, db.ListThreadSendsParams{ThreadID: threadID, Key: key, Rev: -1})
	})
}

// TaggedSend 查 threadID 上 AutoMessage.Tag 为 tag 的投递。
func (s *Service) TaggedSend(ctx context.Context, threadID, tag string) (SendProgress, error) {
	return s.sendProgress(ctx, threadID, func(r *outSend) bool { return r.tag == tag }, func() ([]db.ThreadSend, error) {
		return s.st.Q.ListThreadSendsByTag(ctx, db.ListThreadSendsByTagParams{ThreadID: threadID, Tag: tag})
	})
}

func (s *Service) sendProgress(ctx context.Context, threadID string, is func(*outSend) bool, list func() ([]db.ThreadSend, error)) (SendProgress, error) {
	t, err := s.get(ctx, threadID)
	if err != nil {
		return SendProgress{}, err
	}
	// 进程没了到核对完会话记录（judgeSendsLocked）之间，库里还写着交给了它。先看内存再读库：中间核对完了，库里就是结论
	t.mu.Lock()
	orphan := slices.ContainsFunc(t.sends, func(r *outSend) bool { return is(r) && t.orphanSend(r) })
	t.mu.Unlock()
	rows, err := list()
	if err != nil || len(rows) == 0 || rows[0].State == sendReturned && rows[0].Unsure == 0 {
		return SendProgress{}, err
	}
	m := rows[0]
	return SendProgress{
		At:     m.CreatedAt,
		Queued: m.State == sendQueued || m.State == sendHeld,
		Unsure: m.State == sendReturned || orphan && (m.State == sendWritten || m.State == sendAccepted),
	}, nil
}

// inputTaken 报告主会话里有没有归属于投递 own 的那条 user 消息；same 是正文相同、可能执行过的投递（含它自己）。
func (s *Service) inputTaken(ctx context.Context, own db.TaggedInput, same []db.TaggedInput) (bool, error) {
	id := own.ThreadID + "/" + own.Tag
	s.arrivalMu.Lock()
	defer s.arrivalMu.Unlock()
	from := own.Anchor
	for _, r := range same {
		from = min(from, r.Anchor)
	}
	sc := s.arrivals[id]
	if sc == nil || sc.sha != own.Sha || sc.anchor != from {
		sc = &arrivalScan{anchor: from, after: from, sha: own.Sha}
		if s.arrivals == nil {
			s.arrivals = map[string]*arrivalScan{}
		}
		s.arrivals[id] = sc
	}
	const page = 500
	for {
		list, err := s.st.Reader().ListEntriesAfter(ctx, db.ListEntriesAfterParams{ThreadID: own.ThreadID, AfterSeq: sc.after, Limit: page})
		if err != nil {
			return false, err
		}
		for _, e := range list {
			sc.after = e.Seq
			if e.Type == "message" && !e.Stale && !strings.Contains(e.File, "/") && slices.Contains(userTextShas(e.Payload), own.Sha) {
				sc.seqs = append(sc.seqs, e.Seq)
			}
		}
		if len(list) < page {
			break
		}
	}
	_, found := claimInput(same, own.Tag, sc.seqs)
	if found {
		delete(s.arrivals, id)
	}
	return found, nil
}

// EntriesCurrent 报告线程的会话记录有没有追平：agent 写下的都已在库里，再等也不会有新的。机器不在跑时眼下不会再有，算追平；正在启动、
// 没有 link、正在整文件重发或没读完时返回假，过一会儿再问。orbd 太旧、答不了的，按 link 在就算追平。
func (s *Service) EntriesCurrent(ctx context.Context, id string) (bool, error) {
	t, err := s.get(ctx, id)
	if err != nil {
		return false, err
	}
	t.mu.Lock()
	orbID, resending := t.orbID, s.resendingLocked(t)
	t.mu.Unlock()
	if resending {
		return false, nil
	}
	if orbID == "" {
		return true, nil
	}
	switch s.orbState(orbID) {
	case orbStateDeleted, "deleting", orbStateFailed, "stopped", "frozen":
		return true, nil
	case orbStateReady:
	default:
		return false, nil
	}
	ok, err := s.orbs.FlushEntries(ctx, orbID, id)
	switch {
	case errors.Is(err, orbs.ErrOrbdOutdated):
		return true, nil
	case errors.Is(err, orbs.ErrOrbNotReady):
		return false, nil
	case err != nil:
		slog.Debug("threads: 会话记录还没追平", "thread", id, "orb", orbID, "err", err)
		return false, nil
	}
	return ok, nil
}

// closeSendUnsureLocked 结清一条不知道执行没有的消息：发起方凭它的键继续找证据（SendArrived），不会用同一个键重投。调用方持有 t.mu。
func (s *Service) closeSendUnsureLocked(t *thread, r *outSend) {
	untrackSendLocked(t, r)
	if err := s.st.Q.SettleThreadSendUnsure(context.Background(), db.SettleThreadSendUnsureParams{ThreadID: t.id, Key: r.key}); err != nil {
		slog.Warn("threads: 结清消息记录失败", "thread", t.id, "state", "unsure", "err", err)
	}
}
