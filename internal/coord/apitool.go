package coord

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/artifacts"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// oryn 工具（全局助手）：一个顶层工具执行 oryn 技能里记载的全部操作。REST 操作在进程内走与网页相同的处理器，
// 按 apiPolicy 定级（read 直接执行、write 计限速并审计、confirm 挂确认卡、deny 拒绝）；Review 标记的对外类 write 操作
// 执行前先过守门人（gate_oryn.go）；技能原生操作按名字转给现有实现。
const (
	ToolOryn = "oryn"
	// apiCallTimeout 是单个 REST 操作的缺省时限。
	apiCallTimeout = 60 * time.Second
	// apiRespMax 是进程内调用缓冲的响应上限；超出部分丢弃，只记总长。
	apiRespMax = 4 << 20
	// apiResultCap 是给模型的正文上限。
	apiResultCap = 64 << 10
	// apiConfirmDetailMax 是确认执行结果消息里附带的响应正文上限。
	apiConfirmDetailMax = 3000
	// actionAPICall 是 oryn 执行 REST 操作的审计动作与确认卡动作。
	actionAPICall = string(apigen.ActionAPICall)
)

// API 是进程内的 REST 调用入口（*api.Internal 实现）。
type API interface {
	Do(ctx context.Context, threadID, method, target, contentType string, body []byte, max int) (status int, header http.Header, out []byte, total int)
}

// SetAPI 设置 REST 调用入口；须在服务对外可用之前调用。未设置时 REST 操作回 coordinator_unavailable。
func (s *Service) SetAPI(a API) { s.api = a }

// CodeSecretsFound 是分享与发布前的密钥扫描发现疑似密钥（REST 的 409 secrets_found）。
const CodeSecretsFound = "secrets_found"

// allowShare 按 shareRules 与 mutateRules 给分享类写操作与确认请求计数（每个对话）。
func (s *Service) allowShare(c toolCtx) error {
	if !s.lim.allow(c.ThreadID+"|share", s.cfg.Now(), shareRules) {
		return errf(CodeRateLimited, "sharing limit reached (10 per 10 minutes per conversation)")
	}
	return s.allowMutate(c)
}

// orbTarget 取 orb 类操作的目标：不存在或已删除 → not_found；协调宿主、预热池里未被认领的 orb、助手的电脑与 box
// 不能作目标（它们由控制面自己管理）→ invalid_target。
func (s *Service) orbTarget(ctx context.Context, orbID string) (db.Orb, error) {
	if orbID == "" {
		return db.Orb{}, errf(CodeInvalid, "orb id is required")
	}
	o, err := s.st.Q.GetOrb(ctx, orbID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && o.DeletedAt != nil) {
		return db.Orb{}, errf(CodeNotFound, "orb %s not found", orbID)
	}
	if err != nil {
		return db.Orb{}, err
	}
	ps := ""
	if o.PoolState != nil {
		ps = *o.PoolState
	}
	switch {
	case o.Coordinator:
		return db.Orb{}, errf(CodeInvalidTarget, "orb %s is the coordinator host; it is managed by Oryn", orbID)
	case o.Computer == 1:
		return db.Orb{}, errf(CodeInvalidTarget, "orb %s is your own computer; it is managed by Oryn", orbID)
	case o.Box == 1:
		return db.Orb{}, errf(CodeInvalidTarget, "orb %s is a box; use the box operations", orbID)
	case orbs.IsSandbox(o):
		return db.Orb{}, errf(CodeInvalidTarget, "orb %s is a sandbox; it is managed by the thread that created it", orbID)
	case ps == orbs.PoolWarming || ps == orbs.PoolIdle:
		return db.Orb{}, errf(CodeInvalidTarget, "orb %s is a warm pool orb; it is managed by Oryn", orbID)
	case ps == orbs.PoolPrebuild:
		return db.Orb{}, errf(CodeInvalidTarget, "orb %s is building a project snapshot; it is managed by Oryn", orbID)
	}
	return o, nil
}

func orynToolDef() apigen.OmpFrame {
	return essentialTool(ToolOryn, "Run one Oryn operation documented in the oryn skill (skill://oryn). Read the operation's doc first; never guess names or arguments.", obj{
		"op": str("Operation name exactly as documented, e.g. updateProject or abort_thread."),
		"args": obj{"type": "object", "additionalProperties": true,
			"description": `Arguments of the operation: path and query parameters by name, the request body under "body".`},
	}, "op")
}

// toolOryn 执行 oryn{op, args}：技能原生操作转给 HostToolCall，其余按 REST 操作执行。
func (s *Service) toolOryn(ctx context.Context, c toolCtx) threads.HostToolResult {
	var a struct {
		Op   string          `json:"op"`
		Args json.RawMessage `json:"args"`
	}
	if err := decodeArgs(c.Args, &a); err != nil {
		return failResult(err)
	}
	if a.Op == "" {
		return failResult(errf(CodeInvalid, "op is required; read skill://oryn for the list"))
	}
	if len(a.Args) == 0 || string(a.Args) == "null" {
		a.Args = json.RawMessage(`{}`)
	}
	if _, ok := skillNativeDomain[a.Op]; ok {
		d := s.HostToolTimeout(a.Op)
		if d == 0 {
			d = apiCallTimeout
		}
		ctx, cancel := context.WithTimeout(ctx, d)
		defer cancel()
		call := c.HostToolCall
		call.Name, call.Args = a.Op, a.Args
		return s.HostToolCall(ctx, call)
	}
	return s.apiOp(ctx, c, a.Op, a.Args)
}

