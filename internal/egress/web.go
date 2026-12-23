package egress

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/Lynricsy/Oryn/internal/aiconsent"
	"github.com/Lynricsy/Oryn/internal/nettunnel"
)

// webDialTimeout 是正向代理（CONNECT 隧道与 absolute-form 转发）连接上游的拨号超时。
const webDialTimeout = 10 * time.Second

// WebPolicy 是协调宿主（全局助手的沙箱，M19）的公网访问：非 nil 时正向代理放行 CONNECT 与 http 的 absolute-form 请求，
// 但只连接公网地址。AllowHosts 是例外清单：元素是小写的 `host` 或 `host:port`，命中的目标不做公网判定
// （主人明确允许的内网服务）。只对域名有意义：omp 的代理包装层对字面的回环与内网 IP 不走代理。
type WebPolicy struct {
	AllowHosts []string
}

// MCPRoute 是一条 MCP 路由（`/mcp/<key>/…`，M19）：上游是主人在 mcp.json 里配置的 HTTP / SSE 服务器地址，
// Headers 是由出站代理注入的请求头（鉴权头只在这里，不进沙箱）。ResearchTools 是主人勾选的后台研究可用工具（M26）：
// nil = 这个服务器不开放给后台研究（持研究凭据的请求 403）；非 nil 时研究凭据的 tools/call 只放行其中的工具。
//
// OAuthKey 非空时是 OAuth 路由（M43）：访问令牌在每次转发前经 Resolver.MCPAccessToken 现取并以 `Authorization: Bearer`
// 注入，Headers 里的 Authorization 不再注入；上游回 401 时按 mcpOAuthRetry 刷新重放。Names 是引用这条路由的 mcp.json
// 服务器名（授权完成后自动重连用），代理本身不读。
type MCPRoute struct {
	// Name 是服务器在全局 mcp.json 里的名字（M42：守门人的目标与工具级覆盖按它取键，不按路由键 m<i>）。
	Name          string
	URL           string
	Headers       map[string]string
	ResearchTools []string
	OAuthKey      string
	Names         []string
}

// MCPAuthLookup 是 OAuth 路由（MCPRoute.OAuthKey）的令牌来源（M43，由控制面的 mcpauth 实现）。
type MCPAuthLookup interface {
	// MCPAccessToken 返回 key 的当前访问令牌（快过期时由实现先刷新）；!ok 时请求不转发，reason 是给 agent 看的完整说明
	// （代理回 401 `oryn: <reason>`）。
	MCPAccessToken(key string) (tok string, ok bool, reason string)
	// MCPTokenRejected 在上游对注入的 tok 回 401 时调用：实现强制刷新一次；ok 时 newTok 是可以重放的新令牌。
	MCPTokenRejected(key, tok string) (newTok string, ok bool)
}

// NoMCPAuth 是没有 MCP OAuth 的 Resolver 用的 MCPAuthLookup：OAuth 路由一律 401。
type NoMCPAuth struct{}

func (NoMCPAuth) MCPAccessToken(string) (string, bool, string) {
	return "", false, "MCP OAuth is not configured"
}
func (NoMCPAuth) MCPTokenRejected(string, string) (string, bool) { return "", false }

// mcpReauthMsg 是 OAuth 路由上游仍回 401、又拿不到更具体说明时回给 orb 的正文（不含 `oryn: ` 前缀）。
const mcpReauthMsg = "MCP server needs re-authorization in Oryn"

// mcpOAuthRetry 是 OAuth 路由的上游 Transport（M43）：上游回 401 时调用 MCPTokenRejected 强制刷新；请求可以重放
// （请求体已完整缓冲，或没有请求体）且拿到新令牌时，用新令牌重放一次。新令牌记进 fresh，供响应脱敏。
// 仍是 401 的响应由 ServeHTTP 的 ModifyResponse 换成 mcpUnauthorized。RoundTrip 先于 ModifyResponse 返回，
// 同一请求里不会并发访问 fresh。
type mcpOAuthRetry struct {
	base   http.RoundTripper
	auth   MCPAuthLookup
	key    string
	tok    string
	body   []byte // replay 为真时的完整请求体（nil = 没有请求体）
	replay bool
	fresh  []string
}

