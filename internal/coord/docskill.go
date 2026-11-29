package coord

import (
	"embed"
	"io/fs"
	"strings"
)

// 内置技能 oryn-docs：Oryn 的用户文档（文档站 src/content/docs 下的全部正文页，转成纯 Markdown；由 OpenAPI 动态生成的
// API 端点参考不在其中），全局助手教主人用 Oryn 时按需翻阅。
// userdocs/ 由文档站仓库 OrynDocSite 的 `bun run export:oryn` 生成，勿手改：每页一个文件，另有按侧栏顺序排好的目录
// toc.md。SKILL.md 由 skilldocs/oryn-docs.md 加上目录拼成；与 oryn 技能一起经协调宿主的 omp-home 下发到
// ~/.omp/agent/skills/oryn-docs/。
const (
	// DocsSkillName 是文档技能名（与 orbdrt 的 coordinatorSkills 一致）。
	DocsSkillName = "oryn-docs"
	// docsSkillRef 是文档页之间互相引用的前缀。
	docsSkillRef = "skill://oryn-docs/"
	// docsSkillDir 是文档技能在 omp-home 里的相对目录。
	docsSkillDir = "skills/oryn-docs/"
	// docsTOC 是 userdocs/ 里的目录文件，并进 SKILL.md，不单独下发。
	docsTOC = "toc.md"
)

//go:embed userdocs
var userDocs embed.FS

func buildDocsSkillFiles() map[string][]byte {
	files := map[string][]byte{}
	err := fs.WalkDir(userDocs, "userdocs", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel := strings.TrimPrefix(p, "userdocs/")
		if rel == docsTOC {
			return nil
		}
		b, err := userDocs.ReadFile(p)
		if err != nil {
			return err
		}
		files[docsSkillDir+rel] = b
		return nil
	})
	if err != nil {
		panic("coord: 读取内嵌的用户文档失败: " + err.Error())
	}
	tmpl, err := skillDocs.ReadFile("skilldocs/oryn-docs.md")
	if err != nil {
		panic("coord: 缺少内嵌的 oryn-docs.md: " + err.Error())
	}
	toc, err := userDocs.ReadFile("userdocs/" + docsTOC)
	if err != nil {
		panic("coord: 缺少内嵌的用户文档目录: " + err.Error())
	}
	skill := strings.Replace(string(tmpl), "{{TOC}}", strings.TrimSuffix(string(toc), "\n"), 1)
	files[docsSkillDir+"SKILL.md"] = []byte(skill)
	return files
}
