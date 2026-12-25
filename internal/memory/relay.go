package memory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 模型中转（步骤 2.5）：Hindsight 是 RelayPathPrefix 的唯一调用方，凭中转令牌鉴权。段之后的路径是该协议的原生路径
// （附录 A 第 3 项实测）：
//   - `<用途>/chat/completions`、`<用途>/responses`（openai）、`<用途>/v1/messages`（anthropic）：经 Core 网关
//     （Config.Gateway）转发，模型换成管理页选定的 `provider/id`，思考档位写进请求体，由 Core 换成上游自己的参数；
//   - `gemini/v1beta/models/<别名>:…`：旧版按模型协议写的 `.env` 才会用到，Core 网关没有 gemini 协议，一律 409
//     `family_mismatch`，请主人按新 `.env`（统一 openai）重启；
//   - `embed/embeddings`、`rerank/v1/rerank`：按 memory_endpoints 转发；嵌入响应缺失的 `data[].index` 按位置补齐。
// 其余路径一律 404，别的东西到不了上游。
//
// 每个请求外发前都经 clear：遮掉请求体里的密钥（Hindsight 库里更早的原文与排队的任务只有这里拦得住），开关关着或读不到
// 密钥库时让 Hindsight 推迟任务（hold.go）。

// ModelUpstream 是中央模型目录里一个模型的上游，由 orynd 用 models.yml 的出站路由实现（relayroute 包）；
// 守门人等控制面直连模型的调用方用它。
type ModelUpstream struct {
	// Family 是模型的协议类型。
	Family apigen.MemoryFamily
	// Forward 转发一个原生协议请求：r.URL.Path 是原生路径（如 `/chat/completions`、
	// `/v1beta/models/<真实模型>:generateContent`），请求里已不带任何凭据；实现负责注入 provider 的真实密钥，
	// 并把响应里回显的密钥脱敏（与 orb 出站代理的规则相同）。
	Forward http.Handler
}

// GatewayReply 是 Core 网关对一个对话请求的应答。
type GatewayReply struct {
	Status      int
	ContentType string
	Body        []byte
}

// Core 网关的对话路由（`omp auth-gateway` 的路径）。
const (
	gatewayChat      = "/v1/chat/completions"
	gatewayResponses = "/v1/responses"
	gatewayMessages  = "/v1/messages"
)

const (
	// relayBodyMax 是中转请求体的上限（retain 的提示词、嵌入的批量输入）。
	relayBodyMax = 32 << 20
	// relayRespMax 是嵌入与重排响应的上限（要整体读入以便脱敏与计数）。
	relayRespMax = 64 << 20
	// usageRetention 是用量行的保留期：页面只显示 7 天，多留一天余量。
	usageRetention = 8 * 24 * time.Hour
)

// endpointKeyAAD 是嵌入 / 重排接口 key 在 secrets.Box 里的 AAD（与迁移 0036 的注释一致）。
func endpointKeyAAD(kind apigen.MemoryEndpointKind) string {
	return "memory/endpoint/" + string(kind) + "/api-key"
}

// RelayHandler 返回挂在 RelayPathPrefix 下的模型中转入口（不在 /api/v1 鉴权组内）。
func (s *Service) RelayHandler() http.Handler { return &relay{s: s} }

type relay struct {
	s *Service
	// pruned 是最近一次清理过期用量时的小时（Unix 秒），每小时至多清理一次。
	pruned atomic.Int64
}

// relayTokens 取出请求里所有可能是中转令牌的值：`Authorization: Bearer`、`x-api-key`、`x-goog-api-key`，
// 以及 gemini 的 `?key=`（google-genai 实测用请求头，查询参数只作兼容）。
func relayTokens(r *http.Request) []string {
	var out []string
	if v, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		out = append(out, strings.TrimSpace(v))
	}
	for _, h := range []string{"X-Api-Key", "X-Goog-Api-Key"} {
		if v := r.Header.Get(h); v != "" {
			out = append(out, v)
		}
	}
	if v := r.URL.Query().Get("key"); v != "" {
		out = append(out, v)
	}
	return out
}

func (h *relay) authorized(r *http.Request) (bool, error) {
	for _, t := range relayTokens(r) {
		if ok, err := h.s.VerifyRelayToken(r.Context(), t); ok || err != nil {
			return ok, err
		}
	}
	return false, nil
}