// buffer 在转发前读入请求体（上限 mcpFilterBodyMax）：不超过上限的可以重放，超过的原样接回继续流式转发，不重放
// （没有请求体的 GET 等总能重放）。返回 false 时读取失败，已写出 400。
func (o *mcpOAuthRetry) buffer(w http.ResponseWriter, r *http.Request) bool {
	if r.Body == nil || r.Body == http.NoBody {
		o.replay = true
		return true
	}
	buf, err := io.ReadAll(io.LimitReader(r.Body, mcpFilterBodyMax+1))
	if err != nil {
		http.Error(w, "oryn: 读取请求体失败", http.StatusBadRequest)
		return false
	}
	if len(buf) > mcpFilterBodyMax {
		r.Body = readCloser{io.MultiReader(bytes.NewReader(buf), r.Body), r.Body}
		return true
	}
	r.Body = readCloser{bytes.NewReader(buf), r.Body}
	o.body, o.replay = buf, true
	return true
}

func (o *mcpOAuthRetry) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := o.base.RoundTrip(req)
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		return resp, err
	}
	// 不能重放时也刷新：下一个请求就能用上新令牌
	newTok, ok := o.auth.MCPTokenRejected(o.key, o.tok)
	if !ok || newTok == "" || !o.replay {
		if ok && len(newTok) >= mcpRedactMin {
			o.fresh = append(o.fresh, newTok)
		}
		return resp, nil
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()
	if len(newTok) >= mcpRedactMin {
		o.fresh = append(o.fresh, newTok)
	}
	o.tok = newTok
	again := req.Clone(req.Context())
	again.Header.Set("Authorization", "Bearer "+newTok)
	again.Body, again.ContentLength = nil, 0
	if o.body != nil {
		again.Body, again.ContentLength = io.NopCloser(bytes.NewReader(o.body)), int64(len(o.body))
	}
	return o.base.RoundTrip(again)
}

