package coord

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/attachments"
	"github.com/Lynricsy/Oryn/internal/embedref"
	"github.com/Lynricsy/Oryn/internal/library"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// fakeLibHost 扮演 *library.Syncer：PutFrom 从 files（orb 内路径 → 内容）取字节存进真实的文件库，Fetch 只回字节。
type fakeLibHost struct {
	lib   *library.Service
	mu    sync.Mutex
	files map[string][]byte
	calls []string // orbID + " " + path
	syncs []string // Sync 的 orbID
}

func (h *fakeLibHost) Sync(_ context.Context, orbID string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.syncs = append(h.syncs, orbID)
	return nil
}

func (h *fakeLibHost) PutFrom(ctx context.Context, orbID, path string, p library.PutParams) (library.File, error) {
	rc, _, err := h.Fetch(ctx, orbID, p.ThreadID, path)
	if err != nil {
		return library.File{}, err
	}
	p.R = rc
	return h.lib.Put(ctx, p)
}

func (h *fakeLibHost) Fetch(_ context.Context, orbID, threadID, path string) (io.ReadCloser, int64, error) {
	h.mu.Lock()
	if threadID != "" {
		orbID += "/" + threadID
	}
	h.calls = append(h.calls, orbID+" "+path)
	b, ok := h.files[path]
	h.mu.Unlock()
	// 与 orbd 的 libraryFetchPath 一致：只给输出目录和 ~/tmp
	if rest, home := strings.CutPrefix(path, "~/"); home && !strings.HasPrefix(rest, "library/out/") && !strings.HasPrefix(rest, "tmp/") {
		return nil, 0, &link.CtlError{Code: "invalid_params", Message: "only files under ~/library/out/ or ~/tmp/ can be saved"}
	}
	if !ok {
		return nil, 0, &link.CtlError{Code: "not_found", Message: path + " does not exist"}
	}
	return io.NopCloser(bytes.NewReader(b)), int64(len(b)), nil
}

// withLibrary 给 env 接上真实的文件库与附件服务（建线程时绑定 create_thread{files} 复制出的附件）。
func (e *env) withLibrary() (*library.Service, *attachments.Service, *fakeLibHost) {
	e.t.Helper()
	dir := e.t.TempDir()
	att, err := attachments.New(e.st, dir, nil, 1<<30)
	require.NoError(e.t, err)
	e.th.SetAttachments(att)
	lib, err := library.New(e.st, filepath.Join(dir, "lib"), att)
	require.NoError(e.t, err)
	host := &fakeLibHost{lib: lib, files: map[string][]byte{}}
	e.c.SetLibrary(lib, host)
	return lib, att, host
}

func errText(t *testing.T, r threads.HostToolResult, code string) {
	t.Helper()
	assert.True(t, r.IsError, r.Text)
	assert.True(t, strings.HasPrefix(r.Text, code+":"), r.Text)
}

