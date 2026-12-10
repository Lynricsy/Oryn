package orbdrt

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// askImgEnv 建一个 $HOME 与 $HOME 之外的目录，返回 Runtime、会话目录与外部目录。
func askImgEnv(t *testing.T) (*Runtime, string, string) {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	outside := filepath.Join(root, "tmp")
	require.NoError(t, os.MkdirAll(home, 0o755))
	require.NoError(t, os.MkdirAll(outside, 0o755))
	return &Runtime{home: home}, filepath.Join(home, ".oryn", "threads", "T1"), outside
}

func writeAskFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

var askImgRewritten = regexp.MustCompile(`src="~/\.oryn/threads/T1/ask-img/([0-9a-f]{64}\.[a-z]+)"`)

func TestRewriteAskImages(t *testing.T) {
	r, session, outside := askImgEnv(t)
	writeAskFile(t, filepath.Join(outside, "shot.png"), "PNGDATA")
	writeAskFile(t, filepath.Join(outside, "work", "rel.svg"), "<svg/>")
	writeAskFile(t, filepath.Join(outside, "notes.txt"), "secret")
	writeAskFile(t, filepath.Join(r.home, "in.png"), "HOME")

	doc := `<form>` +
		`<img alt="a" src="` + filepath.Join(outside, "shot.png") + `">` +
		`<img src='rel.svg' alt="b">` +
		`<img src=file://` + filepath.Join(outside, "shot.png") + ` alt="c">` +
		`<img src="` + filepath.Join(r.home, "in.png") + `" alt="d">` +
		`<img src="~/in.png" alt="e">` +
		`<img src="https://example.com/x.png" alt="f">` +
		`<img src="data:image/png;base64,AAAA" alt="g">` +
		`<img src="` + filepath.Join(outside, "notes.txt") + `" alt="h">` +
		`<img data-src="` + filepath.Join(outside, "shot.png") + `" alt="i">` +
		`<img src="` + filepath.Join(outside, "missing.png") + `" alt="j">` +
		`</form>`

	out, changed := r.rewriteAskImages(doc, filepath.Join(outside, "work"), session)
	require.True(t, changed)

	got := askImgRewritten.FindAllStringSubmatch(out, -1)
	require.Len(t, got, 3, out) // a、b、c 被改写
	// a 与 c 是同一个文件：内容寻址，同名
	assert.Equal(t, got[0][1], got[2][1])
	for _, g := range got {
		_, err := os.Stat(filepath.Join(session, askImgDir, g[1]))
		require.NoError(t, err)
	}
	b, err := os.ReadFile(filepath.Join(session, askImgDir, got[0][1]))
	require.NoError(t, err)
	assert.Equal(t, "PNGDATA", string(b))
	b, err = os.ReadFile(filepath.Join(session, askImgDir, got[1][1]))
	require.NoError(t, err)
	assert.Equal(t, "<svg/>", string(b))

	// 其余保持原样：$HOME 内、外链、data:、非图片扩展名、data-src、不存在的文件
	for _, keep := range []string{
		`src="` + filepath.Join(r.home, "in.png") + `"`,
		`src="~/in.png"`,
		`src="https://example.com/x.png"`,
		`src="data:image/png;base64,AAAA"`,
		`src="` + filepath.Join(outside, "notes.txt") + `"`,
		`data-src="` + filepath.Join(outside, "shot.png") + `"`,
		`src="` + filepath.Join(outside, "missing.png") + `"`,
	} {
		assert.Contains(t, out, keep)
	}
	assert.Contains(t, out, `alt="a"`)
}

func TestRewriteAskImagesNoLocalImages(t *testing.T) {
	r, session, _ := askImgEnv(t)
	doc := `<form><img src="https://example.com/x.png"><p>no image</p></form>`
	out, changed := r.rewriteAskImages(doc, "", session)
	assert.False(t, changed)
	assert.Equal(t, doc, out)
	_, err := os.Stat(filepath.Join(session, askImgDir))
	assert.True(t, os.IsNotExist(err), "没有要复制的图片时不建目录")
}

// 属性值、注释、textarea 里出现的 src= / <img 不改写；file://localhost 是本机，其它主机不是；只换 src 的值，其余原文逐字节不变。
func TestRewriteAskImagesOnlyRealSrc(t *testing.T) {
	r, session, outside := askImgEnv(t)
	shot := filepath.Join(outside, "shot.png")
	writeAskFile(t, shot, "PNGDATA")
	doc := `<form>` +
		`<img alt="see src=` + shot + ` > here" title='src="` + shot + `"' src="` + shot + `">` +
		`<!-- <img src="` + shot + `"> -->` +
		`<textarea name="t"><img src="` + shot + `"></textarea>` +
		`<IMG SRC=file://localhost` + shot + ` ALT=up>` +
		`<img src="file://elsewhere` + shot + `" alt="remote">` +
		`<img alt=x src = '` + shot + `' />` +
		`</form>`

	out, changed := r.rewriteAskImages(doc, "", session)
	require.True(t, changed)
	val := regexp.MustCompile(`"~/\.oryn/threads/T1/ask-img/[0-9a-f]{64}\.png"`)
	got := val.FindAllString(out, -1)
	require.Len(t, got, 3, out)
	newVal := got[0]
	want := `<form>` +
		`<img alt="see src=` + shot + ` > here" title='src="` + shot + `"' src=` + newVal + `>` +
		`<!-- <img src="` + shot + `"> -->` +
		`<textarea name="t"><img src="` + shot + `"></textarea>` +
		`<IMG SRC=` + newVal + ` ALT=up>` +
		`<img src="file://elsewhere` + shot + `" alt="remote">` +
		`<img alt=x src = ` + newVal + ` />` +
		`</form>`
	assert.Equal(t, want, out)
}