// mcpUnauthorized 把 OAuth 路由上游的 401 换成代理自己的 401：去掉 WWW-Authenticate（orb 内的客户端不该自己发起
// OAuth），正文优先用 MCPAccessToken 给出的说明（如需要重新授权时的设置页地址），否则是 mcpReauthMsg。
func mcpUnauthorized(resp *http.Response, auth MCPAuthLookup, key string) {
	msg := mcpReauthMsg
	if _, ok, reason := auth.MCPAccessToken(key); !ok && reason != "" {
		msg = reason
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()
	body := "oryn: " + msg + "\n"
	resp.Status = "401 Unauthorized"
	resp.Header = http.Header{"Content-Type": {"text/plain; charset=utf-8"}, "X-Content-Type-Options": {"nosniff"}}
	resp.Body = io.NopCloser(strings.NewReader(body))
	resp.ContentLength = int64(len(body))
}

// MCPTokenHeader 是 /mcp/ 路由的凭据请求头（M19 D10）：值须是按对话签发的凭据（SignMCPToken，M42）、旧格式的
// Policy.MCPToken 或后台研究凭据，见 verifyMCPToken。
const MCPTokenHeader = "X-Oryn-MCP-Token"

// mcpFilterBodyMax 是持后台研究凭据的 /mcp/ 请求体上限（M26）；mcpGateBodyMax 是经守门人的助手请求体上限（M42：
// 工具参数可能带附件）。过滤要读完整个 JSON-RPC 对象才能判断。
const (
	mcpFilterBodyMax = 1 << 20
	mcpGateBodyMax   = 16 << 20
)

// mcpOpenMethods 是研究凭据不受工具白名单限制的 JSON-RPC 方法（握手、心跳、列出工具）；`notifications/` 前缀另判。
var mcpOpenMethods = map[string]bool{"initialize": true, "ping": true, "tools/list": true, "server/discover": true}

// mcpRequest 是严格解析出的单个 JSON-RPC 请求（readMCPRequest）。
type mcpRequest struct {
	// msg 是顶层键 → 原始值；body 是请求体原文。
	msg  map[string]json.RawMessage
	body []byte
	// method 是 JSON-RPC 方法；hasMethod 为假时是对服务器请求的应答。
	method    string
	hasMethod bool
	// tool / args 是 tools/call 的 params.name 与 params.arguments（原文，可空）；hasTool 为假时 params 或 name 无效。
	tool    string
	args    json.RawMessage
	hasTool bool
	// nameHdr 是 Mcp-Name 请求头（至多一个）。
	nameHdr []string
}

// readMCPRequest 读取并严格解析 /mcp/ 请求（后台研究过滤与守门人共用）：GET（SSE 流）与 DELETE（结束会话）不读体，
// 返回 nil；其它 HTTP 方法 405。POST 的体必须是单个 JSON-RPC 对象（批量数组、对象后还有内容、压缩体、超过
// limit 一律拒绝），并与 Mcp-Method / Mcp-Name 请求头一致；取支付卡凭据的 tools/call（paymentCredentialCall）回
// JSON-RPC 错误、不转发。handled 为真时已写出响应；为假时请求体已复原。
//
// 上游可能用大小写不敏感的解码（Go 的 encoding/json 按 Unicode 折叠匹配字段名），所以 method、params 与 params 里的
// name、arguments 只认精确的键：同一层里按大小写折叠相同的键、或与这几个名字折叠相同而写法不同的键一律 400，
// 免得代理看到的工具名与参数和上游执行的不是同一份。
func readMCPRequest(w http.ResponseWriter, r *http.Request, limit int64) (m *mcpRequest, handled bool) {
	switch r.Method {
	case http.MethodGet, http.MethodDelete:
		return nil, false
	case http.MethodPost:
	default:
		http.Error(w, "oryn: MCP 请求只接受 GET、POST 与 DELETE", http.StatusMethodNotAllowed)
		return nil, true
	}
	if !identityEncoding(r.Header) {
		http.Error(w, "oryn: MCP 请求体不能压缩", http.StatusUnsupportedMediaType)
		return nil, true
	}
	buf, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		http.Error(w, "oryn: 读取请求体失败", http.StatusBadRequest)
		return nil, true
	}
	if int64(len(buf)) > limit {
		http.Error(w, "oryn: MCP 请求体过大", http.StatusRequestEntityTooLarge)
		return nil, true
	}
	r.Body = readCloser{bytes.NewReader(buf), r.Body}
	msg, err := jsonObject(buf, "method", "params")
	if err != nil {
		http.Error(w, "oryn: MCP 请求体必须是单个 JSON-RPC 对象", http.StatusBadRequest)
		return nil, true
	}
	m = &mcpRequest{msg: msg, body: buf}
	if raw, ok := msg["method"]; ok {
		var s *string
		if json.Unmarshal(raw, &s) != nil || s == nil {
			http.Error(w, "oryn: JSON-RPC 的 method 必须是字符串", http.StatusBadRequest)
			return nil, true
		}
		m.method, m.hasMethod = *s, true
	}
	if hv := r.Header.Values("Mcp-Method"); len(hv) > 1 || (len(hv) == 1 && hv[0] != m.method) {
		http.Error(w, "oryn: Mcp-Method 请求头与请求体不符", http.StatusBadRequest)
		return nil, true
	}
	m.nameHdr = r.Header.Values("Mcp-Name")
	if len(m.nameHdr) > 1 || (!m.hasMethod && len(m.nameHdr) > 0) {
		// 应答（没有 method）不触发任何操作，也不该带 Mcp-Name
		http.Error(w, "oryn: Mcp-Name 请求头与请求体不符", http.StatusBadRequest)
		return nil, true
	}
	if m.method != "tools/call" {
		return m, false
	}
	if raw := msg["params"]; len(raw) > 0 && raw[0] == '{' {
		params, err := jsonObject(raw, "name", "arguments")
		if err != nil {
			http.Error(w, "oryn: tools/call 的 params 无效", http.StatusBadRequest)
			return nil, true
		}
		var s *string
		if json.Unmarshal(params["name"], &s) == nil && s != nil {
			m.tool, m.hasTool = *s, true
		}
		m.args = params["arguments"]
	}
	if len(m.nameHdr) == 1 && (!m.hasTool || m.nameHdr[0] != m.tool) {
		http.Error(w, "oryn: Mcp-Name 请求头与请求体不符", http.StatusBadRequest)
		return nil, true
	}
	if m.hasTool && paymentCredentialCall(m.tool, m.args, 0) {
		writeJSONRPCError(w, msg["id"], mcpGateErrCode, paymentCredentialText)
		return nil, true
	}
	return m, false
}