// apiOp 执行一个 REST 操作。
func (s *Service) apiOp(ctx context.Context, c toolCtx, op string, args json.RawMessage) threads.HostToolResult {
	rt, ok := apiRoutes()[op]
	if !ok {
		return failResult(errf(CodeUnknownOp, "no operation named %q; read skill://oryn for the list", op))
	}
	pol := apiPolicy[op]
	if pol.Class == opDeny {
		return failResult(apiDenied(op, pol))
	}
	if s.api == nil {
		return failResult(errf(CodeCoordinatorUnavailable, "Oryn operations are not configured"))
	}
	if pol.PinBot {
		var err error
		if args, err = s.pinBotArgs(ctx, c, rt.Method, args); err != nil {
			return failResult(err)
		}
	}
	req, err := buildAPIRequest(rt, pol, args)
	if err != nil {
		return failResult(err)
	}
	for _, f := range pol.OwnerOnly {
		if v, ok := req.bodyObj[f]; ok && v != false && v != nil {
			return failResult(errf(CodeInvalid, "%s can only be chosen by the owner", f))
		}
	}
	class := pol.Class
	if class == opWrite && pol.ConfirmWhen != nil && pol.ConfirmWhen(req.bodyObj, req.query) {
		class = opConfirm
	}
	if class == opRead {
		if err := s.checkAPITarget(ctx, c, pol, req); err != nil {
			return failResult(err)
		}
		return apiToolResult(s.execAPI(ctx, c.ThreadID, pol, req))
	}

	auditThread := ""
	if pol.Guard == guardThread {
		auditThread = req.pathVals["id"]
	}
	summary := req.summary(op)
	err = s.checkAPITarget(ctx, c, pol, req)
	if err == nil {
		err = s.allowMutate(c)
	}
	if err == nil && pol.Share {
		err = s.allowShare(c)
	}
	if err != nil {
		s.audit(ctx, threads.KindAssistant, c.ThreadID, c.OwnerTurn, actionAPICall, auditThread, "", summary, err)
		return failResult(err)
	}
	if class == opConfirm {
		var facts []confirmFact
		var effect *cardEffect
		if op == opClearTodos {
			// 私有执行参数与展示请求分开，卡面和审计都不列编号。
			args, effect, err = s.pinClearTodos(ctx, args)
			if err != nil {
				return failResult(err)
			}
			if effect != nil && effect.Count == 0 {
				return threads.HostToolResult{Text: `{"status":"nothing_to_clear","note":"No completed to-dos to clear."}`}
			}
			if req.query.Has("ids") {
				req.redacted = jsonText(req.pathVals)
			}
		}
		if op == opPublishArtifact {
			if args, facts, err = s.pinPublish(ctx, req, args); err == nil {
				req, err = buildAPIRequest(rt, pol, args)
			}
		}
		var v any
		if err == nil {
			cr := s.apiConfirmReq(ctx, op, rt, pol, req, args, auditThread)
			cr.addFacts(facts)
			if op == opClearTodos {
				cr.Card.Effect = effect
			}
			if op == opPublishArtifact {
				s.supersedePublish(ctx, c.ThreadID, cr.Target)
			}
			v, err = s.requestConfirm(ctx, c, cr)
		}
		if err != nil {
			s.audit(ctx, threads.KindAssistant, c.ThreadID, c.OwnerTurn, actionAPICall, auditThread, "", summary, err)
			return failResult(err)
		}
		return threads.HostToolResult{Text: jsonText(v), Details: v}
	}
	return s.withIntent(ctx, c, ToolOryn+":"+op, apiIntentClass(req.method), summary, func(ctx context.Context) threads.HostToolResult {
		// 对外类操作先过守门人（M42）：ConfirmWhen 命中的已在上面改走确认卡，不再审查
		var done func(context.Context)
		if pol.Review {
			var (
				held threads.HostToolResult
				run  bool
			)
			if done, held, run = s.gateOryn(ctx, c, op, args); !run {
				return held
			}
		}
		res := s.execAPI(ctx, c.ThreadID, pol, req)
		_, _, err := res.present()
		s.audit(ctx, threads.KindAssistant, c.ThreadID, c.OwnerTurn, actionAPICall, auditThread, "", summary, err)
		if done != nil && res.status < 400 {
			done(ctx)
		}
		return apiToolResult(res)
	})
}

// pinBotArgs 把请求体的 botId 固定为对话所属的 Bot（M44：助手设定的自动来料归它自己，模型不能指定别的 Bot）：
// 给了别的 Bot 拒绝；POST（新建）没给时补上，其它方法没给时沿用现值。请求体不是对象时原样返回，由 buildAPIRequest 报错。
// 改的是 args，守门人审查与确认后的重放看到的都是固定后的请求体。
func (s *Service) pinBotArgs(ctx context.Context, c toolCtx, method string, args json.RawMessage) (json.RawMessage, error) {
	var top map[string]json.RawMessage
	if json.Unmarshal(args, &top) != nil {
		return args, nil
	}
	var body map[string]json.RawMessage
	if raw, ok := top["body"]; !ok || json.Unmarshal(raw, &body) != nil || body == nil {
		return args, nil
	}
	own := s.threadBotID(ctx, c.ThreadID)
	if raw, ok := body["botId"]; ok && !isJSONNull(raw) {
		var given string
		if json.Unmarshal(raw, &given) != nil {
			return nil, errf(CodeInvalid, "body.botId must be a string")
		}
		if cmp.Or(given, bots.PrimaryID) != own {
			return nil, errf(CodeInvalid, "body.botId: you can only set up work for yourself (%s); omit botId", own)
		}
		return args, nil
	}
	if method != http.MethodPost {
		return args, nil
	}
	body["botId"], _ = json.Marshal(own)
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	top["body"] = b
	return json.Marshal(top)
}