// 每种白名单扩展名都会复制；恰好等于上限的复制，超过上限的保持原样。
func TestRewriteAskImagesFormatsAndLimit(t *testing.T) {
	r, session, outside := askImgEnv(t)
	for ext := range askImgExts {
		p := filepath.Join(outside, "img"+ext)
		writeAskFile(t, p, "DATA"+ext)
		out, changed := r.rewriteAskImages(`<img src="`+p+`">`, "", session)
		assert.True(t, changed, ext)
		assert.Regexp(t, `ask-img/[0-9a-f]{64}\`+ext+`"`, out, ext)
	}
	for _, tc := range []struct {
		size int64
		copy bool
	}{{1 << 10, true}, {askImgMaxBytes, true}, {askImgMaxBytes + 1, false}} {
		p := filepath.Join(outside, "big.png")
		f, err := os.Create(p)
		require.NoError(t, err)
		require.NoError(t, f.Truncate(tc.size))
		require.NoError(t, f.Close())
		_, changed := r.rewriteAskImages(`<img src="`+p+`">`, "", session)
		assert.Equal(t, tc.copy, changed, "size %d", tc.size)
	}
}

// FIFO（以 .png 结尾）不能让 omp 输出的读取循环阻塞：直接跳过。
func TestRewriteAskImagesSkipsFIFO(t *testing.T) {
	r, session, outside := askImgEnv(t)
	p := filepath.Join(outside, "pipe.png")
	require.NoError(t, syscall.Mkfifo(p, 0o644))
	doc := `<img src="` + p + `">`
	done := make(chan bool, 1)
	go func() {
		_, changed := r.rewriteAskImages(doc, "", session)
		done <- changed
	}()
	select {
	case changed := <-done:
		assert.False(t, changed)
	case <-time.After(5 * time.Second):
		t.Fatal("FIFO 阻塞了改写")
	}
}

func TestLocalizeAskImagesFrame(t *testing.T) {
	r, session, outside := askImgEnv(t)
	writeAskFile(t, filepath.Join(outside, "shot.png"), "PNGDATA")
	th := &thread{r: r, id: "T1", dir: session}
	html := `<form><img src="` + filepath.Join(outside, "shot.png") + `" alt="x & y"><input name="v"></form>`
	frame, err := json.Marshal(map[string]any{"type": "extension_ui_request", "id": "q1", "method": "form", "html": html, "timeout": 30})
	require.NoError(t, err)

	out := th.localizeAskImages(frame)
	var m map[string]any
	require.NoError(t, json.Unmarshal(out, &m))
	assert.Equal(t, "q1", m["id"])
	assert.Equal(t, "form", m["method"])
	assert.EqualValues(t, 30, m["timeout"])
	assert.Regexp(t, askImgRewritten, m["html"])
	assert.Contains(t, m["html"], `alt="x & y"`)
	assert.Contains(t, string(out), "<form>", "HTML 不转义成 \\u003c")

	// 非 form 帧、sections 形态原样返回
	sel := []byte(`{"type":"extension_ui_request","id":"s1","method":"select","title":"/tmp/a.png"}`)
	assert.Equal(t, sel, th.localizeAskImages(sel))

	// runner 形态不改写
	th.r = &Runtime{home: r.home, runner: &runnerState{}}
	assert.Equal(t, frame, th.localizeAskImages(frame))
}

// 端到端：fakeomp 发出带 $HOME 之外图片的 form html 帧，经 orbd 转给控制面的帧已改写为线程会话目录下的副本。
func TestAgentFormFrameLocalizesImages(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	outside := t.TempDir()
	img := filepath.Join(outside, "shot.png")
	writeAskFile(t, img, "PNGDATA")
	frame, err := json.Marshal(map[string]any{
		"type": "extension_ui_request", "id": "q1", "method": "form",
		"html": `<form><img src="` + img + `" alt="s"><input name="v"></form>`,
	})
	require.NoError(t, err)
	script := filepath.Join(t.TempDir(), "form.jsonl")
	require.NoError(t, os.WriteFile(script, []byte(`{"emit":`+string(frame)+"}\n"+`{"sleep":600000}`+"\n"), 0o644))
	startAgent(t, cp, thread1, map[string]string{"FAKEOMP_SCRIPT": script})
	st := waitAgentStream(t, cp)
	cp.waitNotif(t, 0, "agent.status", statusIs(thread1, "ready"))
	fr := readFrames(st)
	sendCmd(t, st, `{"id":"c1","type":"prompt","message":"go"}`)
	got := fr.until(t, "extension_ui_request")

	var m struct {
		HTML string `json:"html"`
	}
	require.NoError(t, json.Unmarshal(got[len(got)-1], &m))
	re := regexp.MustCompile(`src="~/(\.oryn/threads/` + regexp.QuoteMeta(thread1) + `/ask-img/[0-9a-f]{64}\.png)"`)
	sub := re.FindStringSubmatch(m.HTML)
	require.NotNil(t, sub, m.HTML)
	b, err := os.ReadFile(filepath.Join(rt.home, sub[1]))
	require.NoError(t, err)
	assert.Equal(t, "PNGDATA", string(b))
}
