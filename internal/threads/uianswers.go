package threads

import (
	"context"
	"log/slog"
	"slices"
	"strings"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// uiAnswersCap 是每条线程记住的作答数。
const uiAnswersCap = 64

// UIAnswer 是一次被受理的 UI 作答。Key 是客户端给的幂等键，没给时为空。
type UIAnswer struct {
	RequestID string `json:"requestId"`
	Key       string `json:"key,omitempty"`
	// Ended 为真时没有人作答，请求自己结束了：过期、撤回、回合停下或进程退出。
	Ended bool `json:"ended,omitempty"`
	// Unsure 为真时有一次作答写给了 agent、没等到确认：不知道收下没有，也就不能说没有执行。
	Unsure bool `json:"unsure,omitempty"`
}

// uiAnswers 是最近被受理的作答，旧的在前。带键的同时记在 thread_sends（只有键与请求 id，没有内容），控制面重启后放回。由 thread.mu 保护。
// 客户端据此分清「请求没了是因为收下了自己的作答」与「被别处答掉」：前者才能删掉主人写的草稿。
type uiAnswers []UIAnswer

func (a *uiAnswers) add(id, key string) { a.push(UIAnswer{RequestID: id, Key: key}) }

// doubt 记下一次写出了却没有确认的作答；请求若还在，之后仍可能被答掉或明确结束。
func (a *uiAnswers) doubt(id string) { a.push(UIAnswer{RequestID: id, Unsure: true}) }

// unsure 报告请求 id 有没有过没确认的作答。
func (a uiAnswers) unsure(id string) bool {
	return slices.Contains(a, UIAnswer{RequestID: id, Unsure: true})
}

// end 记下没有人作答就结束了的请求；已经答过的不改。
func (a *uiAnswers) end(id string) {
	if _, ok := a.by(id); !ok {
		a.push(UIAnswer{RequestID: id, Ended: true})
	}
}

// ended 报告请求 id 是不是没有人作答就结束了。
func (a uiAnswers) ended(id string) bool {
	return slices.Contains(a, UIAnswer{RequestID: id, Ended: true})
}

func (a *uiAnswers) push(e UIAnswer) {
	if len(*a) >= uiAnswersCap {
		*a = slices.Delete(*a, 0, 1)
	}
	*a = append(*a, e)
}

// by 返回答掉请求 id 的那次作答的键；ok 为假表示不知道它被答掉过。
func (a uiAnswers) by(id string) (key string, ok bool) {
	for _, e := range slices.Backward(a) {
		if e.RequestID == id && !e.Unsure {
			return e.Key, true
		}
	}
	return "", false
}

// answerKeyPrefix 是作答在 thread_sends 里的键前缀；冒号不在 keyPattern 里，不会与消息的键相同。
const answerKeyPrefix = "answer:"

// recordAnswerLocked 记下受理了的作答，在给出回执之前。调用方持有 t.mu。
func (s *Service) recordAnswerLocked(t *thread, id, key string) {
	t.answered.add(id, key)
	if key == "" {
		return
	}
	if err := s.st.Q.InsertThreadSend(context.Background(), db.InsertThreadSendParams{ThreadID: t.id, Key: answerKeyPrefix + key,
		State: sendDone, Attachments: "[]", Tag: id, CreatedAt: s.now()}); err != nil {
		slog.Error("threads: 记录作答已受理失败", "thread", t.id, "err", err)
	}
}

// loadAnswersLocked 在线程加载时放回受理过的作答。调用方持有 t.mu。
func (s *Service) loadAnswersLocked(ctx context.Context, t *thread) {
	rows, err := s.st.Q.ListReadAnswers(ctx, db.ListReadAnswersParams{ThreadID: t.id, Limit: uiAnswersCap})
	if err != nil {
		slog.Error("threads: 读取受理过的作答失败", "thread", t.id, "err", err)
		return
	}
	for _, r := range slices.Backward(rows) {
		t.answered.add(r.Tag, strings.TrimPrefix(r.Key, answerKeyPrefix))
	}
}