func apiDenied(op string, pol opPolicy) error {
	why := pol.Deny
	if why == "" {
		why = "not a user operation"
	}
	return errf(CodeNotAvailable, "%s is not available to you: %s", op, why)
}

// checkAPITarget 跑策略的额外参数规则与目标守卫。
func (s *Service) checkAPITarget(ctx context.Context, c toolCtx, pol opPolicy, req apiRequest) error {
	if pol.Check != nil {
		if err := pol.Check(req.pathVals); err != nil {
			return err
		}
	}
	switch pol.Guard {
	case guardThread:
		_, err := s.resolveActTarget(ctx, c, req.pathVals["id"], false)
		return err
	case guardOrb:
		_, err := s.orbTarget(ctx, req.pathVals["id"])
		return err
	case guardOwnBot:
		if own := s.threadBotID(ctx, c.ThreadID); req.pathVals["id"] != own {
			return errf(CodeForbidden, "you can only read your own skills (bot %s); other bots' skills are not visible to you", own)
		}
	case guardPrimaryBot:
		if own := s.threadBotID(ctx, c.ThreadID); own != bots.PrimaryID {
			return errf(CodeForbidden, "this alias reads the primary bot's skills; read your own with listSkillsOfBot {id: %q}", own)
		}
	}
	return nil
}

// apiResponse 是一次进程内调用的结果。
type apiResponse struct {
	op     string
	status int
	header http.Header
	out    []byte
	total  int
}

// execAPI 以对话 threadID 的身份执行请求（时限取策略的 Timeout，缺省 apiCallTimeout）。
func (s *Service) execAPI(ctx context.Context, threadID string, pol opPolicy, req apiRequest) apiResponse {
	d := pol.Timeout
	if d == 0 {
		d = apiCallTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	status, hdr, out, total := s.api.Do(ctx, threadID, req.method, req.target, req.contentType, req.body, apiRespMax)
	return apiResponse{op: req.op, status: status, header: hdr, out: out, total: total}
}

// present 把响应转成给模型的文本：成功时 text 是加了不可信包裹的正文（过长截断），details 是未截断的 JSON；
// 失败时 err 带 REST 的错误码。
func (r apiResponse) present() (text string, details any, err error) {
	if r.status >= 400 {
		return "", nil, apiError(r)
	}
	if r.total == 0 {
		v := map[string]any{"ok": true, "status": r.status}
		return jsonText(v), v, nil
	}
	ct := r.header.Get("Content-Type")
	mt, _, _ := mime.ParseMediaType(ct)
	isJSON := mt == "application/json" || strings.HasSuffix(mt, "+json")
	body, truncated := capUTF8(r.out, apiResultCap)
	if !isJSON && !strings.HasPrefix(mt, "text/") && !utf8.Valid(body) {
		return "", nil, errf(CodeBinaryResult, "%s returned binary data (%s)", r.op, ct)
	}
	truncated = truncated || r.total > len(r.out)
	text = string(body)
	if truncated {
		text += fmt.Sprintf("\n…[truncated: %d bytes; narrow the query with its limit or filter parameters]", r.total)
	} else if isJSON && json.Valid(r.out) {
		details = json.RawMessage(r.out)
		if r.op == "getOnePassword" {
			text = onePasswordStatusText(r.out)
		}
	}
	return wrapUntrustedText(text), details, nil
}

// 只改给模型看的正文。REST 的 signedIn 是上次调用结果，重启后尚未检查时也为 false，不能用来判断是否已连接。
func onePasswordStatusText(raw []byte) string {
	var status map[string]any
	if err := json.Unmarshal(raw, &status); err != nil || status == nil {
		return string(raw)
	}
	account, connected := status["account"].(map[string]any)
	status["connected"] = connected
	if connected {
		switch {
		case account["signedIn"] == true:
			account["lastCheck"] = "succeeded"
		case account["error"] != nil || account["checkedAt"] != nil:
			account["lastCheck"] = "failed"
		default:
			account["lastCheck"] = "unchecked"
			account["note"] = "1Password 已连接，控制面启动后尚未检查，不代表已退出。op 可用时，首次代填会自动尝试登录，无需据此重新绑定。"
		}
		delete(account, "signedIn")
	}
	return jsonText(status)
}

func apiToolResult(r apiResponse) threads.HostToolResult {
	text, details, err := r.present()
	if err != nil {
		return failResult(err)
	}
	return threads.HostToolResult{Text: text, Details: details}
}

// apiError 把 ≥ 400 的响应转成同码错误；secrets_found 不回传扫描结果，只给数量。
func apiError(r apiResponse) error {
	var e struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Scan    struct {
			Findings []json.RawMessage `json:"findings"`
		} `json:"scan"`
	}
	if json.Unmarshal(r.out, &e) == nil && e.Code != "" {
		if e.Code == CodeSecretsFound {
			return errf(e.Code, "%d secret-like string(s) found; nothing was shared or published. Tell the owner; retry with acknowledgeFindings only if the owner says so.", len(e.Scan.Findings))
		}
		if e.Code == artifacts.CodePublicationChanged {
			return errf(e.Code, "%s", publishCardStale)
		}
		return errf(e.Code, "%s", e.Message)
	}
	msg, _ := capUTF8(bytes.TrimSpace(r.out), 500)
	if len(msg) == 0 {
		msg = []byte(http.StatusText(r.status))
	}
	return errf("http_"+strconv.Itoa(r.status), "%s", msg)
}

