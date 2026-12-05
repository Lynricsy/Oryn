package agentcfg

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// omp-home 里能作为斜杠命令的条目（与 omp 的发现规则一致的子集）：
//   - skills/<目录>/SKILL.md → `/skill:<name>`（name 取 frontmatter 的 name，缺省为目录名）；
//   - commands/<名字>.md → `/<名字>`（description 取 frontmatter，缺省为正文第一行非空文字，截到 60 字符）。
//
// 首页命令菜单在 agent 还没起来时用它补全；项目仓库里的命令、MCP prompt、扩展命令只有 agent 知道。
const (
	skillsGlob   = "skills/*/SKILL.md"
	commandsGlob = "commands/*.md"
)

// SlashCommandDef 是一条斜杠命令的摘要。Source 同 omp 的 AvailableSlashCommandSource（"skill" / "file"）。
type SlashCommandDef struct {
	Name        string
	Description string
	Hint        string
	Source      string
}

// SlashCommands 列出 omp-home 里的技能与文件命令，按路径顺序；读不到或 frontmatter 不合法的文件跳过。
// 直接定位 commands/*.md 与 skills/*/SKILL.md，避免像 h.List() 那样全目录遍历并对无关文件逐个做 SHA-256。
func (h *Home) SlashCommands() ([]SlashCommandDef, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	type item struct {
		rel   string
		abs   string
		skill bool
	}
	var items []item
	if ents, err := os.ReadDir(filepath.Join(h.dir, "commands")); err == nil {
		for _, de := range ents {
			name := de.Name()
			if !strings.HasSuffix(name, ".md") {
				continue
			}
			rel := "commands/" + name
			if Excluded(rel) {
				continue
			}
			abs := filepath.Join(h.dir, "commands", name)
			if st, err := os.Lstat(abs); err == nil && st.Mode().IsRegular() {
				items = append(items, item{rel: rel, abs: abs, skill: false})
			}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if ents, err := os.ReadDir(filepath.Join(h.dir, "skills")); err == nil {
		for _, de := range ents {
			if !de.IsDir() {
				continue
			}
			rel := "skills/" + de.Name() + "/SKILL.md"
			if Excluded(rel) {
				continue
			}
			abs := filepath.Join(h.dir, "skills", de.Name(), "SKILL.md")
			if st, err := os.Lstat(abs); err == nil && st.Mode().IsRegular() {
				items = append(items, item{rel: rel, abs: abs, skill: true})
			}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	sort.Slice(items, func(i, j int) bool { return items[i].rel < items[j].rel })
	var out []SlashCommandDef
	for _, it := range items {
		b, err := os.ReadFile(it.abs)
		if err != nil {
			continue
		}
		if def, ok := slashCommandDef(it.rel, b, it.skill); ok {
			out = append(out, def)
		}
	}
	return out, nil
}

// slashCommandDef 解析一个技能或命令文件；frontmatter 不是合法映射时返回 false。
func slashCommandDef(p string, content []byte, skill bool) (SlashCommandDef, bool) {
	fm, body, ok := splitFrontmatter(content)
	if !ok {
		return SlashCommandDef{}, false
	}
	if skill {
		name := fm["name"]
		if name == "" {
			name = path.Base(path.Dir(p))
		}
		desc := fm["description"]
		if desc == "" {
			desc = "Run " + name + " skill"
		}
		return SlashCommandDef{Name: "skill:" + name, Description: desc, Hint: "arguments", Source: "skill"}, true
	}
	desc := fm["description"]
	if desc == "" {
		for line := range strings.SplitSeq(string(body), "\n") {
			if line = strings.TrimSpace(line); line != "" {
				if r := []rune(line); len(r) > 60 {
					line = string(r[:60]) + "..."
				}
				desc = line
				break
			}
		}
	}
	hint := fm["argument-hint"]
	if hint == "" {
		hint = fm["argumentHint"]
	}
	return SlashCommandDef{Name: strings.TrimSuffix(path.Base(p), ".md"), Description: desc, Hint: hint, Source: "file"}, true
}

// splitFrontmatter 拆出开头 `---` frontmatter 里的字符串标量与正文；没有 frontmatter 时整份都是正文。
// frontmatter 未闭合或不是 YAML 映射时 ok 为 false。
func splitFrontmatter(content []byte) (fm map[string]string, body []byte, ok bool) {
	content = bytes.TrimPrefix(content, []byte("\xef\xbb\xbf"))
	line, rest, _ := bytes.Cut(content, []byte("\n"))
	if !isFence(line, false) {
		return map[string]string{}, content, true
	}
	start := len(content) - len(rest)
	var block []byte
	closed := false
	for len(rest) > 0 {
		end := len(content) - len(rest)
		line, rest, _ = bytes.Cut(rest, []byte("\n"))
		if isFence(line, true) {
			block, body, closed = content[start:end], rest, true
			break
		}
	}
	if !closed {
		return nil, nil, false
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(block, &doc); err != nil {
		return nil, nil, false
	}
	fm = map[string]string{}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return fm, body, true
	}
	root := deref(doc.Content[0])
	if root == nil || isNull(root) {
		return fm, body, true
	}
	if root.Kind != yaml.MappingNode {
		return nil, nil, false
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		if v, ok := str(root.Content[i+1]); ok {
			fm[root.Content[i].Value] = v
		}
	}
	return fm, body, true
}
