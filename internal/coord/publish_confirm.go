package coord

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/artifacts"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 公开发布的确认卡：出卡时就把版本、是否跟随与当时的发布设置定下来写进参数，卡面由这份参数生成，批准后执行的也是它。
// 期间发布设置改过、或卡是升级前挂出的没有这份绑定，都不执行，要重新出卡。

const opPublishArtifact = "publishArtifact"

const publishCardStale = "nothing was published: the publication settings changed after this card was shown, or the card predates an upgrade. " +
	"Call publishArtifact again so the owner sees a card with the current settings."

// pinPublish 把 args 里的发布请求换成定死的一份（version、follow、revision 都写明），并返回要写在卡面上的说明。
func (s *Service) pinPublish(ctx context.Context, req apiRequest, args json.RawMessage) (json.RawMessage, []confirmFact, error) {
	if s.artifacts == nil {
		return nil, nil, errf(CodeCoordinatorUnavailable, "artifacts are not configured")
	}
	var body apigen.ArtifactPublishRequest
	if err := json.Unmarshal(req.body, &body); err != nil {
		return nil, nil, errf(CodeInvalid, "bad publishArtifact body: %s", err.Error())
	}
	id := req.pathVals["id"]
	plan, err := s.artifacts.PlanPublish(ctx, id, artifacts.PublishParams{
		Access: string(body.Access), Version: body.Version, Follow: body.Follow,
		AcknowledgeFindings: body.AcknowledgeFindings != nil && *body.AcknowledgeFindings,
	})
	if err != nil {
		if oe, ok := artifacts.AsOpError(err); ok {
			err = errf(oe.Code, "%s", oe.Message)
		}
		return nil, nil, err
	}
	body.Version, body.Follow, body.Revision, body.AcknowledgeFindings = &plan.Version, &plan.Follow, &plan.Revision, nil
	if plan.Acknowledged {
		body.AcknowledgeFindings = &plan.Acknowledged
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(args, &top); err != nil {
		return nil, nil, err
	}
	if top["body"], err = json.Marshal(body); err != nil {
		return nil, nil, err
	}
	pinned, err := json.Marshal(top)
	return pinned, publishFacts(string(body.Access), plan), err
}

// publishFacts 是卡面上的两行：谁能打开、公开哪一版以及之后的新版本会不会自动公开。
func publishFacts(access string, p artifacts.PublishPlan) []confirmFact {
	n := map[string]int{"version": p.Version, "head": p.Head}
	f := confirmFact{Key: "publish", Nums: n}
	switch {
	case p.Follow && p.Version < p.Head:
		f.Code, f.Value = "follow_behind", fmt.Sprintf("Publish version %d. Version %d, which already exists, and every later version will also be published automatically.", p.Version, p.Head)
	case p.Follow:
		f.Code, f.Value = "follow", fmt.Sprintf("Publish version %d. Later versions will also be published automatically.", p.Version)
	case p.StopsFollow:
		f.Code, f.Value = "fixed_stop", fmt.Sprintf("Publish only version %d and turn off automatic updates. Later versions will not be published automatically.", p.Version)
	default:
		f.Code, f.Value = "fixed", fmt.Sprintf("Publish only version %d. Later versions will not be published automatically.", p.Version)
	}
	return []confirmFact{f, {Key: "access", Value: access, Code: access}}
}

// publishPinned 报告请求带着出卡时的绑定。
func publishPinned(req apiRequest) bool {
	rev, _ := req.bodyObj["revision"].(string)
	_, version := req.bodyObj["version"]
	_, follow := req.bodyObj["follow"]
	return rev != "" && version && follow
}

// supersedePublish 撤下对话 threadID 里同一个 artifact 还没作答的发布卡：助手改了参数重新请求，旧卡不再有效。
func (s *Service) supersedePublish(ctx context.Context, threadID, target string) {
	rows, err := s.st.Q.ListPendingAssistantConfirmations(ctx)
	if err != nil {
		slog.Warn("coord: 读取待答确认卡失败", "err", err)
		return
	}
	for _, row := range rows {
		if row.ThreadID != threadID || row.Action != actionAPICall || row.Target != target {
			continue
		}
		now := s.nowMs()
		n, err := s.st.Q.DecideAssistantConfirmation(ctx, db.DecideAssistantConfirmationParams{State: confirmExpired, DecidedAt: &now, ID: row.ID})
		if err != nil || n == 0 {
			continue // 已在别处作答；已经改了设置的，新卡执行时会核对出来
		}
		s.th.WithdrawUI(ctx, row.ThreadID, row.ID)
		s.roomCardSettled(ctx, row.ID)
	}
}

// addFacts 把 facts 放到卡面键值的最前，并把第一条的英文说明放在正文开头（旧客户端与通知只看正文）。
func (r *confirmReq) addFacts(facts []confirmFact) {
	if len(facts) == 0 {
		return
	}
	r.Card.Facts = append(facts, r.Card.Facts...)
	r.Summary = facts[0].Value + "\n" + r.Summary
}
