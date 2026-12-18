package artifacts

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Lynricsy/Oryn/internal/artifacts/design"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUnclosedDirectives(t *testing.T) {
	for _, tc := range []struct {
		name, md string
		want     []openDirective
	}{
		{"闭合的嵌套块", "# 标题\n\n::::tabs\n:::tab 甲\n一\n:::\n:::tab 乙\n二\n:::\n::::\n\n尾段\n", nil},
		{"围栏代码里的冒号行不算", "```md\n:::note\n```\n\n~~~~\n:::tabs\n~~~\n~~~~\n", nil},
		{"块体里围栏代码的关块行不算", ":::note\n```\n:::\n```\n正文\n:::\n", nil},
		{"顶层词汇外的名字不开块", ":::foo 标题\n正文\n", nil},
		{"块体里词汇外的开块行入栈", ":::note\n:::foo\n:::\n", []openDirective{{Line: 1, Opener: ":::note"}}},
		{"别名不分大小写", "::: Info 说明\n正文\n", []openDirective{{Line: 1, Opener: ":::Info"}}},
		{"关块行冒号多于开块行也能关", ":::warning\n正文\n:::::\n\n后文\n", nil},
		{"关块行冒号更多时关最内层冒号更少的", "::::tabs\n:::tab 甲\n一\n::::\n", nil},
		{"冒号少于所有层的关块行忽略", "::::details\n正文\n:::\n", []openDirective{{Line: 1, Opener: "::::details"}}},
		{"未闭合报开块行行号", "# 标题\n\n:::note\n闭合\n:::\n\n   ::::tabs[甲]\n:::tab 甲\n一\n:::\n", []openDirective{{Line: 7, Opener: "::::tabs"}}},
		{"名字后必须是空白、[ 或行尾", ":::note.x\n", nil},
		{"缩进 4 格不是开块行", "    :::note\n", nil},
		{"CRLF", ":::tip\r\n正文\r\n:::\r\n", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, unclosedDirectives(tc.md))
		})
	}
	assert.Equal(t, []string{"document.md:3：「:::tabs」没有闭合，块会一直延伸到文末；在块末尾加一行与开块行冒号数相同的 :::。"},
		documentWarnings("# x\n\n:::tabs\n"))
}

// 文档的写入结果带 warnings（没闭合的富块），不阻止写入；没问题时没有这个字段，别的类型也没有。
func TestDocumentWriteWarnings(t *testing.T) {
	e := newEnv(t)
	mkThread(t, e.st, "thr_a", "")
	c := threadCaller("thr_a")

	r := mustCall(t, e.s, c, OpCreate, `{"title":"文档","type":"document","files":[{"path":"document.md","content":"# 标题\n\n:::tabs\n:::tab 甲\n一\n:::\n"}]}`)
	out := textObj(t, r)
	id := out["id"].(string)
	assert.EqualValues(t, 1, out["version"])
	assert.Equal(t, []any{"document.md:3：「:::tabs」没有闭合，块会一直延伸到文末；在块末尾加一行与开块行冒号数相同的 :::。"}, out["warnings"])

	r = mustCall(t, e.s, c, OpUpdate, `{"id":"`+id+`","baseVersion":1,"edits":[{"oldText":":::tab 甲\n一\n:::\n","newText":":::tab 甲\n一\n:::\n:::\n"}]}`)
	out = textObj(t, r)
	assert.EqualValues(t, 2, out["version"])
	assert.NotContains(t, out, "warnings")

	r = mustCall(t, e.s, c, OpUpdate, `{"id":"`+id+`","baseVersion":2,"files":[{"path":"document.md","content":"正文\n\n> 引用\n\n::: details 折叠\n"}]}`)
	out = textObj(t, r)
	assert.EqualValues(t, 3, out["version"])
	assert.Equal(t, []any{"document.md:5：「:::details」没有闭合，块会一直延伸到文末；在块末尾加一行与开块行冒号数相同的 :::。"}, out["warnings"])

	// 页面里的 ::: 文字与文档无关
	r = mustCall(t, e.s, c, OpCreate, `{"title":"页","html":"<p>\n:::note\n</p>"}`)
	assert.NotContains(t, textObj(t, r), "warnings")
}

// check_artifact 对文档做静态检查：不渲染、不写 check_json；其它类型化 artifact 仍然报错。
func TestCheckArtifactDocument(t *testing.T) {
	e := newEnv(t)
	mkThread(t, e.st, "thr_a", "")
	c := threadCaller("thr_a")
	ctx := context.Background()
	r := &domRenderer{}
	withRenderer(e, r)

	doc := mustCall(t, e.s, c, OpCreate, `{"title":"文档","type":"document","files":[{"path":"document.md","content":"# 标题\n\n:::note\n正文\n:::\n"}]}`)
	id := textObj(t, doc)["id"].(string)
	res, err := e.s.agentCheckArtifact(ctx, c, json.RawMessage(`{"id":"`+id+`"}`))
	require.NoError(t, err)
	assert.Equal(t, id+" v1 文档检查：clean，0 处问题", res.Text)
	assert.Equal(t, obj{"op": OpCheck, "id": id, "title": "文档", "kind": KindDocument, "version": 1, "status": design.CheckClean, "issues": 0}, res.Details)

	mustCall(t, e.s, c, OpUpdate, `{"id":"`+id+`","baseVersion":1,"files":[{"path":"document.md","content":"# 标题\n\n::::columns\n:::column\n左\n:::\n"}]}`)
	res, err = e.s.agentCheckArtifact(ctx, c, json.RawMessage(`{"id":"`+id+`","path":"document.md"}`))
	require.NoError(t, err)
	assert.Equal(t, id+" v2 文档检查：issues，1 处问题\n"+
		"document.md:3：「::::columns」没有闭合，块会一直延伸到文末；在块末尾加一行与开块行冒号数相同的 ::::。", res.Text)
	assert.Equal(t, design.CheckIssues, res.Details.(obj)["status"])
	assert.Equal(t, 1, res.Details.(obj)["issues"])
	assert.Empty(t, r.jobs, "文档不跑渲染")
	assert.Nil(t, storedCheck(t, e, id, 2), "文档检查不写 check_json")

	_, err = e.s.agentCheckArtifact(ctx, c, json.RawMessage(`{"id":"`+id+`","path":"images/a.png"}`))
	assert.Equal(t, CodeInvalid, code(err))

	pdf := mkOffice(t, e, TypePDF, pdfBytes())
	_, err = e.s.agentCheckArtifact(ctx, Caller{Scope: ScopeAll}, json.RawMessage(`{"id":"`+pdf.ID+`"}`))
	assert.Equal(t, CodeInvalid, code(err))
	assert.Contains(t, err.Error(), "文档（document）")
}
