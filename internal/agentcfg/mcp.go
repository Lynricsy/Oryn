package agentcfg

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// MCPFile 是 omp-home 里的 MCP 服务器配置文件。
const MCPFile = "mcp.json"

// MCPBaseEnv / MCPTokenEnv 是协调宿主 mcp.json 里服务器地址前缀与凭据请求头的变量（M19，D10）：只有全局助手的 agent
// 环境里有它们（地址为出站代理 http://127.0.0.1:<port>，凭据由出站代理逐个请求核对），Space 协调者没有。
const (
	MCPBaseEnv  = "ORYN_MCP_BASE"
	MCPTokenEnv = "ORYN_MCP_TOKEN"
)

// MCP 传输方式。
const (
	MCPTransportHTTP  = "http"
	MCPTransportSSE   = "sse"
	MCPTransportStdio = "stdio"
)

// MCP 服务器对全局助手不可用的原因（M19）。RewriteMCP 也用 command_header / unresolved_env 标记被丢弃的头（M43）。
const (
	MCPReasonStdio         = "stdio"
	MCPReasonCommandHeader = "command_header"
	MCPReasonUnresolvedEnv = "unresolved_env"
	MCPReasonInvalidURL    = "invalid_url"
)

// MCPServer 是 mcp.json 里一个启用的服务器。Usable 为真时 URL 与 Headers 可直接用于出站（头里的环境变量已展开）；
// 为假时 Reason 给出原因，Headers 为空。
//
// OAuth 为真表示它走控制面统一的 OAuth（M43，D2）：ServerURL 是规范 URL，RouteKey 是对应的路由键；ClientID 与 Scope
// 是 oauth.clientId / oauth.scope 的字面值（不展开 ${VAR}）；oauth.clientSecret 从不读取，只用 ClientSecretIgnored
// 记录它出现过。OAuth 服务器的 Headers 不含 Authorization（令牌由控制面注入）。
type MCPServer struct {
	Name, Transport, URL string
	Headers              map[string]string
	Usable               bool
	Reason               string

	OAuth               bool
	ServerURL           string
	RouteKey            string
	ClientID, Scope     string
	ClientSecretIgnored bool
}