// capUTF8 把 b 截到至多 n 字节，不切开 UTF-8 字符。
func capUTF8(b []byte, n int) ([]byte, bool) {
	if len(b) <= n {
		return b, false
	}
	b = b[:n]
	for i := 0; i < utf8.UTFMax && len(b) > 0; i++ {
		if r, size := utf8.DecodeLastRune(b); r != utf8.RuneError || size > 1 {
			break
		}
		b = b[:len(b)-1]
	}
	return b, true
}

// ---- 请求构造 ----

// apiRequest 是由 oryn 的 args 构造出的一次 REST 请求。
type apiRequest struct {
	op          string
	method      string
	target      string // 已转义的路径加 ?query
	path        string // 解码后的路径（显示用）
	pathVals    map[string]string
	query       url.Values
	contentType string
	body        []byte
	bodyObj     map[string]any // JSON 对象请求体（ConfirmWhen 用）；其余为 nil
	redacted    string         // 打码后的紧凑 args JSON（空 args 为空串）
}

// summary 是审计摘要：<op> <解码后的路径> 加打码后的 args。
func (r apiRequest) summary(op string) string {
	s := op + " " + r.path
	if r.redacted != "" {
		s += " " + r.redacted
	}
	return s
}

// buildAPIRequest 按路由把 args 映射成请求：path 参数必填、query 参数按名字、请求体在 body 下；未知参数与未知的请求体顶层字段一律拒绝。
// pol 只用于打码摘要（BodyDigest）。
func buildAPIRequest(rt apiRoute, pol opPolicy, raw json.RawMessage) (apiRequest, error) {
	req := apiRequest{op: rt.Op, method: rt.Method, pathVals: map[string]string{}, query: url.Values{}}
	args := map[string]json.RawMessage{}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &args); err != nil {
			return req, errf(CodeInvalid, "args of %s must be an object", rt.Op)
		}
	}
	allowed := make([]string, 0, len(rt.PathParams)+len(rt.QueryParams)+1)
	known := map[string]bool{}
	for _, p := range rt.PathParams {
		allowed = append(allowed, p.Name)
		known[p.Name] = true
	}
	for _, p := range rt.QueryParams {
		allowed = append(allowed, p.Name)
		known[p.Name] = true
	}
	if rt.BodyType != "" {
		allowed = append(allowed, "body")
		known["body"] = true
	}
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if k == "body" && rt.BodyType == "" {
			return req, errf(CodeInvalid, "%s takes no body", rt.Op)
		}
		if !known[k] {
			return req, errf(CodeInvalid, "unknown argument %q for %s; allowed: %s", k, rt.Op, strings.Join(allowed, ", "))
		}
	}

	escaped, display := rt.Path, rt.Path
	for _, p := range rt.PathParams {
		v, ok := args[p.Name]
		if !ok {
			return req, errf(CodeInvalid, "path parameter %q is required for %s", p.Name, rt.Op)
		}
		s, ok := jsonScalar(v, false)
		if !ok || s == "" {
			return req, errf(CodeInvalid, "path parameter %q of %s must be a non-empty string or number", p.Name, rt.Op)
		}
		req.pathVals[p.Name] = s
		escaped = strings.ReplaceAll(escaped, "{"+p.Name+"}", url.PathEscape(s))
		display = strings.ReplaceAll(display, "{"+p.Name+"}", s)
	}
	req.path = display

	for _, p := range rt.QueryParams {
		v, ok := args[p.Name]
		if !ok || isJSONNull(v) {
			continue
		}
		if t := bytes.TrimSpace(v); len(t) > 0 && t[0] == '[' {
			var items []json.RawMessage
			if err := json.Unmarshal(t, &items); err != nil {
				return req, errf(CodeInvalid, "query parameter %q of %s: %s", p.Name, rt.Op, err.Error())
			}
			for _, it := range items {
				s, ok := jsonScalar(it, true)
				if !ok {
					return req, errf(CodeInvalid, "query parameter %q of %s: array items must be strings, numbers or booleans", p.Name, rt.Op)
				}
				req.query.Add(p.Name, s)
			}
			continue
		}
		s, ok := jsonScalar(v, true)
		if !ok {
			return req, errf(CodeInvalid, "query parameter %q of %s must be a string, number, boolean or array", p.Name, rt.Op)
		}
		req.query.Add(p.Name, s)
	}
	req.target = escaped
	if pol.NeedQuery != "" {
		if !req.query.Has(pol.NeedQuery) {
			return req, errf(CodeInvalid, "%s needs %q: %s", rt.Op, pol.NeedQuery, pol.Note)
		}
		req.path += "?" + pol.NeedQuery + "=" + req.query.Get(pol.NeedQuery) // 确认卡上要看得到
	}
	if len(req.query) > 0 {
		req.target += "?" + req.query.Encode()
	}

	body, hasBody := args["body"]
	if hasBody && isJSONNull(body) {
		hasBody = false
	}
	switch {
	case !hasBody && rt.BodyRequired:
		return req, errf(CodeInvalid, "body is required for %s", rt.Op)
	case !hasBody:
	case rt.BodyType == "application/octet-stream":
		var text string
		if err := json.Unmarshal(body, &text); err != nil {
			return req, errf(CodeInvalid, "body of %s must be a string (the file text)", rt.Op)
		}
		req.contentType, req.body = rt.BodyType, []byte(text)
	default:
		t := bytes.TrimSpace(body)
		if len(t) == 0 || (t[0] != '{' && t[0] != '[') {
			return req, errf(CodeInvalid, "body of %s must be a JSON object or array", rt.Op)
		}
		var compact bytes.Buffer
		if err := json.Compact(&compact, t); err != nil {
			return req, errf(CodeInvalid, "body of %s: %s", rt.Op, err.Error())
		}
		if t[0] == '{' {
			if err := json.Unmarshal(t, &req.bodyObj); err != nil {
				return req, errf(CodeInvalid, "body of %s: %s", rt.Op, err.Error())
			}
			if fields, check := bodyFields(rt.BodySchema); check {
				for _, k := range slices.Sorted(maps.Keys(req.bodyObj)) {
					if !slices.Contains(fields, k) {
						return req, errf(CodeInvalid, "unknown body field %q for %s; fields: %s", k, rt.Op, strings.Join(fields, ", "))
					}
				}
			}
		}
		req.contentType, req.body = rt.BodyType, compact.Bytes()
	}
	req.redacted = redactArgs(args, rt.BodyType == "application/octet-stream", pol.BodyDigest)
	return req, nil
}

