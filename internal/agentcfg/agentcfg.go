// Package agentcfg 处理用户 omp 文本配置（omp-home）：导入时抽取密钥，下发到 orb 时改写 models.yml。
package agentcfg

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"maps"
	"net/url"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/Lynricsy/Oryn/internal/aiconsent"
	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
)

// ModelsFile 是需要做密钥抽取与改写的文件。
const ModelsFile = "models.yml"

// EgressAddr 是 orb 内 orbd 出站代理的监听地址。
const EgressAddr = "127.0.0.1:7811"

// BuiltinBaseURLs 是 models.yml 未写 baseUrl 时可走代理的内置 provider 上游。
var BuiltinBaseURLs = map[string]string{
	"anthropic":  "https://api.anthropic.com",
	"openai":     "https://api.openai.com/v1",
	"google":     "https://generativelanguage.googleapis.com",
	"deepseek":   "https://api.deepseek.com",
	"openrouter": "https://openrouter.ai/api/v1",
	// opencode 两家按模型分协议：omp 去掉末尾 /v1 作根，openai 系模型再接 /v1，anthropic 系直接接 /v1/messages
	"opencode-go":  "https://opencode.ai/inference/go/v1",
	"opencode-zen": "https://opencode.ai/inference/v1",
	// Fireworks Nexus 套餐：模型列表在 `/v1/serverless/models`，Core 从 baseUrl 去掉 /inference/v1 后拼出，同样经代理
	"fireworks-nexus": "https://api.fireworks.ai/inference/v1",
	// 搜索 provider：Core 把官方端点的路径接在 baseUrl 后面（Parallel /v1/search、Exa /search），
	// 有了上游就经出站代理注入 key，全局助手（不下发降级密钥）也能用
	"parallel": "https://api.parallel.ai",
	"exa":      "https://api.exa.ai",
	// 判断模型（TypeSafe System One）：Core 接 /v1/systemone 与 /v1/models，见 https://docs.typesafe.ai/api/regional-endpoints
	"typesafe": "https://api.typesafe.ai",
}

// 密钥只能以环境变量进 orb 的原因（SecretMeta.sentToOrb）。
const (
	InOrbNoAddress = "no_address" // 没写 baseUrl，写上就能走出站代理
	InOrbSearch    = "search"     // Core 把搜索地址写死，写了 baseUrl 搜索也不走它，反而拿到占位符而失败
	InOrbSigned    = "signed"     // agent 要用密钥签名或换取令牌
)

// inOrbAlways 是写 baseUrl 也解决不了的 provider。升级 Core 时对照 web/search/providers 与 compat/rules/auth 核对。
var inOrbAlways = map[string]string{
	"brave": InOrbSearch, "firecrawl": InOrbSearch, "jina": InOrbSearch, "kagi": InOrbSearch, "keenable": InOrbSearch,
	"kimi-code": InOrbSearch, "kimi-code-global": InOrbSearch, "ollama-cloud": InOrbSearch, "perplexity": InOrbSearch,
	"sofya": InOrbSearch, "synthetic": InOrbSearch, "tavily": InOrbSearch, "tinyfish": InOrbSearch, "zai": InOrbSearch,
	"amazon-bedrock": InOrbSigned, "bedrock-mantle": InOrbSigned, "google-vertex": InOrbSigned,
	"github-copilot": InOrbSigned, "snowflake": InOrbSigned,
}

// KeysInOrb 返回按 models.yml 的写法会以环境变量进 orb 的模型密钥（密钥名 → 原因），判断与 renderProvider 的降级一致。
func KeysInOrb(models []byte) (map[string]string, error) {
	doc, providers, err := parseModels(models)
	if err != nil || providers == nil {
		return nil, err
	}
	if err := expandAliases(doc); err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, kv := range mapPairs(providers) {
		key, prov := kv[0].Value, kv[1]
		name := ModelKeySecretName(key)
		ak := mapGet(prov, "apiKey")
		if ak == nil || ak.Value != SecretRef(name) || providerBase(key, prov) != "" || checkProvider(prov) != nil {
			continue
		}
		out[name] = cmp.Or(inOrbAlways[key], InOrbNoAddress)
	}
	return out, nil
}

var (
	refRe      = regexp.MustCompile(`\$\{oryn:secret:([^}]+)\}`)
	nonAlnumRe = regexp.MustCompile(`[^A-Za-z0-9]`)
)

// SecretRef 返回模板中的密钥引用写法。
func SecretRef(name string) string { return "${oryn:secret:" + name + "}" }