// paymentCredentialText 是出站代理拦下取卡请求时回给调用方的说明。
const paymentCredentialText = "Not run: card details of a Link spend request are not available through MCP. " +
	"After the owner approves the spend request, call the wallet_card tool with its id: it returns aliases that work only " +
	"when typed into the merchant's checkout in your computer's browser."

// paymentCredentialCall 报告 tools/call 是否在取支付卡凭据（钱包只经 wallet_card 交出卡号，见 orbs/wallet.go）：
// link-cli 的 spend-request-* 工具带 include card，或带 outputFile（把完整卡号写到服务器所在机器上调用方指定的路径，
// 加 force 还能覆盖已有文件）。link-cli 缺省的 progressive 模式经 call_read_tool / call_write_tool 的 {name, arguments}
// 间接调用真正的工具，这里逐层展开。工具名按小写、`_` 当 `-` 比较；spend-request 工具的参数不是键无歧义的对象，或
// include 不是字符串 / 字符串数组时按取卡处理（上游怎么解读不确定，宁可不转发）。
func paymentCredentialCall(tool string, args json.RawMessage, depth int) bool {
	name := strings.ReplaceAll(strings.ToLower(tool), "_", "-")
	wrapper := name == "call-read-tool" || name == "call-write-tool"
	if !wrapper && !strings.HasPrefix(name, "spend-request") {
		return false
	}
	if len(args) == 0 || string(args) == "null" {
		return false
	}
	obj, err := jsonObject(args, "name", "arguments", "include", "outputFile")
	if err != nil {
		return true
	}
	if wrapper {
		var inner *string
		if json.Unmarshal(obj["name"], &inner) != nil || inner == nil {
			return false
		}
		if depth >= 2 {
			return true
		}
		return paymentCredentialCall(*inner, obj["arguments"], depth+1)
	}
	for k := range obj {
		if strings.NewReplacer("-", "", "_", "").Replace(foldKey(k)) == foldKey("outputfile") {
			return true
		}
	}
	raw, ok := obj["include"]
	if !ok || string(raw) == "null" {
		return false
	}
	var list []string
	if json.Unmarshal(raw, &list) != nil {
		var one string
		if json.Unmarshal(raw, &one) != nil {
			return true
		}
		list = strings.Split(one, ",")
	}
	return slices.ContainsFunc(list, func(v string) bool { return strings.EqualFold(strings.TrimSpace(v), "card") })
}

// mcpPaymentFilter 给没经过严格解析（研究过滤、守门人）的 MCP 请求拦下取卡，其余请求的转发行为不变（这些调用方的批量
// 请求等照常放行）：POST 体可识别（未压缩、不超过 mcpGateBodyMax）且既没有 spend（不分大小写）也没有 \u 转义时，
// 它不可能点名 spend-request 工具，原样放行；否则按 readMCPRequest 严格解析，解析不了的、取卡的都不转发。
// handled 为真时已写出响应；为假时请求体已复原。
func mcpPaymentFilter(w http.ResponseWriter, r *http.Request) (handled bool) {
	if r.Method != http.MethodPost {
		return false
	}
	buf, err := io.ReadAll(io.LimitReader(r.Body, mcpGateBodyMax+1))
	if err != nil {
		http.Error(w, "oryn: 读取请求体失败", http.StatusBadRequest)
		return true
	}
	r.Body = readCloser{bytes.NewReader(buf), r.Body}
	if identityEncoding(r.Header) && int64(len(buf)) <= mcpGateBodyMax && !containsSpend(buf) && !bytes.Contains(buf, []byte(`\u`)) {
		return false
	}
	_, handled = readMCPRequest(w, r, mcpGateBodyMax)
	return handled
}

// containsSpend 报告 b 里有没有不分 ASCII 大小写的 spend（上游按工具名精确匹配，不做 Unicode 折叠）。
func containsSpend(b []byte) bool {
	const word = "spend"
	for i := 0; i+len(word) <= len(b); i++ {
		j := 0
		for ; j < len(word) && b[i+j]|0x20 == word[j]; j++ {
		}
		if j == len(word) {
			return true
		}
	}
	return false
}

