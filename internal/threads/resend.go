package threads

import (
	"context"
	"time"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 控制面重启后的重发（thread_sends）。网页对没等到应答的消息会在重连后用同一个幂等键再发一次，而内存里的键（keyed.go）
// 随重启没了。受理时把键落库，写给 agent 之前再记下写给了哪个进程，重发时据此三选一：
//
//   - 从没写出过：只在旧控制面的内存里排过队，照常下发；
//   - 写给了眼下这个进程：再写一次，Core 按键去重（oryn-command-dedupe.ts），不会执行两次，应答也是同一份。它在进程内只留最近
//     512 个键，所以只在写出不久、其后写出的消息也不多时这样做（resendWithin、resendNewer）；
//   - 写给了别的进程，或 Core 可能已经忘了这个键：收没收到、执行到哪都无从确认，不自动再发，答 CodeDraftSendUnconfirmed，由主人决定。
//
// 撤回、停止清掉的都是已经写给 Core 的消息，重发落在后两条里，不会再进队列。

const (
	// CodeDraftSendUnconfirmed 表示这条消息以前发过，但无法确认有没有送达（409）；没有再次下发，内容应留在输入框里。
	CodeDraftSendUnconfirmed = "draft_send_unconfirmed"
	// sendKeep 是键的保留时长，远大于网页重发的时限。
	sendKeep = 24 * time.Hour
	// resendWithin / resendNewer：写出多久之内、其后又写出不超过多少条时，相信 Core 还记得这个键。
	resendWithin = 10 * time.Minute
	resendNewer  = 256
)

func errSendUnconfirmed() error {
	return errf(CodeDraftSendUnconfirmed, "this message was sent before, but whether it reached the agent is unknown")
}

// findSends 查 key 是否记过，以及有没有别的命令发出过草稿的第 rev 版。首页草稿没有键。
func findSends(ctx context.Context, q *db.Queries, threadID, key string, rev int64) (known, others bool, err error) {
	if threadID == HomeComposerID {
		return false, false, nil
	}
	rows, err := q.ListThreadSends(ctx, db.ListThreadSendsParams{ThreadID: threadID, Key: key, Rev: rev})
	for _, r := range rows {
		if r.Key == key {
			known = true
		} else {
			others = true
		}
	}
	return known, others, err
}

// insertSend 记下一条新命令的键；没有键时什么也不做。
func (s *Service) insertSend(ctx context.Context, q *db.Queries, threadID, key string, rev int64) error {
	if key == "" {
		return nil
	}
	now := s.now()
	if err := q.PruneThreadSends(ctx, db.PruneThreadSendsParams{ThreadID: threadID, Before: now - sendKeep.Milliseconds()}); err != nil {
		return err
	}
	return q.InsertThreadSend(ctx, db.InsertThreadSendParams{ThreadID: threadID, Key: key, Rev: rev, CreatedAt: now})
}

// recordSendTx 记下一条没有认领草稿的消息的键。
func (s *Service) recordSendTx(ctx context.Context, q *db.Queries, threadID, key string) (*composerMark, error) {
	known, _, err := findSends(ctx, q, threadID, key, 0)
	if err != nil {
		return nil, err
	}
	if !known {
		err = s.insertSend(ctx, q, threadID, key, 0)
	}
	return &composerMark{key: key, replay: known}, err
}

// markSendLocked 在消息写给 agent 之前记下写给了哪个进程；重发的消息不能写给另一个进程（见文件头）。
// 记不下来就不写出，否则重启后会当成从没写出过。调用方持有 t.mu。
func (s *Service) markSendLocked(t *thread, key string, p *pendingCmd) error {
	if key == "" {
		return nil
	}
	ctx, now := context.Background(), s.now()
	if p == nil || p.composer == nil || !p.composer.replay {
		return s.st.Q.MarkThreadSend(ctx, db.MarkThreadSendParams{Proc: t.rxProc, WrittenAt: now, ThreadID: t.id, Key: key})
	}
	n, err := s.st.Q.MarkThreadResend(ctx, db.MarkThreadResendParams{Proc: t.rxProc, WrittenAt: now, ThreadID: t.id, Key: key,
		Since: now - resendWithin.Milliseconds(), Newer: resendNewer})
	if err == nil && n == 0 {
		return errSendUnconfirmed()
	}
	return err
}

// checkResendWithheld 把「带着禁发的图」换成更准确的说法：这个键的消息以前已经写给过 agent（那时还没打码，或者已被撤回、去图后
// 重发），不能说它没有发送。两种情况都不会再写出。
func (s *Service) checkResendWithheld(ctx context.Context, threadID, key string, withheld error) error {
	if key == "" {
		return withheld
	}
	rows, err := s.st.Q.ListThreadSends(ctx, db.ListThreadSendsParams{ThreadID: threadID, Key: key, Rev: -1})
	if err != nil || len(rows) == 0 || rows[0].Proc == "" {
		return withheld
	}
	return errSendUnconfirmed()
}