// mcpEnvRe 匹配 ${VAR} 与 ${VAR:-默认}。
var mcpEnvRe = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?::-([^}]*))?\}`)

// mcpEntry 是 mcp.json 里一个启用、传输已识别的服务器条目：srv 是解析结果，headers 是未展开的头（OAuth 服务器已去掉
// Authorization）。
type mcpEntry struct {
	srv     MCPServer
	headers map[string]string
}

// ParseMCP 解析 mcp.json（M19 全局助手的 HTTP MCP；M43 起也用于识别 OAuth 服务器）：读顶层 mcpServers，跳过
// enabled: false 与列在 disabledServers 里的条目；有 command 的是 stdio（不可用）；type 为 http / sse 取其值，缺省但有
// url 按 http。有 oauth 对象（可为空对象）或 auth.type 为 "oauth" 的 http / sse 服务器是 OAuth 服务器（D2），其
// Authorization 头被去掉、url 须能规范化。头的值以 ! 开头（命令生成）、头引用了 env 里没有且无默认的变量、url 不是带
// 主机的 http(s) 地址时不可用。结果按名字排序。内容为空返回空表；不是合法 JSON 返回错误。
func ParseMCP(content []byte, env map[string]string) ([]MCPServer, error) {
	entries, err := parseMCPEntries(content, env)
	if err != nil {
		return nil, err
	}
	out := make([]MCPServer, len(entries))
	for i, e := range entries {
		out[i] = e.srv
	}
	return out, nil
}

// parseMCPEntries 是 ParseMCP 的实现，额外带出每个条目未展开的头，供 RewriteMCP 逐个处理。
func parseMCPEntries(content []byte, env map[string]string) ([]mcpEntry, error) {
	if len(strings.TrimSpace(string(content))) == 0 {
		return []mcpEntry{}, nil
	}
	var doc struct {
		MCPServers      map[string]json.RawMessage `json:"mcpServers"`
		DisabledServers []string                   `json:"disabledServers"`
	}
	if err := json.Unmarshal(content, &doc); err != nil {
		return nil, fmt.Errorf("mcp.json: %w", err)
	}
	disabled := map[string]bool{}
	for _, n := range doc.DisabledServers {
		disabled[n] = true
	}
	out := []mcpEntry{}
	for name, raw := range doc.MCPServers {
		if disabled[name] {
			continue
		}
		var c struct {
			Enabled *bool             `json:"enabled"`
			Type    string            `json:"type"`
			Command string            `json:"command"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
			Auth    json.RawMessage   `json:"auth"`
			OAuth   json.RawMessage   `json:"oauth"`
		}
		if err := json.Unmarshal(raw, &c); err != nil {
			return nil, fmt.Errorf("mcp.json: server %q: %w", name, err)
		}
		if c.Enabled != nil && !*c.Enabled {
			continue
		}
		srv := MCPServer{Name: name}
		switch {
		case c.Command != "" || c.Type == MCPTransportStdio:
			srv.Transport, srv.Reason = MCPTransportStdio, MCPReasonStdio
		case c.Type == MCPTransportHTTP || c.Type == MCPTransportSSE:
			srv.Transport = c.Type
		case c.Type == "" && c.URL != "":
			srv.Transport = MCPTransportHTTP
		default:
			// 未知传输：omp 自己也不认，不列出
			continue
		}
		headers := c.Headers
		if srv.Reason == "" {
			srv.URL = c.URL
			if mcpOAuthEntry(&srv, c.Auth, c.OAuth) {
				headers = withoutAuthorization(c.Headers)
				if canon, err := MCPCanonical(c.URL); err == nil {
					srv.ServerURL, srv.RouteKey = canon, MCPRouteKey(canon)
				}
			}
			srv.Reason = mcpUnusable(c.URL, headers, env)
			if srv.Reason == "" && srv.OAuth && srv.RouteKey == "" {
				srv.Reason = MCPReasonInvalidURL
			}
		}
		if srv.Reason == "" {
			srv.Usable = true
			srv.Headers = expandMCPHeaders(headers, env)
		}
		out = append(out, mcpEntry{srv: srv, headers: headers})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].srv.Name < out[j].srv.Name })
	return out, nil
}

// mcpOAuthEntry 按 D2 判定条目是否走控制面 OAuth：有 oauth 对象（可为空对象），或 auth.type 为 "oauth"。是时在 srv 上
// 记下 oauth.clientId / oauth.scope 的字面值与 clientSecret 是否出现；clientSecret 的值与 auth 的其余字段一律不读。
func mcpOAuthEntry(srv *MCPServer, auth, oauth json.RawMessage) bool {
	var o struct {
		ClientID     string          `json:"clientId"`
		Scope        string          `json:"scope"`
		ClientSecret json.RawMessage `json:"clientSecret"`
	}
	hasOAuth := isJSONObject(oauth) && json.Unmarshal(oauth, &o) == nil
	var a struct {
		Type string `json:"type"`
	}
	authOAuth := isJSONObject(auth) && json.Unmarshal(auth, &a) == nil && a.Type == "oauth"
	if !hasOAuth && !authOAuth {
		return false
	}
	srv.OAuth = true
	srv.ClientID, srv.Scope = o.ClientID, o.Scope
	srv.ClientSecretIgnored = len(o.ClientSecret) > 0 && string(o.ClientSecret) != "null"
	return true
}

// isJSONObject 判断原始 JSON 值是否是对象。
func isJSONObject(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	return len(t) > 0 && t[0] == '{'
}

// withoutAuthorization 返回去掉 Authorization 头（大小写不敏感）后的头表。
func withoutAuthorization(headers map[string]string) map[string]string {
	out := make(map[string]string, len(headers))
	for k, v := range headers {
		if !strings.EqualFold(k, "Authorization") {
			out[k] = v
		}
	}
	return out
}

// mcpUnusable 返回 HTTP / SSE 服务器不能交给全局助手的原因；可用时为空。
func mcpUnusable(raw string, headers map[string]string, env map[string]string) string {
	for _, v := range headers {
		if strings.HasPrefix(v, "!") {
			return MCPReasonCommandHeader
		}
	}
	for _, v := range headers {
		if !mcpEnvResolved(v, env) {
			return MCPReasonUnresolvedEnv
		}
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return MCPReasonInvalidURL
	}
	return ""
}