// ModelKeySecretName 是 models.yml 中 provider apiKey 对应的密钥名。
func ModelKeySecretName(providerKey string) string { return "omp/models/" + providerKey + "/apiKey" }

// Placeholder 是下发到 orb 的占位令牌，控制面 egress 代理据此替换真实密钥。
func Placeholder(secretID string) string { return "oryn-ph-" + secretID }

// EnvFallbackName 是环境变量降级时使用的变量名。
func EnvFallbackName(providerKey string) string {
	return "ORYN_MODEL_KEY_" + strings.ToUpper(nonAlnumRe.ReplaceAllString(providerKey, "_"))
}

// excludedDirs / excludedRootGlobs / excludedGlobs 是 `oryn config push` 不上传的路径。
//
// omp 的运行时数据只写在配置根（~/.omp/agent）这一层，所以目录与 history* 只匹配根目录，
// 不误伤 skills/、extensions/ 里同名的正常文件（如 skills/x/references/history-rewrite.md）。
// 凭据与数据库不论在哪一层都不是文本配置，按任意深度匹配。
var (
	// ssh-keys/（私钥）、memories/（记忆库运行时数据）与 skill-repositories/（按 agent-config-hub.json 克隆的
	// 技能仓库缓存，可由配置重新拉取，体积常达上百 MiB）同样排除。只看路径首段。
	excludedDirs = []string{"sessions", "blobs", "cache", "logs", "natives", "terminal-sessions", "ssh-keys", "memories", "skill-repositories"}
	// 只匹配根目录下的文件名：history*（history.db 及其旁路文件等提示历史）；
	// ssh.json 由 orb 内的 SSH 网关生成（M18，主机在 设置 → SSH 主机 登记）。
	excludedRootGlobs = []string{"history*", "ssh.json"}
	// 任意深度匹配文件名：SQLite 数据库及旁路文件（agent.db 存加密凭据）、auth.json、
	// remote-pairing.json（配对令牌）、*.bak（常为含明文密钥的 models.yml 备份）——它们会把凭据带进 orb。
	excludedGlobs = []string{"*.db", "*.db-*", "auth.json", "remote-pairing.json", "*.bak", "*.bak.*"}
)

// Excluded 判断相对路径（以 / 分隔）是否应排除在导入之外。
func Excluded(rel string) bool {
	rel = strings.TrimPrefix(path.Clean("/"+rel), "/")
	first, _, nested := strings.Cut(rel, "/")
	for _, d := range excludedDirs {
		if first == d {
			return true
		}
	}
	if !nested {
		for _, g := range excludedRootGlobs {
			if ok, _ := path.Match(g, first); ok {
				return true
			}
		}
	}
	// 版本库元数据与依赖目录不是配置（且常含超大文件）
	for _, seg := range strings.Split(rel, "/") {
		if seg == ".git" || seg == "node_modules" {
			return true
		}
	}
	base := path.Base(rel)
	for _, g := range excludedGlobs {
		if ok, _ := path.Match(g, base); ok {
			return true
		}
	}
	return false
}

