package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/coord"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/workitems"
)

// CoordinatorHost 报告协调宿主的可用性与沙箱报告（*coordhost.Host 实现）。
type CoordinatorHost interface {
	Status(ctx context.Context) apigen.CoordinatorStatus
}

// CoordDeps 是 M9 协调领域（Space、全局助手对话、协调宿主状态、操作记录）的依赖。
type CoordDeps struct {
	Service *coord.Service
	// Host 为 nil 时 GET coordinator 回 available=false。
	Host CoordinatorHost
}

func (s *Server) coordSvc(w http.ResponseWriter) (*coord.Service, bool) {
	if s.Coord == nil || s.Coord.Service == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "coordinator service not configured")
		return nil, false
	}
	return s.Coord.Service, true
}

// coordErrStatus 把协调层的错误码映射为 HTTP 状态。
var coordErrStatus = map[string]int{
	coord.CodeCoordinatorUnavailable: http.StatusConflict,
	coord.CodeSpaceNotFound:          http.StatusNotFound,
	coord.CodeSpaceNameTaken:         http.StatusConflict,
	// Space 笔记：修订号不符
	coord.CodeConflict: http.StatusConflict,
	coord.CodeInvalid:  http.StatusBadRequest,
	coord.CodeNotFound: http.StatusNotFound,
	// M19：助手的电脑在等待时长内没有就绪；电脑的 orb 状态不允许该操作、已删除、orbd 过旧或未就绪
	coord.CodeComputerStarting: http.StatusConflict,
	"invalid_state":            http.StatusConflict,
	"orb_gone":                 http.StatusConflict,
	"orbd_outdated":            http.StatusConflict,
	"orb_not_ready":            http.StatusConflict,
	// M44：Bot 不用电脑或绑定的独立电脑不可用；共享电脑正被别的 Bot 使用
	coord.CodeComputerUnavailable: http.StatusConflict,
	coord.CodeComputerBusy:        http.StatusConflict,
	// M45：这块屏正被同一 Bot 的另一个对话使用；orbd 拉起 Bot 的屏失败
	coord.CodeScreenBusy:        http.StatusConflict,
	coord.CodeScreenUnavailable: http.StatusServiceUnavailable,
	// M26：列出 MCP 服务器的工具：SSE 服务器不支持；连接上游失败
	coord.CodeUnsupportedTransport: http.StatusBadRequest,
	coord.CodeUpstreamFailed:       http.StatusBadGateway,
	// M47 演示模式：已在录 / 没有可取走的演示；视频超过上限
	"already_recording": http.StatusConflict,
	"not_recording":     http.StatusConflict,
	coord.CodeTooLarge:  http.StatusRequestEntityTooLarge,
	// M49 事项：版本不符或检查后又有新链接；关闭时还有未完成的工作
	workitems.CodeChanged:  http.StatusConflict,
	workitems.CodeOpenWork: http.StatusConflict,
	// 提问卡已经结掉（已回答、已忽略、已撤回、已过期、对话已归档）
	coord.CodeQuestionAnswered:  http.StatusConflict,
	coord.CodeQuestionDismissed: http.StatusConflict,
	coord.CodeQuestionWithdrawn: http.StatusConflict,
	coord.CodeQuestionExpired:   http.StatusConflict,
	coord.CodeQuestionClosed:    http.StatusConflict,
	// 改已归档 Bot 的顾问开关
	coord.CodeBotArchived: http.StatusConflict,
}

// writeCoordErr 写出协调层的错误：*coord.Error 按码映射，线程服务的错误按线程映射，其余按通用映射。
func writeCoordErr(w http.ResponseWriter, r *http.Request, err error) {
	var ce *coord.Error
	if errors.As(err, &ce) {
		status, ok := coordErrStatus[ce.Code]
		if !ok {
			status = http.StatusBadRequest
		}
		WriteError(w, status, ce.Code, ce.Message)
		return
	}
	var te *threads.Error
	if errors.As(err, &te) {
		writeThreadErr(w, err)
		return
	}
	writeErr(w, r, err)
}