// mcpEnvResolved 判断值里引用的变量是否都在 env 里或带默认值。
func mcpEnvResolved(v string, env map[string]string) bool {
	for _, m := range mcpEnvRe.FindAllStringSubmatch(v, -1) {
		if _, ok := env[m[1]]; !ok && !strings.Contains(m[0], ":-") {
			return false
		}
	}
	return true
}

// expandMCPHeaders 展开头里的 ${VAR} 与 ${VAR:-默认}（调用方已确认变量都有值或默认）。
func expandMCPHeaders(headers map[string]string, env map[string]string) map[string]string {
	out := make(map[string]string, len(headers))
	for k, v := range headers {
		out[k] = expandMCPValue(v, env)
	}
	return out
}

// expandMCPValue 展开一个值里的 ${VAR} 与 ${VAR:-默认}。
func expandMCPValue(v string, env map[string]string) string {
	return mcpEnvRe.ReplaceAllStringFunc(v, func(s string) string {
		m := mcpEnvRe.FindStringSubmatch(s)
		if val, ok := env[m[1]]; ok {
			return val
		}
		return m[2]
	})
}

// mcpRewriteKeep 是 OAuth 服务器条目改写后保留的非鉴权字段，按此顺序写在 type、url 之后。
var mcpRewriteKeep = []string{"enabled", "timeout", "instructions", "requestIdFormat"}

// RewriteMCP 在 mcp.json 下发给普通 orb 前改写其中启用的 http / sse OAuth 服务器（M43，D3）：条目替换为
// {"type": <传输>, "url": base + "/mcp/" + RouteKey}，保留 enabled / timeout / instructions / requestIdFormat，删掉
// auth、oauth、headers 等其余字段。被删的非 Authorization 头展开后放进返回项的 Headers，由出站代理注入；引用了 env 里
// 没有且无默认的变量的头丢弃并设 Reason = MCPReasonUnresolvedEnv，以 ! 开头的命令头丢弃并设
// Reason = MCPReasonCommandHeader（两者都有时取后者）。返回项 Usable 为真、按名字排序，URL 是原上游地址。
//
// 按 D2 判定为 OAuth、但没有被改写的条目（停用、列在 disabledServers 里、url 不能规范化等），删掉其中的
// oauth.clientSecret 与 auth.clientSecret，其余字段原样保留。
//
// 文件其余部分逐字节保留：只替换上述条目（或其 oauth / auth 值）所在的字节区间。没有要替换的内容（或内容为空）时
// out 就是 content；不是合法 JSON 返回错误。
func RewriteMCP(content []byte, env map[string]string, base string) (out []byte, routes []MCPServer, err error) {
	entries, err := parseMCPEntries(content, env)
	if err != nil {
		return nil, nil, err
	}
	routes = []MCPServer{}
	rewritten := map[string]MCPServer{}
	for _, e := range entries {
		s := e.srv
		if !s.OAuth || s.RouteKey == "" {
			continue
		}
		route := MCPServer{
			Name: s.Name, Transport: s.Transport, URL: s.URL, Headers: map[string]string{}, Usable: true,
			OAuth: true, ServerURL: s.ServerURL, RouteKey: s.RouteKey, ClientID: s.ClientID, Scope: s.Scope,
			ClientSecretIgnored: s.ClientSecretIgnored,
		}
		for k, v := range e.headers {
			switch {
			case strings.HasPrefix(v, "!"):
				route.Reason = MCPReasonCommandHeader
			case !mcpEnvResolved(v, env):
				if route.Reason == "" {
					route.Reason = MCPReasonUnresolvedEnv
				}
			default:
				route.Headers[k] = expandMCPValue(v, env)
			}
		}
		routes = append(routes, route)
		rewritten[route.Name] = route
	}
	if len(strings.TrimSpace(string(content))) == 0 {
		return content, routes, nil
	}
	spans, err := mcpServerSpans(content)
	if err != nil {
		return nil, nil, err
	}
	var splices []byteSplice
	for name, list := range spans {
		for _, sp := range list {
			raw := content[sp[0]:sp[1]]
			var repl []byte
			if r, ok := rewritten[name]; ok {
				repl, err = rewriteMCPEntry(raw, r, base)
			} else {
				repl, err = stripMCPClientSecret(raw)
			}
			if err != nil {
				return nil, nil, err
			}
			if repl != nil {
				splices = append(splices, byteSplice{sp[0], sp[1], repl})
			}
		}
	}
	if len(splices) == 0 {
		return content, routes, nil
	}
	return spliceBytes(content, splices), routes, nil
}

