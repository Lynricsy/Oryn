package notify

import (
	"context"
	"log/slog"
	"slices"
	"strings"

	"github.com/Lynricsy/Oryn/internal/transcript"
)

// lastAnswers 返回最近一轮说完的全部答复，没有则空。
func (s *Service) lastAnswers(ctx context.Context, threadID string) []transcript.Answer {
	answers, err := s.st.LastAnswers(ctx, threadID)
	if err != nil {
		slog.Warn("notify: 读取最近一轮的答复失败", "thread", threadID, "err", err)
	}
	return answers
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
	if len(answers) < 2 {
		return plainSummary(strings.Join(transcript.AnswerTexts(answers), ""), maxPushBody)
	}
	lead := len(answers) - 1
	for lead > 0 && answers[lead].Supplement {
		lead--
	}
	var notes []string
	for _, a := range answers[lead+1:] {
		notes = append(notes, s.st.OwnerText(ctx, "顾问提醒后有补充：", "Added after advisor review: ")+plainOneLine(a.Text, maxPushBody))
	}
	for _, a := range slices.Backward(answers[:lead]) {
		notes = append(notes, s.st.OwnerText(ctx, "之前：", "Earlier: ")+plainOneLine(a.Text, maxPushBody))
	}
	// 其余各段合起来至多占一半，结论用剩下的
	tail := plainSummary(strings.Join(notes, "\n\n"), maxPushBody/2)
	return plainSummary(answers[lead].Text, maxPushBody-len([]rune(tail))-1) + "\n" + tail
}

// doneBody 给出完成通知的正文：总结已成功且依据的仍是这几段答复时用总结，否则用确定性摘要。
func (s *Service) doneBody(ctx context.Context, answers []transcript.Answer, job *summaryJob) string {
	if job != nil && job.finished() && job.text != "" && job.source == answersSource(answers) {
		return plainSummary(job.text, maxPushBody)
	}
	return s.doneText(ctx, answers)
}
