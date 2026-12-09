package github

import (
	"context"
	"log/slog"
	"slices"
	"strconv"
	"time"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 线程的已知集合（github_seen）：线程已经看到过的检查运行。CI 回流只列出不在集合里的失败项，全部已知时不投递。
// 记入集合的来源：回流投递被 agent 接受（delivered）、共享等待返回（wait）、显式确认（ack）、出站代理能证明完整覆盖的读取（egress）。

// seenRetention 是已知集合的保留期。
const seenRetention = 30 * 24 * time.Hour

// seenDelivered 是已知集合的来源：回流投递被 agent 接受（github_seen.source；其余取值见迁移 0116）。
const seenDelivered = "delivered"

// checkRunKey / statusKey 是一次检查运行、一条提交状态在已知集合里的键。
func checkRunKey(id int64) string { return "check_run:" + strconv.FormatInt(id, 10) }
func statusKey(id int64) string   { return "status:" + strconv.FormatInt(id, 10) }

// unseenChecks 去掉线程在该 PR 上已知的检查运行；没有 ID 的（旧回流行）一律保留。
func (s *Service) unseenChecks(ctx context.Context, threadID string, repoID, number int64, checks []failedCheck) ([]failedCheck, error) {
	keys := make([]string, 0, len(checks))
	for _, c := range checks {
		if c.ID != "" {
			keys = append(keys, c.ID)
		}
	}
	if len(keys) == 0 {
		return checks, nil
	}
	known, err := s.st.Q.ListGithubSeenKeys(ctx, db.ListGithubSeenKeysParams{ThreadID: threadID, RepoID: repoID, Number: number, Keys: keys})
	if err != nil || len(known) == 0 {
		return checks, err
	}
	return slices.DeleteFunc(slices.Clone(checks), func(c failedCheck) bool { return slices.Contains(known, c.ID) }), nil
}

// markSeen 把检查运行记入线程在该 PR 上的已知集合（已有的不动）。失败只记日志：最坏是同一失败再回流一次。
func (s *Service) markSeen(ctx context.Context, threadID string, repoID, number int64, head, source string, keys []string) {
	now := s.nowMs()
	for _, k := range keys {
		if k == "" {
			continue
		}
		if err := s.st.Q.InsertGithubSeen(ctx, db.InsertGithubSeenParams{
			ThreadID: threadID, RepoID: repoID, Number: number, Key: k, HeadSha: head, Source: source, SeenAt: now,
		}); err != nil {
			slog.Warn("github: 记入已知集合失败", "thread", threadID, "key", k, "err", err)
		}
	}
}

// checkKeys 取检查运行的键。
func checkKeys(checks []failedCheck) []string {
	out := make([]string, 0, len(checks))
	for _, c := range checks {
		if c.ID != "" {
			out = append(out, c.ID)
		}
	}
	return out
}
