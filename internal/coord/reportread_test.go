package coord

import (
	"context"

	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/threads/threadstest"
)

type deliverFunc func(ctx context.Context, threadID string, m threads.AutoMessage, ack func(error)) (func() bool, error)

// reads 让假投递 fn 留下真投递会留下的记录：发送队列里的一行与写出位置；应答接受之后，收件的对话随即读到它（会话里出现那条消息）。
func reads(c *Service, fn deliverFunc) deliverFunc {
	return accepts(c, fn, func(ctx context.Context, conv string, m threads.AutoMessage) { c.read(ctx, conv, m.Text) })
}

// accepts 同 reads，应答接受之后做什么由 then 决定；nil = 还没读到。
func accepts(c *Service, fn deliverFunc, then func(ctx context.Context, conv string, m threads.AutoMessage)) deliverFunc {
	return func(ctx context.Context, conv string, m threads.AutoMessage, ack func(error)) (func() bool, error) {
		if m.Key == "" || ack == nil {
			return fn(ctx, conv, m, ack)
		}
		ctx = context.WithoutCancel(ctx)
		c.sent(ctx, conv, m, "written")
		cancel, err := fn(ctx, conv, m, func(err error) {
			if err != nil {
				_ = c.st.Q.FailTaggedInput(ctx, db.FailTaggedInputParams{Failed: new(err.Error()), ThreadID: conv, Tag: m.Key, Sha: threadstest.Sha(m.Text)})
				c.sent(ctx, conv, m, "returned")
			} else {
				c.sent(ctx, conv, m, "done")
				if then != nil {
					then(ctx, conv, m)
				}
			}
			ack(err)
		})
		if err != nil { // 没有受理：队列里什么也没留下
			_, _ = c.st.DB.ExecContext(ctx, `DELETE FROM thread_sends WHERE thread_id = ? AND key = ?`, conv, m.Key)
			_, _ = c.st.DB.ExecContext(ctx, `DELETE FROM tagged_inputs WHERE thread_id = ? AND tag = ?`, conv, m.Key)
		}
		return cancel, err
	}
}

// sent 把投递 m 在 conv 的发送队列里记成 state；收件的对话已经不在时没有地方记。
func (s *Service) sent(ctx context.Context, conv string, m threads.AutoMessage, state string) {
	if state == "written" {
		if threadstest.Written(ctx, s.st, conv, m.Key, m.Text) != nil {
			return
		}
	}
	_, _ = s.st.DB.ExecContext(ctx, `INSERT INTO thread_sends (thread_id, key, rev, seq, state, origin, peer, created_at)
VALUES (?1, ?2, 0, (SELECT COALESCE(MAX(seq), 0) + 1 FROM thread_sends WHERE thread_id = ?1), ?3, 1, ?4, ?5)
ON CONFLICT (thread_id, key) DO UPDATE SET state = excluded.state`, conv, m.Key, state, m.Peer, s.nowMs())
}

// read 让对话 conv 读到正文 text：主会话里出现那条 user 消息。
func (s *Service) read(ctx context.Context, conv, text string) {
	if threadstest.Append(ctx, s.st, conv, s.nowMs(), threadstest.User(text)) == nil {
		s.EntriesAppended(conv)
	}
}