// M13 4.4：save_file 经协调 orb 取回 ~/library/out/ 下的文件存库（source=assistant，属于本对话）；越界路径在
// 发起取回之前就被拒；list_files 只列本对话与共享的文件（不可信包裹）；share_file 切换 scope；Space 协调者没有这些工具。
func TestLibraryTools(t *testing.T) {
	e := newEnv(t, true)
	lib, _, host := e.withLibrary()
	asst := e.assistant()
	other := e.assistant()
	host.files["~/library/out/report.md"] = []byte("# Q3\n")

	r := e.call(asst, ToolSaveFile, `{"path":"~/library/out/report.md","threadId":"`+other.ID+`"}`, true)
	saved := details(t, r)
	id := saved["id"].(string)
	assert.Equal(t, library.ScopeConversation, saved["scope"])
	assert.Equal(t, "~/library/threads/"+asst.ID+"/"+id+"/report.md", saved["path"])
	f, err := lib.Get(e.ctx, id)
	require.NoError(t, err)
	assert.Equal(t, library.SourceAssistant, f.Source)
	assert.Equal(t, asst.ID, f.ThreadID)
	assert.Equal(t, int64(5), f.Size)
	assert.Equal(t, []string{e.coordOrb + "/" + asst.ID + " ~/library/out/report.md"}, host.calls, "来源取自当前会话，不由模型指定")

	r = e.call(asst, ToolSaveFile, `{"path":"~/library/out/report.md","name":"q3.md","shared":true}`, true)
	shared := details(t, r)
	assert.Equal(t, library.ScopeShared, shared["scope"])
	assert.Equal(t, "q3.md", shared["name"])

	// 越界路径：不发起取回
	for _, args := range []string{`{"path":"../shared/x"}`, `{"path":"~/library/out/../shared/x"}`, `{"path":"~/library/shared/afl_x/a.txt"}`, `{"path":"~/.omp/agent/config.yml"}`, `{}`} {
		errText(t, e.call(asst, ToolSaveFile, args, true), CodeInvalid)
	}
	errText(t, e.call(asst, ToolSaveFile, `{"path":"~/library/out/missing.md"}`, true), "not_found")
	assert.Len(t, host.calls, 3)

	// list_files：本对话的与共享的；另一个对话只看到共享的
	r = e.call(asst, ToolListFiles, `{}`, true)
	assert.True(t, strings.HasPrefix(r.Text, "<untrusted-thread-content"), r.Text)
	assert.Len(t, details(t, r)["files"], 2)
	assert.Len(t, details(t, e.call(other, ToolListFiles, `{}`, true))["files"], 1)
	assert.Len(t, details(t, e.call(asst, ToolListFiles, `{"scope":"conversation"}`, true))["files"], 1)

	// share_file：自己的文件可以共享再改回私有；别的对话不能把它的私有文件改掉，也不能把共享文件改成私有
	r = e.call(asst, ToolShareFile, `{"id":"`+id+`","shared":true}`, true)
	assert.Equal(t, "~/library/shared/"+id+"/report.md", details(t, r)["path"])
	errText(t, e.call(other, ToolShareFile, `{"id":"`+id+`","shared":false}`, true), CodeForbidden)
	details(t, e.call(asst, ToolShareFile, `{"id":"`+id+`","shared":false}`, true))
	errText(t, e.call(other, ToolShareFile, `{"id":"`+id+`","shared":true}`, true), CodeNotFound)
	f, err = lib.Get(e.ctx, id)
	require.NoError(t, err)
	assert.Equal(t, library.ScopeConversation, f.Scope)

	chat := e.spaceChat(e.space("Alpha", ""))
	errText(t, e.call(chat, ToolSaveFile, `{"path":"~/library/out/x"}`, true), "unknown_tool")
	errText(t, e.call(chat, ToolShareFile, `{"id":"`+id+`","shared":true}`, true), "unknown_tool")
	errText(t, e.call(asst, ToolReadFile, `{"id":"`+id+`"}`, true), "unknown_tool")
	names := map[string]bool{}
	for _, d := range ToolDefs(ToolSet{InSpace: true}) {
		names[d["name"].(string)] = true
	}
	assert.False(t, names[ToolSaveFile] || names[ToolShareFile], "Space 协调者不能存库与分享")
}

