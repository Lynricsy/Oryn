package notify

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// noteHeldLocked 记下回到 working 时有没有一条还没发出的完成通知（会被取消），在这次活动结束时返回。顾问或后台任务又唤醒了 agent，
// 它只回一句 [SILENT]，前面说完的结论仍要通知；已经通知过的不再发。调用方持有 s.mu，且须在取消定时器之前调用。
func (s *Service) noteHeldLocked(ev threads.StateEvent) bool {
	switch ev.State {
	case threads.StateWorking:
		if s.timers[ev.ThreadID][timerKey{kind: KindDone}] != nil {
			s.held[ev.ThreadID] = true
		}
	case threads.StateIdle, threads.StateError:
		held := s.held[ev.ThreadID]
		delete(s.held, ev.ThreadID)
		return held
	}
	return false
}

// lastAnswers 返回最近一轮说完的全部答复，没有则空；没什么要说的（[SILENT]）几段去掉，整轮都是时 nothing 为真。
func (s *Service) lastAnswers(ctx context.Context, threadID string) (answers []transcript.Answer, nothing bool) {
	answers, err := s.st.LastAnswers(ctx, threadID)
	if err != nil {
		slog.Warn("notify: 读取最近一轮的答复失败", "thread", threadID, "err", err)
	}
	return transcript.Spoken(answers)
}

// answersSource 是交给摘要模型的原文：一轮里说完的答复按顺序全给，补充的标明。
func answersSource(answers []transcript.Answer) string {
	texts := transcript.AnswerTexts(answers)
	for i, a := range answers {
		if a.Supplement {
			texts[i] = "[Added after a reviewer's note; where it differs from the text above, this is the correct version]\n" + texts[i]
		}
	}
	return transcript.JoinTexts(texts, summaryInputRunes)
}

// doneText 是完成通知的确定性正文：先写结论，再写顾问提醒后的补充。一轮里有几段结论（后台任务结束后又说了一次）时，先写最近
// 的，前面的随后。
func (s *Service) doneText(ctx context.Context, answers []transcript.Answer) string {
	if len(answers) == 0 {
		return ""
	}
	lead := len(answers) - 1
	for lead > 0 && answers[lead].Supplement {
		lead--
	}
	var notes []string
	add := func(a transcript.Answer, label string) {
		if t := cutRunes(strings.Join(conclusionLines(a.Text), " "), maxPushBody); t != "" {
			notes = append(notes, label+t)
		}
	}
	for _, a := range answers[lead+1:] {
		add(a, s.st.OwnerText(ctx, "补充：", "Update: "))
	}
	for _, a := range slices.Backward(answers[:lead]) {
		add(a, s.st.OwnerText(ctx, "之前：", "Earlier: "))
	}
	lines := conclusionLines(answers[lead].Text)
	if len(notes) == 0 {
		return truncateLines(lines, maxPushBody)
	}
	// 其余各段合起来至多占一半，每段都分得到；结论用剩下的。各段都已是一行纯文本
	tail := strings.ReplaceAll(transcript.JoinTexts(notes, maxPushBody/2), "\n\n", "\n")
	return strings.TrimPrefix(truncateLines(lines, maxPushBody-utf8.RuneCountInString(tail)-1)+"\n"+tail, "\n")
}

// doneBody 给出完成通知的正文：总结已成功且依据的仍是这几段答复时用总结，否则用确定性摘要。
func (s *Service) doneBody(ctx context.Context, answers []transcript.Answer, job *summaryJob) string {
	if job != nil && job.finished() && job.text != "" && job.source == answersSource(answers) {
		return truncateLines(conclusionLines(job.text), maxPushBody)
	}
	return s.doneText(ctx, answers)
}
