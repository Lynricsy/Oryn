package agentcfg

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"gopkg.in/yaml.v3"

	"github.com/Lynricsy/Oryn/core"
	"github.com/Lynricsy/Oryn/internal/egress"
)

// Core 遇到一处结构错误（api 拼错、类型写错等）就停用整份 models.yml，所以下发之前要逐个 provider 判断写法。规则由
// scripts/gen-models-schema.sh 从钉住的 Core 导出并编进来，在进程内判断：不依赖宿主上的 omp，也不受磁盘快慢影响。

// modelsSchemas 是编译好的规则：provider 是单个 provider 的，top 是 providers 之外各顶层键的。
type modelsSchemas struct {
	provider *jsonschema.Schema
	top      map[string]*jsonschema.Schema
}

// 规则随程序编译进来，解析不了说明构建产物损坏，直接 panic。
var modelsSchema = sync.OnceValue(func() modelsSchemas {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(core.ModelsSchema()))
	if err != nil {
		panic("agentcfg: 模型配置规则无法解析: " + err.Error())
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("models.json", doc); err != nil {
		panic("agentcfg: 模型配置规则无法加载: " + err.Error())
	}
	out := modelsSchemas{provider: c.MustCompile("models.json#/properties/providers/additionalProperties"), top: map[string]*jsonschema.Schema{}}
	for k := range doc.(map[string]any)["properties"].(map[string]any) {
		if k != "providers" {
			out.top[k] = c.MustCompile("models.json#/properties/" + k)
		}
	}
	return out
})

// checkProvider 判断一个 provider 的写法 Core 是否接受；不接受时返回 *egress.ProviderError，逐条指明哪个字段。
func checkProvider(prov *yaml.Node) error {
	v := coreValue(prov)
	if err := modelsSchema().provider.Validate(v); err != nil {
		return &egress.ProviderError{Reason: strings.Join(schemaIssues(err), "；")}
	}
	// 规则里表达不了的一条：两个字段之间的比较
	m, _ := v.(map[string]any)
	list, _ := m["models"].([]any)
	for i, x := range list {
		if windowTooSmall(x) {
			return &egress.ProviderError{Reason: fmt.Sprintf("models[%d].maxContextWindow 不能小于 contextWindow", i)}
		}
	}
	over, _ := m["modelOverrides"].(map[string]any)
	for id, x := range over {
		if windowTooSmall(x) {
			return &egress.ProviderError{Reason: fmt.Sprintf("modelOverrides.%s.maxContextWindow 不能小于 contextWindow", id)}
		}
	}
	return nil
}

func windowTooSmall(model any) bool {
	m, _ := model.(map[string]any)
	limit, ok1 := m["maxContextWindow"].(float64)
	window, ok2 := m["contextWindow"].(float64)
	return ok1 && ok2 && limit < window
}

// dropBadTopLevel 删掉 Core 不接受的顶层键（providers 之外），返回逐条说明。
func dropBadTopLevel(root *yaml.Node) []string {
	var out []string
	for _, kv := range mapPairs(root) {
		key := kv[0].Value
		s := modelsSchema().top[key]
		if s == nil {
			continue
		}
		if err := s.Validate(coreValue(kv[1])); err != nil {
			mapDelete(root, key)
			out = append(out, fmt.Sprintf("%s 写错，已忽略：%s", key, strings.Join(schemaIssues(err), "；")))
		}
	}
	return out
}

// skippedNotes 说明 Core 会单独跳过的内容：缺了必需的字段，不影响别的 provider，只提示。
func skippedNotes(key string, prov *yaml.Node) []string {
	m, _ := coreValue(prov).(map[string]any)
	models, _ := m["models"].([]any)
	if len(models) == 0 {
		return nil
	}
	var out []string
	if m["baseUrl"] == nil {
		out = append(out, fmt.Sprintf("模型服务 %s 写了 models 却没有 baseUrl，这些模型不会出现", key))
	}
	if m["apiKey"] == nil && m["auth"] != "none" {
		out = append(out, fmt.Sprintf("模型服务 %s 写了 models 却没有 apiKey（不需要密钥时写 auth: none），这些模型不会出现", key))
	}
	for i, x := range models {
		e, _ := x.(map[string]any)
		for _, f := range []string{"contextWindow", "maxTokens"} {
			if n, ok := e[f].(float64); ok && n <= 0 {
				out = append(out, fmt.Sprintf("模型服务 %s 的 models[%d].%s 必须大于 0，这个模型不会出现", key, i, f))
			}
		}
	}
	return out
}

// schemaIssues 把校验错误展开成逐条说明，不带主人写的值（可能是填错位置的密钥）。
func schemaIssues(err error) []string {
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		return []string{err.Error()}
	}
	var out []string
	var visit func(e *jsonschema.ValidationError)
	visit = func(e *jsonschema.ValidationError) {
		at := issuePath(e.InstanceLocation)
		switch k := e.ErrorKind.(type) {
		case *kind.AnyOf: // 几种写法都不符合：分支各自的错误没有意义
			out = append(out, at+" 的写法不对")
			return
		case *kind.Type:
			out = append(out, fmt.Sprintf("%s 应为 %s", at, typeNames(k.Want)))
		case *kind.Enum:
			want := make([]string, len(k.Want))
			for i, w := range k.Want {
				want[i] = fmt.Sprint(w)
			}
			out = append(out, fmt.Sprintf("%s 只能是 %s", at, strings.Join(want, "、")))
		case *kind.Required:
			out = append(out, fmt.Sprintf("%s 缺少 %s", at, strings.Join(k.Missing, "、")))
		case *kind.MinLength:
			out = append(out, at+" 不能为空")
		case *kind.Minimum, *kind.ExclusiveMinimum, *kind.Maximum:
			out = append(out, at+" 超出允许的范围")
		default:
			if len(e.Causes) == 0 {
				out = append(out, at+" 的写法不对")
			}
		}
		for _, c := range e.Causes {
			visit(c)
		}
	}
	visit(ve)
	slices.Sort(out)
	return slices.Compact(out)
}