func (h *relay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rest, ok := strings.CutPrefix(r.URL.Path, RelayPathPrefix)
	if !ok || r.URL.RawPath != "" {
		WriteError(w, http.StatusNotFound, "not_found", "未知的中转路径")
		return
	}
	ok, err := h.authorized(r)
	if err != nil {
		e := auth.Unavailable(err)
		w.Header().Set("Retry-After", strconv.Itoa(e.RetryAfter))
		WriteError(w, e.Status, e.Code, e.Message)
		return
	}
	if !ok {
		WriteError(w, http.StatusUnauthorized, "unauthorized", "中转令牌无效")
		return
	}
	if r.Method != http.MethodPost {
		WriteError(w, http.StatusMethodNotAllowed, "method_not_allowed", "中转只接受 POST")
		return
	}
	segment, native, _ := strings.Cut(rest, "/")
	native = "/" + native
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, relayBodyMax))
	if err != nil {
		WriteError(w, http.StatusRequestEntityTooLarge, "too_large", "请求体过大或读取失败")
		return
	}
	switch segment {
	case RelayEmbed:
		if native != "/embeddings" {
			break
		}
		h.endpoint(w, r, apigen.MemoryEndpointEmbed, native, body)
		return
	case RelayRerank:
		if native != rerankEndpoint {
			break
		}
		h.endpoint(w, r, apigen.MemoryEndpointRerank, native, body)
		return
	case RelayGemini:
		// 旧版 `.env` 的 gemini 协议：按别名认出用途后让主人改 `.env` 重启（Core 网关不收 gemini 协议）
		alias, _, ok := strings.Cut(strings.TrimPrefix(native, "/v1beta/models/"), ":")
		if _, known := PurposeForAlias(alias); !strings.HasPrefix(native, "/v1beta/models/") || !ok || !known {
			break
		}
		WriteError(w, http.StatusConflict, "family_mismatch",
			"Hindsight 仍按 gemini 协议调用；记忆中转已统一为 OpenAI 兼容协议，请按管理页给出的 .env 片段修改并重启 Hindsight")
		return
	default:
		purpose := apigen.MemoryPurpose(segment)
		gw := map[string]string{"/chat/completions": gatewayChat, "/responses": gatewayResponses, "/v1/messages": gatewayMessages}[native]
		if !purpose.Valid() || gw == "" {
			break
		}
		h.llm(w, r, purpose, gw, body)
		return
	}
	WriteError(w, http.StatusNotFound, "not_found", "未知的中转路径")
}

// selectedModel 返回用途选定的模型：没单独选的跟随 default；都没选时 ok 为假。
func (s *Service) selectedModel(ctx context.Context, p apigen.MemoryPurpose) (db.MemoryModel, bool, error) {
	rows, err := s.cfg.Q.ListMemoryModels(ctx)
	if err != nil {
		return db.MemoryModel{}, false, err
	}
	var def *db.MemoryModel
	for i := range rows {
		switch apigen.MemoryPurpose(rows[i].Purpose) {
		case p:
			return rows[i], true, nil
		case apigen.MemoryPurposeDefault:
			def = &rows[i]
		}
	}
	if def == nil {
		return db.MemoryModel{}, false, nil
	}
	return *def, true, nil
}

// deployedFamily 返回 `.env` 里该用途已部署的协议类型（主人点「已重启」后更新）；没有记录时按 openai。
func (s *Service) deployedFamily(ctx context.Context, p apigen.MemoryPurpose) (apigen.MemoryFamily, error) {
	st, err := s.loadSettings(ctx)
	if err != nil {
		return "", err
	}
	var fams map[apigen.MemoryPurpose]apigen.MemoryFamily
	if st.DeployedFamilies != "" {
		if err := json.Unmarshal([]byte(st.DeployedFamilies), &fams); err != nil {
			return "", err
		}
	}
	if f := fams[p]; f.Valid() {
		return f, nil
	}
	return apigen.MemoryFamilyOpenai, nil
}

