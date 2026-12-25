package coord

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/workitems"
)

// 事项的读取时视图与关闭守卫（M49 C3）。事项只存 Bot 声明的状态；链接对象（线程、PR、确认卡、定时）的状态在这里现查：
// 线程看 threads 行，PR 看 GitHub 缓存（经关联线程的 thread_pulls ⋈ github_pulls，或按 owner/repo#n 查），卡片看
// assistant_confirmations，定时看 schedules。缓存里没有的 PR 是「未读取」，不当成没有 PR：关闭守卫照样拦。

// itemErr 把事项服务的错误转成协调层的错误（保留错误码）。
func itemErr(err error) error {
	var we *workitems.Error
	if errors.As(err, &we) {
		return errf(we.Code, "%s", we.Message)
	}
	return err
}

// itemLinkView 现算一个事项的链接视图：自己的链接按加入顺序，线程链接之后紧跟经它现查出的 PR（derived）。
func (s *Service) itemLinkView(ctx context.Context, links []db.WorkItemLink) ([]apigen.WorkItemLinkView, error) {
	out := make([]apigen.WorkItemLinkView, 0, len(links))
	own := map[string]bool{}
	for _, l := range links {
		if l.Kind == workitems.LinkPR {
			own[strings.ToLower(l.Ref)] = true
		}
	}
	for _, l := range links {
		v := apigen.WorkItemLinkView{Kind: apigen.WorkItemLinkKind(l.Kind), Ref: l.Ref, AddedEvent: l.AddedEvent, State: apigen.WorkItemLinkStateNone}
		var derived []apigen.WorkItemLinkView
		switch l.Kind {
		case workitems.LinkThread:
			t, err := s.st.Q.GetThread(ctx, l.Ref)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				v.State = apigen.WorkItemLinkStateMissing
			case err != nil:
				return nil, err
			default:
				v.State, v.Title = threadLinkState(t), new(store.DisplayTitle(t.Title))
				pulls, err := s.st.Q.ListWorkItemThreadPulls(ctx, t.ID)
				if err != nil {
					return nil, err
				}
				for _, p := range pulls {
					ref := fmt.Sprintf("%s#%d", p.RepoFullName, p.Number)
					if own[strings.ToLower(ref)] {
						continue // 事项自己也链接了这个 PR：只列一次
					}
					own[strings.ToLower(ref)] = true
					d := prView(ref, p.State, p.Draft, p.Title, p.HtmlUrl, p.Checks, p.UpdatedAt)
					d.Derived, d.ViaThreadID = new(true), new(t.ID)
					derived = append(derived, d)
				}
			}
		case workitems.LinkPR:
			v.State = apigen.WorkItemLinkStateUnread
			if repo, n, ok := workitems.ParsePR(l.Ref); ok {
				p, err := s.st.Q.GetGithubPullByName(ctx, db.GetGithubPullByNameParams{RepoFullName: repo, Number: n})
				switch {
				case errors.Is(err, sql.ErrNoRows):
				case err != nil:
					return nil, err
				default:
					pv := prView(l.Ref, p.State, p.Draft, p.Title, p.HtmlUrl, p.Checks, p.UpdatedAt)
					v.State, v.Title, v.URL, v.Checks, v.CheckedAt = pv.State, pv.Title, pv.URL, pv.Checks, pv.CheckedAt
				}
			}
		case workitems.LinkCard:
			c, err := s.st.Q.GetAssistantConfirmation(ctx, l.Ref)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				v.State = apigen.WorkItemLinkStateMissing
			case err != nil:
				return nil, err
			default:
				v.State = cardLinkState(c.State)
			}
		case workitems.LinkSchedule:
			sc, err := s.st.Q.GetSchedule(ctx, l.Ref)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				v.State = apigen.WorkItemLinkStateMissing
			case err != nil:
				return nil, err
			default:
				v.State, v.Title = apigen.WorkItemLinkStatePaused, new(sc.Name)
				if sc.Enabled {
					v.State = apigen.WorkItemLinkStateEnabled
				}
			}
		}
		out = append(out, v)
		out = append(out, derived...)
	}
	return out, nil
}