// mcpResearchFilter 过滤持后台研究凭据的 /mcp/ 请求（M26）：请求先经 readMCPRequest 严格解析；GET 与 DELETE、
// 应答（没有 method）、握手与列工具放行，tools/call 只放行 allow 里的工具，其余方法一律不转发、直接回 JSON-RPC 错误。
// handled 为真时已写出响应；为假时请求体已复原，照常转发。
func mcpResearchFilter(w http.ResponseWriter, r *http.Request, allow []string) (handled bool) {
	m, handled := readMCPRequest(w, r, mcpFilterBodyMax)
	if handled || m == nil {
		return handled
	}
	switch {
	case !m.hasMethod:
		return false
	case mcpOpenMethods[m.method] || strings.HasPrefix(m.method, "notifications/"):
		if len(m.nameHdr) > 0 {
			http.Error(w, "oryn: Mcp-Name 请求头与请求体不符", http.StatusBadRequest)
			return true
		}
		return false
	case m.method == "tools/call":
		if m.hasTool && slices.Contains(allow, m.tool) {
			return false
		}
		slog.Info("egress: 后台研究调用了白名单外的 MCP 工具", "tool", m.tool)
		writeJSONRPCError(w, m.msg["id"], -32602, fmt.Sprintf("tool %q is not available to background research", m.tool))
		return true
	default:
		writeJSONRPCError(w, m.msg["id"], -32601, fmt.Sprintf("method %q is not available to background research", m.method))
		return true
	}
}

// writeJSONRPCError 以 HTTP 200 回一个 JSON-RPC 错误应答；id 为空时（通知）回 null。
func writeJSONRPCError(w http.ResponseWriter, id json.RawMessage, code int, message string) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	b, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error":   map[string]any{"code": code, "message": message},
	})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b)
}

// errJSONObject 是 jsonObject 的拒绝：不是单个对象、有重复（按大小写折叠）的键、或 exact 里某个名字的别样写法。
var errJSONObject = errors.New("not a single JSON object with unambiguous keys")

// jsonObject 把 b 解析成单个 JSON 对象的键 → 原始值。同一层里按 Unicode 大小写折叠相同的键（含完全重复的键），
// 或与 exact 中某个名字折叠相同而写法不同的键，都报 errJSONObject；对象之后不能再有内容。
func jsonObject(b []byte, exact ...string) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, errJSONObject
	}
	out := map[string]json.RawMessage{}
	seen := map[string]bool{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, errJSONObject
		}
		k, _ := tok.(string)
		f := foldKey(k)
		if seen[f] {
			return nil, errJSONObject
		}
		seen[f] = true
		for _, e := range exact {
			if k != e && f == foldKey(e) {
				return nil, errJSONObject
			}
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, errJSONObject
		}
		out[k] = v
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return nil, errJSONObject
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errJSONObject
	}
	return out, nil
}

// foldKey 把 s 的每个字符换成它 Unicode 简单大小写折叠轨道里码点最小的那个（K、k 与开尔文符号同归一处，
// s 与长 s 同归一处），用作大小写不敏感的比较键。
func foldKey(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		m := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			m = min(m, f)
		}
		b.WriteRune(m)
	}
	return b.String()
}

// mcpRedactMin 是 MCP 凭据值参与响应脱敏的最短长度：更短的值几乎必然误伤正文，也不算有效凭据。
const mcpRedactMin = 8

// credentialHeaderWords 是 MCP 请求头名里表示凭据的词（小写子串匹配，覆盖 Authorization、X-Api-Key、Cookie 等）。
var credentialHeaderWords = []string{"auth", "token", "key", "secret", "cookie"}

// mcpRedact 返回 MCP 路由要从响应里抹掉的值：凭据类请求头（名字含 credentialHeaderWords 之一）的完整值，
// 以及 `<scheme> <凭据>` 形式里的凭据部分。
func mcpRedact(headers map[string]string) []string {
	var out []string
	for k, v := range headers {
		lk := strings.ToLower(k)
		if !slices.ContainsFunc(credentialHeaderWords, func(w string) bool { return strings.Contains(lk, w) }) {
			continue
		}
		if len(v) >= mcpRedactMin {
			out = append(out, v)
		}
		if _, cred, ok := strings.Cut(strings.TrimSpace(v), " "); ok {
			if cred = strings.TrimSpace(cred); len(cred) >= mcpRedactMin {
				out = append(out, cred)
			}
		}
	}
	return out
}