// byteSplice 是一次字节区间替换：src[start:end] 换成 repl。
type byteSplice struct {
	start, end int
	repl       []byte
}

// spliceBytes 把互不重叠的替换应用到 src 上，返回新切片。
func spliceBytes(src []byte, splices []byteSplice) []byte {
	sort.Slice(splices, func(i, j int) bool { return splices[i].start < splices[j].start })
	var buf bytes.Buffer
	prev := 0
	for _, sp := range splices {
		buf.Write(src[prev:sp.start])
		buf.Write(sp.repl)
		prev = sp.end
	}
	buf.Write(src[prev:])
	return buf.Bytes()
}

// rewriteMCPEntry 生成 OAuth 服务器改写后的条目：type、url，再接原条目里保留的非鉴权字段（值原样）。
func rewriteMCPEntry(raw []byte, r MCPServer, base string) ([]byte, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, fmt.Errorf("mcp.json: server %q: %w", r.Name, err)
	}
	typ, _ := json.Marshal(r.Transport)
	u, _ := json.Marshal(strings.TrimRight(base, "/") + "/mcp/" + r.RouteKey)
	var buf bytes.Buffer
	buf.WriteString(`{"type": `)
	buf.Write(typ)
	buf.WriteString(`, "url": `)
	buf.Write(u)
	for _, k := range mcpRewriteKeep {
		if v, ok := fields[k]; ok {
			buf.WriteString(`, "` + k + `": `)
			buf.Write(v)
		}
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// stripMCPClientSecret 对按 D2 判定为 OAuth 的条目删掉 oauth.clientSecret 与 auth.clientSecret：只重写这两个对象的值
// （其余成员的值原样、顺序不变），条目其余字节不动。不是 OAuth 条目或没有 clientSecret 时返回 nil。
func stripMCPClientSecret(raw []byte) ([]byte, error) {
	var c struct {
		Auth  json.RawMessage `json:"auth"`
		OAuth json.RawMessage `json:"oauth"`
	}
	if json.Unmarshal(raw, &c) != nil || !mcpOAuthEntry(&MCPServer{}, c.Auth, c.OAuth) {
		return nil, nil
	}
	members, _, err := jsonMembers(raw)
	if err != nil {
		return nil, err
	}
	var splices []byteSplice
	for _, m := range members {
		if m.key != "oauth" && m.key != "auth" {
			continue
		}
		val := raw[m.start:m.end]
		sub, ok, err := jsonMembers(val)
		if err != nil {
			return nil, err
		}
		if !ok || !hasMember(sub, "clientSecret") {
			continue
		}
		var buf bytes.Buffer
		buf.WriteByte('{')
		first := true
		for _, s := range sub {
			if s.key == "clientSecret" {
				continue
			}
			if !first {
				buf.WriteString(", ")
			}
			first = false
			key, _ := json.Marshal(s.key)
			buf.Write(key)
			buf.WriteString(": ")
			buf.Write(val[s.start:s.end])
		}
		buf.WriteByte('}')
		splices = append(splices, byteSplice{m.start, m.end, buf.Bytes()})
	}
	if len(splices) == 0 {
		return nil, nil
	}
	return spliceBytes(raw, splices), nil
}

// hasMember 判断成员表里是否有某个键。
func hasMember(members []jsonMember, key string) bool {
	for _, m := range members {
		if m.key == key {
			return true
		}
	}
	return false
}

// jsonMember 是 JSON 对象的一个成员：键与值在原始字节中的区间 [start, end)。
type jsonMember struct {
	key        string
	start, end int
}

// jsonMembers 按出现顺序列出 JSON 对象的成员（重复的键全部列出）；raw 不是对象时 ok 为假。
func jsonMembers(raw []byte) (members []jsonMember, ok bool, err error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return nil, false, fmt.Errorf("mcp.json: %w", err)
	}
	if tok != json.Delim('{') {
		return nil, false, nil
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return nil, false, fmt.Errorf("mcp.json: %w", err)
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, false, fmt.Errorf("mcp.json: %w", err)
		}
		end := int(dec.InputOffset())
		k, _ := key.(string)
		members = append(members, jsonMember{key: k, start: end - len(v), end: end})
	}
	return members, true, nil
}