// threadLinkState 把线程行映射成链接状态：已交付 → delivered，已归档 → stopped，其余按线程状态。
func threadLinkState(t db.Thread) apigen.WorkItemLinkViewState {
	switch {
	case t.ShippedAt != nil:
		return apigen.WorkItemLinkStateDelivered
	case t.ArchivedAt != nil:
		return apigen.WorkItemLinkStateStopped
	}
	switch t.State {
	case threads.StateWorking, threads.StateProvisioning:
		return apigen.WorkItemLinkStateWorking
	case threads.StateAwaitingInput:
		return apigen.WorkItemLinkStateNeedsYou
	case threads.StateError:
		return apigen.WorkItemLinkStateFailed
	}
	return apigen.WorkItemLinkStateCompleted
}

func cardLinkState(state string) apigen.WorkItemLinkViewState {
	switch state {
	case confirmPending:
		return apigen.WorkItemLinkStatePending
	case confirmApproved:
		return apigen.WorkItemLinkStateApproved
	case confirmRejected:
		return apigen.WorkItemLinkStateRejected
	case confirmExpired:
		return apigen.WorkItemLinkStateExpired
	case confirmFailed:
		return apigen.WorkItemLinkStateFailed
	}
	return apigen.WorkItemLinkStateMissing
}

// prView 是缓存里一个 PR 的链接视图（checkedAt 是缓存的更新时间，不冒充实时）。
func prView(ref, state string, draft bool, title, url string, checks *string, updatedAt int64) apigen.WorkItemLinkView {
	v := apigen.WorkItemLinkView{Kind: apigen.WorkItemLinkKindPr, Ref: ref, State: apigen.WorkItemLinkViewState(state), Title: new(title),
		CheckedAt: new(updatedAt)}
	if state == "open" && draft {
		v.State = apigen.WorkItemLinkStateDraft
	}
	if url != "" {
		v.URL = new(url)
	}
	if checks != nil {
		v.Checks = new(apigen.WorkItemLinkViewChecks(*checks))
	}
	return v
}

// itemOpenWork 是关闭守卫认的未完成工作：open / draft / 没读到的 PR（缓存显示 open 时保守地拦）、还活着的线程
// （provisioning、working、awaiting_input）、启用的关联定时。
func itemOpenWork(views []apigen.WorkItemLinkView) []apigen.WorkItemOpenWork {
	out := []apigen.WorkItemOpenWork{}
	for _, v := range views {
		var kind apigen.WorkItemOpenWorkKind
		switch {
		case v.Kind == apigen.WorkItemLinkKindPr && (v.State == apigen.WorkItemLinkStateOpen || v.State == apigen.WorkItemLinkStateDraft ||
			v.State == apigen.WorkItemLinkStateUnread):
			kind = apigen.WorkItemOpenWorkKindPr
		case v.Kind == apigen.WorkItemLinkKindThread && (v.State == apigen.WorkItemLinkStateWorking || v.State == apigen.WorkItemLinkStateNeedsYou):
			kind = apigen.WorkItemOpenWorkKindThread
		case v.Kind == apigen.WorkItemLinkKindSchedule && v.State == apigen.WorkItemLinkStateEnabled:
			kind = apigen.WorkItemOpenWorkKindSchedule
		default:
			continue
		}
		out = append(out, apigen.WorkItemOpenWork{Kind: kind, Ref: v.Ref, State: string(v.State)})
	}
	return out
}

// itemWaitingOn 是派生的「在等你」：待答的确认卡，或在等作答的线程（不含派生的 PR）。
func itemWaitingOn(views []apigen.WorkItemLinkView) []apigen.WorkItemWaitingOn {
	out := []apigen.WorkItemWaitingOn{}
	for _, v := range views {
		switch {
		case v.Kind == apigen.WorkItemLinkKindCard && v.State == apigen.WorkItemLinkStatePending:
			out = append(out, apigen.WorkItemWaitingOn{Kind: apigen.WorkItemWaitingOnKindCard, ID: v.Ref})
		case v.Kind == apigen.WorkItemLinkKindThread && v.State == apigen.WorkItemLinkStateNeedsYou:
			out = append(out, apigen.WorkItemWaitingOn{Kind: apigen.WorkItemWaitingOnKindThread, ID: v.Ref})
		}
	}
	return out
}