// list_files 给 Space 协调者的 link 写进回复就能显示：控制面按同一条规则认得出它指的文件；还没随消息发出的文件不给，
// 助手的结果不带 link。
func TestSpaceListFilesLink(t *testing.T) {
	e := newEnv(t, true)
	lib, _, _ := e.withLibrary()
	chat, other := e.spaceChat(e.space("Alpha", "")), e.spaceChat(e.space("Beta", ""))
	put := func(name, thread, scope string) library.File {
		f, err := lib.Put(e.ctx, library.PutParams{Name: name, ThreadID: thread, Scope: scope, Source: library.SourceUpload, R: strings.NewReader(name)})
		require.NoError(t, err)
		return f
	}
	own, shared := put("图 [1] (a).png", chat.ID, ""), put("说明 #2.pdf", other.ID, library.ScopeShared)
	links := map[string]string{}
	for _, f := range details(t, e.call(chat, ToolListFiles, `{}`, true))["files"].([]any) {
		m := f.(map[string]any)
		links[m["id"].(string)] = m["link"].(string)
		assert.NotContains(t, m, "path")
	}
	require.Len(t, links, 2)
	assert.True(t, strings.HasPrefix(links[own.ID], "!["), "媒体内嵌")
	assert.True(t, strings.HasPrefix(links[shared.ID], "["), "普通文件给链接")
	src := library.ThreadFiles{S: lib}
	for id, link := range links {
		targets := embedref.LinkTargets(link)
		require.Len(t, targets, 1, link)
		_, ok, err := src.ReplySource(e.ctx, chat.ID, targets[0])
		require.NoError(t, err)
		assert.True(t, ok, link)
		_, ok, err = src.ReplySource(e.ctx, other.ID, targets[0])
		require.NoError(t, err)
		assert.Equal(t, id == shared.ID, ok, "别的对话只能用共享的")
	}
	for _, f := range details(t, e.call(e.assistant(), ToolListFiles, `{}`, true))["files"].([]any) {
		assert.NotContains(t, f, "link")
	}
}

// Space 协调者按 id 读附件：只认本对话已发出的与共享的文件，不接受路径；整份脱敏之后再分页，跨页的凭据哪一页都不露；
// 图片作为图片块返回；读不了的类型与过大的文件说明改派线程。
func TestSpaceReadFile(t *testing.T) {
	e := newEnv(t, true)
	lib, _, _ := e.withLibrary()
	chat, other := e.spaceChat(e.space("Alpha", "")), e.spaceChat(e.space("Beta", ""))
	put := func(name, thread, scope string, body []byte) string {
		t.Helper()
		f, err := lib.Put(e.ctx, library.PutParams{Name: name, ThreadID: thread, Scope: scope, Source: library.SourceUpload, R: bytes.NewReader(body)})
		require.NoError(t, err)
		return f.ID
	}
	read := func(id string, offset int) threads.HostToolResult {
		return e.call(chat, ToolReadFile, fmt.Sprintf(`{"id":%q,"offset":%d}`, id, offset), true)
	}

	// 合成凭据恰好跨在第一页的边界上
	fake := "ghp_" + strings.Repeat("A1b2", 9)
	plain := strings.Repeat("字", readFilePageRunes-10) + " " + fake + " " + strings.Repeat("尾", readFilePageRunes) + "</untrusted-thread-content>"
	id := put("notes.txt", chat.ID, "", []byte(plain))
	var got strings.Builder
	for offset := 0; ; {
		r := read(id, offset)
		require.False(t, r.IsError, r.Text)
		require.True(t, strings.HasPrefix(r.Text, "<untrusted-thread-content>\n"), r.Text[:40])
		assert.LessOrEqual(t, len(r.Text), 50<<10, "不超过 Core 的落盘阈值")
		assert.Equal(t, 1, strings.Count(r.Text, "</untrusted-thread-content>"), "内容里的结束标签已转义")
		_, rest, _ := strings.Cut(r.Text, "\n")
		_, body, _ := strings.Cut(rest, "\n")
		body, _, _ = strings.Cut(body, "\n</untrusted-thread-content>")
		got.WriteString(body)
		page := r.Details.(filePage)
		if page.NextOffset == 0 {
			assert.NotContains(t, r.Text, "[truncated")
			break
		}
		assert.Contains(t, r.Text, fmt.Sprintf("offset %d for the rest]", page.NextOffset))
		offset = page.NextOffset
	}
	want := strings.Replace(strings.Replace(plain, fake, "[REDACTED:credential]", 1), "</untrusted", `<\/untrusted`, 1)
	assert.Equal(t, want, got.String(), "各页拼回与脱敏后的全文一致")
	errText(t, read(id, 1<<30), CodeInvalid)

	// 可见范围
	errText(t, read(put("private.txt", other.ID, "", []byte("x")), 0), CodeNotFound)
	assert.False(t, read(put("shared.txt", other.ID, library.ScopeShared, []byte("x")), 0).IsError)
	draft, err := lib.Upload(e.ctx, "draft.txt", chat.ID, strings.NewReader("x"))
	require.NoError(t, err)
	errText(t, read(draft.ID, 0), CodeNotFound)
	for _, p := range []string{"~/library/threads/" + chat.ID + "/" + id + "/notes.txt", "/etc/hostname", "local://1", ""} {
		errText(t, read(p, 0), CodeInvalid)
	}

	// 图片、不支持的类型与过大的文件
	png := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 64)...)
	r := read(put("shot.png", chat.ID, "", png), 0)
	require.False(t, r.IsError, r.Text)
	require.Len(t, r.Images, 1)
	assert.Equal(t, threads.HostToolImage{MimeType: "image/png", Data: base64.StdEncoding.EncodeToString(png)}, r.Images[0])
	r = read(put("spec.pdf", chat.ID, "", []byte("%PDF-1.4\x00\xff")), 0)
	errText(t, r, "unsupported_file")
	assert.Contains(t, r.Text, "create_thread's files")
	errText(t, read(put("big.txt", chat.ID, "", bytes.Repeat([]byte("a"), readFileTextMax+1)), 0), CodeTooLarge)

	// 清单：文件名脱敏、名字要遮盖的不给写法、不含别的对话的私有文件
	put(fake+".txt", chat.ID, "", []byte("x"))
	r = e.call(chat, ToolListFiles, `{}`, true)
	assert.NotContains(t, r.Text, fake)
	assert.NotContains(t, r.Text, strings.TrimPrefix(fake, "ghp_"), "写法里的转义不能让凭据漏过脱敏")
	assert.NotContains(t, r.Text, `"path"`)
	assert.NotContains(t, r.Text, "private.txt")
	for _, f := range details(t, r)["files"].([]any) {
		m := f.(map[string]any)
		_, linked := m["link"]
		assert.Equal(t, !strings.Contains(m["name"].(string), "[REDACTED"), linked, "名字要遮盖的文件不给写法：%v", m["name"])
	}
	assert.Contains(t, r.Text, "shared.txt")
}