func issuePath(loc []string) string {
	if len(loc) == 0 {
		return "整项"
	}
	var b strings.Builder
	for i, p := range loc {
		if _, err := strconv.Atoi(p); err == nil && i > 0 {
			b.WriteString("[" + p + "]")
			continue
		}
		if i > 0 {
			b.WriteByte('.')
		}
		b.WriteString(p)
	}
	return b.String()
}

func typeNames(want []string) string {
	names := map[string]string{"string": "文字（数字要加引号）", "number": "数字", "integer": "整数", "boolean": "true 或 false", "array": "列表", "object": "映射"}
	if slices.Contains(want, "object") {
		return names["object"] // Core 也收列表，但那不是主人要写的
	}
	out := make([]string, len(want))
	for i, w := range want {
		out[i] = names[w]
	}
	return strings.Join(out, "或")
}

var coreNumber = regexp.MustCompile(`^[-+]?(\.[0-9]+|[0-9]+(\.[0-9]*)?)([eE][-+]?[0-9]+)?$`)

// coreValue 按 Core 的 YAML 规则（1.2，与 yaml.v3 不同：1_000 是文字、日期是文字）把节点转成 JSON 值；数字一律 float64。
// 别名须已展开（expandAliases）。
func coreValue(n *yaml.Node) any {
	switch n.Kind {
	case yaml.SequenceNode:
		out := make([]any, len(n.Content))
		for i, c := range n.Content {
			out[i] = coreValue(c)
		}
		return out
	case yaml.MappingNode:
		out, merged := map[string]any{}, map[string]any{}
		for _, kv := range mapPairs(n) {
			v := coreValue(kv[1])
			if kv[0].Value != "<<" || kv[0].Style != 0 {
				out[kv[0].Value] = v
				continue
			}
			from, ok := v.([]any)
			if !ok {
				from = []any{v}
			}
			for _, f := range from {
				m, _ := f.(map[string]any)
				for k, x := range m {
					if _, dup := merged[k]; !dup {
						merged[k] = x
					}
				}
			}
		}
		for k, x := range merged {
			if _, own := out[k]; !own {
				out[k] = x
			}
		}
		return out
	}
	return coreScalar(n)
}

// maxExpandedNodes 限制展开别名后的节点数：别名可以指回自己，也可以层层翻倍。
const maxExpandedNodes = 200_000

// expandAliases 把子树里的别名原地换成所指内容的副本，并去掉锚点名。
func expandAliases(n *yaml.Node) error {
	left := maxExpandedNodes
	var expand func(n *yaml.Node) error
	expand = func(n *yaml.Node) error {
		if left--; left < 0 {
			return errors.New("别名（*）引用过多或指回了自己")
		}
		if n.Kind == yaml.AliasNode {
			*n = *cloneNode(n.Alias, &left)
			return expand(n)
		}
		for _, c := range n.Content {
			if err := expand(c); err != nil {
				return err
			}
		}
		return nil
	}
	if err := expand(n); err != nil {
		return err
	}
	walk(n, func(n *yaml.Node) { n.Anchor = "" })
	return nil
}

// cloneNode 深拷贝子树（别名节点保持原样），拷贝的节点数从 left 里扣，用完即停。
func cloneNode(n *yaml.Node, left *int) *yaml.Node {
	c := *n
	c.Content = nil
	for _, x := range n.Content {
		if *left--; *left < 0 {
			break
		}
		c.Content = append(c.Content, cloneNode(x, left))
	}
	return &c
}

func coreScalar(n *yaml.Node) any {
	s := n.Value
	if n.Style&(yaml.SingleQuotedStyle|yaml.DoubleQuotedStyle|yaml.LiteralStyle|yaml.FoldedStyle) != 0 || n.Tag == "!!str" && n.Style&yaml.TaggedStyle != 0 {
		return s
	}
	switch s {
	case "", "~", "null", "Null", "NULL":
		return nil
	case "true", "True", "TRUE":
		return true
	case "false", "False", "FALSE":
		return false
	case ".nan", ".NaN", ".NAN", ".inf", ".Inf", ".INF", "+.inf", "+.Inf", "+.INF", "-.inf", "-.Inf", "-.INF":
		return nil // 既不是文字，也不算有效数字
	}
	if coreNumber.MatchString(s) {
		f, _ := strconv.ParseFloat(s, 64)
		return f
	}
	if len(s) > 2 && (s[:2] == "0x" || s[:2] == "0o") {
		if i, err := strconv.ParseUint(s, 0, 64); err == nil && !strings.Contains(s, "_") {
			return float64(i)
		}
	}
	return s
}