// llm 中转一个 LLM 请求：查出用途选定的模型与思考档位，改写请求体后交给 Core 网关，原样回写应答并计用量。
func (h *relay) llm(w http.ResponseWriter, r *http.Request, purpose apigen.MemoryPurpose, path string, body []byte) {
	ctx := r.Context()
	if h.s.cfg.Gateway == nil {
		WriteError(w, http.StatusServiceUnavailable, "relay_unavailable", "模型中转未装配")
		return
	}
	sel, ok, err := h.s.selectedModel(ctx, purpose)
	if err != nil {
		slog.Warn("记忆中转：读取选定模型失败", "purpose", purpose, "err", err)
		WriteError(w, http.StatusInternalServerError, "internal", "读取选定模型失败")
		return
	}
	if !ok {
		WriteError(w, http.StatusConflict, "model_not_selected", "管理页还没有为记忆选择模型")
		return
	}
	if _, reason := h.s.familyOfModel(ctx, sel.ProviderKey, sel.ModelID); reason != "" {
		WriteError(w, http.StatusBadGateway, "upstream_unavailable", "解析模型上游失败："+reason)
		return
	}
	level := ""
	if sel.ThinkingLevel != nil {
		level = *sel.ThinkingLevel
	}
	// 紧挨着外发：遮掉密钥并确认开关，两者之间不再有等待
	body, ok = h.clear(w, r, string(purpose), body)
	if !ok {
		return
	}
	if body, err = gatewayBody(body, path, sel.ProviderKey+"/"+sel.ModelID, level); err != nil {
		WriteError(w, http.StatusBadRequest, "invalid_request", "请求体不是 JSON 对象")
		return
	}
	reply, err := h.s.cfg.Gateway(ctx, path, body)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		slog.Warn("记忆中转：Core 网关失败", "purpose", purpose, "provider", sel.ProviderKey, "model", sel.ModelID, "err", err)
		WriteError(w, http.StatusBadGateway, "upstream_unavailable", "Core 网关失败："+err.Error())
		return
	}
	if reply.Status == http.StatusTooManyRequests && purpose != apigen.MemoryPurposeReflect && !h.s.fromGlobal(body) {
		// 网关的应答不带恢复时间，原样转回去 Hindsight 重试几分钟就永久放弃：让它推迟。reflect 与全局记忆的同步写入有人在等，推迟不了
		slog.Warn("记忆中转：模型限流，推迟任务", "purpose", purpose, "provider", sel.ProviderKey, "model", sel.ModelID)
		writeHold(w, "模型供应商限流", holdSeconds, false)
		return
	}
	w.Header().Set("Content-Type", reply.ContentType)
	w.WriteHeader(reply.Status)
	_, _ = w.Write(reply.Body)
	if reply.Status >= 200 && reply.Status < 300 {
		var in, out int64
		if reply.ContentType == "application/json" {
			in, out = parseUsage(reply.Body)
		}
		h.record(context.WithoutCancel(ctx), string(purpose), in, out)
	}
}

// gatewayBody 把 Hindsight 的请求体改写给 Core 网关：model 换成 omp 选择器 `provider/id`；思考档位（空与 auto =
// 不指定，交给 Core 按模型默认）按协议写进请求体，主人的设置覆盖 Hindsight 自带的：
//   - chat completions：`reasoning_effort`（off 写 `none`）；
//   - responses：`reasoning.effort`（off 写 `none`）；
//   - anthropic messages：`output_config.effort`；off 写 `thinking: {type: disabled}` 并去掉 effort。
func gatewayBody(body []byte, path, selector, level string) ([]byte, error) {
	var m map[string]any
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber() // 原样保留数字（seed 等大整数）
	if err := dec.Decode(&m); err != nil || m == nil {
		return nil, errors.New("not a JSON object")
	}
	m["model"] = selector
	delete(m, "user") // bank 名只给中转看（见 clear）
	if level == "" || level == "auto" {
		return json.Marshal(m)
	}
	effort := level
	if level == "off" {
		effort = "none"
	}
	switch path {
	case gatewayMessages:
		oc, _ := m["output_config"].(map[string]any)
		if level == "off" {
			m["thinking"] = map[string]any{"type": "disabled"}
			delete(oc, "effort")
			if len(oc) == 0 {
				delete(m, "output_config")
			}
			break
		}
		if oc == nil {
			oc = map[string]any{}
		}
		oc["effort"] = level
		m["output_config"] = oc
		if t, _ := m["thinking"].(map[string]any); t["type"] == "disabled" {
			delete(m, "thinking")
		}
	case gatewayResponses:
		rs, _ := m["reasoning"].(map[string]any)
		if rs == nil {
			rs = map[string]any{}
		}
		rs["effort"] = effort
		m["reasoning"] = rs
	default:
		m["reasoning_effort"] = effort
	}
	return json.Marshal(m)
}

// replaceModel 把请求体顶层的 `model` 换成真实模型名，并去掉 bank 标记。
func replaceModel(body []byte, model string) ([]byte, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil || m == nil {
		return nil, errors.New("not a JSON object")
	}
	mv, err := json.Marshal(model)
	if err != nil {
		return nil, err
	}
	m["model"] = mv
	delete(m, "user") // 同 gatewayBody
	return json.Marshal(m)
}