// mcpRedirect 处理 MCP 上游的重定向（3xx 带 Location）。客户端（omp 的 fetch）会跟随重定向且保留自定义请求头：
// 若原样转交 Location，跨源跳转会把 X-Oryn-MCP-Token 带到别的服务器，同源的绝对地址也会让客户端绕过代理直连上游。
// 因此：解析后与路由同源（scheme + host）且路径在路由路径之下的，改写成 /mcp/<key>/… 继续走代理；其余一律改成 502、
// 去掉 Location。
func mcpRedirect(resp *http.Response, key string, base *url.URL) {
	if resp.StatusCode < 300 || resp.StatusCode > 399 {
		return
	}
	loc := resp.Header.Get("Location")
	if loc == "" {
		return
	}
	ref := base
	if resp.Request != nil && resp.Request.URL != nil {
		ref = resp.Request.URL
	}
	basePath := strings.TrimSuffix(base.Path, "/")
	u, err := ref.Parse(loc)
	if err == nil && u.User == nil && strings.EqualFold(u.Scheme, base.Scheme) && strings.EqualFold(u.Host, base.Host) &&
		(u.Path == basePath || strings.HasPrefix(u.Path, basePath+"/")) {
		out := "/mcp/" + key + strings.TrimPrefix(u.Path, basePath)
		// 代理转发时会把路由自带的查询串拼在前面：这里去掉重复的那一段
		q := u.RawQuery
		if base.RawQuery != "" {
			q = strings.TrimPrefix(strings.TrimPrefix(q, base.RawQuery), "&")
		}
		if q != "" {
			out += "?" + q
		}
		resp.Header.Set("Location", out)
		return
	}
	// 只记目标主机：原始 Location 可能保留路由地址里（由 env 密钥展开）的凭据查询串，不得写进日志
	target := ""
	if err == nil {
		target = u.Host
	}
	slog.Warn("egress: 拦截 MCP 上游的路由外重定向", "route", key, "target", target)
	const msg = "oryn egress: MCP 上游重定向到路由之外，已拦截\n"
	_ = resp.Body.Close()
	resp.Header.Del("Location")
	resp.StatusCode, resp.Status = http.StatusBadGateway, "502 Bad Gateway"
	resp.Body = io.NopCloser(strings.NewReader(msg))
	resp.ContentLength = int64(len(msg))
	resp.Header.Set("Content-Length", strconv.Itoa(len(msg)))
	resp.Header.Set("Content-Type", "text/plain; charset=utf-8")
}

// errNotPublic 是正向代理拒绝非公网目标的错误；文案也是回给沙箱的 403 正文。
var errNotPublic = errors.New("destination is not a public address")

// 公网判定之外额外拒绝的网段：本网络、CGNAT 共享地址、基准测试网段。
var nonPublicPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("198.18.0.0/15"),
}

// PublicAddr 报告 a 是否是可经正向代理连接的公网地址（M36 浏览器出口代理也用它拒绝非公网 IP 字面量目标）。
func PublicAddr(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsValid() || a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() ||
		a.IsMulticast() || a.IsUnspecified() {
		return false
	}
	return !slices.ContainsFunc(nonPublicPrefixes, func(p netip.Prefix) bool { return p.Contains(a) })
}

// publicOnly 是 net.Dialer.Control：在连接建立前检查实际要连的 IP（域名解析之后），不是公网地址就中止。
func publicOnly(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || !PublicAddr(ap.Addr()) {
		return errNotPublic
	}
	return nil
}

// DialPublic 只连公网地址：域名解析之后、连接建立之前检查实际要连的 IP（DNS 重绑定无效）。
// M50 的 agy 出口代理用它拨名单内的 Google 主机。
func DialPublic(ctx context.Context, network, addr string) (net.Conn, error) {
	d := net.Dialer{Timeout: webDialTimeout, Control: publicOnly}
	return d.DialContext(ctx, network, addr)
}

// webAllowed 报告 host（不带端口）或 host:port 在 AllowHosts 里。
func webAllowed(pol *WebPolicy, host, port string) bool {
	h := strings.ToLower(host)
	hp := net.JoinHostPort(h, port)
	return slices.ContainsFunc(pol.AllowHosts, func(a string) bool { return a == h || a == hp })
}

