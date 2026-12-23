package threads

import "slices"

// uiAnswersCap 是每条线程记住的作答数。
const uiAnswersCap = 64

// UIAnswer 是一次被受理的 UI 作答。Key 是客户端给的幂等键，没给时为空。
type UIAnswer struct {
	RequestID string `json:"requestId"`
	Key       string `json:"key,omitempty"`
}

// uiAnswers 是最近被受理的作答，旧的在前；只在内存里，控制面重启后为空。由 thread.mu 保护。
// 客户端据此分清「请求没了是因为收下了自己的作答」与「被别处答掉」：前者才能删掉主人写的草稿。
type uiAnswers []UIAnswer

func (a *uiAnswers) add(id, key string) {
	if len(*a) >= uiAnswersCap {
		*a = slices.Delete(*a, 0, 1)
	}
	*a = append(*a, UIAnswer{RequestID: id, Key: key})
}

func (a uiAnswers) keyOf(id string) string {
	for _, e := range slices.Backward(a) {
		if e.RequestID == id {
			return e.Key
		}
	}
	return ""
}