var secretLikeRes = []*regexp.Regexp{
	regexp.MustCompile(`sk-[A-Za-z0-9_-]{16,}`),
	regexp.MustCompile(`ghp_[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
	// 通用长串：≥32 位 base64url 字符；ScanSecretLike 只保留大小写字母与数字混排的命中，
	// 排除 git 哈希、校验和、单词拼接等误报。
	genericSecretRe,
}

var genericSecretRe = regexp.MustCompile(`(?:^|[^A-Za-z0-9+/_-])([A-Za-z0-9+_-]{32,}={0,2})(?:$|[^A-Za-z0-9+/=_-])`)

// mixedClasses 判断串同时含大写、小写与数字。
func mixedClasses(s []byte) bool {
	var up, lo, dg bool
	for _, c := range s {
		switch {
		case c >= 'A' && c <= 'Z':
			up = true
		case c >= 'a' && c <= 'z':
			lo = true
		case c >= '0' && c <= '9':
			dg = true
		}
	}
	return up && lo && dg
}

// ScanSecretLike 返回内容中形似密钥的片段（已脱敏，仅保留前 4 个字符），用于告警。
func ScanSecretLike(content []byte) []string {
	seen := map[string]bool{}
	var out []string
	for _, re := range secretLikeRes {
		for _, m := range re.FindAllSubmatch(content, -1) {
			s := m[0]
			if len(m) > 1 && m[1] != nil {
				s = m[1]
			}
			if re == genericSecretRe && !mixedClasses(s) {
				continue
			}
			masked := string(s[:4]) + "…"
			if !seen[masked] {
				seen[masked] = true
				out = append(out, masked)
			}
		}
	}
	return out
}

// MaskSecretLike 把 ScanSecretLike 会报的片段换成 placeholder，返回换过的文本与处数。
func MaskSecretLike(content, placeholder string) (string, int) {
	n := 0
	for _, re := range secretLikeRes {
		var b strings.Builder
		last := 0
		for _, m := range re.FindAllStringSubmatchIndex(content, -1) {
			from, to := m[0], m[1]
			if len(m) > 2 && m[2] >= 0 {
				from, to = m[2], m[3]
			}
			if re == genericSecretRe && !mixedClasses([]byte(content[from:to])) {
				continue
			}
			b.WriteString(content[last:from])
			b.WriteString(placeholder)
			last = to
			n++
		}
		content = b.String() + content[last:]
	}
	return content, n
}

// Enforced 报告全局层的 path 是不是必须立即生效的文件：里面是模型服务与 MCP 服务器的地址和凭据，主人撤掉或换掉之后，
// orb 里改过的旧版本不能因为没留好底就继续用。
func Enforced(path string) bool { return path == ModelsFile || path == "mcp.json" }

// ImportResult 是导入结果。
type ImportResult struct {
	// Files 是落盘的模板文件（models.yml 已把字面密钥替换为引用）。
	Files map[string][]byte
	// Secrets 是抽取出的密钥名 → 明文，调用方写入密钥库（mode=proxy）。
	Secrets map[string]string
	// SecretHosts 是密钥名 → 允许的上游主机（provider 的 baseUrl / 内置上游主机；未知时为 nil）。
	SecretHosts map[string][]string
	// Warnings 是给用户看的提示。
	Warnings []string
}

// Import 处理一次 `oryn config push` 的全部文件。
func Import(files map[string][]byte) (ImportResult, error) {
	res := ImportResult{Files: map[string][]byte{}, Secrets: map[string]string{}, SecretHosts: map[string][]string{}}
	for _, p := range sortedKeys(files) {
		content := files[p]
		if Excluded(p) {
			continue
		}
		if p == ModelsFile {
			out, err := importModels(content, res.Secrets, res.SecretHosts)
			if err != nil {
				return res, fmt.Errorf("%s: %w", p, err)
			}
			res.Files[p] = out
			continue
		}
		if hits := ScanSecretLike(content); len(hits) > 0 && isText(content) {
			res.Warnings = append(res.Warnings, fmt.Sprintf("%s 含形似密钥的字符串（%s），该文件原样下发到 orb", p, strings.Join(hits, ", ")))
		}
		res.Files[p] = content
	}
	return res, nil
}

func importModels(content []byte, out map[string]string, hosts map[string][]string) ([]byte, error) {
	doc, providers, err := parseModels(content)
	if err != nil {
		return content, err
	}
	if err := checkRefs(doc, providers); err != nil {
		return nil, err
	}
	if providers == nil {
		return content, nil
	}
	for _, kv := range mapPairs(providers) {
		key, prov := kv[0].Value, kv[1]
		if prov.Kind != yaml.MappingNode {
			continue
		}
		ak := mapGet(prov, "apiKey")
		if ak == nil || ak.Kind != yaml.ScalarNode || !isLiteralKey(ak.Value) {
			continue
		}
		name := ModelKeySecretName(key)
		out[name] = ak.Value
		if hs := upstreamHosts(key, prov); len(hs) > 0 {
			hosts[name] = hs
		}
		ak.Value = SecretRef(name)
		ak.Style = yaml.DoubleQuotedStyle
	}
	return encode(doc)
}

// upstreamHosts 返回 provider 密钥允许的上游主机：provider 的 baseUrl（或内置上游）以及各模型条目自带
// baseUrl 的主机（去重、按出现顺序）。provider 本身没有上游时（环境变量降级）返回 nil：降级的密钥不绑定主机。
func upstreamHosts(key string, prov *yaml.Node) []string {
	u, err := url.Parse(providerBase(key, prov))
	if err != nil || u.Hostname() == "" {
		return nil
	}
	out := []string{strings.ToLower(u.Hostname())}
	if models := mapGet(prov, "models"); models != nil && models.Kind == yaml.SequenceNode {
		for _, m := range models.Content {
			if m.Kind != yaml.MappingNode {
				continue
			}
			mb := mapGet(m, "baseUrl")
			if mb == nil || mb.Kind != yaml.ScalarNode {
				continue
			}
			if mu, err := url.Parse(mb.Value); err == nil && mu.Hostname() != "" {
				if h := strings.ToLower(mu.Hostname()); !slices.Contains(out, h) {
					out = append(out, h)
				}
			}
		}
	}
	return out
}

// checkRefs 做不依赖密钥库的引用校验：models.yml 不得引用 git/* 密钥；provider 的 apiKey 只能整体引用
// 它自己的密钥 omp/models/<key>/apiKey（防止把任意密钥经 apiKey 送进 orb 或送往任意上游）。
func checkRefs(doc, providers *yaml.Node) error {
	var err error
	walk(doc, func(n *yaml.Node) {
		if err != nil || n.Kind != yaml.ScalarNode {
			return
		}
		for _, m := range refRe.FindAllStringSubmatch(n.Value, -1) {
			if strings.HasPrefix(m[1], "git/") {
				err = fmt.Errorf("models.yml 不能引用 git 密钥 %s", m[1])
				return
			}
		}
	})
	if err != nil || providers == nil {
		return err
	}
	for _, kv := range mapPairs(providers) {
		key, prov := kv[0].Value, kv[1]
		if prov.Kind != yaml.MappingNode {
			continue
		}
		ak := mapGet(prov, "apiKey")
		if ak == nil || ak.Kind != yaml.ScalarNode || !refRe.MatchString(ak.Value) {
			continue
		}
		if ak.Value != SecretRef(ModelKeySecretName(key)) {
			return fmt.Errorf("provider %s 的 apiKey 只能引用它自己的密钥 %s", key, ModelKeySecretName(key))
		}
	}
	return nil
}

// isLiteralKey：不是 `!命令`、不是环境变量名、不是已有引用。
func isLiteralKey(v string) bool {
	return v != "" && !strings.HasPrefix(v, "!") && !secrets.IsEnvName(v) && !refRe.MatchString(v)
}

// Resolver 按名称查询密钥库。
type Resolver interface {
	// Lookup 返回密钥 id 与明文值。
	Lookup(name string) (id, value string, err error)
	// SecretByID 按 id 返回明文与允许的上游主机（空 = 未绑定主机）。
	SecretByID(ctx context.Context, id string) (value string, hosts []string, err error)
}

// Rendered 是下发到 orb 的配置。
type Rendered struct {
	Files map[string][]byte
	// Routes 是 egress 路由键 → 上游前缀（scheme://host，不含路径）与允许在该路由上使用的密钥 id。
	Routes map[string]egress.Route
	// Env 是环境变量降级时注入 agent 进程的真实密钥。
	Env map[string]string
	// Warnings 是改写过程中的提示。
	Warnings []string
	// Invalid 逐条说明哪个 provider 因配置有误而不可用（它的路由带 Err）；其余 provider 照常可用。
	Invalid []string
}

// Render 为一台 orb 生成 omp-home 文件（模型代理地址为 orb 内的 EgressAddr）。
func Render(files map[string][]byte, r Resolver) (Rendered, error) {
	return RenderWith(files, r, RenderOptions{})
}

// RenderAt 同 Render，但模型 baseUrl 改写到 egressAddr（host:port）；协调宿主的代理端口来自配置。
func RenderAt(files map[string][]byte, r Resolver, egressAddr string) (Rendered, error) {
	return RenderWith(files, r, RenderOptions{EgressAddr: egressAddr})
}

// RenderOptions 是 RenderWith 的选项；零值即 Render 的行为。
type RenderOptions struct {
	// EgressAddr 是模型 baseUrl 改写到的代理地址（host:port）；空 = EgressAddr。
	EgressAddr string
	// NoEnvFallback 为真时关闭环境变量降级（M21：runner 是用户自己的机器，下发的文件与环境里不得有 vault 明文）：
	// 没有 baseUrl 的 provider 的 apiKey 换成占位符、不进 Env、不绑定路由——这类 provider 在该宿主上不可用，
	// 模型目录照常显示。
	NoEnvFallback bool
	// Builtins 追加到 models.yml 的 providers 下，baseUrl 指向 `http://<EgressAddr>/llm/<Key>`（Antigravity 另加 /v1），
	// 路由是 egress.Route{Builtin: Key}。主人自己写了同名 provider 时以主人的为准，
	// 内置的不注入并给一条 Warning。files 里没有 models.yml 时按空文档处理。
	Builtins []BuiltinProvider
}

// BuiltinProvider 是一个控制面内置的模型 provider。
type BuiltinProvider struct {
	// Key 是 provider 键，同时是 egress 的路由键与 Route.Builtin。
	Key string
	// Node 是 provider 的 models.yml 内容（不含 baseUrl，渲染时写入）。
	Node map[string]any
}

// RenderWith 按 opts 生成 omp-home 文件。
func RenderWith(files map[string][]byte, r Resolver, opts RenderOptions) (Rendered, error) {
	if opts.EgressAddr == "" {
		opts.EgressAddr = EgressAddr
	}
	out := Rendered{Files: map[string][]byte{}, Routes: map[string]egress.Route{}, Env: map[string]string{}}
	if _, ok := files[ModelsFile]; !ok && len(opts.Builtins) > 0 {
		files = maps.Clone(files)
		if files == nil {
			files = map[string][]byte{}
		}
		files[ModelsFile] = nil
	}
	for p, content := range files {
		if p != ModelsFile {
			out.Files[p] = content
			continue
		}
		b, err := renderModels(content, r, opts, &out)
		if err != nil {
			return out, fmt.Errorf("%s: %w", p, err)
		}
		out.Files[p] = b
	}
	return out, nil
}

// renderModels 改写 models.yml 并生成 egress 路由。密钥绑定规则（防止改 models.yml 把密钥带出控制面）：
//   - apiKey 只能引用本 provider 自己的密钥（checkRefs）；它绑定到本 provider 的全部路由；
//   - 环境变量降级只用于该密钥，且仅当它没有绑定上游主机（绑定了主机的密钥只能经代理使用）；opts.NoEnvFallback 时不降级；
//   - provider 子树里的其它引用必须属于 hosts 非空的密钥，且只绑定到上游主机与 hosts 匹配的路由；
//   - providers 之外的引用换成占位符但不绑定任何路由（egress 拒绝使用）；任何位置都不能引用 git/* 密钥。
//
// 不带 Oryn 密钥的 provider（apiKey 是环境变量名、`!命令`，或只写了 baseUrl）上游在公网时同样改写到出站代理：路由不绑定
// 任何密钥，请求里的凭据原样转发（与 internal/api 的接收方推导同一口径：有 apiKey 或 baseUrl
// 时含顶层上游，模型条目自带的 baseUrl 总是改写）。上游在本机或内网的维持直连（它们不是第三方，orb 内的本机也不是控制面的本机）。
func renderModels(content []byte, r Resolver, opts RenderOptions, out *Rendered) ([]byte, error) {
	egressAddr := opts.EgressAddr
	doc, providers, err := parseModels(content)
	if err != nil {
		return content, err
	}
	if err := checkRefs(doc, providers); err != nil {
		return nil, err
	}
	// 下面会整个替换写错的 provider：先展开别名，别处引用它的内容时才不会落空
	if err := expandAliases(doc); err != nil {
		return nil, err
	}
	if providers == nil {
		if len(opts.Builtins) == 0 {
			return content, nil
		}
		if providers = ensureProviders(doc); providers == nil {
			out.Warnings = append(out.Warnings, "models.yml 顶层不是映射，内置 provider 没有注入")
			return content, nil
		}
	}
	for _, kv := range mapPairs(providers) {
		key, prov := kv[0].Value, kv[1]
		one := Rendered{Routes: map[string]egress.Route{}, Env: map[string]string{}}
		if err := checkProvider(prov); err != nil {
			one = disableProvider(key, prov, egressAddr, err)
		} else if err := renderProvider(key, prov, r, opts, &one); err != nil {
			if store.ReadFailed(err) {
				return nil, fmt.Errorf("provider %s：%w", key, err)
			}
			one = disableProvider(key, prov, egressAddr, err)
		} else {
			one.Invalid = skippedNotes(key, prov)
		}
		maps.Copy(out.Routes, one.Routes)
		maps.Copy(out.Env, one.Env)
		out.Warnings = append(out.Warnings, one.Warnings...)
		out.Invalid = append(out.Invalid, one.Invalid...)
	}
	out.Invalid = append(out.Invalid, dropBadTopLevel(doc.Content[0])...)
	// providers 之外的引用：换成占位符但不绑定任何路由（egress 会拒绝使用）；取不到的同样不影响各 provider
	if _, err := replaceRefs(doc, r); err != nil {
		if store.ReadFailed(err) {
			return nil, err
		}
		blankRefs(doc)
		out.Invalid = append(out.Invalid, err.Error())
	}
	if err := injectBuiltins(providers, opts, out); err != nil {
		return nil, err
	}
	return encode(doc)
}

// minimalProvider 把结构有误的 provider 缩成 Core 一定接受的最小写法：只留模型 id，请求才能走到出站代理并得到原因。
func minimalProvider(prov *yaml.Node) {
	models := &yaml.Node{Kind: yaml.SequenceNode}
	if ms := mapGet(prov, "models"); ms != nil && ms.Kind == yaml.SequenceNode {
		for _, m := range ms.Content {
			if id := mapGet(m, "id"); id != nil && id.Kind == yaml.ScalarNode && id.Value != "" {
				one := &yaml.Node{Kind: yaml.MappingNode}
				appendPair(one, "id", id.Value)
				models.Content = append(models.Content, one)
			}
		}
	}
	*prov = yaml.Node{Kind: yaml.MappingNode}
	if len(models.Content) > 0 {
		appendPair(prov, "api", "openai-completions")
		prov.Content = append(prov.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "models"}, models)
	}
}

