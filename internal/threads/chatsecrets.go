package threads

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/Lynricsy/Oryn/internal/secrets"
)

// 对话密钥注册（见 docs/protocol.md「对话密钥」）：消息里的 @s:<id> 由 Core 解析成密钥原子，Core 需要先知道真值。
// 控制面在 dispatchLocked（唯一写 agent 流的地方）写出消息命令之前，把本线程引用过的对话密钥逐个写成
// oryn_register_secret{secretId, value, ephemeral}；agent 就绪（Core 可能刚重启、内存里的注册已丢）时再全部补注册一次。
// 这些帧只在内存里经 agent 流发送：不登记未决命令（应答到达时 onResponse 找不到未决项、直接丢弃），不排队、不进
// startup_frames、不广播、不记日志；流断开时没写出的也不放回（requeueUnwrittenLocked 只放回有未决项的命令），
// 下次就绪与下一条消息会重新注册。Core 端注册是幂等的。

// chatSecretTimeout 是持锁解析对话密钥的读库时限：超时就不注册（Core 会把未注册的 @s:<id> 当作普通文本），不卡住线程。
const chatSecretTimeout = 2 * time.Second

// ChatSecrets 给线程服务解析消息里的 @s:<id>（由 secrets.ChatSecrets 实现；测试可替换）。
type ChatSecrets interface {
	// ThreadSecrets 先把 mentions 里能解析的记入线程引用（未绑定的线程级密钥绑定到本线程；属于别的线程的忽略），
	// 再返回线程全部引用的明文（按引用时间）。mentions 为空时只读不写。在持有线程锁时调用，必须快。
	ThreadSecrets(ctx context.Context, threadID string, mentions []string) ([]secrets.ChatValue, error)
}

// SetChatSecrets 设置对话密钥库；须在 orb link 接入之前调用。
func (s *Service) SetChatSecrets(c ChatSecrets) { s.chatSecrets = c }

// registerSecretFrame 是 Core 的 oryn_register_secret 命令（不带 id：应答无人等待）。
type registerSecretFrame struct {
	Type      string `json:"type"`
	SecretID  string `json:"secretId"`
	Value     string `json:"value"`
	Ephemeral bool   `json:"ephemeral,omitempty"`
}

// registerMentionedSecretsLocked 在消息命令写出之前注册它提到的（连同本线程以前引用过的）对话密钥。
// 不含 @s: 的帧不读库。调用方持有 t.mu 且 agent 就绪。
func (s *Service) registerMentionedSecretsLocked(t *thread, frame []byte) {
	if s.chatSecrets == nil || !bytes.Contains(frame, secrets.ChatMentionPrefix()) {
		return
	}
	var m struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(frame, &m) != nil {
		return
	}
	ids := secrets.ChatMentions(m.Message)
	if len(ids) == 0 {
		return
	}
	s.registerChatSecretsLocked(t, ids)
}

// registerChatSecretsLocked 把线程的对话密钥（先记入 mentions）逐个写进 agent 流。调用方持有 t.mu 且 agent 就绪。
func (s *Service) registerChatSecretsLocked(t *thread, mentions []string) {
	if s.chatSecrets == nil || t.agent == nil {
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, chatSecretTimeout)
	vals, err := s.chatSecrets.ThreadSecrets(ctx, t.id, mentions)
	cancel()
	if err != nil {
		// 错误只来自读库 / 写引用，不含值
		slog.Warn("threads: 解析对话密钥失败", "thread", t.id, "err", err)
		return
	}
	for _, v := range vals {
		line, err := json.Marshal(registerSecretFrame{Type: "oryn_register_secret", SecretID: v.ID, Value: v.Value, Ephemeral: v.Ephemeral})
		if err != nil || !t.agent.send(line) {
			return
		}
	}
}
