package gate

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
)

// GuardRole 是守门人模型的角色名（决策 D3）；没有配置时依次回落 smol、default。
const GuardRole = "guard"

// guardChain 是 GuardRole 的回落链。
var guardChain = []string{GuardRole, "smol", "default"}

// JudgeRole 是 M46 房间判官的角色名（拍板 R1）：它不是 config.yml 里的 role，而是 smol → default 的回落链。
const JudgeRole = "judge"

// judgeChain 是 JudgeRole 的回落链。
var judgeChain = []string{"smol", "default"}

// ErrModelUnresolved 表示无法从 config.yml 解析出守门人模型；此时审查一律当失败（出卡）。
var ErrModelUnresolved = errors.New("gate: guard model cannot be resolved")

// ModelRef 是中央模型目录里的一个模型。Level 是调用时用的思考档位（见 ThinkingLevelSupported）；
// 空 = 不指定，请求里不写思考参数。ResolveModels 解析出的模型一律不带档位（选择器的 `:档位` 后缀被忽略）。
type ModelRef struct {
	Provider string
	ID       string
	Level    string
}

// String 返回 `provider/id`。
func (m ModelRef) String() string { return m.Provider + "/" + m.ID }

// ResolveModels 从 omp 的 config.yml 内容解析 role 的模型回落链（按优先级、去重）。role 为 GuardRole（或空）时
// 依次取 guard、smol、default 各自选择器里能解析的每一项；role 为 JudgeRole 时依次取 smol、default；
// 其余 role 只看它自己。调用失败时按这个顺序换下一个模型。
//
// 选择器只支持最小子集：`provider/id`（可带 `:档位` 后缀，档位忽略）、`@role` 引用（防环）与 omp 的
// `pi/<已知 role>` 别名；逗号（或数组）是回退链。通配（`*`）与只写模型 id 的写法不支持。
// 一个也解析不出时返回包装 ErrModelUnresolved 的错误，带每个 role 的原因。
func ResolveModels(config []byte, role string) ([]ModelRef, error) {
	known, err := agentcfg.ParseKnownRoles(config)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrModelUnresolved, err)
	}
	r := resolver{selectors: make(map[string]string, len(known)), known: make(map[string]bool, len(known))}
	for _, k := range known {
		r.selectors[k.Role] = k.Selector
		r.known[k.Role] = true
	}
	chain := []string{role}
	switch role {
	case "", GuardRole:
		chain = guardChain
	case JudgeRole:
		chain = judgeChain
	}
	var out []ModelRef
	var reasons []string
	for _, ro := range chain {
		refs, err := r.role(ro, nil)
		if len(refs) == 0 {
			reasons = append(reasons, fmt.Sprintf("%s: %v", ro, err))
		}
		for _, m := range refs {
			if !slices.Contains(out, m) {
				out = append(out, m)
			}
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w (%s)", ErrModelUnresolved, strings.Join(reasons, "; "))
	}
	return out, nil
}

type resolver struct {
	selectors map[string]string // modelRoles.<role> 的原始值（agentcfg 规范化：数组以 ", " 连接）
	known     map[string]bool   // 已知 role：cycleOrder、modelRoles 的键与内置 role
}

// role 解析一个 role 的选择器里能解析的每一项（按回退顺序）；seen 是引用链上已经过的 role（防环）。
// 一项也解析不出时返回原因。
func (r resolver) role(role string, seen []string) ([]ModelRef, error) {
	if slices.Contains(seen, role) {
		return nil, fmt.Errorf("@%s refers back to itself", strings.Join(append(seen, role), " → @"))
	}
	sel := r.selectors[role]
	if sel == "" {
		return nil, errors.New("not configured")
	}
	seen = append(seen, role)
	var out []ModelRef
	var reasons []string
	for _, item := range strings.Split(sel, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		refs, err := r.item(item, seen)
		if err != nil {
			reasons = append(reasons, fmt.Sprintf("%q %v", item, err))
			continue
		}
		out = append(out, refs...)
	}
	if len(out) == 0 {
		return nil, errors.New(strings.Join(reasons, ", "))
	}
	return out, nil
}

// item 解析回退链里的一项。
func (r resolver) item(item string, seen []string) ([]ModelRef, error) {
	if strings.Contains(item, "*") {
		return nil, errors.New("is a wildcard, which the gate does not support")
	}
	item = stripLevel(item)
	if ref, ok := strings.CutPrefix(item, "@"); ok {
		if !r.known[ref] {
			return nil, fmt.Errorf("refers to unknown role %q", ref)
		}
		return r.role(ref, seen)
	}
	provider, id, ok := strings.Cut(item, "/")
	if !ok || provider == "" || id == "" {
		return nil, errors.New("is not provider/id")
	}
	if provider == "pi" && r.known[id] {
		return r.role(id, seen) // omp 把 `pi/<role>` 当作该 role 的别名
	}
	return []ModelRef{{Provider: provider, ID: id}}, nil
}

// stripLevel 去掉 `:档位` 后缀（只认 omp 的思考档位，模型 id 里别的冒号原样保留）。
func stripLevel(s string) string {
	if i := strings.LastIndexByte(s, ':'); i >= 0 && agentcfg.ValidThinkingLevel(s[i+1:]) {
		return s[:i]
	}
	return s
}
