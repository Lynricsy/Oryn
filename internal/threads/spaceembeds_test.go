package threads

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/embedref"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// Space 协调者回复里的媒体只来自文件库里本对话可见的文件：协调宿主是共用的沙箱，orbd 上报的快照一概不采信
// （路径写法、符号链接、检查后替换都发生在沙箱里，控制面无从核对）。
func TestSpaceEmbedsOnlyFromVisibleLibraryFiles(t *testing.T) {
	f := newFixture(t, Config{})
	sink := &embedSink{}
	f.s.SetSink(sink)
	orb := f.orb("ready")
	th := f.coordThread(orb, KindSpace, StateIdle)
	lib := &fakeLibrary{sources: map[string]LibrarySource{}}
	f.s.SetLibrary(lib)
	own := "~/library/threads/" + th.id + "/afl_1/图 #1.png"
	body := []byte("\x89PNG\r\n\x1a\n合成图片")
	file := filepath.Join(t.TempDir(), "bytes")
	require.NoError(t, os.WriteFile(file, body, 0o600))
	src := LibrarySource{Path: file, SHA256: fmt.Sprintf("%x", sha256.Sum256(body)), Size: int64(len(body))}
	lib.sources[own] = src

	denied := []string{
		"~/library/threads/T-other/afl_9/secret.png",
		"~/library/threads/" + th.id + "/../T-other/afl_9/secret.png",
		"/home/oryn/library/threads/T-other/afl_9/secret.png",
		"file:///home/oryn/library/threads/T-other/afl_9/secret.png",
		"file:///home/oryn/library/threads/T%2Dother/afl_9/secret.png",
		"~/library/THREADS/T-other/afl_9/secret.png",
		"link.png", // 工作目录里指向别处的符号链接
	}
	text := "![自己的](<" + own + ">)"
	// orbd 给本对话的文件报了别的字节：以文件库的为准
	reported := []apigen.LinkCtlEntryEmbed{{Line: 0, Target: own, Sha256: shaOf('b'), Size: 1, Mime: "image/png"}}
	for _, d := range denied {
		text += " ![x](" + d + ")"
		reported = append(reported, apigen.LinkCtlEntryEmbed{Line: 0, Target: d, Sha256: shaOf('b'), Size: 1, Mime: "image/png"})
	}
	line := embedMsg("a1", "", "assistant", text)
	want := []apigen.EntryEmbed{{Target: own, Sha256: src.SHA256, Size: src.Size, Mime: "image/png"}}
	check := func(want []apigen.EntryEmbed) {
		t.Helper()
		page, err := f.s.Entries(f.ctx, th.id, 0, 0)
		require.NoError(t, err)
		require.Len(t, page.Entries, 1)
		assert.Equal(t, want, page.Entries[0].Embeds, "REST 分页")
		before, err := f.s.EntriesBefore(f.ctx, th.id, 1<<40, 0)
		require.NoError(t, err)
		require.Len(t, before.Entries, 1)
		assert.Equal(t, want, before.Entries[0].Embeds, "向前翻页")
		rng, err := f.s.EntriesRange(f.ctx, th.id, 0, 1<<40, 10)
		require.NoError(t, err)
		require.Len(t, rng, 1)
		assert.Equal(t, want, rng[0].Embeds, "WS 补发")
	}

	f.appendEmbeds(th, orb, 0, reported, line)
	assert.Equal(t, want, sink.take()["a1"].Embeds, "实时推送")
	check(want)
	orbs, err := f.st.Q.ListBlobRefOrbs(f.ctx, shaOf('b'))
	require.NoError(t, err)
	assert.Empty(t, orbs, "上报的 sha 不登记，也就不会从协调宿主拉取")
	_, p, err := f.s.Blob(f.ctx, src.SHA256)
	require.NoError(t, err)
	got, err := os.ReadFile(p)
	require.NoError(t, err)
	assert.Equal(t, body, got, "快照的字节来自文件库")

	// 会话文件重发（分支切换、协调宿主重连后都走它）同样不采信上报
	raw, _ := json.Marshal(apigen.LinkCtlEntriesResetParams{ThreadID: th.id, File: "main.jsonl"})
	f.s.onReset(f.ctx, orb, raw)
	f.appendEmbeds(th, orb, 0, reported, embedMsg("a1", "", "assistant", text+" 改写过"))
	assert.Equal(t, want, sink.take()["a1"].Embeds)
	check(want)

	// 本规则之前入库的快照：越界的、与库文件字节对不上的都不再给出
	for _, d := range denied {
		_, err := f.st.Q.InsertEntryEmbed(f.ctx, db.InsertEntryEmbedParams{ThreadID: th.id, EntryID: "a1", Target: d, Sha256: shaOf('c'), Size: 1, Mime: "image/png"})
		require.NoError(t, err)
	}
	check(want)
	lib.sources[own] = LibrarySource{Path: file, SHA256: shaOf('d'), Size: src.Size}
	check(nil)
	// 文件被删除或收回共享之后，历史消息里也不再显示
	delete(lib.sources, own)
	check(nil)
}

