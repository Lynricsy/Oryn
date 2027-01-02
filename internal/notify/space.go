package notify

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// Space 协调对话的通知（spaces.notify_level）：档位在发出那一刻现读，改了立即生效。
//
//   - all：每个回合结束都通知。
//   - important：线程回报、定时与别的 agent 触发的回合结束时不通知（未读点由线程服务照常置）；主人发起的回合、提问卡与
//     其它待答请求、出错、协调者的主动通知照常。
//   - off：都不推送；待答请求、出错与主动通知仍写进通知列表，写入时就已读（见 record）。

const (
	levelImportant = string(apigen.SpaceNotifyImportant)
	levelOff       = string(apigen.SpaceNotifyOff)
)

// questionTurnWait 是提问卡通知等回合结束的上限：同一回合里接连挂出的卡合成一条，回合很长时也不让主人一直等。
const questionTurnWait = time.Minute

// questionIDPrefix 是提问卡 id 的前缀（coord 以 ids.New("oqs") 生成）。
const questionIDPrefix = "oqs_"

// questionIDs 返回提问卡通知包含的卡 id（request_id 以「,」相连）；其它通知为 nil。
func questionIDs(n db.Notification) []string {
	if n.Kind != KindInput || n.RequestID == nil || !strings.HasPrefix(*n.RequestID, questionIDPrefix) {
		return nil
	}
	return strings.Split(*n.RequestID, ",")
}

// questionKey 是一个对话里还没发出的提问卡通知（一批卡共用一个定时器）。
var questionKey = timerKey{kind: KindInput, request: "questions"}

// spaceOf 返回协调对话所属的 Space；不是 Space 的协调对话（或读不到）时为零值，按照常通知处理。
func (s *Service) spaceOf(ctx context.Context, th apigen.Thread) db.Space {
	if th.Kind == nil || *th.Kind != apigen.ThreadKindSpace {
		return db.Space{}
	}
	sp, err := s.st.Q.GetSpaceByThread(ctx, th.ID)
	if err != nil {
		slog.Warn("notify: 读取 Space 的通知档位失败，照常通知", "thread", th.ID, "err", err)
		return db.Space{}
	}
	return sp
}

// doneWithheld 报告 Space 协调对话的这次完成按档位不通知。
func (pt *pendingTimer) doneWithheld(level string) bool {
	return level == levelOff || level == levelImportant && pt.auto && !pt.owed
}

// QuestionAsked 登记一张新挂出的提问卡。inTurn 为真表示协调者的回合还在跑：等回合结束（至多 questionTurnWait）再发，
// 期间挂出的卡并入同一条。有人在看时与其它待答请求一样暂缓，离开后仍未作答再发。
func (s *Service) QuestionAsked(threadID, questionID string, inTurn bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.cfg.Now()
	pt := &pendingTimer{since: now, inTurn: inTurn, questions: []string{questionID}}
	if old := s.timers[threadID][questionKey]; old != nil {
		pt.since, pt.questions = old.since, append(slices.Clone(old.questions), questionID)
	}
	s.scheduleInputLocked(threadID, questionKey, pt, now, s.cfg.Presence.Watch(threadID, now, s.cfg.PresenceIdle))
}

// QuestionSettled 在提问卡结掉（作答、忽略、撤回、过期、归档）之后调用：还没发出的从那一批里去掉，已发出的在它包含的卡
// 都结掉之后标为已解决并撤回推送。
func (s *Service) QuestionSettled(threadID, questionID string) {
	s.mu.Lock()
	if old := s.timers[threadID][questionKey]; old != nil && slices.Contains(old.questions, questionID) {
		if len(old.questions) == 1 {
			s.cancelLocked(threadID, questionKey)
		} else {
			// 换指针让已入队的旧回调失效
			next := *old
			next.questions = slices.DeleteFunc(slices.Clone(old.questions), func(id string) bool { return id == questionID })
			s.scheduleInputLocked(threadID, questionKey, &next, s.cfg.Now(), old.watch)
		}
	}
	s.queue = append(s.queue, event{kind: evQuestionSettled, threadID: threadID, requestID: questionID})
	s.mu.Unlock()
	signal(s.wake)
}

// questionTurnOverLocked 在回合结束时把等着的提问卡通知改为普通去抖，返回这个回合是否有刚挂出、还没通知的卡。
// 调用方持有 s.mu。
func (s *Service) questionTurnOverLocked(threadID string) bool {
	old := s.timers[threadID][questionKey]
	if old == nil || !old.inTurn {
		return false
	}
	next := *old
	next.inTurn = false
	now := s.cfg.Now()
	s.scheduleInputLocked(threadID, questionKey, &next, now, s.cfg.Presence.Watch(threadID, now, s.cfg.PresenceIdle))
	return true
}

