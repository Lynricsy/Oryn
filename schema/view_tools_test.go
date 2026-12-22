package schema

import (
	"bytes"
	"encoding/json"
	"maps"
	"strings"
	"testing"
)

// 视图工具契约的体积上限：整个文件（两份工具定义与三段指引）去空白后的字节数，用来限制 token 成本，不是协议或模型 API 的限制。
// 写作块与内嵌引用两段指引每个请求都带；工具定义与视图指引在加载 views 组之后才带。
// 上限从 20 KiB 放宽到 22 KiB，多出来的是写作块指引（writingGuide）。
// 再放宽到 25 KiB：场景块（timeline / range / sources）、list 的图标与尾值、按钮的 url / compose。
const maxViewToolsCompact = 25 << 10

// $ref 全部内联后 render_ui 参数的体积上限。Core 给 Google 系模型下发工具时这样展开，每个请求都带；20 多种块在三层容器里
// 重复 40 份，加一个块字段就放大 40 倍。工作线程由 oryn-orb.ts 在发出前瘦身，全局助手的宿主工具没有这一步。
// 现值约 534 KB（不计 Core 另加的约束说明）。不要为新增块调高它：先减少重复。
const maxRenderUIInlined = 540_000

type viewToolsDoc struct {
	Guide        string `json:"guide"`
	WritingGuide string `json:"writingGuide"`
	EmbedGuide   string `json:"embedGuide"`
	Tools        []struct {
		Name        string         `json:"name"`
		Label       string         `json:"label"`
		Description string         `json:"description"`
		Parameters  map[string]any `json:"parameters"`
	} `json:"tools"`
}

func TestViewToolsContract(t *testing.T) {
	var doc viewToolsDoc
	dec := json.NewDecoder(bytes.NewReader(ViewTools))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		t.Fatalf("解析 view-tools.json: %v", err)
	}
	if !strings.HasPrefix(doc.Guide, "# Views") {
		t.Fatalf("guide 开头不对: %q", doc.Guide[:min(len(doc.Guide), 40)])
	}
	if !strings.HasPrefix(doc.WritingGuide, "# Writing blocks") {
		t.Fatalf("writingGuide 开头不对: %q", doc.WritingGuide[:min(len(doc.WritingGuide), 40)])
	}
	if !strings.HasPrefix(doc.EmbedGuide, "# Embeds and references") {
		t.Fatalf("embedGuide 开头不对: %q", doc.EmbedGuide[:min(len(doc.EmbedGuide), 40)])
	}
	if len(doc.Tools) != 2 || doc.Tools[0].Name != "render_ui" || doc.Tools[1].Name != "render_html" {
		t.Fatalf("工具名单不对: %+v", doc.Tools)
	}
	for _, tool := range doc.Tools {
		if tool.Label == "" || tool.Description == "" {
			t.Fatalf("%s 缺 label / description", tool.Name)
		}
		if tool.Parameters["type"] != "object" || tool.Parameters["additionalProperties"] != false {
			t.Fatalf("%s 的参数必须是 additionalProperties:false 的对象", tool.Name)
		}
		props, _ := tool.Parameters["properties"].(map[string]any)
		if _, ok := props["await"]; !ok {
			t.Fatalf("%s 缺 await 参数", tool.Name)
		}
		defs, _ := tool.Parameters["$defs"].(map[string]any)
		refs := map[string][]string{} // 定义名 → 它引用的定义
		collectRefs(t, tool.Name, tool.Parameters, defs, "", refs)
		// 没有递归：从任意定义出发都走不回自己。
		for name := range defs {
			if reaches(name, name, refs, map[string]bool{}) {
				t.Fatalf("%s 的 $defs/%s 递归引用了自己", tool.Name, name)
			}
		}
	}

	params := doc.Tools[0].Parameters
	defs, _ := params["$defs"].(map[string]any)
	var inlined bytes.Buffer
	enc := json.NewEncoder(&inlined)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(inlineRefs(params, defs)); err != nil {
		t.Fatal(err)
	}
	if inlined.Len() > maxRenderUIInlined {
		t.Fatalf("render_ui 参数内联 $ref 后 %d 字节，超过 %d", inlined.Len(), maxRenderUIInlined)
	}

	var compact bytes.Buffer
	if err := json.Compact(&compact, ViewTools); err != nil {
		t.Fatal(err)
	}
	if compact.Len() > maxViewToolsCompact {
		t.Fatalf("view-tools.json 压缩后 %d 字节，超过 %d", compact.Len(), maxViewToolsCompact)
	}
}

// inlineRefs 把 $ref 换成它指向的定义（同层的其它关键字并入），去掉 $defs。只用于已确认没有递归引用的契约。
func inlineRefs(node any, defs map[string]any) any {
	switch v := node.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		if ref, ok := v["$ref"].(string); ok {
			target, _ := inlineRefs(defs[strings.TrimPrefix(ref, "#/$defs/")], defs).(map[string]any)
			maps.Copy(out, target)
		}
		for key, child := range v {
			if key != "$ref" && key != "$defs" {
				out[key] = inlineRefs(child, defs)
			}
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, child := range v {
			out[i] = inlineRefs(child, defs)
		}
		return out
	}
	return node
}

// collectRefs 检查每个 $ref 都指向存在的 $defs，并记下定义之间的引用关系。
func collectRefs(t *testing.T, tool string, node any, defs map[string]any, owner string, refs map[string][]string) {
	t.Helper()
	switch v := node.(type) {
	case map[string]any:
		for key, child := range v {
			if key == "$ref" {
				ref, _ := child.(string)
				name, ok := strings.CutPrefix(ref, "#/$defs/")
				if !ok || defs[name] == nil {
					t.Fatalf("%s: $ref %q 指向不存在的定义", tool, ref)
				}
				if owner != "" {
					refs[owner] = append(refs[owner], name)
				}
				continue
			}
			if key == "$defs" && owner == "" {
				for name, def := range child.(map[string]any) {
					collectRefs(t, tool, def, defs, name, refs)
				}
				continue
			}
			collectRefs(t, tool, child, defs, owner, refs)
		}
	case []any:
		for _, child := range v {
			collectRefs(t, tool, child, defs, owner, refs)
		}
	}
}

func reaches(from, target string, refs map[string][]string, seen map[string]bool) bool {
	for _, next := range refs[from] {
		if next == target {
			return true
		}
		if !seen[next] {
			seen[next] = true
			if reaches(next, target, refs, seen) {
				return true
			}
		}
	}
	return false
}