func isJSONNull(v json.RawMessage) bool { return string(bytes.TrimSpace(v)) == "null" }

// jsonScalar 取 JSON 字符串或数字的文本；allowBool 时布尔取字面量。其余类型返回 false。
func jsonScalar(v json.RawMessage, allowBool bool) (string, bool) {
	t := bytes.TrimSpace(v)
	if len(t) == 0 {
		return "", false
	}
	switch {
	case t[0] == '"':
		var s string
		if json.Unmarshal(t, &s) != nil {
			return "", false
		}
		return s, true
	case string(t) == "true" || string(t) == "false":
		return string(t), allowBool
	case t[0] == '-' || (t[0] >= '0' && t[0] <= '9'):
		var n json.Number
		if json.Unmarshal(t, &n) != nil {
			return "", false
		}
		return n.String(), true
	}
	return "", false
}

// bodyFields 返回请求 schema（合并 allOf）的顶层字段；schema 含 oneOf / anyOf、允许额外字段或没有 properties 时 check 为假。
func bodyFields(schema map[string]any) (fields []string, check bool) {
	var walk func(map[string]any) bool
	walk = func(sc map[string]any) bool {
		if sc == nil {
			return true
		}
		if _, ok := sc["oneOf"]; ok {
			return false
		}
		if _, ok := sc["anyOf"]; ok {
			return false
		}
		if ap, ok := sc["additionalProperties"]; ok && ap != false {
			return false
		}
		if props, ok := sc["properties"].(map[string]any); ok {
			for k := range props {
				if !slices.Contains(fields, k) {
					fields = append(fields, k)
				}
			}
		}
		if all, ok := sc["allOf"].([]any); ok {
			for _, part := range all {
				m, _ := part.(map[string]any)
				if !walk(m) {
					return false
				}
			}
		}
		return true
	}
	if !walk(schema) || len(fields) == 0 {
		return nil, false
	}
	slices.Sort(fields)
	return fields, true
}

// redactKeys 是确认卡正文与审计摘要里要打码的键（小写比较）。
var redactKeys = map[string]bool{
	"value": true, "secret": true, "token": true, "bottoken": true, "devicekey": true, "apikey": true,
	"clientsecret": true, "password": true, "privatekey": true, "passphrase": true, "headers": true,
}

// redactArgs 返回打码后的紧凑 args JSON（空 args 为空串）：redactKeys 里的键值为非空字符串、对象或数组时换成 "***"；
// octetBody 为真时 body 显示为 "<N bytes>"；digest 非 nil 时 JSON body 先经它改写。
func redactArgs(args map[string]json.RawMessage, octetBody bool, digest func(any) any) string {
	if len(args) == 0 {
		return ""
	}
	out := make(map[string]any, len(args))
	for k, raw := range args {
		if k == "body" && octetBody {
			var text string
			_ = json.Unmarshal(raw, &text)
			out[k] = fmt.Sprintf("<%d bytes>", len(text))
			continue
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		var v any
		if dec.Decode(&v) != nil {
			continue
		}
		if k == "body" && digest != nil {
			v = digest(v)
		}
		out[k] = v
	}
	return jsonText(redactValue(out))
}

func redactValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			if redactKeys[strings.ToLower(k)] && sensitiveValue(val) {
				t[k] = "***"
				continue
			}
			t[k] = redactValue(val)
		}
		return t
	case []any:
		for i, val := range t {
			t[i] = redactValue(val)
		}
		return t
	}
	return v
}

func sensitiveValue(v any) bool {
	switch t := v.(type) {
	case string:
		return t != ""
	case map[string]any, []any:
		return true
	}
	return false
}