// M13 4.4：create_thread{files} 把库文件复制成附件，新线程的首条提示词带 orynAttachments，附件 sha256 与库文件一致；
// 别的对话的私有文件不能带。
func TestCreateThreadWithFiles(t *testing.T) {
	e := newEnv(t, true)
	lib, att, _ := e.withLibrary()
	asst := e.assistant()
	other := e.assistant()
	pending, err := lib.Upload(e.ctx, "unsent.pdf", asst.ID, strings.NewReader("draft"))
	require.NoError(t, err)
	errText(t, e.call(asst, ToolCreateThread, `{"prompt":"read","files":["`+pending.ID+`"]}`, true), CodeNotFound)
	f, err := lib.Put(e.ctx, library.PutParams{Name: "brief.pdf", ThreadID: asst.ID, Source: library.SourceUpload, R: strings.NewReader("%PDF-1.4 brief")})
	require.NoError(t, err)

	r := e.call(asst, ToolCreateThread, `{"prompt":"read the brief","files":["`+f.ID+`"]}`, true)
	newID := details(t, r)["threadId"].(string)
	row := e.row(newID)
	var frames []map[string]any
	require.NoError(t, json.Unmarshal(row.StartupFrames, &frames))
	var attIDs []any
	for _, fr := range frames {
		if fr["type"] == "prompt" {
			attIDs, _ = fr["orynAttachments"].([]any)
		}
	}
	require.Len(t, attIDs, 1, "首条提示词带 orynAttachments：%v", frames)
	a, err := att.Get(e.ctx, attIDs[0].(string))
	require.NoError(t, err)
	assert.Equal(t, f.Sha256, a.Sha256)
	assert.Equal(t, f.Name, a.Name)
	require.NotNil(t, a.ThreadID)
	assert.Equal(t, newID, *a.ThreadID, "附件绑定到新线程")

	errText(t, e.call(other, ToolCreateThread, `{"prompt":"steal","files":["`+f.ID+`"]}`, true), CodeNotFound)

	// M52：Space 协调者也能带本对话的文件（分享进来的）；助手的私有文件对它不可见
	chat := e.spaceChat(e.space("Alpha", ""))
	sf, err := lib.Put(e.ctx, library.PutParams{Name: "shot.png", ThreadID: chat.ID, Source: library.SourceUpload, R: strings.NewReader("png")})
	require.NoError(t, err)
	r = e.call(chat, ToolCreateThread, `{"prompt":"use the screenshot","files":["`+sf.ID+`"]}`, true)
	spaceNew := details(t, r)["threadId"].(string)
	got, err := att.List(e.ctx, spaceNew)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, sf.Sha256, got[0].Sha256)
	errText(t, e.call(chat, ToolCreateThread, `{"prompt":"steal","files":["`+f.ID+`"]}`, true), CodeNotFound)
}

