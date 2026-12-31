package github

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

type intakeFailure string

const (
	intakeStore   intakeFailure = "store_unavailable"
	intakeFull    intakeFailure = "quota_full"
	intakeExpired intakeFailure = "quota_expired"
)

// HTTP 客户端的超时也可能包着 DeadlineExceeded，仍按上游故障处理。
func intakeReadFailed(err error) bool {
	return store.ReadFailed(err) && !IsUpstream(err)
}

// dropIntake 只在确定不再处理时通知。项目表读不出时仍可按仓库编号从线程关联表找回目标。
func (s *Service) dropIntake(ctx context.Context, row db.GithubDelivery, k subjectKey, reason intakeFailure) {
	if s.n != nil && k.number != 0 {
		var ev hookEvent
		if err := json.Unmarshal(row.Payload, &ev); err == nil {
			if err := s.tellIntake(ctx, k, row.Event, ev, reason); err != nil {
				slog.Warn("github: 未能记录漏送通知，保留投递", "guid", row.Guid, "err", err)
				return
			}
		}
	}
	s.finish(ctx, row.Guid, "error:"+string(reason))
}

func (s *Service) tellIntake(ctx context.Context, k subjectKey, event string, ev hookEvent, reason intakeFailure) error {
	var tgt listenTarget
	var err error
	if ev.PullRequest != nil || ev.Issue != nil && ev.Issue.isPull() {
		tgt, _, err = s.pullTarget(ctx, k.repoID, k.number)
	}
	if err == nil && tgt.threadID == "" && ev.Issue != nil {
		tgt, _, err = s.issueTarget(ctx, k.repoID, k.number)
	}
	if err != nil {
		return err
	}
	key := tgt.threadID
	if key == "" {
		key = fmt.Sprintf("%d#%d", k.repoID, k.number)
	}
	if s.intakeTold[key][reason] {
		return nil
	}
	kindZH, kindEN, text := "评论", "comment", ev.Comment.Body
	switch event {
	case "pull_request_review":
		kindZH, kindEN, text = "评审", "review", deref(ev.Review.Body)
	case "pull_request_review_comment":
		kindZH, kindEN = "行内评论", "inline comment"
	case "issues":
		kindZH, kindEN = "issue 事件", "issue event"
	}
	zh, en := quoteItems([]outboxItem{{Actor: ev.Sender.Login, Body: text}})
	at := fmt.Sprintf("%s#%d", ev.Repository.FullName, k.number)
	whyZH, whyEN := "GitHub 限流，等待队列已满", "GitHub rate limit: the queue is full"
	switch reason {
	case intakeStore:
		whyZH, whyEN = "重试后仍读不到本地数据", "Local data is still unavailable after retries"
	case intakeExpired:
		whyZH, whyEN = "等了 24 小时仍受 GitHub 限流", "GitHub was still rate limiting requests after 24 hours"
	}
	body := s.st.OwnerText(ctx,
		fmt.Sprintf("%s 的%s没送到：%s。%s，请到 GitHub 查看这条和后续消息。", at, kindZH, zh, whyZH),
		fmt.Sprintf("Undelivered %s on %s: %s. %s. Check GitHub for this and later updates.", kindEN, at, en, whyEN))
	if tgt.threadID != "" {
		err = s.n.PostThread(ctx, tgt.threadID, "error", body)
	} else {
		err = s.n.PostSystem(ctx, "error", s.st.OwnerText(ctx, "GitHub 消息未送达", "GitHub update not delivered"), body, githubSettingsPath)
	}
	if err == nil {
		if s.intakeTold == nil {
			s.intakeTold = make(map[string]map[intakeFailure]bool)
		}
		if s.intakeTold[key] == nil {
			s.intakeTold[key] = make(map[intakeFailure]bool)
		}
		s.intakeTold[key][reason] = true
	}
	return err
}