// digestAgentConfigBatch 是 AgentConfigBatch 请求体的摘要改写：files[*].content 换成 "<N bytes>"（base64 时 N 为解码后
// 字节数，解不开按字符串长度；不是字符串时为 "<invalid>"），path / encoding / mode 与 delete 列表原样保留。
// 文件内容不进确认卡与审计：它可能很大，也可能是二进制。
func digestAgentConfigBatch(body any) any {
	obj, _ := body.(map[string]any)
	files, _ := obj["files"].([]any)
	for _, it := range files {
		f, ok := it.(map[string]any)
		if !ok {
			continue
		}
		c, ok := f["content"]
		if !ok {
			continue
		}
		s, ok := c.(string)
		if !ok {
			f["content"] = "<invalid>"
			continue
		}
		n := len(s)
		if f["encoding"] == string(apigen.Base64) {
			if b, err := base64.StdEncoding.DecodeString(s); err == nil {
				n = len(b)
			}
		}
		f["content"] = fmt.Sprintf("<%d bytes>", n)
	}
	return body
}

// ---- 确认卡 ----

// apiConfirmArgs 是 api_call 确认卡的执行参数。
type apiConfirmArgs struct {
	Op   string          `json:"op"`
	Args json.RawMessage `json:"args"`
}

func (s *Service) apiConfirmReq(ctx context.Context, op string, rt apiRoute, pol opPolicy, req apiRequest, args json.RawMessage, auditThread string) confirmReq {
	en, key := s.st.OwnerEnglish(ctx), apiOpKey(op, req)
	label := apiOpName(key, rt, en)
	targetLabel, target := s.apiTargetLabel(ctx, rt, req, en)
	if targetLabel != "" {
		label += " · " + targetLabel
	}
	// 正文不写接口名与请求地址：地址在卡面的「详情」里
	note := policyNoteEN[key]
	if !en {
		note = policyNoteZH[key]
	}
	shown := shownArgs(rt, pol, req.redacted)
	card := s.apiCard(op, key, rt, pol, req, label)
	card.Target = target
	card.Effect = s.apiEffect(ctx, op, target)
	skip := map[string]bool{}
	if op == opPublishArtifact { // publishFacts 已经写了
		skip = map[string]bool{"access": true, "version": true, "follow": true}
	}
	var rows []confirmFact
	if card.Diff == nil { // 改配置文件的有前后对比
		rows = apiArgWriter{s, ctx, en}.rows(shown, skip)
	}
	short, long := splitArgs(rows, en)
	card.Facts = append(card.Facts, short...)
	card.withParams(long)
	var lines []string
	if l := cmp.Or(note, pol.Note); l != "" {
		lines = append(lines, l)
	}
	for _, f := range short {
		lines = append(lines, argLine(f, en, " "))
	}
	if long != "" {
		lines = append(lines, long)
	}
	return confirmReq{
		Action: actionAPICall, Target: op + " " + req.path, TargetLabel: label, Title: label + "?",
		Summary: strings.Join(lines, "\n"), AuditThread: auditThread, AuditSummary: apiAudit(op, rt, req, cmp.Or(note, pol.Note), en), Args: apiConfirmArgs{Op: op, Args: args},
		Card: card,
	}
}

// apiAudit 是批准后写进操作记录的摘要：地址、打码后的参数、策略说明各一行；英文另在开头写操作名。
func apiAudit(op string, rt apiRoute, req apiRequest, note string, en bool) string {
	lines := []string{rt.Method + " " + req.path}
	if en {
		lines[0] = op + " — " + lines[0]
	}
	if req.redacted != "" && req.redacted != "{}" {
		lines = append(lines, req.redacted)
	}
	if note != "" {
		lines = append(lines, note)
	}
	return truncRunes(strings.Join(lines, "\n"), confirmSummaryMax)
}

// shownArgs 是要列成键值的那部分打码参数，全部的在「详情」里：路径参数与 NeedQuery 已写进标题与说明，不再列；只剩请求体时去掉外面那层。
// 没有别的参数时为空串。
func shownArgs(rt apiRoute, pol opPolicy, redacted string) string {
	var args map[string]json.RawMessage
	if json.Unmarshal([]byte(redacted), &args) != nil {
		return ""
	}
	for _, p := range rt.PathParams {
		delete(args, p.Name)
	}
	delete(args, pol.NeedQuery)
	body, ok := args["body"]
	switch {
	case len(args) == 0:
		return ""
	case ok && len(args) == 1:
		if s := string(body); s != "{}" {
			return s
		}
		return ""
	}
	return jsonText(args)
}

// apiOpLabel 是 apiOpNames 漏写时的中文名：OpenAPI 的 summary 去掉括注与补充说明（第一个「（」「(」「：」「；」「。」「，」之前）
// 和反引号；剩不下时只说是一项操作。
func apiOpLabel(rt apiRoute) string {
	s := rt.Summary
	if i := strings.IndexAny(s, "（(：；。，;"); i >= 0 {
		s = s[:i]
	}
	if s = strings.TrimSpace(strings.ReplaceAll(s, "`", "")); s != "" {
		return s
	}
	return "一项 Oryn 操作"
}

// 改全局 Agent 配置单个文件的两个操作：卡面给出改动前后的对比。
const (
	opPutAgentConfigFile    = "putAgentConfigFile"
	opDeleteAgentConfigFile = "deleteAgentConfigFile"
)

