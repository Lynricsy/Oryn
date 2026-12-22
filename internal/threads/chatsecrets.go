package threads

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/secrets"
)

// 对话密钥注册（见 docs/protocol.md「对话密钥」）：命令正文里的 @s:<id> 由 Core 解析成密钥原子，Core 需要先知道真值。
// 控制面在 dispatchLocked（唯一写 agent 流的地方）写出带正文的命令（chatSecretFields）之前，把本线程引用过的对话密钥
// 逐个写成 oryn_register_secret{secretId, value, ephemeral}；任何一帧没写进流，命令就不写出、按 agent stream busy
// 失败应答（客户端把草稿放回）。agent 就绪（Core 可能刚重启、内存里的注册已丢）时再全部补注册一次。
// 删除对话密钥时（RevokeChatSecret）给引用过它的线程写 oryn_unregister_secret{secretId}。
// 这些帧只在内存里经 agent 流发送：不登记未决命令（应答不带 id，onResponse 找不到未决项、直接丢弃），不进 startup_frames、
// 不广播、不记日志；流断开时没写出的注册帧不放回（requeueUnwrittenLocked 只放回有未决项的命令），下次就绪与下一条消息会
// 重新注册。Core 端注册与注销都是幂等的。
//
// 信任：线程不可信（threads.untrusted，或所在 orb 的 orbs.untrusted：访问令牌 / webhook 建的线程及其子线程）时，
// orb 里跑的是不受主人控制的输入，不能让它经 @s:<id> 取用主人的凭据。ChatSecrets.ThreadSecrets 在解析、绑定与补注册
// 之前统一检查：不可信线程只解析「创建时就带了本线程 threadId、因而已绑定本线程」的线程级密钥（主人在该线程输入框里
// 亲手粘贴的）；全局 / 项目命名密钥与未绑定的线程级密钥一律不解析、不绑定、不注册。

// chatSecretTimeout 是持锁解析对话密钥的读库时限：超时就不注册，依赖它的命令也不写出。
const chatSecretTimeout = 2 * time.Second

// chatSecretFields 是会把用户正文交给 Core 作为输入的命令及其正文字段：消息命令，以及目标、访谈和循环命令。
var chatSecretFields = map[string]string{
	"prompt": "message", "steer": "message", "follow_up": "message", "abort_and_prompt": "message",
	"set_goal": "objective", "guided_goal": "initial", "set_loop_mode": "args",
}