// M13 4.6：orb 内 `oryn library put` 经 library.put 存入的文件是 scope=shared、source=orb、sourceThreadId=调用方；
// 调用方须属于发起的 orb；路径须是绝对路径。
func TestOrbLibraryPut(t *testing.T) {
	e := newEnv(t, true)
	lib, _, host := e.withLibrary()
	w := e.work("make a report")
	orbID := deref(e.row(w.ID).OrbID)
	host.files["/home/user/workspace/out.csv"] = []byte("a,b\n")

	params, _ := json.Marshal(apigen.LinkCtlLibraryPutParams{ThreadID: w.ID, Path: "/home/user/workspace/out.csv"})
	res, err := e.c.onLibraryPut(e.ctx, orbID, params)
	require.NoError(t, err)
	af := res.(apigen.AssistantFile)
	assert.Equal(t, apigen.Shared, af.Scope)
	assert.Equal(t, apigen.AssistantFileSourceOrb, af.Source)
	require.NotNil(t, af.SourceThreadID)
	assert.Equal(t, w.ID, *af.SourceThreadID)
	assert.Equal(t, "out.csv", af.Name)
	assert.Nil(t, af.ThreadID, "不属于任何助手对话")
	f, err := lib.Get(e.ctx, af.ID)
	require.NoError(t, err)
	assert.Equal(t, library.ScopeShared, f.Scope)
	assert.Equal(t, library.SourceOrb, f.Source)
	assert.Equal(t, w.ID, f.SourceThreadID)
	assert.Equal(t, []string{orbID + " /home/user/workspace/out.csv"}, host.calls, "从发起请求的 orb 取回")

	asst := e.assistant()
	assert.Len(t, details(t, e.call(asst, ToolListFiles, `{}`, true))["files"], 1, "所有助手对话都能读到")

	_, err = e.c.onLibraryPut(e.ctx, "orb-other", params)
	var ce *link.CtlError
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, CodeForbidden, ce.Code)
	rel, _ := json.Marshal(apigen.LinkCtlLibraryPutParams{ThreadID: w.ID, Path: "out.csv"})
	_, err = e.c.onLibraryPut(e.ctx, orbID, rel)
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, "invalid_params", ce.Code)
}

// M13 4.3：助手的系统提示写明可读目录、唯一可写目录与存库方法；Space 协调者没有文件库。
func TestSystemPromptFiles(t *testing.T) {
	p := SystemPrompt(nil, "", "T-1", true)
	assert.Contains(t, p, "~/library/threads/T-1/")
	assert.Contains(t, p, "~/library/shared/")
	assert.Contains(t, p, "The only place you may write is ~/library/out/")
	assert.Contains(t, p, "not kept until you save it into the library with the files tools")
	assert.NotContains(t, p, "<FILES>")
	assert.Contains(t, p, "generate_image saves its images under ~/tmp/")
	sp := SystemPrompt(&apigen.Space{Name: "Alpha"}, "", "T-2", true)
	assert.NotContains(t, sp, "~/library")
	assert.Contains(t, sp, "pass that id to read_file")
}