// mcpServerSpans 返回顶层 mcpServers 里每个条目的值在 content 中的字节区间 [start, end)；同名条目重复出现时全部列出，
// 免得前一份带着 auth / oauth 原样下发。顶层为 null 时没有条目。
func mcpServerSpans(content []byte) (map[string][][2]int, error) {
	spans := map[string][][2]int{}
	top, _, err := jsonMembers(content)
	if err != nil {
		return nil, err
	}
	for _, t := range top {
		if t.key != "mcpServers" {
			continue
		}
		servers, _, err := jsonMembers(content[t.start:t.end])
		if err != nil {
			return nil, err
		}
		for _, s := range servers {
			spans[s.key] = append(spans[s.key], [2]int{t.start + s.start, t.start + s.end})
		}
	}
	return spans, nil
}

// MCPBotsOnlyKey 是 mcp.json 服务器条目上「仅 Bots 可用」的标记字段。标了的服务器只交给协调宿主上的全局助手与专职
// Bot（经出站代理 /mcp/，每次 tools/call 过守门人）；工作 orb、runner 与项目层一律不下发（StripBotsOnlyMCP）。
const MCPBotsOnlyKey = "botsOnly"

// AddBotsOnlyMCP 给下发副本加一台仅 Bots 可用的 HTTP 服务器，不重编码原文件（特别是同名重复的 botsOnly 标记）。
// addr 为空时只检查冲突。已定义的条目即使停用也不覆盖，disabledServers 里的名字同样保留给主人。
func AddBotsOnlyMCP(content []byte, name, addr string) (out []byte, conflict bool, err error) {
	if len(bytes.TrimSpace(content)) == 0 {
		content = []byte("{}")
	}
	if _, err := ParseMCP(content, nil); err != nil {
		return content, false, err
	}
	top, ok, err := jsonMembers(content)
	if err != nil || !ok {
		return content, false, errors.New("mcp.json: expected an object")
	}
	pos := bytes.IndexByte(content, '{') + 1
	nested, comma := false, len(top) != 0
	for _, m := range top {
		switch m.key {
		case "disabledServers":
			var disabled []string
			if err := json.Unmarshal(content[m.start:m.end], &disabled); err != nil {
				return content, false, err
			}
			if slices.Contains(disabled, name) {
				return content, true, nil
			}
		case "mcpServers":
			servers, ok, err := jsonMembers(content[m.start:m.end])
			if err != nil || !ok {
				return content, false, errors.New("mcp.json: expected an mcpServers object")
			}
			if hasMember(servers, name) {
				return content, true, nil
			}
			pos, nested, comma = m.start+1, true, len(servers) != 0
		}
	}
	if addr == "" {
		return content, false, nil
	}
	key, _ := json.Marshal(name)
	u, _ := json.Marshal(addr)
	entry := fmt.Sprintf(`%s:{"type":"http","url":%s,"botsOnly":true}`, key, u)
	if !nested {
		entry = `"mcpServers":{` + entry + `}`
	}
	if comma {
		entry += ","
	}
	return spliceBytes(content, []byteSplice{{pos, pos, []byte(entry)}}), false, nil
}

