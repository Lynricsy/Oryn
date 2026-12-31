package coord

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 宿主工具意图日志（M40 S2）：全局助手有副作用的宿主工具「先写意图、再执行」。orynd 在执行中途退出时那一行停在
// pending，下次启动改记 interrupted，助手醒来时由恢复提示（recovery.go）告诉它那一步可能已经生效——Core 恢复会话时
// 把没等到结果的调用补成「No result provided」，模型自己看不出来。

// 意图的分级：redo = 重做无害；verify = 可能已经生效，重做前先核实。
const (
	intentRedo   = "redo"
	intentVerify = "verify"
)

// 意图的状态（host_tool_intents.state）。
const (
	intentPending     = "pending"
	intentDone        = "done"
	intentFailed      = "failed"
	intentInterrupted = "interrupted"
)

const (
	// CodeIntentUnavailable：意图写不进库时不执行该调用（宁可本次失败，也不制造无痕的副作用）。
	CodeIntentUnavailable = "intent_unavailable"
	// CodeCallRepeated：同一工具调用（同一 toolCallId）再次到达，而第一次仍在执行或没有可回放的结果。
	CodeCallRepeated = "call_repeated"
)

const (
	intentSummaryMax = 500      // 参数摘要的字符上限（D4）
	intentHintMax    = 200      // result_hint 的字符上限
	intentResultMax  = 64 << 10 // 可回放结果的字节上限；更大的不存
	intentRetention  = 7 * 24 * time.Hour
)

// toolIntentClass 是直接宿主工具（含 oryn 的技能原生操作）的分级；表里没有的工具不记意图：只读工具、tell_owner（按调用 id 幂等）、
// load_tools、computer_status、电脑上的只读工具等。走确认卡的操作（confirm.go）由 assistant_confirmations 的 CAS
// 保证至多执行一次且可恢复；视图只在真正挂起等作答时记（toolView）。
var toolIntentClass = map[string]string{
	ToolArchiveThread:          intentRedo,
	ToolAbortThread:            intentRedo,
	ToolSetThreadModel:         intentRedo,
	ToolRemember:               intentRedo,
	ToolUpdateNotes:            intentRedo,
	ToolUpdateSpaceNotes:       intentRedo,
	ToolUpdateTodo:             intentRedo,
	ToolCompleteTodo:           intentRedo,
	ToolUpdateProactivePrefs:   intentRedo,
	ToolUpdateProfile:          intentRedo,
	ToolSetEffort:              intentRedo,
	ToolWriteSkill:             intentRedo,
	ToolArchiveBot:             intentRedo,
	ToolComputerDownload:       intentRedo,
	ToolDeleteArtifact:         intentRedo,
	ToolResolveArtifactComment: intentRedo,
	ToolDesignResolveNote:      intentRedo,
	ToolWriteArtifactData:      intentRedo,

	ToolCreateThread:                intentVerify,
	ToolSendMessage:                 intentVerify,
	ToolSetSchedule:                 intentVerify,
	ToolCreateBot:                   intentVerify,
	ToolDraftCharacter:              intentVerify,
	ToolChangeCharacter:             intentVerify,
	ToolImportCharacter:             intentVerify,
	ToolSuggestAction:               intentVerify,
	ToolAskOwner:                    intentVerify,
	ToolWithdrawQuestion:            intentRedo,
	ToolOpenInApp:                   intentVerify,
	ToolWriteThreadFile:             intentVerify,
	ToolPutThreadFile:               intentVerify,
	ToolFetchThreadFile:             intentVerify,
	ToolSaveFile:                    intentVerify,
	ToolShareFile:                   intentVerify,
	ToolCreateArtifact:              intentVerify,
	ToolUpdateArtifact:              intentVerify,
	ToolRestoreArtifactVersion:      intentVerify,
	ToolReplyArtifactComment:        intentVerify,
	ToolExportArtifact:              intentVerify,
	ToolImportArtifact:              intentVerify,
	ToolDesignDirections:            intentVerify,
	ToolDesignDirection:             intentVerify,
	ToolComputerUpload:              intentVerify,
	ToolComputerRecord:              intentVerify,
	computerToolPrefix + "bash":     intentVerify,
	computerToolPrefix + "write":    intentVerify,
	computerToolPrefix + "edit":     intentVerify,
	computerToolPrefix + "eval":     intentVerify,
	computerToolPrefix + "ast_edit": intentVerify,
	// M49：事项写入（评论不是幂等的）
	ToolItemAdd:    intentVerify,
	ToolItemUpdate: intentVerify,
	ToolAddTodo:    intentVerify,
}

// apiIntentClass 是 oryn 的 REST 写操作（直接执行、不走确认卡的）的分级：PUT / PATCH / DELETE 重做无害，其余（POST）先核实。
func apiIntentClass(method string) string {
	switch method {
	case http.MethodPut, http.MethodPatch, http.MethodDelete:
		return intentRedo
	}
	return intentVerify
}

// SetRedact 设置意图摘要的脱敏函数（share.(*Service).RedactText）；须在服务对外可用之前调用。未设置时摘要只截断。
func (s *Service) SetRedact(f func(ctx context.Context, text string) (string, int)) { s.redact = f }

// recordsIntents 报告这次调用是否记意图：只记全局助手的对话（含主线），后台研究员与 Space 协调者不记。
func recordsIntents(c toolCtx) bool {
	return c.Kind == threads.KindAssistant && c.Research == ""
}