// ChatSecrets 给线程服务解析消息里的 @s:<id>（由 secrets.ChatSecrets 实现；测试可替换）。
type ChatSecrets interface {
	// ThreadSecrets 先把 mentions 里能解析的记入线程引用（未绑定的线程级密钥绑定到本线程；属于别的线程的忽略；
	// 不可信线程只认本线程粘贴的线程级密钥），再返回线程全部引用的明文（按引用时间）。mentions 为空时只读不写。
	// 在持有线程锁时调用，必须快。
	ThreadSecrets(ctx context.Context, threadID string, mentions []string) ([]secrets.ChatValue, error)
	// ThreadSecretsStrict 只读地返回线程全部引用的明文；任一条解不开就返回错误（secrets.ErrUnreadable）。
	ThreadSecretsStrict(ctx context.Context, threadID string) ([]secrets.ChatValue, error)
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

// unregisterSecretFrame 是 Core 的 oryn_unregister_secret 命令（不带 id；应答 {removed} 无人等待）。
type unregisterSecretFrame struct {
	Type     string `json:"type"`
	SecretID string `json:"secretId"`
}

// registerMentionedSecretsLocked 在带正文的命令写出之前注册它提到的（连同本线程以前引用过的）对话密钥。
// 返回空串 = 可以写出命令；否则是失败原因（命令不得写出）。不含 @s: 的帧不读库。调用方持有 t.mu 且 agent 就绪。
func (s *Service) registerMentionedSecretsLocked(t *thread, typ string, frame []byte) string {
	field, ok := chatSecretFields[typ]
	if !ok || s.chatSecrets == nil || !bytes.Contains(frame, secrets.ChatMentionPrefix()) {
		return ""
	}
	var m map[string]json.RawMessage
	var text string
	if json.Unmarshal(frame, &m) != nil || json.Unmarshal(m[field], &text) != nil {
		return ""
	}
	ids := secrets.ChatMentions(text)
	if len(ids) == 0 {
		return ""
	}
	return s.registerChatSecretsLocked(t, ids)
}

// registerChatSecretsLocked 先写出待发的注销，再把线程的对话密钥（先记入 mentions）逐个写进 agent 流。
// 返回空串 = 全部写出；否则是失败原因。调用方持有 t.mu。
func (s *Service) registerChatSecretsLocked(t *thread, mentions []string) string {
	if t.agent == nil {
		return agentStreamBusy
	}
	if !s.flushChatUnregisterLocked(t) {
		return agentStreamBusy
	}
	if s.chatSecrets == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(s.ctx, chatSecretTimeout)
	vals, err := s.chatSecrets.ThreadSecrets(ctx, t.id, mentions)
	cancel()
	if err != nil {
		// 错误只来自读库 / 写引用，不含值
		slog.Warn("threads: 解析对话密钥失败", "thread", t.id, "err", err)
		return "chat secret registration failed"
	}
	for _, v := range vals {
		line, err := json.Marshal(registerSecretFrame{Type: "oryn_register_secret", SecretID: v.ID, Value: v.Value, Ephemeral: v.Ephemeral})
		if err != nil || !t.agent.send(line) {
			return agentStreamBusy
		}
		if !slices.Contains(t.chatValues, v.Value) {
			t.chatValues = append(t.chatValues, v.Value)
		}
	}
	return ""
}

// HoldsChatSecret 报告宿主工具参数 args 的字符串值里是否含线程引用过的对话密钥原值。Core 执行工具前把模型写的别名逐字
// 还原进字符串值（键不变），所以解码后按子串比较就能认出，与 JSON 转义、嵌套层级无关；再短的值也算（宁可多拒）。
// 参数解析不了时按含有处理。读库失败或有引用的密钥解不开时返回错误，调用方不得执行该调用：解不开的值 Core 可能仍注册着。
func (s *Service) HoldsChatSecret(ctx context.Context, threadID string, args []byte) (bool, error) {
	if s.chatSecrets == nil || len(args) == 0 {
		return false, nil
	}
	t, err := s.get(ctx, threadID)
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(ctx, chatSecretTimeout)
	defer cancel()
	vals, err := s.chatSecrets.ThreadSecretsStrict(ctx, threadID)
	if err != nil {
		return false, err
	}
	t.mu.Lock()
	held := slices.Clone(t.chatValues)
	t.mu.Unlock()
	for _, v := range vals {
		held = append(held, v.Value)
	}
	if len(held) == 0 {
		return false, nil
	}
	var doc any
	if json.Unmarshal(args, &doc) != nil {
		return true, nil
	}
	return jsonHolds(doc, held), nil
}

// jsonHolds 报告解码后的 JSON 值 v 里是否有字符串值含 held 中的任何一个。
func jsonHolds(v any, held []string) bool {
	switch v := v.(type) {
	case string:
		return slices.ContainsFunc(held, func(h string) bool { return strings.Contains(v, h) })
	case []any:
		return slices.ContainsFunc(v, func(e any) bool { return jsonHolds(e, held) })
	case map[string]any:
		for _, e := range v {
			if jsonHolds(e, held) {
				return true
			}
		}
	}
	return false
}

// flushChatUnregisterLocked 写出待发的 oryn_unregister_secret；返回是否全部写出（没写出的留着下次再发）。调用方持有 t.mu。
func (s *Service) flushChatUnregisterLocked(t *thread) bool {
	for len(t.chatUnregister) > 0 {
		line, _ := json.Marshal(unregisterSecretFrame{Type: "oryn_unregister_secret", SecretID: t.chatUnregister[0]})
		if t.agent == nil || !t.agent.send(line) {
			return false
		}
		t.chatUnregister = t.chatUnregister[1:]
	}
	t.chatUnregister = nil
	return true
}

// RevokeChatSecret 在对话密钥 id 被删除后让受影响线程的 agent 注销它（revoked 来自 secrets.ChatSecrets.Delete）。
// 只处理已加载的线程（agent 在跑的线程必然已加载）：有 agent 流的立即写 oryn_unregister_secret；流暂时不在的记下，
// 下次就绪先注销再补注册。Fallback（同 id 回落到别的行）的随后补注册线程引用，Core 拿到新值。没加载的线程没有 agent，
// 引用已按 Delete 的结果更新，下次就绪自然不会再注册它。
func (s *Service) RevokeChatSecret(id string, revoked []secrets.ChatRevoked) {
	for _, r := range revoked {
		s.mu.Lock()
		t := s.threads[r.ThreadID]
		s.mu.Unlock()
		if t == nil {
			continue
		}
		t.mu.Lock()
		if !slices.Contains(t.chatUnregister, id) {
			t.chatUnregister = append(t.chatUnregister, id)
		}
		if t.agent != nil {
			if r.Fallback {
				_ = s.registerChatSecretsLocked(t, nil)
			} else {
				_ = s.flushChatUnregisterLocked(t)
			}
		}
		t.mu.Unlock()
	}
}

// RegisterSecrets 在协调线程在跑的 agent 里逐个注册 vals（oryn_register_secret），每个都等到 Core 的成功应答才注册下一个。
// 宿主工具要把凭据交给模型时用它（钱包的 wallet_card）：先注册、再在工具结果里写原值，Core 把结果交给模型之前把注册过的
// 值遮成别名（$$SECRET…$$），模型之后在工具参数里写别名，Core 执行前还原。Core 处理 oryn_register_secret 不等当前回合，
// 所以在宿主工具调用里也能用；必须在写回该调用的结果之前返回成功，否则结果里的原值会原样交给模型。
// 没有在跑的 agent（无从注册）、工作线程、或任何一个注册失败都返回错误：调用方此时不得把原值写进结果。
// 注册只在 Core 内存里：agent 重启后丢失，不补注册（与对话密钥不同，控制面不保存这些值）。
func (s *Service) RegisterSecrets(ctx context.Context, threadID string, vals []secrets.ChatValue) error {
	t, err := s.get(ctx, threadID)
	if err != nil {
		return err
	}
	t.mu.Lock()
	kind, live := t.kind, t.agentReady() && !t.stopping
	t.mu.Unlock()
	if kind == KindWork {
		return errf(CodeCoordinatorRestricted, "secrets are registered for coordinator threads only")
	}
	if !live {
		return errf("agent_unavailable", "the agent is not running")
	}
	for _, v := range vals {
		frame, err := json.Marshal(registerSecretFrame{Type: "oryn_register_secret", SecretID: v.ID, Value: v.Value, Ephemeral: v.Ephemeral})
		if err != nil {
			return err
		}
		if _, _, err := s.call(ctx, t, frame); err != nil {
			return err
		}
	}
	return nil
}
