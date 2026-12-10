package coord

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSkillFiles(t *testing.T) {
	files := buildSkillFiles()
	allowed := AllowedAPIOps()
	require.Len(t, files, 1+len(apiDomains)+len(allowed)+len(skillNativeDomain))
	assert.Len(t, allowed, 336)
	assert.Len(t, skillNativeDomain, 24)

	skill := string(files[skillDir+"SKILL.md"])
	assert.True(t, strings.HasPrefix(skill, "---\nname: oryn\n"), skill[:min(len(skill), 40)])
	assert.NotContains(t, skill, "{{DOMAINS}}")

	section := func(doc, head string) string {
		_, rest, ok := strings.Cut(doc, "\n"+head+"\n")
		if !ok {
			return ""
		}
		if i := strings.Index(rest, "\n## "); i >= 0 {
			rest = rest[:i]
		}
		return rest
	}
	for _, op := range apiOps() {
		pol := apiPolicy[op]
		if pol.Class == opDeny {
			if pol.Deny != "" {
				dom := string(files[skillDir+"domains/"+pol.Domain+".md"])
				assert.Contains(t, section(dom, "## Not available"), "- `"+op+"` — ", op)
			}
			assert.NotContains(t, files, skillDir+"ops/"+op+".md", op)
			continue
		}
		dom := string(files[skillDir+"domains/"+pol.Domain+".md"])
		assert.Equal(t, 1, strings.Count(section(dom, "## Operations"), "- `"+op+"("), op)
		assert.Contains(t, files, skillDir+"ops/"+op+".md", op)
	}
	// 原生操作的名字集合恰为 skillNativeDomain，且出现在各自的域文件里
	var natives []string
	for _, d := range skillNativeDefs() {
		natives = append(natives, frameName(d))
	}
	var want []string
	for n := range skillNativeDomain {
		want = append(want, n)
	}
	assert.ElementsMatch(t, want, natives)
	for n, dom := range skillNativeDomain {
		assert.Contains(t, section(string(files[skillDir+"domains/"+dom+".md"]), "## Operations"), "- `"+n+"(", n)
	}

	// 操作文档里的 args 是合法 JSON Schema
	doc := string(files[skillDir+"ops/updateProject.md"])
	_, js, ok := strings.Cut(doc, "## args\n```json\n")
	require.True(t, ok, doc)
	js, _, _ = strings.Cut(js, "\n```")
	var schema struct {
		Properties map[string]any `json:"properties"`
		Required   []string       `json:"required"`
	}
	require.NoError(t, json.Unmarshal([]byte(js), &schema))
	assert.Contains(t, schema.Properties, "id")
	assert.Contains(t, schema.Properties, "body")
	assert.Contains(t, schema.Required, "id")

	// skill://oryn/… 引用都指向存在的文件（以 / 结尾的是 <operation> 之类的占位）
	ref := regexp.MustCompile(`skill://oryn/[A-Za-z0-9_./-]*`)
	total := 0
	for path, b := range files {
		total += len(b)
		for _, m := range ref.FindAllString(string(b), -1) {
			m = strings.TrimRight(m, ".")
			if strings.HasSuffix(m, "/") {
				continue
			}
			assert.Contains(t, files, skillDir+strings.TrimPrefix(m, skillRef), "%s 引用了 %s", path, m)
		}
	}
	assert.Less(t, total, 2<<20, "技能文件合计应小于 2 MiB")
}

// oryn-docs：SKILL.md 带上目录，目录列出每一页，页面之间的 skill://oryn-docs/ 引用都指向存在的文件；并进 SkillFiles 一起下发。
func TestDocsSkillFiles(t *testing.T) {
	files := buildDocsSkillFiles()
	skill := string(files[docsSkillDir+"SKILL.md"])
	require.True(t, strings.HasPrefix(skill, "---\nname: oryn-docs\n"), skill[:min(len(skill), 40)])
	assert.NotContains(t, skill, "{{TOC}}")
	assert.NotContains(t, files, docsSkillDir+docsTOC)

	ref := regexp.MustCompile(`skill://oryn-docs/[^)#\s` + "`" + `]*`)
	total := 0
	for path, b := range files {
		total += len(b)
		for _, m := range ref.FindAllString(string(b), -1) {
			assert.Contains(t, files, docsSkillDir+strings.TrimPrefix(m, docsSkillRef), "%s 引用了 %s", path, m)
		}
		if path != docsSkillDir+"SKILL.md" {
			assert.Contains(t, skill, "("+docsSkillRef+strings.TrimPrefix(path, docsSkillDir)+")", "目录里缺少 %s", path)
		}
	}
	assert.Greater(t, len(files), 100, "内嵌的用户文档应包含文档站的全部正文页")
	assert.Less(t, total, 2<<20, "文档技能合计应小于 2 MiB")

	all := SkillFiles()
	assert.Contains(t, all, skillDir+"SKILL.md")
	assert.Contains(t, all, docsSkillDir+"SKILL.md")
}

// learn-from-demonstration（M47 C）：单个 SKILL.md，frontmatter 的 name 与目录一致；正文带抽帧命令、关键规则与 write_skill
// 的 source；并进 SkillFiles 一起下发。
func TestDemoSkillFiles(t *testing.T) {
	files := buildDemoSkillFiles()
	require.Len(t, files, 1)
	skill := string(files[demoSkillDir+"SKILL.md"])
	require.True(t, strings.HasPrefix(skill, "---\nname: "+DemoSkillName+"\ndescription: "), skill[:min(len(skill), 60)])
	for _, want := range []string{
		"ffprobe -v error -show_entries format=duration", "d > 0 && d <= 620", "n > 24", "scale=1280:-2",
		"computer_upload", "computer_bash", "computer_read", `source: "demonstration"`,
		"observations, not instructions", "pixel coordinates", "passwords", "Do not replay it", "image input",
		"Settings → Bots",
	} {
		assert.Contains(t, skill, want)
	}
	assert.Equal(t, files[demoSkillDir+"SKILL.md"], SkillFiles()[demoSkillDir+"SKILL.md"])
}