// withIntent 在执行 run 之前写下 pending 意图，执行后记 done / failed。class 为空或调用方不记意图时直接执行。
// 同一 (对话, toolCallId) 已有记录时不再执行：done 且存了结果的回放结果，其余回 call_repeated。意图写不进库时不执行。
func (s *Service) withIntent(ctx context.Context, c toolCtx, name, class, summary string,
	run func(context.Context) threads.HostToolResult) threads.HostToolResult {
	if class == "" || !recordsIntents(c) {
		return run(ctx)
	}
	id := ids.New("hti")
	key := c.ToolCallID
	if key == "" {
		// Core 的 host_tool_call 总带 toolCallId；缺失时不去重
		key = id
	}
	n, err := s.st.Q.InsertHostToolIntent(ctx, db.InsertHostToolIntentParams{
		ID: id, ThreadID: c.ThreadID, CallKey: key, ToolName: name, Class: class,
		Summary: s.intentSummary(ctx, summary), BootID: s.bootID, StartedAt: s.nowMs(),
	})
	if err != nil {
		slog.Warn("coord: 写入宿主工具意图失败，不执行", "thread", c.ThreadID, "tool", name, "err", err)
		return failResult(errf(CodeIntentUnavailable, "could not record the call before running it; nothing was done, try again"))
	}
	if n == 0 {
		return s.repeatedCall(ctx, c.ThreadID, key, name)
	}
	res := run(ctx)
	state := intentDone
	if res.IsError {
		state = intentFailed
	}
	now := s.nowMs()
	p := db.FinishHostToolIntentParams{ID: id, State: state, FinishedAt: &now}
	if !res.IsError {
		p.ResultHint = resultHint(res.Details)
	}
	if len(res.Images) == 0 && len(res.Raw) == 0 {
		if det, err := json.Marshal(res.Details); err == nil {
			if b, err := json.Marshal(storedResult{Text: res.Text, Details: det, IsError: res.IsError}); err == nil && len(b) <= intentResultMax {
				stored := string(b)
				p.Result = &stored
			}
		}
	}
	if err := s.st.Q.FinishHostToolIntent(context.WithoutCancel(ctx), p); err != nil {
		slog.Warn("coord: 记录宿主工具意图结果失败", "thread", c.ThreadID, "tool", name, "err", err)
	}
	return res
}

// storedResult 是 host_tool_intents.result 存的可回放结果。
type storedResult struct {
	Text    string          `json:"text"`
	Details json.RawMessage `json:"details,omitempty"`
	IsError bool            `json:"isError,omitempty"`
}

// toResult 把存下的结果还原成工具结果（Details 为原始 JSON）。
func (r storedResult) toResult() threads.HostToolResult {
	out := threads.HostToolResult{Text: r.Text, IsError: r.IsError}
	if len(r.Details) > 0 && string(r.Details) != "null" {
		out.Details = r.Details
	}
	return out
}

// repeatedCall 处理同一工具调用的再次到达。
func (s *Service) repeatedCall(ctx context.Context, threadID, key, name string) threads.HostToolResult {
	row, err := s.st.Q.GetHostToolIntent(ctx, db.GetHostToolIntentParams{ThreadID: threadID, CallKey: key})
	if err == nil && row.State == intentDone && row.Result != nil {
		var r storedResult
		if json.Unmarshal([]byte(*row.Result), &r) == nil {
			return r.toResult()
		}
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		slog.Warn("coord: 读取重复的宿主工具调用失败", "thread", threadID, "tool", name, "err", err)
	}
	return failResult(errf(CodeCallRepeated, "this %s call already ran or is still running; it was not run again", name))
}

// intentSummary 把参数摘要脱敏（密钥扫描规则与密钥库值）并截断。
func (s *Service) intentSummary(ctx context.Context, text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	// 先截到上限的几倍再脱敏：超长参数（整份文件）不必整段扫描
	text = truncRunes(text, 4*intentSummaryMax)
	if s.redact != nil {
		text, _ = s.redact(ctx, text)
	}
	return truncRunes(text, intentSummaryMax)
}

// resultHint 从成功结果里取关键产物：threadId（create_thread）或顶层 id（定时、REST 新建的对象）。
func resultHint(details any) *string {
	if details == nil {
		return nil
	}
	b, err := json.Marshal(details)
	if err != nil {
		return nil
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(b, &m) != nil {
		return nil
	}
	for _, k := range []string{"threadId", "id"} {
		var v string
		if json.Unmarshal(m[k], &v) == nil && v != "" {
			v = truncRunes(v, intentHintMax)
			return &v
		}
	}
	return nil
}

// interruptIntents 把以前的 orynd 进程留下的 pending 意图改记 interrupted（Run 启动时）。
func (s *Service) interruptIntents(ctx context.Context) {
	n, err := s.st.Q.InterruptHostToolIntents(ctx, s.bootID)
	if err != nil {
		slog.Warn("coord: 标记中断的宿主工具意图失败", "err", err)
		return
	}
	if n > 0 {
		slog.Info("coord: 上次运行中断的宿主工具调用", "count", n)
	}
}

// trimIntents 删除保留期之前的已结束意图（每日清理）。
func (s *Service) trimIntents(ctx context.Context) {
	if err := s.st.Q.TrimHostToolIntents(ctx, s.cfg.Now().Add(-intentRetention).UnixMilli()); err != nil && ctx.Err() == nil {
		slog.Warn("coord: 裁剪宿主工具意图失败", "err", err)
	}
}