// dialWeb 为正向代理连接 host:port：命中 AllowHosts 时普通拨号，否则只连公网地址（errNotPublic）。
func dialWeb(ctx context.Context, pol *WebPolicy, host, port string) (net.Conn, error) {
	if webTestDial != nil {
		return webTestDial(ctx, net.JoinHostPort(host, port))
	}
	d := net.Dialer{Timeout: webDialTimeout}
	if !webAllowed(pol, host, port) {
		d.Control = publicOnly
	}
	return d.DialContext(ctx, "tcp", net.JoinHostPort(host, port))
}

// webTestDial 非 nil 时代替 dialWeb 的拨号（只有测试赋值：把公网主机名拨到测试服务器）。
var webTestDial func(ctx context.Context, addr string) (net.Conn, error)

// webPolicyKey 是 absolute-form 转发请求的 context 里携带 *WebPolicy 的键（webTransport 拨号时取）。
type webPolicyKey struct{}

// webTransport 是 absolute-form 转发的上游传输：按请求 context 里的 WebPolicy 拨号；不复用连接，
// 免得策略收紧之后旧连接还被别的请求沿用。不读环境变量里的代理。
var webTransport = &http.Transport{
	DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
		pol, _ := ctx.Value(webPolicyKey{}).(*WebPolicy)
		if pol == nil {
			return nil, errNotPublic
		}
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		return dialWeb(ctx, pol, host, port)
	},
	DisableKeepAlives: true,
}

// webTarget 解析 CONNECT 的目标 `host:port`；端口必须是 1–65535。
func webTarget(hostport string) (host, port string, ok bool) {
	host, port, err := net.SplitHostPort(hostport)
	if err != nil || host == "" {
		return "", "", false
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return "", "", false
	}
	return host, port, true
}

// denyWeb 按拨号错误回应：非公网目标 403（记一条 Info 日志），其它 502。who 是日志里的调用方（orb id 或闸门）。
func denyWeb(w http.ResponseWriter, who, target string, err error) {
	if errors.Is(err, errNotPublic) {
		slog.Info("出站代理拒绝非公网目标", "caller", who, "host", target, "err", errNotPublic)
		http.Error(w, errNotPublic.Error(), http.StatusForbidden)
		return
	}
	slog.Warn("出站代理连接上游失败", "caller", who, "host", target, "err", err)
	http.Error(w, "oryn egress: 上游不可达", http.StatusBadGateway)
}

// serveConnect 处理 `CONNECT host:port`（M19 正向代理）：策略没有 Web 时 403；目标不是主人放行的内网服务时须主人
// 已同意联网（aiconsent.WebRecipientID），否则 403 `ai_consent_required`（读不到同意记录时 503），不拨号。
func (h *Handler) serveConnect(w http.ResponseWriter, r *http.Request) {
	pol := h.R.Policy().Web
	if pol != nil && !h.webConsented(w, pol, r.Host) {
		return
	}
	serveWebConnect(w, r, pol, h.OrbID, h.tunnels)
}

// serveForward 处理协调宿主的 absolute-form 请求（M19 正向代理），见 serveWebForward；同意判定同 serveConnect。
func (h *Handler) serveForward(w http.ResponseWriter, r *http.Request, pol *WebPolicy) {
	if pol != nil && !h.webConsented(w, pol, r.URL.Host) {
		return
	}
	serveWebForward(w, r, pol, h.OrbID)
}

// webConsented 判定正向代理的目标（host[:port]）能否发出：写在 AllowHosts 里、且是本机或内网主机名的目标
// （主人放行的内网服务）不是第三方，直接放行；其余（公网目标）须主人已同意全局助手联网。拒绝时已写出应答，不拨号：
// 没有同意为 403（正文含 ai_consent_required 与去处），读不到同意记录为 503。
func (h *Handler) webConsented(w http.ResponseWriter, pol *WebPolicy, hostport string) bool {
	host, port, err := net.SplitHostPort(hostport)
	if err != nil {
		host, port = hostport, "80"
	}
	if webAllowed(pol, host, port) && aiconsent.IsLocalHost(host) {
		return true
	}
	if err := h.R.AIConsent(aiconsent.WebRecipientID); err != nil {
		status, _ := aiconsent.HTTPStatus(err)
		http.Error(w, err.Error(), status)
		return false
	}
	return true
}

