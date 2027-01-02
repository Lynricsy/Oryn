package threads

import (
	"encoding/json"
	"log/slog"
	"regexp"
)

// 对应 Core session-entries.ts 的 SessionEntry，沿活动父链向前找，不按文件顺序。
// 旧版恢复会把投递、压缩和失败边界重新投影。不能把没有 toolResult 的提醒当成安全分隔符。
type recoveryEntry struct {
	CustomType         string
	Attribution        string
	ExcludeFromContext bool
	Message            struct {
		Role, StopReason, ToolCallID, CustomType, Attribution string
		IsError                                               *bool
		ExcludeFromContext                                    bool
		Content                                               json.RawMessage
	}
}
type tailKind int

const (
	tailStop    tailKind = iota
	tailSkip             // 元数据或上下文投递，不截断回查
	tailContext          // 改写过历史，只能用禁止重放的 Core，还要继续核对原批次
	tailUser             // 真正的输入边界，须位于失败之前且没有未配对结果
	tailMessage          // 助手或真实工具结果，交给配对逻辑
)

func (e *recoveryEntry) kind(typ string) tailKind {
	switch typ {
	case "session", "title", "reset_boundary":
		// 文件头、标题槽不在可恢复父链中。重置后的上下文已经不是原回合。
		return tailStop
	case "model_usage", "thinking_level_change", "model_change", "service_tier_change", "model_preset", "sampling_change",
		"label", "title_change", "ttsr_injection", "session_init", "mode_change", "credential_pin":
		// 设置与用量不代表换了回合。主人主动换模型另在命令入口撤销等待。
		return tailSkip
	case "compaction", "branch_summary":
		return tailContext
	case "custom":
		switch e.CustomType {
		case "session_exit", "session_activation", "committed-head", "date-cwd-reminder", "tool_execution_start", "job_result",
			"provider_refusal", "tool_approval_requested", "tool_approval_resolved", "oryn-model-source", "oryn-plan-baseline",
			"live-call", "live-transcript", "experimental_context_notes":
			return tailSkip
		case "shake-delta-v1":
			return tailContext
		case "oryn-leaf":
			return tailStop
		}
		return unknownRecoveryType(e.CustomType)
	case "custom_message":
		return recoveryDelivery(e.CustomType, e.Attribution, e.ExcludeFromContext)
	case "message":
		m := e.Message
		switch m.Role {
		case "user":
			if m.ExcludeFromContext {
				return tailSkip
			}
			return tailUser
		case "assistant", "toolResult":
			return tailMessage
		case "custom":
			return recoveryDelivery(m.CustomType, m.Attribution, m.ExcludeFromContext)
		case "hookMessage", "fileMention", "developer":
			return tailSkip
		case "branchSummary", "compactionSummary":
			return tailContext
		case "bashExecution", "pythonExecution":
			if m.ExcludeFromContext {
				return tailSkip
			}
			return tailStop
		}
		return unknownRecoveryType(m.Role)
	}
	return unknownRecoveryType(typ)
}

// customType 是开放字符串：只略过已知辅助投递，未知扩展不能靠 display 或角色猜成主人输入。
func recoveryDelivery(kind, attribution string, excluded bool) tailKind {
	switch kind {
	case "skill-prompt", "collab-prompt", "btw-inject":
		if attribution == "user" && !excluded {
			return tailUser
		}
		return tailSkip
	case "advisor", "advisor-status", "async-result", "async-notify", "launch-completion", "background-tan-dispatch", "tan-result",
		"restored-subagents", "fleet-receipt", "fleet-sent", "irc:incoming", "irc:relay", "irc:workpool", "live-delegation", "live-ended",
		"eval-state-context", "idle-compaction-marker", "interrupted-thinking", "streaming-edit-recovery", "tool-call-loop-redirect",
		"image-description-notice", "experimental-context-notes-reminder", "ttsr-injection", "checkpoint-active-reminder",
		"prewalk-plan", "prewalk-continue", "prewalk-checklist", "plan-yolo-handoff", "plan-mode-reference", "plan-mode-context",
		"vibe-mode-context", "goal-mode-context", "goal-continuation", "goal-budget-limit", "session-stop-continuation", "resolve-reminder",
		"auto-parallel-plan", "eager-task-prelude", "eager-todo-prelude", "mid-run-todo-nudge", "todo-error-reminder", "autolearn-nudge",
		"autoresearch-resume", "memory-recall-changes", "anthropic-usage-wrap-up", "python-memory-notice", "lsp-late-diagnostic",
		"session-agent-notice", "skillful-notice", "skill-notice", "tool-roster-notice", "tool-command-mount-notice", "eval-prelude-notice",
		"eval-prelude-guide", "mcp-instructions-notice", "slash-command-output", "session-move", "session-transfer", "image-attachment",
		"audio-attachment", "video-attachment", "image-attachment-description", "ultrathink-notice", "chillax-notice", "orchestrate-notice",
		"workflow-notice", "jevify-notice", "agy-system", "claude-context", "codex-context", "collab-entry-too-large":
		return tailSkip
	case "handoff", "rewind-report", "snapcompact-recovery":
		return tailContext
	case "oryn-turn-undo", "oryn-coordinator-stop":
		return tailStop
	}
	return unknownRecoveryType(kind)
}

var recoveryTypeName = regexp.MustCompile(`^[A-Za-z0-9_:.\-]{1,64}$`)

func unknownRecoveryType(name string) tailKind {
	if !recoveryTypeName.MatchString(name) {
		name = "unknown"
	}
	slog.Warn("额度接续遇到未知条目类型", "type", name)
	return tailStop
}