// renderProvider 改写一个 provider 并把它的路由、降级的环境变量写进 out。出错时 prov 可能已改了一部分：读库失败要整体
// 重来，其余是这个 provider 自己的配置有误，由 disableProvider 收尾。
func renderProvider(key string, prov *yaml.Node, r Resolver, opts RenderOptions, out *Rendered) error {
	egressAddr := opts.EgressAddr
	origins := map[string]string{} // 本 provider 产生的路由键 → 上游前缀
	var own []string               // 本 provider 自己的 apiKey 密钥 id
	ak := mapGet(prov, "apiKey")
	bu := mapGet(prov, "baseUrl")
	ownKey := ak != nil && ak.Kind == yaml.ScalarNode && ak.Value == SecretRef(ModelKeySecretName(key))
	if ownKey {
		secretName := ModelKeySecretName(key)
		id, value, err := r.Lookup(secretName)
		if err != nil {
			return fmt.Errorf("引用的密钥 %s：%w", secretName, err)
		}
		base := providerBase(key, prov)
		switch {
		case base == "" && opts.NoEnvFallback:
			// 不降级：占位符既不是环境变量名也不绑定路由，真实密钥不离开控制面
			ak.Value = Placeholder(id)
			ak.Style = yaml.DoubleQuotedStyle
			out.Warnings = append(out.Warnings, fmt.Sprintf("provider %s 没有 baseUrl 且不在内置表中，在不下发密钥的宿主上不可用", key))
		case base == "":
			// 环境变量降级：omp 先把 apiKey 当环境变量名解析
			_, hosts, err := r.SecretByID(context.Background(), id)
			if err != nil {
				return fmt.Errorf("引用的密钥 %s：%w", secretName, err)
			}
			if len(hosts) > 0 {
				return &egress.ProviderError{Reason: fmt.Sprintf("没有填写 baseUrl，而它的密钥限定了上游主机（%s）", strings.Join(hosts, ", "))}
			}
			env := EnvFallbackName(key)
			ak.Value = env
			ak.Style = 0
			out.Env[env] = value
			out.Warnings = append(out.Warnings, fmt.Sprintf("provider %s 没有 baseUrl 且不在内置表中，真实密钥以环境变量 %s 进入 orb", key, env))
		default:
			local, origin, err := rewriteBase(base, key, egressAddr)
			if err != nil {
				return err
			}
			ak.Value = Placeholder(id)
			ak.Style = yaml.DoubleQuotedStyle
			own = append(own, id)
			origins[key] = origin
			setBase(prov, bu, local)
		}
	} else if hasValue(ak) || hasValue(bu) {
		// 不带 Oryn 密钥：公网上游同样经出站代理（与带密钥的一致，重定向由 blockRedirect 拦下），本机 / 内网上游维持直连
		if base := providerBase(key, prov); base != "" && !aiconsent.IsLocalHost(aiconsent.URLHost(base)) {
			local, origin, err := rewriteBase(base, key, egressAddr)
			if err != nil {
				return err
			}
			origins[key] = origin
			setBase(prov, bu, local)
		}
	}
	// 自定义模型条目自带的 baseUrl（不带 Oryn 密钥时只改写公网上游）
	if models := mapGet(prov, "models"); models != nil && models.Kind == yaml.SequenceNode {
		for i, m := range models.Content {
			if m.Kind != yaml.MappingNode {
				continue
			}
			mb := mapGet(m, "baseUrl")
			if mb == nil || mb.Kind != yaml.ScalarNode || mb.Value == "" {
				continue
			}
			if !ownKey && aiconsent.IsLocalHost(aiconsent.URLHost(mb.Value)) {
				continue
			}
			rk := fmt.Sprintf("%s.m%d", key, i)
			local, origin, err := rewriteBase(mb.Value, rk, egressAddr)
			if err != nil {
				return fmt.Errorf("models[%d]：%w", i, err)
			}
			mb.Value = local
			origins[rk] = origin
		}
	}
	// provider 子树内其余密钥引用（如自定义请求头）：只绑定到主机匹配的路由
	refs, err := replaceRefs(prov, r)
	if err != nil {
		return err
	}
	bound := map[string][]string{}
	for _, ref := range refs {
		if len(ref.hosts) == 0 {
			return &egress.ProviderError{Reason: fmt.Sprintf("引用的密钥 %s 没有限定上游主机（hosts），不能在 models.yml 中使用", ref.name)}
		}
		matched := false
		for rk, origin := range origins {
			if u, err := url.Parse(origin); err == nil && egress.HostAllowed(ref.hosts, u.Hostname()) {
				if !slices.Contains(bound[rk], ref.id) {
					bound[rk] = append(bound[rk], ref.id)
				}
				matched = true
			}
		}
		if !matched {
			out.Warnings = append(out.Warnings, fmt.Sprintf("provider %s 引用的密钥 %s 绑定的主机（%s）与该 provider 的上游都不匹配，不会被注入",
				key, ref.name, strings.Join(ref.hosts, ", ")))
		}
	}
	for rk, origin := range origins {
		out.Routes[rk] = egress.Route{Origin: origin, SecretIDs: own, HostBoundIDs: bound[rk]}
	}
	return nil
}

