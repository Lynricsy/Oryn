package notify

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"unicode/utf8"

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
	if len(answers) == 0 {
		return ""
	}
	lead := len(answers) - 1
	for lead > 0 && answers[lead].Supplement {
		lead--
	}
	var notes []string
	add := func(a transcript.Answer, label string) {
		if t := plainOneLine(a.Text, maxPushBody); t != "" {
			notes = append(notes, label+t)
		}
	}
	for _, a := range answers[lead+1:] {
		add(a, s.st.OwnerText(ctx, "补充：", "Update: "))
	}
	for _, a := range slices.Backward(answers[:lead]) {
		add(a, s.st.OwnerText(ctx, "之前：", "Earlier: "))
	}
	if len(notes) == 0 {
		return plainSummary(answers[lead].Text, maxPushBody)
	}
	// 其余各段合起来至多占一半，每段都分得到；结论用剩下的。各段都已是一行纯文本
	tail := strings.ReplaceAll(transcript.JoinTexts(notes, maxPushBody/2), "\n\n", "\n")
	return strings.TrimPrefix(plainSummary(answers[lead].Text, maxPushBody-utf8.RuneCountInString(tail)-1)+"\n"+tail, "\n")
}

// doneBody 给出完成通知的正文：总结已成功且依据的仍是这几段答复时用总结，否则用确定性摘要。
func (s *Service) doneBody(ctx context.Context, answers []transcript.Answer, job *summaryJob) string {
	if job != nil && job.finished() && job.text != "" && job.source == answersSource(answers) {
		return plainSummary(job.text, maxPushBody)
	}
	return s.doneText(ctx, answers)
}
