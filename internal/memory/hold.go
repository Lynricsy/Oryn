package memory

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 暂停外发。Hindsight 自己排着抽取、整理与心智模型刷新，关掉开关它不会知道；它的全部模型、嵌入、重排请求都经中转，所以
// 由中转拒绝。应答用带恢复时间的 429：Hindsight 把任务推迟到那时再试，不算失败、不耗重试次数，任务一直留在它的库里
// （worker/poller.py 的 DeferOperation）；普通的错误码会让写入任务重试 3 次后永久失败。

const (
	// holdSeconds 是让 Hindsight 过多久再试。须大于它的 HINDSIGHT_API_LLM_MAX_BACKOFF（60 秒），否则按普通限流处理、
	// 耗掉重试次数。嵌入不看这个值，固定推迟 15 分钟。
	holdSeconds = 600
	// holdCode 是嵌入请求被 Hindsight 认作「额度用完、以后再试」的错误码；其余错误码会耗掉重试次数。
	holdCode = "insufficient_quota"
	// bankHeader 是重排请求里的 bank（deploy/hindsight/compose.yaml 开启）；对话与嵌入请求写在请求体的 `user` 里。
	bankHeader = "X-Hindsight-Bank-Id"
)

// bankGate 是某个 bank 自己的开关。
type bankGate struct {
	bank string
	on   func(ctx context.Context) bool
}

// GateBank 让 bank 的后台请求另受 on 控制（主人记忆的开关）；须在服务对外可用之前调用。
func (s *Service) GateBank(bank string, on func(ctx context.Context) bool) {
	s.gates = append(s.gates, bankGate{bank, on})
}

// held 报告来自 bank 的请求现在是否不能外发，返回原因（空串表示可以）。bank 为空表示 Hindsight 没有标明（compose.yaml
// 还是旧的）：有开关关着的 bank 正在跑任务时一并推迟，分不清就不放行。purpose 是请求的用途，seconds 是推迟多久。
func (s *Service) held(ctx context.Context, bank, purpose string, body []byte) (reason string, seconds int) {
	if s.Paused() != nil {
		return "Oryn 的记忆在这一版暂停", holdSeconds
	}
	if !s.Enabled(ctx) {
		return "记忆总开关已关闭", holdSeconds
	}
	for _, g := range s.gates {
		if bank != "" && bank != g.bank || g.on(ctx) {
			continue
		}
		if bank == g.bank || s.bankRunning(ctx, g.bank) {
			return "bank " + g.bank + " 的记忆已关闭", holdSeconds
		}
	}
	if bank == "" || bank == BankID {
		return s.projectHeld(ctx, purpose, body)
	}
	return "", 0
}

// bankRunning 报告 Hindsight 是否正在跑 bank 的任务；查不到时按正在跑。
func (s *Service) bankRunning(ctx context.Context, bank string) bool {
	h, err := s.Client(ctx)
	if err != nil {
		return true
	}
	n, err := h.operations(ctx, bank, "processing")
	if statusOf(err) == http.StatusNotFound {
		return false
	}
	return err != nil || n > 0
}

// writeHold 让 Hindsight 把这次的任务推迟。
func writeHold(w http.ResponseWriter, reason string, seconds int) {
	b, _ := json.Marshal(map[string]any{"error": map[string]string{"code": holdCode, "type": holdCode, "message": reason}})
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	w.Header().Set("X-Should-Retry", "false") // OpenAI SDK 不要自己立即重试
	w.WriteHeader(http.StatusTooManyRequests)
	_, _ = w.Write(b)
}

// clear 是中转外发前的关口：遮掉密钥，再确认开关仍开着。返回可以外发的请求体；ok 为假时已写出应答。
func (h *relay) clear(w http.ResponseWriter, r *http.Request, purpose string, body []byte) ([]byte, bool) {
	ctx := r.Context()
	if opaque(body) {
		WriteError(w, http.StatusUnprocessableEntity, "unscannable", "请求里有没法检查密钥的内容（图片、音频或文件），已拦下")
		return nil, false
	}
	var from struct {
		User string `json:"user"`
	}
	_ = json.Unmarshal(body, &from)
	bank := from.User
	if v := r.Header.Get(bankHeader); v != "" {
		bank = v
	}
	out, err := h.s.scrubOutbound(ctx, body)
	if err != nil {
		var me *Error
		if !errors.As(err, &me) {
			slog.Warn("记忆中转：检查请求里的密钥失败", "err", err)
		}
		writeHold(w, errScrub.Message, holdSeconds)
		return nil, false
	}
	if reason, seconds := h.s.held(ctx, bank, purpose, body); reason != "" {
		writeHold(w, reason, seconds)
		return nil, false
	}
	return out, true
}

// hold 是全部外发现在暂停的原因（状态页显示）；没有暂停时为空串。
func (s *Service) hold(ctx context.Context) apigen.MemoryStatusHold {
	if s.Paused() != nil {
		return apigen.MemoryHoldPaused
	}
	if !s.Enabled(ctx) {
		return apigen.MemoryHoldDisabled
	}
	if _, err := s.redactor(ctx); err != nil {
		return apigen.MemoryHoldSecrets
	}
	return ""
}