// invalidKey 填在写错的 provider 里原本放密钥的位置：不含任何凭据，请求到出站代理就被拒绝。
const invalidKey = "oryn-invalid-provider"

// disableProvider 收尾一个配置有误的 provider：它仍留在 models.yml 里，但全部地址都指向出站代理上一条带 Err 的路由，
// 请求得到明确的拒绝与原因，而不是用旧地址、旧密钥发出去；其它 provider 不受影响。
func disableProvider(key string, prov *yaml.Node, egressAddr string, cause error) Rendered {
	out := Rendered{
		Routes:  map[string]egress.Route{key: {Err: cause}},
		Invalid: []string{fmt.Sprintf("模型服务 %s 不可用：%v", key, cause)},
	}
	if models := mapGet(prov, "models"); models != nil && models.Kind == yaml.SequenceNode {
		for i, m := range models.Content {
			// 还没换上新配置的 agent 仍会请求条目自己的路由
			out.Routes[fmt.Sprintf("%s.m%d", key, i)] = egress.Route{Err: cause}
			if m.Kind == yaml.MappingNode {
				mapDelete(m, "baseUrl")
			}
		}
	}
	if checkProvider(prov) != nil {
		minimalProvider(prov)
	}
	blankRefs(prov)
	mapDelete(prov, "apiKey")
	mapDelete(prov, "baseUrl")
	appendPair(prov, "apiKey", invalidKey)
	appendPair(prov, "baseUrl", "http://"+egressAddr+"/llm/"+key)
	return out
}