// StripBotsOnlyMCP 删掉 mcp.json 里标了 botsOnly 的服务器条目，返回新内容与删掉的名字（按名字排序）。同名条目只要有
// 一份标了就全部删掉（失败关闭）。只改动 mcpServers 对象内部：其余成员的字节与留下的条目原样保留。内容为空或没有要删的
// 条目时 out 就是 content；不是合法 JSON 返回错误。
func StripBotsOnlyMCP(content []byte) (out []byte, removed []string, err error) {
	if len(bytes.TrimSpace(content)) == 0 {
		return content, nil, nil
	}
	top, _, err := jsonMembers(content)
	if err != nil {
		return nil, nil, err
	}
	marked := map[string]bool{}
	var objs []jsonMember
	for _, t := range top {
		if t.key != "mcpServers" {
			continue
		}
		obj := content[t.start:t.end]
		servers, ok, err := jsonMembers(obj)
		if err != nil {
			return nil, nil, err
		}
		if !ok {
			continue
		}
		objs = append(objs, t)
		for _, s := range servers {
			if mcpBotsOnly(obj[s.start:s.end]) {
				marked[s.key] = true
			}
		}
	}
	if len(marked) == 0 {
		return content, nil, nil
	}
	splices := make([]byteSplice, 0, len(objs))
	for _, t := range objs {
		repl, err := removeMembers(content[t.start:t.end], marked)
		if err != nil {
			return nil, nil, err
		}
		splices = append(splices, byteSplice{t.start, t.end, repl})
	}
	return spliceBytes(content, splices), slices.Sorted(maps.Keys(marked)), nil
}

// ErrMCPServerNotFound 表示 mcp.json 的 mcpServers 里没有这个名字的条目。
var ErrMCPServerNotFound = errors.New("mcp.json: no such server")

// MCPHasServer 报告 mcp.json 的 mcpServers 里有名为 name 的条目（停用的也算）。内容为空时为假；不是合法 JSON 时报错。
func MCPHasServer(content []byte, name string) (bool, error) {
	if len(bytes.TrimSpace(content)) == 0 {
		return false, nil
	}
	spans, err := mcpServerSpans(content)
	if err != nil {
		return false, err
	}
	return len(spans[name]) > 0, nil
}

// SetMCPBotsOnly 给 mcp.json 里名为 name 的服务器条目打上或去掉 botsOnly 标记，返回整文件的新内容；只改这些条目内部，
// 其余字节原样保留。同名条目全部处理（StripBotsOnlyMCP 只要有一份标了就整组剔除，去标记时漏一份就等于没去）。
// on 为真：已按 mcpBotsOnly 算作标了的条目不动，其余条目里值为 false / null 的 botsOnly 改成 true，没有该字段的在条目
// 开头插入 `"botsOnly": true`。on 为假：删掉条目里全部 botsOnly 字段。没有这个名字 → ErrMCPServerNotFound；条目不是
// 对象或文件不是合法 JSON 时报错。
func SetMCPBotsOnly(content []byte, name string, on bool) ([]byte, error) {
	if len(bytes.TrimSpace(content)) == 0 {
		return nil, ErrMCPServerNotFound
	}
	spans, err := mcpServerSpans(content)
	if err != nil {
		return nil, err
	}
	entries := spans[name]
	if len(entries) == 0 {
		return nil, ErrMCPServerNotFound
	}
	splices := make([]byteSplice, 0, len(entries))
	for _, sp := range entries {
		raw := content[sp[0]:sp[1]]
		members, ok, err := jsonMembers(raw)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, fmt.Errorf("mcp.json: server %q is not an object", name)
		}
		var repl []byte
		switch {
		case !on:
			if !hasMember(members, MCPBotsOnlyKey) {
				continue
			}
			if repl, err = removeMembers(raw, map[string]bool{MCPBotsOnlyKey: true}); err != nil {
				return nil, err
			}
		case mcpBotsOnly(raw):
			continue
		case hasMember(members, MCPBotsOnlyKey):
			var inner []byteSplice
			for _, m := range members {
				if m.key == MCPBotsOnlyKey {
					inner = append(inner, byteSplice{m.start, m.end, []byte("true")})
				}
			}
			repl = spliceBytes(raw, inner)
		default:
			pos := bytes.IndexByte(raw, '{') + 1
			field := `"` + MCPBotsOnlyKey + `": true`
			if len(members) > 0 {
				field += ", "
			}
			repl = spliceBytes(raw, []byteSplice{{pos, pos, []byte(field)}})
		}
		splices = append(splices, byteSplice{sp[0], sp[1], repl})
	}
	return spliceBytes(content, splices), nil
}