// questionNotice 填好一批提问卡的通知：request_id 是各卡 id 以「,」相连。已结掉或已经通知过的（orynd 重启后重新登记）不算；
// 一张都不剩时返回 false。
func (s *Service) questionNotice(ctx context.Context, threadID string, questions []string, p *db.InsertNotificationParams) (bool, error) {
	rows, err := s.st.Q.ListPendingOwnerQuestions(ctx, threadID)
	if err != nil {
		return false, err
	}
	var ids, texts []string
	for _, r := range rows {
		if !slices.Contains(questions, r.ID) {
			continue
		}
		sent, err := s.st.Q.ListQuestionNotifications(ctx, db.ListQuestionNotificationsParams{ThreadID: threadID, QuestionID: r.ID})
		if err != nil {
			return false, err
		}
		if len(sent) == 0 {
			ids, texts = append(ids, r.ID), append(texts, r.Question)
		}
	}
	if len(ids) == 0 {
		return false, nil
	}
	p.RequestID = new(strings.Join(ids, ","))
	p.Body = Plain(texts[0])
	if len(texts) > 1 {
		// 每个问题一行，都露出开头
		for i, t := range texts {
			texts[i] = fmt.Sprintf("%d. %s", i+1, plainOneLine(t, maxPushBody/len(texts)-4))
		}
		p.Body = strings.Join(texts, "\n")
	}
	return true, nil
}

// resolveQuestion 把包含这张卡、且所含的卡都已结掉的通知标为已解决。
func (s *Service) resolveQuestion(ctx context.Context, threadID, questionID string) {
	sent, err := s.st.Q.ListQuestionNotifications(ctx, db.ListQuestionNotificationsParams{ThreadID: threadID, QuestionID: questionID})
	if err != nil || len(sent) == 0 {
		if err != nil {
			slog.Warn("notify: 读取提问卡的通知失败", "thread", threadID, "question", questionID, "err", err)
		}
		return
	}
	var open []string
	for _, n := range sent {
		if n.ResolvedAt == nil {
			open = append(open, n.ID)
		}
	}
	if len(open) == 0 {
		return
	}
	rows, err := s.st.Reader().ListInputResolutions(ctx, open)
	if err != nil {
		slog.Warn("notify: 读取提问卡结局失败", "thread", threadID, "err", err)
		return
	}
	for _, row := range rows {
		if row.Outcome != "pending" {
			s.resolve(ctx, threadID, row.RequestID, apigen.WsServerNotificationsResolvedReason(row.Outcome))
		}
	}
}

// 主动通知的结局。
const (
	NoticeSent     = "sent"
	NoticeWatching = "owner_is_watching"
	NoticeOff      = "notifications_off"
)

// SpaceNotice 发出协调者的主动通知（notify_owner），返回结局：主人正在看这个对话时不发；档位为 off 时只写进通知列表。
func (s *Service) SpaceNotice(ctx context.Context, threadID, text string) (string, error) {
	if s.Watching(threadID) {
		return NoticeWatching, nil
	}
	sp, err := s.st.Q.GetSpaceByThread(ctx, threadID)
	if err != nil {
		return "", err
	}
	if err := s.postThread(ctx, threadID, KindDone, text, true); err != nil {
		return "", err
	}
	if sp.NotifyLevel == levelOff {
		return NoticeOff, nil
	}
	return NoticeSent, nil
}

// noteOwedLocked 记下主人发起的回合是否还欠一条完成通知，返回这次状态变化时欠着的值：主人的回合刚结束、去抖还没到点，线程回报就
// 开启了下一个回合，那条通知会被取消；后一个回合虽是自动的，结束时仍要通知。主人看过（reconsiderLocked）或出错后不再欠。
// 调用方持有 s.mu，且须在取消定时器之前调用。
func (s *Service) noteOwedLocked(ev threads.StateEvent) bool {
	switch ev.State {
	case threads.StateWorking:
		if pt := s.timers[ev.ThreadID][timerKey{kind: KindDone}]; pt != nil && (!pt.auto || pt.owed) {
			s.owed[ev.ThreadID] = true
		}
	case threads.StateIdle, threads.StateError:
		owed := s.owed[ev.ThreadID]
		delete(s.owed, ev.ThreadID)
		return owed
	}
	return false
}