// blankRefs 把子树里剩下的密钥引用换成 invalidKey。
func blankRefs(n *yaml.Node) {
	walk(n, func(n *yaml.Node) {
		if n.Kind == yaml.ScalarNode {
			n.Value = refRe.ReplaceAllString(n.Value, invalidKey)
		}
	})
}

// ensureProviders 在没有 providers 映射的文档里建一个并返回它；顶层不是映射（也不是空）时返回 nil。
func ensureProviders(doc *yaml.Node) *yaml.Node {
	if len(doc.Content) == 0 {
		doc.Kind = yaml.DocumentNode
		doc.Content = []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}
	}
	root := doc.Content[0]
	if root.Kind == yaml.ScalarNode && root.Tag == "!!null" {
		*root = yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	}
	if root.Kind != yaml.MappingNode {
		return nil
	}
	prov := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	if p := mapGet(root, "providers"); p != nil {
		*p = *prov
		return p
	}
	root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "providers"}, prov)
	return prov
}

// injectBuiltins 把 opts.Builtins 追加到 providers 下并登记路由（见 RenderOptions.Builtins）。
func injectBuiltins(providers *yaml.Node, opts RenderOptions, out *Rendered) error {
	for _, b := range opts.Builtins {
		if mapGet(providers, b.Key) != nil {
			out.Warnings = append(out.Warnings, fmt.Sprintf("models.yml 里已有 provider %s，以它为准，控制面内置的同名 provider 没有注入", b.Key))
			continue
		}
		var n yaml.Node
		if err := n.Encode(b.Node); err != nil {
			return fmt.Errorf("内置 provider %s: %w", b.Key, err)
		}
		if n.Kind != yaml.MappingNode {
			return fmt.Errorf("内置 provider %s 不是映射", b.Key)
		}
		base := "http://" + opts.EgressAddr + "/llm/" + b.Key
		if b.Key == egress.BuiltinAntigravity {
			base += "/v1"
		}
		appendPair(&n, "baseUrl", base)
		providers.Content = append(providers.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: b.Key}, &n)
		out.Routes[b.Key] = egress.Route{Builtin: b.Key}
	}
	return nil
}