// mcpBotsOnly 报告服务器条目是否标了 botsOnly：任一同名字段的值不是 false 或 null 即算标了（写成 "yes"、1 也按标了
// 处理，失败关闭）。条目不是对象时为假。
func mcpBotsOnly(raw []byte) bool {
	members, ok, err := jsonMembers(raw)
	if err != nil || !ok {
		return false
	}
	for _, m := range members {
		if m.key != MCPBotsOnlyKey {
			continue
		}
		if v := string(bytes.TrimSpace(raw[m.start:m.end])); v != "false" && v != "null" {
			return true
		}
	}
	return false
}

// removeMembers 从 JSON 对象 obj 里删掉键在 drop 里的成员，保留其余成员及其前后的空白与换行：删掉的成员连同它前面的
// 逗号一起去掉；第一个留下的成员接在原第一个成员的前导空白之后。obj 不是对象时原样返回。
func removeMembers(obj []byte, drop map[string]bool) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(obj))
	tok, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("mcp.json: %w", err)
	}
	if tok != json.Delim('{') {
		return obj, nil
	}
	// 每个成员：start 是上一个值之后（第一个成员是 `{` 之后）的位置，keyStart 是键的引号，end 是值之后的位置。
	// start 不取解码器的偏移：dec.More 会越过空白，第一个成员的前导空白就丢了。
	type member struct {
		start, keyStart, end int
		drop                 bool
	}
	var members []member
	prev := bytes.IndexByte(obj, '{') + 1
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("mcp.json: %w", err)
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, fmt.Errorf("mcp.json: %w", err)
		}
		keyStart := prev
		for keyStart < len(obj) && (obj[keyStart] == ',' || isJSONSpace(obj[keyStart])) {
			keyStart++
		}
		k, _ := key.(string)
		end := int(dec.InputOffset())
		members = append(members, member{start: prev, keyStart: keyStart, end: end, drop: drop[k]})
		prev = end
	}
	if len(members) == 0 {
		return obj, nil
	}
	first := members[0]
	var buf bytes.Buffer
	buf.Write(obj[:first.start])
	kept := false
	for _, m := range members {
		if m.drop {
			continue
		}
		if kept {
			buf.Write(obj[m.start:m.end])
		} else {
			buf.Write(obj[first.start:first.keyStart])
			buf.Write(obj[m.keyStart:m.end])
			kept = true
		}
	}
	buf.Write(obj[members[len(members)-1].end:])
	return buf.Bytes(), nil
}

// isJSONSpace 报告 c 是否是 JSON 的空白字符。
func isJSONSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}

// MCPCanonical 把 MCP 服务器地址规范化成控制面统一 OAuth（M43）的服务器标识：scheme 与主机小写，去掉默认端口、
// fragment 与路径末尾的 `/`，保留路径与查询串。不是带主机的 http(s) 地址、或带 userinfo 时报错。
func MCPCanonical(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("MCP 服务器地址无效: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Host == "" || u.Hostname() == "" {
		return "", errors.New("MCP 服务器地址必须是带主机的 http(s) 地址")
	}
	if u.User != nil {
		return "", errors.New("MCP 服务器地址不能带用户名或密码")
	}
	host := strings.ToLower(u.Hostname())
	if port := u.Port(); port != "" && !(scheme == "http" && port == "80") && !(scheme == "https" && port == "443") {
		host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	out := scheme + "://" + host + strings.TrimRight(u.EscapedPath(), "/")
	if u.RawQuery != "" {
		out += "?" + u.RawQuery
	}
	return out, nil
}

// MCPRouteKey 是规范 URL 对应的路由键（`/mcp/<key>`、凭据表的 route_key）：`o` + sha256 的前 16 位十六进制。
func MCPRouteKey(canonical string) string {
	sum := sha256.Sum256([]byte(canonical))
	return "o" + hex.EncodeToString(sum[:])[:16]
}