// itemView 是一个事项的 API 形状：存储的字段加现算的链接视图、未完成的工作与「在等你」。
func (s *Service) itemView(ctx context.Context, it db.WorkItem) (apigen.WorkItem, error) {
	links, err := s.items.Links(ctx, it.ID)
	if err != nil {
		return apigen.WorkItem{}, err
	}
	views, err := s.itemLinkView(ctx, links)
	if err != nil {
		return apigen.WorkItem{}, err
	}
	waiting := itemWaitingOn(views)
	return apigen.WorkItem{
		ID: it.ID, Number: it.Number, BotID: it.BotID, Title: it.Title, Icon: it.Icon, Description: it.Description, DoneMeans: it.DoneMeans,
		Status: apigen.WorkItemStatus(it.Status), WaitNote: it.WaitNote, CloseNote: it.CloseNote, Version: it.Version,
		LastEventID: it.LastEventID, OthersLastEventID: it.OthersLastEventID, CreatedBy: apigen.WorkItemCreatedBy(it.CreatedBy),
		OriginThreadID: it.OriginThreadID, CreatedAt: it.CreatedAt, UpdatedAt: it.UpdatedAt, LastActivityAt: it.LastActivityAt,
		ClosedAt: it.ClosedAt, Links: views, OpenWork: itemOpenWork(views), NeedsYou: len(waiting) > 0, WaitingOn: waiting,
	}, nil
}

// itemEventView 是一条事件的 API 形状。
func itemEventView(e db.WorkItemEvent) apigen.WorkItemEvent {
	data := map[string]any{}
	_ = json.Unmarshal([]byte(e.Data), &data)
	return apigen.WorkItemEvent{ID: e.ID, ItemID: e.ItemID, Kind: apigen.WorkItemEventKind(e.Kind), ActorKind: apigen.WorkItemEventActorKind(e.ActorKind),
		ActorBotID: e.ActorBotID, ActorThreadID: e.ActorThreadID, Data: data, Action: e.Action, CreatedAt: e.CreatedAt}
}

// updateItem 是带关闭守卫的一次写入（Bot 的 item_update、主人的 PATCH 与确认卡执行共用）：关闭（done / canceled）且没有
// force 时，先现算未完成的工作，有就报 item_has_open_work；然后把守卫看过的链接交给写入事务复核（检查后又加进来的链接
// → item_changed）。force 不查。
func (s *Service) updateItem(ctx context.Context, in workitems.UpdateInput) (db.WorkItem, []db.WorkItemEvent, error) {
	if workitems.Closed(in.Status) && !in.Force {
		cur, err := s.items.Get(ctx, in.ID)
		if err != nil {
			return db.WorkItem{}, nil, itemErr(err)
		}
		if !workitems.Closed(cur.Status) {
			links, err := s.items.Links(ctx, cur.ID)
			if err != nil {
				return db.WorkItem{}, nil, err
			}
			views, err := s.itemLinkView(ctx, links)
			if err != nil {
				return db.WorkItem{}, nil, err
			}
			if open := itemOpenWork(views); len(open) > 0 {
				parts := make([]string, len(open))
				for i, w := range open {
					parts[i] = fmt.Sprintf("%s %s (%s)", w.Kind, w.Ref, w.State)
				}
				return db.WorkItem{}, nil, errf(workitems.CodeOpenWork, "item #%d still has open work: %s. Finish or unlink it first, or close with force and a reason (a PR shown as unread is one Oryn has not read: check it yourself)",
					cur.Number, strings.Join(parts, "; "))
			}
			in.CheckedLinks = make([]workitems.Link, 0, len(links))
			for _, l := range links {
				in.CheckedLinks = append(in.CheckedLinks, workitems.Link{Kind: l.Kind, Ref: l.Ref})
			}
		}
	}
	it, evs, err := s.items.Update(ctx, in)
	return it, evs, itemErr(err)
}