type secretUse struct {
	name  string
	id    string
	hosts []string
}

// replaceRefs 把子树中的 ${oryn:secret:…} 换成占位符，返回用到的密钥（按出现顺序去重）。
func replaceRefs(n *yaml.Node, r Resolver) ([]secretUse, error) {
	var uses []secretUse
	var walkErr error
	fail := func(name string, err error) {
		if walkErr == nil || store.ReadFailed(err) {
			walkErr = fmt.Errorf("引用的密钥 %s：%w", name, err)
		}
	}
	walk(n, func(n *yaml.Node) {
		if n.Kind != yaml.ScalarNode || !refRe.MatchString(n.Value) {
			return
		}
		n.Value = refRe.ReplaceAllStringFunc(n.Value, func(s string) string {
			name := refRe.FindStringSubmatch(s)[1]
			id, _, err := r.Lookup(name)
			if err != nil {
				fail(name, err)
				return s
			}
			if !slices.ContainsFunc(uses, func(u secretUse) bool { return u.id == id }) {
				_, hosts, err := r.SecretByID(context.Background(), id)
				if err != nil {
					fail(name, err)
					return s
				}
				uses = append(uses, secretUse{name: name, id: id, hosts: hosts})
			}
			return Placeholder(id)
		})
	})
	return uses, walkErr
}

