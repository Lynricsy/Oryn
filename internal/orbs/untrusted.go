package orbs

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"unicode"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/store"
)

// 不可信 orb 可被项目显式允许的主人凭据种类（M38 第 3a 节，projects.untrusted_credentials 的 kind）。
const (
	// UntrustedEnv 是全局 env 模式密钥（name = 变量名 = 密钥名）。
	UntrustedEnv = "env"
	// UntrustedProjectEnv 是项目环境变量（name = 变量名）。
	UntrustedProjectEnv = "project_env"
	// UntrustedGitHost 是 git 主机令牌（name = 主机，可带端口；全局与项目的 git/<host>/token 都算）。
	UntrustedGitHost = "git_host"
	// UntrustedProxySecret 是 proxy 模式密钥（name = 全局密钥名）：允许它的占位符在模型路由上被替换。
	UntrustedProxySecret = "proxy_secret"
	// UntrustedMCP 是全局 mcp.json 里的 MCP 服务器（name = 服务器名）。
	UntrustedMCP = "mcp"
	// UntrustedMemory 是主人的记忆（/memory/；name 恒为空串）。
	UntrustedMemory = "memory"
)

// 白名单的上限：条目数与单个名字的字节数。
const (
	maxUntrustedCredentials = 200
	maxUntrustedNameLen     = 256
)

// UntrustedCredential 是项目允许不可信 orb 使用的一项主人凭据。
type UntrustedCredential struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

var untrustedKinds = []string{UntrustedEnv, UntrustedProjectEnv, UntrustedGitHost, UntrustedProxySecret, UntrustedMCP, UntrustedMemory}

// EncodeUntrustedCredentials 校验并规整白名单（去掉名字两端空白、git 主机转小写、memory 的名字置空、去重、排序），
// 返回存进 projects.untrusted_credentials 的 JSON。种类不认识、名字为空、过长或含控制字符、条目过多时返回错误。
func EncodeUntrustedCredentials(list []UntrustedCredential) (string, error) {
	if len(list) > maxUntrustedCredentials {
		return "", fmt.Errorf("untrustedCredentials: at most %d entries", maxUntrustedCredentials)
	}
	out := make([]UntrustedCredential, 0, len(list))
	for _, c := range list {
		if !slices.Contains(untrustedKinds, c.Kind) {
			return "", fmt.Errorf("untrustedCredentials: unknown kind %q", c.Kind)
		}
		name := strings.TrimSpace(c.Name)
		switch c.Kind {
		case UntrustedMemory:
			name = ""
		case UntrustedGitHost:
			name = strings.ToLower(name)
		}
		if c.Kind != UntrustedMemory && (name == "" || len(name) > maxUntrustedNameLen || strings.ContainsFunc(name, unicode.IsControl)) {
			return "", fmt.Errorf("untrustedCredentials: invalid %s name %q", c.Kind, c.Name)
		}
		out = append(out, UntrustedCredential{Kind: c.Kind, Name: name})
	}
	slices.SortFunc(out, func(a, b UntrustedCredential) int {
		if a.Kind != b.Kind {
			return strings.Compare(a.Kind, b.Kind)
		}
		return strings.Compare(a.Name, b.Name)
	})
	out = slices.Compact(out)
	b, err := json.Marshal(out)
	return string(b), err
}

// ParseUntrustedCredentials 解析 projects.untrusted_credentials；解析失败按空白名单处理（失败关闭）。
func ParseUntrustedCredentials(raw string) []UntrustedCredential {
	if raw == "" {
		return nil
	}
	var out []UntrustedCredential
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		slog.Warn("orbs: 项目的不可信凭据白名单无法解析，按空白名单处理", "err", err)
		return nil
	}
	return out
}

// untrustedNames 返回白名单里 kind 种类的名字集合；git 主机按小写比较。
func untrustedNames(allow []UntrustedCredential, kind string) map[string]bool {
	out := map[string]bool{}
	for _, c := range allow {
		if c.Kind != kind {
			continue
		}
		if kind == UntrustedGitHost {
			out[strings.ToLower(c.Name)] = true
		} else {
			out[c.Name] = true
		}
	}
	return out
}