// GetCoordinator 对应 `GET coordinator`：协调宿主的可用性与沙箱报告。
func (s *Server) GetCoordinator(w http.ResponseWriter, r *http.Request) {
	if s.Coord == nil || s.Coord.Host == nil {
		reason := "coordinator host is not configured"
		WriteJSON(w, http.StatusOK, apigen.CoordinatorStatus{Available: false, Reason: &reason})
		return
	}
	WriteJSON(w, http.StatusOK, s.Coord.Host.Status(r.Context()))
}

// ListAutomationActions 对应 `GET automation/actions?thread=&limit=`。
func (s *Server) ListAutomationActions(w http.ResponseWriter, r *http.Request, params apigen.ListAutomationActionsParams) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	limit := 50
	if params.Limit != nil {
		if *params.Limit < 1 || *params.Limit > 200 {
			WriteError(w, http.StatusBadRequest, "invalid_request", "limit 须在 1–200 之间")
			return
		}
		limit = *params.Limit
	}
	thread := ""
	if params.Thread != nil {
		thread = *params.Thread
	}
	actions, err := svc.Actions(r.Context(), thread, limit)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.AutomationActionList{Actions: actions})
}

// CreateAssistantConversation 对应 `POST assistant/conversations`：新建一个全局助手对话。请求体可省略；
// 给了 prompt / files / images 时它们是新对话的第一条用户消息（files 绑定到新对话）。
func (s *Server) CreateAssistantConversation(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	var req apigen.CreateAssistantConversationRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxThreadBody)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		WriteError(w, http.StatusBadRequest, "invalid_request", "请求体不是有效 JSON: "+err.Error())
		return
	}
	p := threads.CoordinatorParams{Images: req.Images, Files: req.Files, HomeDraft: req.HomeDraft}
	if req.Prompt != nil {
		p.Prompt = *req.Prompt
	}
	if req.Model != nil && req.Model.Provider != "" && req.Model.ID != "" {
		p.Model = req.Model.Provider + "/" + req.Model.ID
	}
	if req.ThinkingLevel != nil {
		p.ThinkingLevel = *req.ThinkingLevel
	}
	if req.BotID != nil {
		p.BotID = *req.BotID
	}
	t, err := svc.CreateConversation(r.Context(), p)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusCreated, apigen.ThreadEnvelope{Thread: t})
}

// ListMentionableThreads 对应 `GET threads/{id}/mentionable-threads`：输入框 `@` 线程作用域的候选（见 coord.MentionableThreads）。
func (s *Server) ListMentionableThreads(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath, params apigen.ListMentionableThreadsParams) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	var q string
	if params.Q != nil {
		q = *params.Q
	}
	ids, err := svc.MentionableThreads(r.Context(), id, q)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.MentionableThreadList{ThreadIds: ids})
}

// ListNewThreadMentionableThreads 对应 `GET mentionable-threads`：首页输入框（还没有线程）`@` 线程作用域的候选
// （见 coord.NewThreadMentionable）。
func (s *Server) ListNewThreadMentionableThreads(w http.ResponseWriter, r *http.Request, params apigen.ListNewThreadMentionableThreadsParams) {
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	if params.Target != nil && !params.Target.Valid() {
		WriteError(w, http.StatusBadRequest, "invalid_request", "target 须为 work / assistant")
		return
	}
	if len(params.LinkedProjectID) > 8 {
		WriteError(w, http.StatusBadRequest, "invalid_request", "linkedProjectId 至多 8 个")
		return
	}
	p := coord.NewThreadMention{
		Assistant:        params.Target != nil && *params.Target == apigen.ListNewThreadMentionableThreadsParamsTargetAssistant,
		LinkedProjectIDs: params.LinkedProjectID,
	}
	if params.ProjectID != nil {
		p.ProjectID = *params.ProjectID
	}
	var q string
	if params.Q != nil {
		q = *params.Q
	}
	ids, err := svc.NewThreadMentionable(r.Context(), p, q)
	if err != nil {
		writeCoordErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.MentionableThreadList{ThreadIds: ids})
}
