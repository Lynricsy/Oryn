package threads

import (
	"encoding/json"
	"strings"
)

// 中途回复：agent 写完一条最终回复时若已有新消息在排队，omp 把它并入同一个 run 接着做，不为刚才那条回复发 agent_end，
// 整个 run 只在最后给一次终态，带的是最后一条回复。带标签的投递据此只看得到最后一条，前面的回复就丢了。
//
// 这里认出那个时刻：assistant 消息以 stop 结束（finalReply 记下正文），下一条就是 user 输入（中间没有新的 assistant 消息，
// 也没有 agent_start / agent_end）。这时 finalReply 回答的是此前读到、还没得到回复的那些投递（readTags），经
// ReplyObserver 交出去；投递的终态照旧由 TurnEnded 给出。

// ReplyObserver 是 Observer 的可选扩展。
type ReplyObserver interface {
	// InterimReply：带标签投递 tags 的最终回复 text（至多 MaxTurnTextRunes 字符）已写完，但 agent 随即读入了新消息、
	// run 没有结束。与其它回调一样在持有线程锁时同步调用：实现方只可入队，不得回调 Service。
	InterimReply(threadID string, tags []string, text string)
}

func (l observerList) InterimReply(threadID string, tags []string, text string) {
	for _, o := range l {
		if ro, ok := o.(ReplyObserver); ok {
			ro.InterimReply(threadID, tags, text)
		}
	}
}

// onMessageEndLocked 处理 message_end：有等回复的投递时记下 assistant 以 stop 结束的正文。调用方持有 t.mu。
func onMessageEndLocked(t *thread, line []byte) {
	if len(t.readTags) == 0 {
		return
	}
	var f struct {
		Message json.RawMessage `json:"message"`
	}
	var h assistantHead
	if json.Unmarshal(line, &f) != nil || json.Unmarshal(f.Message, &h) != nil || h.Role != "assistant" {
		return
	}
	t.finalReply = ""
	if h.StopReason != "stop" {
		return
	}
	if _, text := messageText(f.Message); strings.TrimSpace(text) != "" && !silentReply(text) {
		t.finalReply = truncText(text, MaxTurnTextRunes)
	}
}

// interimReplyLocked 在模型读到一条 user 输入时调用：前面刚写完的最终回复交给它所回答的投递，再把这条输入的标签（认得出
// 且有标签时）记为等回复。调用方持有 t.mu。
func (s *Service) interimReplyLocked(t *thread, tag string, known bool) {
	if t.finalReply != "" {
		if ro, ok := s.observer().(ReplyObserver); ok && len(t.readTags) > 0 {
			ro.InterimReply(t.id, t.readTags, t.finalReply)
		}
		t.finalReply, t.readTags = "", nil
	}
	if known && tag != "" {
		t.readTags = append(t.readTags, tag)
	}
}
