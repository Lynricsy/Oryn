package notify

// 通知摘要（可选，缺省关闭）：线程完成通知在去抖期间请小模型把这一轮说完的答复总结成一两句，再推送。
// 时序约束：processEvents 串行处理全部线程的通知、撤回与已读，emit 里绝不等模型。总结在完成通知开始去抖时
// （AdvisorWait 的线程在 advisor 全部表态后）后台启动，结果挂在该次的去抖定时器上；定时器到点时总结还没好就先不入队，
// 等总结结束（成功、失败或超时，至多单次超时）再入队。emit 只在总结成功且所依据的仍是这一轮的答复时采用它，
// 否则用 plainSummary 的确定性摘要。定时器被取消（主人看了、线程又开始工作）时一并取消总结。
// 模型：设置里选了模型就只用它；没选时用 SummaryModel.Models（config.yml 的 default 角色，不复用 smol）。设置里的思考档位用于每个模型。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/gate"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// SummaryModel 是通知摘要用的模型调用入口（*gate.Caller 满足它）。Models 是设置里没选模型时用的模型（default 角色）；
// CallTool 按 ModelRef.Level 写思考参数。
type SummaryModel interface {
	Models(ctx context.Context) ([]gate.ModelRef, error)
	CallTool(ctx context.Context, m gate.ModelRef, system, user string, tool gate.ToolSpec, timeout time.Duration) (json.RawMessage, error)
}

// summaryInputRunes 是交给模型的回复原文上限（更长的截断，摘要只需要结论）。
const summaryInputRunes = 8000

const summarySystem = `You write the text of a phone push notification for an AI coding assistant.
The input is the assistant's final reply of a finished task (Markdown) and the task title. The reply may have later parts that correct or add to the first; report the corrected outcome, not only the correction.
Write 1 to 3 short lines of plain text in the same language as the reply:
first the outcome (what was done, what failed, or what the owner must do), then the single most important detail (a number, name, or next step).
Use only facts stated in the reply; never guess or add anything. No greetings, forms of address, emoji, or Markdown.
At most 120 characters in total. Submit it with the notification_summary tool.`

var summaryTool = gate.ToolSpec{
	Name:        "notification_summary",
	Description: "Submit the push notification text.",
	Parameters: map[string]any{
		"type": "object",
		"properties": map[string]any{
			"summary": map[string]any{"type": "string", "description": "1-3 short plain-text lines, at most 120 characters."},
		},
		"required": []string{"summary"},
	},
}

// summaryJob 是一次后台总结。source / text 在 done 关闭前由生成方写入，之后只读。
type summaryJob struct {
	cancel context.CancelFunc
	done   chan struct{}
	// source 是总结所依据的回复原文；text 是模型给出的摘要（失败、关闭或超时时为空）。
	source, text string
}

func (j *summaryJob) finished() bool {
	select {
	case <-j.done:
		return true
	default:
		return false
	}
}

// SetSummaryModel 接上通知摘要的模型入口（须在 Run 之前调用）。
func (s *Service) SetSummaryModel(m SummaryModel) {
	s.cfg.Summary = m
}

// startSummaryLocked 为完成通知的去抖定时器 pt 启动后台总结（未接模型时不启动）。调用方持有 s.mu。
func (s *Service) startSummaryLocked(threadID string, pt *pendingTimer) {
	if s.cfg.Summary == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	job := &summaryJob{cancel: cancel, done: make(chan struct{})}
	pt.sum = job
	go s.runSummary(ctx, threadID, pt, job)
}

func (s *Service) runSummary(ctx context.Context, threadID string, pt *pendingTimer, job *summaryJob) {
	defer func() {
		job.cancel()
		close(job.done)
		s.summaryFinished(threadID, pt)
	}()
	set, err := s.st.Reader().GetOwnerNotificationSummary(ctx)
	if err != nil || set.NotifySummary != 1 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(set.NotifySummaryTimeoutMs)*time.Millisecond)
	defer cancel()
	title := ""
	if th, err := s.th.Get(ctx, threadID); err == nil {
		if muted(th) {
			// 静音线程不发完成通知，不必花一次模型调用
			return
		}
		if pt.doneWithheld(s.spaceOf(ctx, th).NotifyLevel) {
			return
		}
		// 等待中的失败不是结论，不能把旧回复或错误交给摘要模型。
		if r, err := currentRecovery(ctx, s.st.Reader(), threadID); err != nil || r.ID != "" && (r.Phase != "stopped" || r.Reason != "model_error") {
			return
		}
		title = s.threadTitle(ctx, th)
	}
	answers, _ := s.lastAnswers(ctx, threadID)
	source := answersSource(answers)
	if strings.TrimSpace(source) == "" {
		return
	}
	text, err := summarize(ctx, s.cfg.Summary, summaryModelRef(set), deref(set.NotifySummaryThinkingLevel), title, source)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			slog.Info("notify: 通知摘要失败，改用直接转换的摘要", "thread", threadID, "err", err)
		}
		return
	}
	job.source, job.text = source, text
}

// summaryFinished 在总结结束后、若定时器已到点在等它，把完成通知入队。
func (s *Service) summaryFinished(threadID string, pt *pendingTimer) {
	key := timerKey{kind: KindDone}
	s.mu.Lock()
	if s.timers[threadID][key] != pt || !pt.awaitingSummary {
		s.mu.Unlock()
		return
	}
	pt.awaitingSummary = false
	s.queue = append(s.queue, event{kind: evEmit, threadID: threadID, key: key, timer: pt})
	s.mu.Unlock()
	signal(s.wake)
}

// summaryModelRef 是设置里选的模型（`provider/id`）；没选或格式不对时为 nil。
func summaryModelRef(set db.GetOwnerNotificationSummaryRow) *gate.ModelRef {
	if set.NotifySummaryModel == nil {
		return nil
	}
	p, id, ok := strings.Cut(*set.NotifySummaryModel, "/")
	if !ok || p == "" || id == "" {
		return nil
	}
	return &gate.ModelRef{Provider: p, ID: id}
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// summarize 用 chosen（设置里选的模型；nil 时用 m.Models）按思考档位 level 依次尝试（共用 ctx 的截止时间），
// 返回第一个非空摘要。
func summarize(ctx context.Context, m SummaryModel, chosen *gate.ModelRef, level, title, text string) (string, error) {
	var models []gate.ModelRef
	if chosen != nil {
		models = []gate.ModelRef{*chosen}
	} else {
		var err error
		if models, err = m.Models(ctx); err != nil {
			return "", err
		}
	}
	user := fmt.Sprintf("Task title: %s\n\nFinal reply:\n%s", title, cutRunes(text, summaryInputRunes))
	errs := make([]error, 0, len(models))
	for _, ref := range models {
		ref.Level = level
		deadline, ok := ctx.Deadline()
		if !ok || ctx.Err() != nil {
			break
		}
		args, err := m.CallTool(ctx, ref, summarySystem, user, summaryTool, time.Until(deadline))
		if err == nil {
			var out struct {
				Summary string `json:"summary"`
			}
			if err = json.Unmarshal(args, &out); err == nil {
				if s := strings.TrimSpace(out.Summary); s != "" {
					return s, nil
				}
				err = errors.New("empty summary")
			}
		}
		errs = append(errs, fmt.Errorf("%s: %w", ref, err))
	}
	if err := ctx.Err(); err != nil {
		errs = append(errs, err)
	}
	return "", errors.Join(errs...)
}