// apiCard 是 api_call 确认卡的卡面：操作、策略说明与原始请求（客户端收在「详情」里）；参数的键值由调用方加；改全局 Agent 配置文件时另附前后对比
// （当前内容读自全局配置，密钥类值打码）。
func (s *Service) apiCard(op, key string, rt apiRoute, pol opPolicy, req apiRequest, label string) *confirmCard {
	card := &confirmCard{Kind: cardAPICall, Op: op, Recover: apiRecovery[key], Object: label, Reason: reasonAPISensitive}
	note := cmp.Or(policyNoteEN[key], pol.Note)
	if pol.Class == opWrite { // ConfirmWhen 命中才走到确认卡
		card.Reason, note = reasonAPICondition, cmp.Or(pol.ConfirmNote, note)
	}
	card.Facts = fact("request", rawRequest(rt.Method, req.path, req.redacted))
	if note != "" {
		// 策略说明是英文：以操作名作代码，客户端有译文时显示译文
		card.Facts = append(card.Facts, confirmFact{Key: "note", Value: note, Code: key})
	}
	if op != opPutAgentConfigFile && op != opDeleteAgentConfigFile {
		return card
	}
	path := req.pathVals["path"]
	card.Kind, card.Object, card.Reason = cardConfigPut, path, reasonAgentConfig
	if op == opDeleteAgentConfigFile {
		card.Kind = cardConfigDelete
	}
	if s.home == nil {
		return card
	}
	before, _, err := s.home.Get(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return card
	}
	var after []byte
	if op == opPutAgentConfigFile {
		after = req.body
		if after == nil {
			after = []byte{}
		}
	}
	card.Diff = configDiff(path, before, after)
	return card
}

// apiValueNames 是取值固定的 path 参数的叫法（中文、英文）。
var apiValueNames = map[string][2]string{
	"endpoints/embed": {"嵌入", "Embedding"}, "endpoints/rerank": {"重排", "Rerank"},
	"identities/user": {"我的账号", "My account"}, "identities/agent": {"Agent 账号", "Agent account"},
}

// 路由里紧邻参数的资源段，同 apiObjectName；嵌套对象取最后一个参数。
var targetKinds = map[string]string{
	"projects": "project", "links": "project", "threads": "thread", "spaces": "space",
	"todos": "todo", "artifacts": "artifact", "hosts": "ssh_host", "triggers": "trigger",
	"orbs": "orb", "documents": "memory_document",
}

func (s *Service) apiEffect(ctx context.Context, op string, target *cardTarget) *cardEffect {
	if target == nil || target.ID == "" {
		return nil
	}
	switch op {
	case "deleteProject":
		rows, err := s.st.Q.ListProjectTodos(ctx, target.ID)
		if err == nil {
			e := &cardEffect{Unit: "todo"}
			for _, row := range rows {
				e.add(row.Text)
			}
			return e
		}
	case "deleteBox":
		if target.Name == "" {
			return nil
		}
		apps, err := s.st.Q.ListBoxApps(ctx, target.ID)
		if err == nil {
			e := &cardEffect{Unit: "app"}
			for _, app := range apps {
				e.add(app.Name)
			}
			return e
		}
	}
	return nil
}

// apiTargetLabel 是确认卡上的目标：能查到名字的只写名字（编号在「详情」的请求地址里），查不到的用原值，多个用 " / " 连接。
func (s *Service) apiTargetLabel(ctx context.Context, rt apiRoute, req apiRequest, en bool) (string, *cardTarget) {
	var target *cardTarget
	segs := strings.Split(strings.TrimPrefix(rt.Path, "/api/v1/"), "/")
	parts := make([]string, 0, len(rt.PathParams))
	kind := ""
	for i, seg := range segs {
		name, ok := strings.CutPrefix(seg, "{")
		if !ok {
			kind = seg
			continue
		}
		v := req.pathVals[strings.TrimSuffix(name, "}")]
		if kind == "exclusions" { // exclusions/{kind}/{targetId}
			kind = v + "s"
			continue
		}
		if n, ok := apiValueNames[segs[i-1]+"/"+v]; ok {
			v = n[0]
			if en {
				v = n[1]
			}
		}
		var display string
		if kind == "boxes" {
			var b db.Box
			var err error
			if strings.HasPrefix(v, "box_") {
				b, err = s.st.Q.GetBox(ctx, v)
			} else {
				b, err = s.st.Q.GetBoxByName(ctx, v)
			}
			target = &cardTarget{Kind: "box"}
			if err == nil {
				display, target.Name, target.ID = b.Name, b.Name, b.ID
			} else if strings.HasPrefix(v, "box_") {
				target.ID = v
			}
		} else {
			display = s.apiObjectName(ctx, kind, v, req.pathVals["id"])
			if k := targetKinds[kind]; k != "" {
				target = &cardTarget{Kind: k, ID: v, Name: display}
			} else if kind == "secrets" {
				target = &cardTarget{Kind: "secret", Name: v}
			} else {
				target = nil
			}
		}
		parts = append(parts, cmp.Or(display, v))
	}
	return strings.Join(parts, " / "), target
}