// filterUntrusted 按白名单过滤不可信 orb 的 env 条目（envKind 为 UntrustedEnv 或 UntrustedProjectEnv）与 git 主机
// （UntrustedGitHost，不分大小写）；返回新的 map 与切片，不改入参。
func filterUntrusted(allow []UntrustedCredential, envKind string, env map[string]string, hosts []string) (map[string]string, []string) {
	names := untrustedNames(allow, envKind)
	outEnv := maps.Clone(env)
	maps.DeleteFunc(outEnv, func(k, _ string) bool { return !names[k] })
	gitHosts := untrustedNames(allow, UntrustedGitHost)
	var outHosts []string
	for _, h := range hosts {
		if gitHosts[strings.ToLower(h)] {
			outHosts = append(outHosts, h)
		}
	}
	return outEnv, outHosts
}

// untrustedAllow 生成不可信 orb 出站策略的放行集合：proxy 模式密钥的名字经 lookup 换成密钥 id（没有的忽略，读不到时返回错误），
// git 主机转小写；MCP 只给出站路由里已有的键（工作 orb 没有 /mcp/ 路由，恒为空）。
func untrustedAllow(allow []UntrustedCredential, lookup func(name string) (id, value string, err error)) (egress.UntrustedAllow, error) {
	var out egress.UntrustedAllow
	for _, c := range allow {
		switch c.Kind {
		case UntrustedProxySecret:
			if lookup == nil {
				continue
			}
			id, _, err := lookup(c.Name)
			switch {
			case err == nil:
				out.SecretIDs = append(out.SecretIDs, id)
			case store.ReadFailed(err):
				return out, fmt.Errorf("读取密钥 %s: %w", c.Name, err)
			}
		case UntrustedGitHost:
			out.GitHosts = append(out.GitHosts, strings.ToLower(c.Name))
		case UntrustedMemory:
			out.Memory = true
		}
	}
	return out, nil
}

// errMCPUnreadable 表示 mcp.json 不是可解析的 JSON 对象（不可信 orb 整个文件不下发）。
var errMCPUnreadable = errors.New("mcp.json 无法解析")

// filterUntrustedMCP 只保留清单里 mcp.json 的 mcpServers 中白名单允许的服务器（服务器的地址与请求头可能写着主人的
// 凭据）；mcp.json 解析不了时整个文件不下发（失败关闭）。其余文件原样返回。
func filterUntrustedMCP(files []apigen.LinkCtlOmpHomeFile, allow []UntrustedCredential) []apigen.LinkCtlOmpHomeFile {
	names := untrustedNames(allow, UntrustedMCP)
	out := make([]apigen.LinkCtlOmpHomeFile, 0, len(files))
	for _, f := range files {
		if f.Path != agentcfg.MCPFile {
			out = append(out, f)
			continue
		}
		b, err := filterMCPServers(f.ContentB64, names)
		if err != nil {
			slog.Warn("orbs: 不可信 orb 的 mcp.json 无法解析，不下发", "err", err)
			continue
		}
		f.ContentB64 = b
		out = append(out, f)
	}
	return out
}

// filterMCPServers 解码 base64 的 mcp.json，删掉 mcpServers 里不在 names 之列的服务器，重新编码。
func filterMCPServers(contentB64 string, names map[string]bool) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(contentB64)
	if err != nil {
		return "", errMCPUnreadable
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil || doc == nil {
		return "", errMCPUnreadable
	}
	if s, ok := doc["mcpServers"]; ok {
		var servers map[string]json.RawMessage
		if err := json.Unmarshal(s, &servers); err != nil {
			return "", errMCPUnreadable
		}
		maps.DeleteFunc(servers, func(name string, _ json.RawMessage) bool { return !names[name] })
		if doc["mcpServers"], err = json.Marshal(servers); err != nil {
			return "", err
		}
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(b), nil
}