// endpoint 中转嵌入或重排请求到管理页配置的远端接口：别名换成配置的模型，注入配置的 key，响应里的 key 脱敏。
func (h *relay) endpoint(w http.ResponseWriter, r *http.Request, kind apigen.MemoryEndpointKind, native string, body []byte) {
	ctx := r.Context()
	eps, err := h.s.cfg.Q.ListMemoryEndpoints(ctx)
	if err != nil {
		slog.Warn("记忆中转：读取接口配置失败", "kind", kind, "err", err)
		WriteError(w, http.StatusInternalServerError, "internal", "读取接口配置失败")
		return
	}
	var ep *db.MemoryEndpoint
	for i := range eps {
		if eps[i].Kind == string(kind) {
			ep = &eps[i]
		}
	}
	if ep == nil {
		WriteError(w, http.StatusConflict, "endpoint_not_configured", "管理页还没有配置"+string(kind)+"接口")
		return
	}
	var key string
	if len(ep.ApiKeyEnc) > 0 {
		plain, err := h.s.cfg.Box.Open(endpointKeyAAD(kind), ep.ApiKeyEnc)
		if err != nil {
			slog.Warn("记忆中转：解密接口 key 失败", "kind", kind, "err", err)
			WriteError(w, http.StatusInternalServerError, "internal", "解密接口 key 失败")
			return
		}
		key = string(plain)
	}
	body, ok := h.clear(w, r, string(kind), body)
	if !ok {
		return
	}
	if body, err = replaceModel(body, ep.Model); err != nil {
		WriteError(w, http.StatusBadRequest, "invalid_request", "请求体不是 JSON 对象")
		return
	}
	u, err := url.Parse(strings.TrimRight(ep.BaseUrl, "/") + native)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		WriteError(w, http.StatusBadGateway, "upstream_unavailable", "接口地址无效")
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		WriteError(w, http.StatusBadGateway, "upstream_unavailable", "接口地址无效")
		return
	}
	for _, k := range []string{"Content-Type", "Accept", "User-Agent"} {
		if v := r.Header.Get(k); v != "" {
			req.Header.Set(k, v)
		}
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	// 不跟随重定向：307 / 308 会把记忆文本原样重放到 Location 的主机，那台主机不是主人配置的（同 internal/decision）
	guarded := *h.s.cfg.HTTP
	guarded.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := guarded.Do(req)
	if err != nil {
		slog.Warn("记忆中转：接口不可达", "kind", kind, "host", u.Host, "err", hideKey(err.Error(), key))
		WriteError(w, http.StatusBadGateway, "upstream_unreachable", "接口不可达")
		return
	}
	defer func() { _ = resp.Body.Close() }()
	// 3xx 也不转给 Hindsight：它的客户端会自己跟着 Location 直连过去，同样绕开同意判定
	if resp.StatusCode/100 == 3 {
		slog.Warn("记忆中转：拦下接口的重定向", "kind", kind, "host", u.Host, "status", resp.StatusCode)
		WriteError(w, http.StatusBadGateway, "upstream_redirect", "接口返回了重定向，已拦下（不跟随到没有配置过的主机）")
		return
	}
	if kind == apigen.MemoryEndpointEmbed && resp.StatusCode == http.StatusTooManyRequests {
		slog.Warn("记忆中转：嵌入接口限流，推迟任务", "host", u.Host)
		// 召回也用嵌入，而且有人在等：先让 SDK 重试，还不行才推迟
		writeHold(w, "嵌入接口限流", holdSeconds, true)
		return
	}
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, relayRespMax+1))
	if err != nil || len(respBody) > relayRespMax {
		WriteError(w, http.StatusBadGateway, "upstream_unreachable", "接口响应读取失败或过大")
		return
	}
	if key != "" {
		respBody = bytes.ReplaceAll(respBody, []byte(key), []byte(redacted))
	}
	if kind == apigen.MemoryEndpointEmbed && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		respBody = fillEmbeddingIndex(respBody)
	}
	for k, vs := range resp.Header {
		if hopHeader(k) {
			continue
		}
		for _, v := range vs {
			w.Header().Add(k, hideKey(v, key))
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(respBody)
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		in, out := parseUsage(respBody)
		h.record(context.WithoutCancel(ctx), string(kind), in, out)
	}
}

