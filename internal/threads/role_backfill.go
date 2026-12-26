package threads

import (
	"context"
	"log/slog"
	"time"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// stateRoleCursor 是升级后补模型 role 的游标（stats_state；由迁移 0192 写入，补完后删除）：比它小的线程 id 还没补。
const stateRoleCursor = "model_role_cursor"

// roleBackfillBatch 是每个事务最多处理的线程数，roleBackfillHold 是一个事务占用写连接的时间上限（到了就提交，
// 正在算的那条算完为止），roleBackfillPause 是两批之间让出写连接的时间。
const (
	roleBackfillBatch = 50
	roleBackfillHold  = 25 * time.Millisecond
	roleBackfillPause = 50 * time.Millisecond
)

// BackfillModelRoles 为升级前的线程补上模型 role，从新到旧分批；没有游标（已补完）时立即返回。
// 每批在一个事务里用入库同一个 syncRole 现算并推进游标：与新消息的写入先后都以库里最新的条目为准，中断后从游标续作。
// 没归档的线程补完即推送，列表不用刷新；归档的在下次读取时带上。
func (s *Service) BackfillModelRoles(ctx context.Context) error {
	cur, ok, err := getState(ctx, s.st.Q, stateRoleCursor)
	if err != nil || !ok {
		return err
	}
	start, done := time.Now(), 0
	for {
		page := db.ListModelRoleBackfillThreadsParams{BeforeID: cur, Limit: roleBackfillBatch}
		// 旧条目多半不在缓存里：先用只读连接读一遍，写事务里重算时不用占着写连接等磁盘。读到的结果不用，以事务里的为准
		warm, err := s.st.Reader().ListModelRoleBackfillThreads(ctx, page)
		if err != nil {
			return err
		}
		for _, r := range warm {
			if _, _, err := branchRole(ctx, s.st.Reader(), r.ID, r.LeafEntryID); err != nil {
				return err
			}
		}
		var changed []string
		var n int
		err = s.st.Tx(ctx, func(q *db.Queries) error {
			began := time.Now()
			rows, err := q.ListModelRoleBackfillThreads(ctx, page)
			if err != nil {
				return err
			}
			if len(rows) == 0 {
				return q.DeleteStatsState(ctx, stateRoleCursor)
			}
			for _, r := range rows {
				moved, err := syncRole(ctx, q, r.ID, r.LeafEntryID)
				if err != nil {
					return err
				}
				if moved && r.ArchivedAt == nil {
					changed = append(changed, r.ID)
				}
				cur, n = r.ID, n+1
				if time.Since(began) > roleBackfillHold {
					break
				}
			}
			return q.SetStatsState(ctx, db.SetStatsStateParams{Key: stateRoleCursor, Value: cur})
		})
		if err != nil {
			return err
		}
		if n == 0 {
			slog.Info("threads: 已补上旧线程的模型 role", "threads", done, "duration", time.Since(start))
			return nil
		}
		done += n
		for _, id := range changed {
			if t, err := s.get(ctx, id); err == nil {
				t.mu.Lock()
				s.publish(ctx, id)
				t.mu.Unlock()
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(roleBackfillPause):
		}
	}
}