// 协调者用普通链接发文件库里的任意文件；类型按扩展名定，与主线发言一致；别的对话的文件用链接写也不行。
func TestSpaceEmbedsAnyLibraryFile(t *testing.T) {
	f := newFixture(t, Config{})
	sink := &embedSink{}
	f.s.SetSink(sink)
	orb := f.orb("ready")
	th := f.coordThread(orb, KindSpace, StateIdle)
	lib := &fakeLibrary{sources: map[string]LibrarySource{}}
	f.s.SetLibrary(lib)
	dir, text := t.TempDir(), ""
	want := []apigen.EntryEmbed{}
	for i, c := range []struct{ name, body, mime string }{
		{"报告 #1.pdf", "%PDF-1.7", "application/octet-stream"},
		{"page.html", "<!doctype html><script>1</script>", "application/octet-stream"},
		{"clip.webm", "\x1a\x45\xdf\xa3clip", "video/webm"},
	} {
		file := filepath.Join(dir, fmt.Sprint(i))
		require.NoError(t, os.WriteFile(file, []byte(c.body), 0o600))
		target := fmt.Sprintf("~/library/shared/afl_%d/%s", i, c.name)
		src := LibrarySource{Path: file, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(c.body))), Size: int64(len(c.body))}
		lib.sources[target] = src
		text += embedref.Link(c.name, target) + "\n\n"
		want = append(want, apigen.EntryEmbed{Target: target, Sha256: src.SHA256, Size: src.Size, Mime: c.mime})
	}
	text += "[别人的](~/library/threads/T-other/afl_9/x.pdf) [网页](https://example.com/a.pdf)"
	f.appendEmbeds(th, orb, 0, nil, embedMsg("a1", "", "assistant", text))
	assert.Equal(t, want, sink.take()["a1"].Embeds)
	page, err := f.s.Entries(f.ctx, th.id, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, want, page.Entries[0].Embeds)
	// 文件删除之后不再给出
	delete(lib.sources, want[0].Target)
	page, err = f.s.Entries(f.ctx, th.id, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, want[1:], page.Entries[0].Embeds)
}

// 没有接文件库时 Space 的回复不带任何快照；其它线程照旧采信上报。
func TestSpaceEmbedsWithoutLibrary(t *testing.T) {
	f := newFixture(t, Config{})
	sink := &embedSink{}
	f.s.SetSink(sink)
	orb := f.orb("ready")
	line := embedMsg("a1", "", "assistant", "![x](~/a.png)")
	reported := []apigen.LinkCtlEntryEmbed{{Line: 0, Target: "~/a.png", Sha256: shaOf('a'), Size: 1, Mime: "image/png"}}
	for kind, want := range map[string]int{KindSpace: 0, KindAssistant: 1, KindWork: 1} {
		th := f.coordThread(orb, kind, StateIdle)
		f.appendEmbeds(th, orb, 0, reported, line)
		assert.Len(t, sink.take()["a1"].Embeds, want, kind)
		page, err := f.s.Entries(f.ctx, th.id, 0, 0)
		require.NoError(t, err)
		assert.Len(t, page.Entries[0].Embeds, want, kind)
	}
}

// 两种研究员读不到协调宿主上的文件，回复里的媒体同样只来自本对话可见的库文件；之前入库的越界快照也不再给出。
func TestResearcherEmbedsOnlyFromVisibleLibraryFiles(t *testing.T) {
	f := newFixture(t, Config{})
	sink := &embedSink{}
	f.s.SetSink(sink)
	orb := f.orb("ready")
	body := []byte("合成图片")
	file := filepath.Join(t.TempDir(), "bytes")
	require.NoError(t, os.WriteFile(file, body, 0o600))
	src := LibrarySource{Path: file, SHA256: fmt.Sprintf("%x", sha256.Sum256(body)), Size: int64(len(body))}
	const shared, foreign = "~/library/shared/afl_1/a.png", "~/library/threads/T-other/afl_9/secret.png"
	f.s.SetLibrary(&fakeLibrary{sources: map[string]LibrarySource{shared: src}})
	reported := []apigen.LinkCtlEntryEmbed{{Line: 0, Target: foreign, Sha256: shaOf('b'), Size: 1, Mime: "image/png"}}
	want := []apigen.EntryEmbed{{Target: shared, Sha256: src.SHA256, Size: src.Size, Mime: "image/png"}}
	for _, role := range []string{"web", "private"} {
		out, err := f.s.CreateCoordinator(f.ctx, CoordinatorParams{Kind: KindAssistant, OrbID: orb, Hidden: true, Research: role})
		require.NoError(t, err)
		th, err := f.s.get(f.ctx, out.ID)
		require.NoError(t, err)
		f.appendEmbeds(th, orb, 0, reported, embedMsg("a1", "", "assistant", "![共享]("+shared+") ![别的]("+foreign+")"))
		assert.Equal(t, want, sink.take()["a1"].Embeds, role)
		_, err = f.st.Q.InsertEntryEmbed(f.ctx, db.InsertEntryEmbedParams{ThreadID: th.id, EntryID: "a1", Target: foreign, Sha256: shaOf('b'), Size: 1, Mime: "image/png"})
		require.NoError(t, err)
		page, err := f.s.Entries(f.ctx, th.id, 0, 0)
		require.NoError(t, err)
		require.Len(t, page.Entries, 1)
		assert.Equal(t, want, page.Entries[0].Embeds, role)
	}
}