// fillEmbeddingIndex 补齐嵌入响应里缺失或为 null 的 `data[].index`（按数组位置）。Gemini 的 OpenAI 兼容接口按 proto3
// 省略零值，第 0 条的 index 是 null；Hindsight 按 index 排序（embeddings.py `sorted(response.data, key=lambda x: x.index)`），
// 一批两条以上时 None 与 int 比较直接抛 TypeError，retain 与 consolidation 全部失败。不是预期形状或无需补齐时原样返回。
func fillEmbeddingIndex(body []byte) []byte {
	var resp map[string]json.RawMessage
	if json.Unmarshal(body, &resp) != nil {
		return body
	}
	var data []map[string]json.RawMessage
	if json.Unmarshal(resp["data"], &data) != nil {
		return body
	}
	filled := false
	for i, item := range data {
		if v, ok := item["index"]; ok && !bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			continue
		}
		item["index"] = json.RawMessage(strconv.Itoa(i))
		filled = true
	}
	if !filled {
		return body
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return body
	}
	resp["data"] = raw
	out, err := json.Marshal(resp)
	if err != nil {
		return body
	}
	return out
}

// hideKey 把 s 里的真实值换成 redacted；secret 为空时原样返回。
func hideKey(s, secret string) string {
	if secret == "" {
		return s
	}
	return strings.ReplaceAll(s, secret, redacted)
}

// hopHeader 报告响应头是否不应原样转回：逐跳头，以及已由本进程重新决定的长度与编码。
func hopHeader(k string) bool {
	switch http.CanonicalHeaderKey(k) {
	case "Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Connection", "Te", "Trailer", "Transfer-Encoding",
		"Upgrade", "Content-Length", "Content-Encoding":
		return true
	}
	return false
}

// usageBody 覆盖各协议响应里的用量字段（附录 A 第 3 项）。
type usageBody struct {
	Usage *struct {
		// openai chat completions、嵌入
		PromptTokens     int64 `json:"prompt_tokens"`
		CompletionTokens int64 `json:"completion_tokens"`
		// openai responses、anthropic
		InputTokens  int64 `json:"input_tokens"`
		OutputTokens int64 `json:"output_tokens"`
		// anthropic 的缓存命中与写入不计在 input_tokens 里
		CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
		CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
	} `json:"usage"`
	// gemini
	UsageMetadata *struct {
		PromptTokenCount     int64 `json:"promptTokenCount"`
		CandidatesTokenCount int64 `json:"candidatesTokenCount"`
		ThoughtsTokenCount   int64 `json:"thoughtsTokenCount"`
	} `json:"usageMetadata"`
	// cohere 重排
	Meta *struct {
		BilledUnits *struct {
			InputTokens  int64 `json:"input_tokens"`
			OutputTokens int64 `json:"output_tokens"`
		} `json:"billed_units"`
	} `json:"meta"`
}

// parseUsage 从响应体解析输入与输出 token。口径与 openai 一致：输入含缓存命中的部分，输出含推理 token
// （anthropic 另计的缓存 token 加进输入，gemini 另计的 thoughts 加进输出）。解析不出时为 0。
func parseUsage(b []byte) (in, out int64) {
	var u usageBody
	if json.Unmarshal(b, &u) != nil {
		return 0, 0
	}
	switch {
	case u.Usage != nil:
		in = u.Usage.PromptTokens + u.Usage.InputTokens + u.Usage.CacheCreationInputTokens + u.Usage.CacheReadInputTokens
		out = u.Usage.CompletionTokens + u.Usage.OutputTokens
	case u.UsageMetadata != nil:
		in = u.UsageMetadata.PromptTokenCount
		out = u.UsageMetadata.CandidatesTokenCount + u.UsageMetadata.ThoughtsTokenCount
	case u.Meta != nil && u.Meta.BilledUnits != nil:
		in, out = u.Meta.BilledUnits.InputTokens, u.Meta.BilledUnits.OutputTokens
	}
	return in, out
}

// record 把一次成功的中转调用按小时计进 memory_usage（R18），并每小时清理一次过期行。计数失败只记日志。
func (h *relay) record(ctx context.Context, purpose string, in, out int64) {
	hour := h.s.cfg.Now().Unix() / 3600 * 3600
	if err := h.s.cfg.Q.AddMemoryUsage(ctx, db.AddMemoryUsageParams{
		Hour: hour, Purpose: purpose, InputTokens: in, OutputTokens: out,
	}); err != nil {
		slog.Warn("记忆中转：写入用量失败", "purpose", purpose, "err", err)
	}
	if last := h.pruned.Load(); hour > last && h.pruned.CompareAndSwap(last, hour) {
		if err := h.s.cfg.Q.PruneMemoryUsage(ctx, hour-int64(usageRetention/time.Second)); err != nil {
			slog.Warn("记忆中转：清理过期用量失败", "err", err)
		}
	}
}
