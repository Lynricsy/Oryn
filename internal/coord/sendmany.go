package coord

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// send_message 的 threads：同一段正文一次发给多条线程，每条可以另附一小段补充。
//
//   - 目标校验、投递、回报登记与操作记录逐条做，和单发走同一段代码；一条没发出去不影响别的。
//   - 限流按条数从单发的同一份额度里扣，不够时一条都不发。
//   - 投递带幂等键（对话 + 正文 + 补充，落在 thread_sends）：没拿到结果就重试整批时，repeatWindow 内已经收到的线程不再发。
//     单发没有这层去重，确实要再说一遍同样的话用 threadId。

const (
	// maxSendThreads 是一次最多发给几条线程：每条线程做完都会送回一份回报，额度（sendMessageRules）也只有每 10 分钟 60 条，
	// 一次用掉三分之一为止。
	maxSendThreads = 20
	// repeatWindow 是认作重试的时限，与限流的窗口相同：更久之后再发同样的话（定时催进度）是有意的。
	repeatWindow = 10 * time.Minute
)

// codeNotSent 是一条都没发出去时的错误码；原因各条自己写。
const codeNotSent = "not_sent"

// 发出去的线程的状态；没发出去的，状态是单发时的错误码。
const (
	sendStatusSent        = "sent"
	sendStatusWaiting     = "waiting"      // 收下了，还没交给 agent（多半在等环境唤醒）
	sendStatusAlreadySent = "already_sent" // 重试：刚才已经发过
	sendStatusUnconfirmed = "unconfirmed"  // 重试：刚才发过，但收下它的进程没了，不知道执行没有
)

// codeNotDelivered 是投出后马上被退回：那条线程的 agent 没有接。
const codeNotDelivered = "not_delivered"

// sendAccepted 是那条线程收下过的状态，其余都是没发出去。
var sendAccepted = map[string]bool{sendStatusSent: true, sendStatusWaiting: true, sendStatusAlreadySent: true, sendStatusUnconfirmed: true}

// sendTarget 是 threads 的一项。
type sendTarget struct {
	ThreadID string `json:"threadId"`
	Note     string `json:"note"`
}

type sendResult struct {
	ThreadID string `json:"threadId"`
	Status   string `json:"status"`
	Error    string `json:"error,omitempty"`
}

// sendTargets 合并重复的线程并校验条数。同一条线程给了两段不同的补充时不猜用哪段。
func sendTargets(list []sendTarget) ([]sendTarget, error) {
	var out []sendTarget
	at := map[string]int{}
	for _, t := range list {
		t.ThreadID, t.Note = strings.TrimSpace(t.ThreadID), strings.TrimSpace(t.Note)
		i, seen := at[t.ThreadID]
		switch {
		case !seen:
			at[t.ThreadID] = len(out)
			out = append(out, t)
		case out[i].Note == "":
			out[i].Note = t.Note
		case t.Note != "" && t.Note != out[i].Note:
			return nil, errf(CodeInvalid, "nothing was sent: %s is listed twice with different notes; list it once", t.ThreadID)
		}
	}
	if len(out) > maxSendThreads {
		return nil, errf(CodeInvalid, "nothing was sent: %d threads given, at most %d per call; split them into several calls", len(out), maxSendThreads)
	}
	return out, nil
}

// batchKey 是批量投递的幂等键；slot 是 repeatWindow 的第几格，过了时限键就不同。
func batchKey(conv, body string, slot int64) string {
	sum := sha256.Sum256([]byte(conv + "\n" + body))
	return fmt.Sprintf("many_%x_%x", sum[:16], slot)
}

// sentRecently 查 repeatWindow 内有没有用批量把 body 发给过 threadID：发过的返回 already_sent 或 unconfirmed，没有的为空。
// 键里的格按整批开始的时间算，受理可能晚到下一格，所以多查一格。调用方持 repMu。
func (s *Service) sentRecently(ctx context.Context, conv, threadID, body string, now time.Time) (string, error) {
	slot := now.UnixMilli() / repeatWindow.Milliseconds()
	for n := slot; n >= slot-2; n-- {
		sent, err := s.th.KeyedSend(ctx, threadID, batchKey(conv, body, n))
		switch {
		case err != nil:
			return "", err
		case sent.At <= now.Add(-repeatWindow).UnixMilli():
		case sent.Unsure:
			return sendStatusUnconfirmed, nil
		default:
			return sendStatusAlreadySent, nil
		}
	}
	return "", nil
}