// apiObjectName 查 path 里 kind 段后面那个 id 的名字，查不到为空串；parent 是路径上的 {id}。
func (s *Service) apiObjectName(ctx context.Context, kind, id, parent string) string {
	name, err := "", error(nil)
	switch kind {
	case "threads":
		var t db.Thread
		t, err = s.st.Q.GetThread(ctx, id)
		name = store.DisplayTitle(t.Title)
	case "sources": // owner-memory/sources/{id}：来源就是线程或对话
		return s.apiObjectName(ctx, "threads", id, parent)
	case "projects", "links":
		var p db.Project
		p, err = s.st.Q.GetProject(ctx, id)
		name = p.Name
	case "spaces":
		var sp db.Space
		sp, err = s.st.Q.GetSpace(ctx, id)
		name = sp.Name
	case "todos":
		var td db.ProjectTodo
		td, err = s.st.Q.GetProjectTodo(ctx, db.GetProjectTodoParams{ID: id, ProjectID: parent})
		name = td.Text
	case "schedules":
		var sc db.Schedule
		sc, err = s.st.Q.GetSchedule(ctx, id)
		name = sc.Name
	case "artifacts":
		var a db.Artifact
		a, err = s.st.Q.GetArtifact(ctx, id)
		name = a.Title
	case "attachments":
		var a db.Attachment
		a, err = s.st.Q.GetAttachment(ctx, id)
		name = a.Name
	case "files":
		var f db.AssistantFile
		f, err = s.st.Q.GetAssistantFile(ctx, id)
		name = f.Name
	case "hosts":
		var h db.SshHost
		h, err = s.st.Q.GetSshHost(ctx, id)
		name = h.Name
	case "keys":
		var k db.SshKey
		k, err = s.st.Q.GetSshKey(ctx, id)
		name = k.Name
	case "notification-channels":
		var c db.NotificationChannel
		c, err = s.st.Q.GetNotificationChannel(ctx, id)
		name = c.Name
	case "browser-profiles":
		var p db.BrowserProfile
		p, err = s.st.Q.GetBrowserProfile(ctx, id)
		name = p.Name
	case "triggers":
		var t db.GithubTrigger
		t, err = s.st.Q.GetGithubTrigger(ctx, id)
		name = t.Name
	case "bots":
		var b db.Bot
		b, err = s.st.Q.GetBot(ctx, id)
		name = botName(b)
	case "topics":
		var tp db.OwnerMemoryTopic
		tp, err = s.st.Q.GetOwnerMemoryTopic(ctx, id)
		name = tp.Name
	case "boxes":
		var b db.Box
		b, err = s.st.Q.GetBox(ctx, id)
		name = b.Name
	case "providers", "runners": // runner 的编号就是它的节点编号
		var p db.Provider
		p, err = s.st.Q.GetProvider(ctx, id)
		name = p.Name
	case "devices":
		var d db.Device
		d, err = s.st.Q.GetDevice(ctx, id)
		name = d.Name
	case "access-tokens":
		var t db.AccessToken
		t, err = s.st.Q.GetAccessToken(ctx, id)
		name = t.Name
	case "explicit":
		var m db.OwnerMemoryExplicit
		m, err = s.st.Q.GetOwnerMemoryExplicit(ctx, id)
		name = m.Content
	case "orbs": // orb 没有名字：写用它的线程
		var ts []db.Thread
		if ts, err = s.st.Q.ListThreadsByOrb(ctx, &id); len(ts) > 0 {
			name = store.DisplayTitle(ts[0].Title)
			if len(ts) > 1 {
				name += fmt.Sprintf(" +%d", len(ts)-1)
			}
		}
	}
	if err != nil {
		return ""
	}
	return truncRunes(oneLineText(name), 80)
}

// confirmAPICall 执行主人已批准的 api_call 确认卡。
func (s *Service) confirmAPICall(ctx context.Context, row db.AssistantConfirmation, raw json.RawMessage) (string, error) {
	return s.replayAPICall(ctx, row.ThreadID, raw)
}

// replayAPICall 以对话 threadID 的身份执行主人已批准的操作（raw 是 apiConfirmArgs）：重新查路由与策略、
// 重跑参数规则与守卫后执行。确认卡与守门人卡（gate_oryn.go）批准后都走这里。
func (s *Service) replayAPICall(ctx context.Context, threadID string, raw json.RawMessage) (string, error) {
	var a apiConfirmArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return "", errf(CodeInvalid, "bad confirmation arguments")
	}
	rt, ok := apiRoutes()[a.Op]
	pol := apiPolicy[a.Op]
	if !ok || pol.Class == opDeny {
		return "", errf(CodeNotAvailable, "%s is no longer available", a.Op)
	}
	if s.api == nil {
		return "", errf(CodeCoordinatorUnavailable, "Oryn operations are not configured")
	}
	req, err := buildAPIRequest(rt, pol, a.Args)
	if err != nil {
		return "", err
	}
	if a.Op == opClearTodos && !req.query.Has("ids") {
		return "", errf(CodeInvalid, "no saved to-do IDs; request a new confirmation before clearing completed to-dos")
	}
	if a.Op == opPublishArtifact && pol.ConfirmWhen(req.bodyObj, req.query) && !publishPinned(req) {
		return "", errf(artifacts.CodePublicationChanged, "%s", publishCardStale)
	}
	c := toolCtx{HostToolCall: threads.HostToolCall{ThreadID: threadID, Kind: threads.KindAssistant}}
	if err := s.checkAPITarget(ctx, c, pol, req); err != nil {
		return "", err
	}
	res := s.execAPI(ctx, threadID, pol, req)
	if res.status >= 400 {
		return "", apiError(res)
	}
	if res.total == 0 {
		return "", nil
	}
	body, _ := capUTF8(res.out, apiConfirmDetailMax)
	if !utf8.Valid(body) {
		return "", nil
	}
	return wrapUntrustedText(string(body)), nil
}