// providerBase 返回 provider 的上游 baseUrl（未写时取内置表；都没有返回空串）。
func providerBase(key string, prov *yaml.Node) string {
	if bu := mapGet(prov, "baseUrl"); bu != nil && bu.Kind == yaml.ScalarNode && bu.Value != "" {
		return bu.Value
	}
	return BuiltinBaseURLs[key]
}

// hasValue 报告节点是非空的标量。
func hasValue(n *yaml.Node) bool {
	return n != nil && n.Kind == yaml.ScalarNode && strings.TrimSpace(n.Value) != ""
}

// setBase 把 provider 的 baseUrl 设为 local（没有 baseUrl 键时追加）。
func setBase(prov, bu *yaml.Node, local string) {
	if bu == nil {
		appendPair(prov, "baseUrl", local)
		return
	}
	bu.Value = local
}

// rewriteBase 把上游 baseUrl 改写为经 orbd 出站代理的地址，返回新地址与上游前缀。
func rewriteBase(base, routeKey, egressAddr string) (local, origin string, err error) {
	u, err := url.Parse(base)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", "", &egress.ProviderError{Reason: "baseUrl 不是有效的网址"}
	}
	origin = u.Scheme + "://" + u.Host
	local = "http://" + egressAddr + "/llm/" + routeKey + strings.TrimSuffix(u.EscapedPath(), "/")
	if u.RawQuery != "" {
		local += "?" + u.RawQuery
	}
	return local, origin, nil
}

func parseModels(content []byte) (*yaml.Node, *yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(content, &doc); err != nil {
		return nil, nil, err
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return &doc, nil, nil
	}
	p := mapGet(doc.Content[0], "providers")
	if p == nil || p.Kind != yaml.MappingNode {
		return &doc, nil, nil
	}
	return &doc, p, nil
}

func encode(doc *yaml.Node) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func mapGet(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func mapDelete(m *yaml.Node, key string) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content = slices.Delete(m.Content, i, i+2)
			return
		}
	}
}

func mapPairs(m *yaml.Node) [][2]*yaml.Node {
	var out [][2]*yaml.Node
	for i := 0; i+1 < len(m.Content); i += 2 {
		out = append(out, [2]*yaml.Node{m.Content[i], m.Content[i+1]})
	}
	return out
}

func appendPair(m *yaml.Node, key, value string) {
	m.Content = append(m.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value})
}

func walk(n *yaml.Node, f func(*yaml.Node)) {
	f(n)
	for _, c := range n.Content {
		walk(c, f)
	}
}

func isText(b []byte) bool { return !bytes.Contains(b, []byte{0}) }

func sortedKeys(m map[string][]byte) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}