// sendToMany 执行带 threads 的 send_message。全都没发出去时返回错误，正文在首行之后附各条的结果。
func (s *Service) sendToMany(ctx context.Context, c toolCtx, a sendMessageArgs) (any, error) {
	audit := func(target, body string, err error) {
		s.audit(ctx, c.Kind, c.ThreadID, c.OwnerTurn, string(apigen.ActionSendMessage), target, "", body, err)
	}
	var err error
	if a.ThreadID != "" || a.Space != "" || a.ReplyTo != "" || a.NeedsReply {
		err = errf(CodeInvalid, "nothing was sent: threads cannot be combined with threadId, space, replyTo or needsReply")
	} else {
		a.Threads, err = sendTargets(a.Threads)
	}
	if err != nil {
		audit("", a.Message, err)
		return nil, err
	}

	results := make([]sendResult, len(a.Threads))
	bodies := make([]string, len(a.Threads))
	fail := func(i int, err error) {
		audit(a.Threads[i].ThreadID, bodies[i], err)
		results[i] = s.sendFailure(ctx, c, a.Threads[i].ThreadID, err)
	}
	for i, t := range a.Threads {
		results[i].ThreadID, bodies[i] = t.ThreadID, a.Message
		if t.Note != "" {
			bodies[i] += "\n\n" + t.Note
		}
		if _, err := s.resolveActTarget(ctx, c, t.ThreadID, true); err != nil {
			fail(i, err)
		}
	}

	s.repMu.Lock()
	defer s.repMu.Unlock()
	now := s.cfg.Now()
	var due []int
	for i, r := range results {
		if r.Status != "" {
			continue
		}
		sent, err := s.sentRecently(ctx, c.ThreadID, r.ThreadID, bodies[i], now)
		switch {
		case err != nil:
			fail(i, err)
		case sent != "":
			results[i].Status = sent
		default:
			due = append(due, i)
		}
	}
	if ok, left, retry := s.lim.takeN(c.ThreadID+"|send_message", now, len(due), sendMessageRules); !ok {
		err := errf(CodeRateLimited, "nothing was sent: this needs %d messages, and %d of the %d per 10 minutes are left in this conversation. Try again in %d minute(s), listing only the threads marked rate_limited",
			len(due), left, sendMessageRules[0].n, int(math.Ceil(retry.Sub(now).Minutes())))
		for _, i := range due {
			audit(results[i].ThreadID, bodies[i], err)
			results[i].Status = CodeRateLimited
		}
		return nil, withResults(err, results)
	}
	slot := now.UnixMilli() / repeatWindow.Milliseconds()
	for _, i := range due {
		id := results[i].ThreadID
		key := batchKey(c.ThreadID, bodies[i], slot)
		err := s.sendToThread(ctx, c, id, bodies[i], a.Steer == nil || *a.Steer, key)
		results[i].Status = sendStatusSent
		if err == nil {
			switch sent, qerr := s.th.KeyedSend(ctx, id, key); {
			case qerr != nil: // 已经收下，只是查不到走到了哪一步
			case sent.Queued:
				results[i].Status = sendStatusWaiting
			case sent.At == 0:
				err = errf(codeNotDelivered, "the thread's agent did not take it")
			}
		}
		if err != nil {
			fail(i, err)
			continue
		}
		audit(id, bodies[i], nil)
	}

	if !slices.ContainsFunc(results, func(r sendResult) bool { return sendAccepted[r.Status] }) {
		return nil, withResults(errf(codeNotSent, "no thread got the message"), results)
	}
	return resultsBody(results), nil
}

// resultsBody 是各条的结果，加上出现了的状态各自的说明。
func resultsBody(results []sendResult) map[string]any {
	seen, failed := map[string]bool{}, false
	for _, r := range results {
		seen[r.Status] = true
		failed = failed || !sendAccepted[r.Status]
	}
	var notes []string
	if failed {
		notes = append(notes, "Threads with an error did not get the message. If you retry, list only those.")
	}
	if seen[sendStatusWaiting] {
		notes = append(notes, "waiting: accepted and kept, delivered in order once the thread's agent is up; do not send it again.")
	}
	if seen[sendStatusAlreadySent] {
		notes = append(notes, "already_sent: this conversation sent that thread the same text within the last 10 minutes, so it was not sent again. To repeat it on purpose, use threadId.")
	}
	if seen[sendStatusUnconfirmed] {
		notes = append(notes, "unconfirmed: sent within the last 10 minutes, but the agent that took it is gone and may or may not have acted on it, so it was not sent again. Read the thread first; if it is missing there, send it with threadId.")
	}
	res := map[string]any{"results": results}
	if len(notes) > 0 {
		res["note"] = strings.Join(notes, " ")
	}
	return res
}

// withResults 在错误的首行之后附上各条的结果：Core 只留下出错结果的文本，网页从这里取。
func withResults(err error, results []sendResult) error {
	return errf(errCode(err), "%s\n%s", errMessage(err), jsonText(resultsBody(results)))
}

// sendFailure 是一条没发出去的结果；给 Space 协调者的原因同单发一样先脱敏。
func (s *Service) sendFailure(ctx context.Context, c toolCtx, threadID string, err error) sendResult {
	r := failResult(err)
	if c.inSpace() {
		c.Args, _ = json.Marshal(sendTarget{ThreadID: threadID})
		r = s.redactToolError(ctx, c, r)
	}
	code, msg, _ := strings.Cut(r.Text, ": ")
	return sendResult{ThreadID: threadID, Status: code, Error: msg}
}