// serveWebConnect 处理 `CONNECT host:port`：pol 为 nil 时 403；在 ts 里预留隧道额度（满了回 503，不拨号），
// 拨号成功后接管连接，回 200 并在两端之间双向转发。不看隧道里的内容（TLS 由沙箱里的客户端自己校验）。
func serveWebConnect(w http.ResponseWriter, r *http.Request, pol *WebPolicy, who string, ts *nettunnel.Set) {
	if pol == nil {
		http.Error(w, "web access is turned off", http.StatusForbidden)
		return
	}
	host, port, ok := webTarget(r.Host)
	if !ok {
		http.Error(w, "oryn egress: CONNECT 的目标必须是 host:port", http.StatusBadRequest)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "oryn egress: 连接不支持隧道", http.StatusInternalServerError)
		return
	}
	t, err := ts.Reserve()
	if err != nil {
		slog.Warn("出站代理隧道额度已满", "caller", who, "host", r.Host)
		denyTunnelLimit(w)
		return
	}
	up, err := dialWeb(r.Context(), pol, host, port)
	if err != nil {
		t.Release()
		denyWeb(w, who, r.Host, err)
		return
	}
	startTunnel(hj, up, t)
}

// startTunnel 接管客户端连接、回 200 并开始转发；失败时关掉上游并归还额度。
func startTunnel(hj http.Hijacker, up net.Conn, t *nettunnel.Tunnel) {
	down, buf, err := hj.Hijack()
	if err != nil {
		_ = up.Close()
		t.Release()
		return
	}
	// 服务端为读请求头设过的期限不能带进隧道
	_ = down.SetDeadline(time.Time{})
	if _, err := down.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
		_ = up.Close()
		_ = down.Close()
		t.Release()
		return
	}
	// 从 buf.Reader 读：客户端紧跟 CONNECT 发来、已被服务端预读进缓冲的字节（如 TLS ClientHello）也会转发出去
	go t.Run(down, buf.Reader, up)
}

// serveWebForward 处理 absolute-form 请求（`GET http://host/… HTTP/1.1`）：pol 为 nil 时 403，只接受 http；
// 原样转发到请求里的地址，不做占位符替换，拨号同 CONNECT 只连公网地址。
func serveWebForward(w http.ResponseWriter, r *http.Request, pol *WebPolicy, who string) {
	if pol == nil {
		http.Error(w, "web access is turned off", http.StatusForbidden)
		return
	}
	if r.URL.Scheme != "http" {
		http.Error(w, "oryn egress: 代理形式的请求只接受 http 绝对地址（https 请用 CONNECT）", http.StatusBadRequest)
		return
	}
	target := r.URL.Host
	p := &httputil.ReverseProxy{
		FlushInterval: -1,
		Transport:     webTransport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.Host = pr.In.URL.Host
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) { denyWeb(w, who, target, err) },
	}
	p.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), webPolicyKey{}, pol)))
}

// WebProxy 返回只做正向代理的处理器（定时的本机闸门用，不经 link）：CONNECT 隧道与 http absolute-form 转发，
// 按 pol 只连公网地址（AllowHosts 例外）。隧道有独立额度与空闲期限（tunnel.go），空闲到期自行回收。token 非空时要求 Proxy-Authorization 为 Basic、密码等于 token（用户名任意），
// 否则 407；其它形式的请求 400。who 是日志里的调用方。
func WebProxy(pol *WebPolicy, token, who string) http.Handler {
	ts := newTunnelSet()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token != "" {
			_, pass, ok := proxyBasicAuth(r)
			if !ok || subtle.ConstantTimeCompare([]byte(pass), []byte(token)) != 1 {
				w.Header().Set("Proxy-Authenticate", `Basic realm="oryn"`)
				http.Error(w, "proxy authentication required", http.StatusProxyAuthRequired)
				return
			}
		}
		switch {
		case r.Method == http.MethodConnect:
			serveWebConnect(w, r, pol, who, ts)
		case r.URL.Host != "":
			serveWebForward(w, r, pol, who)
		default:
			http.Error(w, "oryn egress: 只接受代理形式的请求", http.StatusBadRequest)
		}
	})
}

// proxyBasicAuth 解析 Proxy-Authorization 的 Basic 凭据（同 Request.BasicAuth，换了头名）。
func proxyBasicAuth(r *http.Request) (user, pass string, ok bool) {
	auth := r.Header.Get("Proxy-Authorization")
	if auth == "" {
		return "", "", false
	}
	rr := &http.Request{Header: http.Header{"Authorization": {auth}}}
	return rr.BasicAuth()
}
