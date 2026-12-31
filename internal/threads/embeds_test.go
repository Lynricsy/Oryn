package threads

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/videoposter"
)

// embedSink 记下推送的条目（含 embeds）。
type embedSink struct {
	nopSink
	mu      sync.Mutex
	entries []Entry
}

func (s *embedSink) Entries(_ string, es []Entry, _ *string, _ int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = append(s.entries, es...)
}

func (s *embedSink) take() map[string]Entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]Entry{}
	for _, e := range s.entries {
		out[e.EntryID] = e
	}
	s.entries = nil
	return out
}

func embedMsg(id, parent, role, text string) string {
	b, _ := json.Marshal(map[string]any{
		"type": "message", "id": id, "parentId": parent,
		"message": map[string]any{"role": role, "content": []map[string]any{{"type": "text", "text": text}}},
	})
	return string(b)
}

func shaOf(c byte) string { return strings.Repeat(string(c), 64) }

func (f *fixture) appendEmbeds(th *thread, orbID string, base int64, embeds []apigen.LinkCtlEntryEmbed, lines ...string) int64 {
	f.t.Helper()
	end := base
	for _, l := range lines {
		end += int64(len(l) + 1)
	}
	raw, _ := json.Marshal(apigen.LinkCtlEntriesAppendParams{ThreadID: th.id, File: "main.jsonl", BaseOffset: base, EndOffset: end, Lines: lines, Embeds: embeds})
	res, err := f.s.onAppend(f.ctx, orbID, raw)
	require.NoError(f.t, err)
	require.True(f.t, res.(apigen.LinkCtlEntriesAppendResult).Accepted)
	return end
}

// M51：入库时校验 orbd 上报的 embeds，只把合格的、落在助手消息行上的写进 entry_embeds 与 blob_refs；推送与 REST 分页的条目都带上。
func TestIngestEntryEmbeds(t *testing.T) {
	f := newFixture(t, Config{})
	sink := &embedSink{}
	f.s.SetSink(sink)
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)

	user := embedMsg("u1", "", "user", "![u](u.png)")
	asst := embedMsg("a1", "u1", "assistant", "![a](a.png) ![v](<my clip.mp4>)")
	good := apigen.LinkCtlEntryEmbed{Line: 1, Target: "a.png", Sha256: shaOf('a'), Size: 3, Mime: "image/png"}
	clip := apigen.LinkCtlEntryEmbed{Line: 1, Target: "my clip.mp4", Sha256: shaOf('c'), Size: 100 << 20, Mime: "video/mp4"}
	embeds := []apigen.LinkCtlEntryEmbed{
		good, clip,
		{Line: 0, Target: "u.png", Sha256: shaOf('b'), Size: 1, Mime: "image/png"},                            // user 消息不接受
		{Line: 2, Target: "a.png", Sha256: shaOf('b'), Size: 1, Mime: "image/png"},                            // 下标越界
		{Line: -1, Target: "a.png", Sha256: shaOf('b'), Size: 1, Mime: "image/png"},                           // 下标越界
		{Line: 1, Target: "b.png", Sha256: strings.Repeat("A", 64), Size: 1, Mime: "image/png"},               // sha 不是小写 hex
		{Line: 1, Target: "c.png", Sha256: shaOf('b')[:63], Size: 1, Mime: "image/png"},                       // sha 长度不对
		{Line: 1, Target: "d.png", Sha256: shaOf('b'), Size: 1, Mime: "text/html"},                            // mime 不在白名单
		{Line: 1, Target: "e.png", Sha256: shaOf('b'), Size: 1, Mime: "video/mp4"},                            // mime 与扩展名不符
		{Line: 1, Target: "f.mp4", Sha256: shaOf('b'), Size: 100<<20 + 1, Mime: "video/mp4"},                  // 超过 100 MiB
		{Line: 1, Target: strings.Repeat("x", 1021) + ".png", Sha256: shaOf('b'), Size: 1, Mime: "image/png"}, // target 过长
		{Line: 1, Target: "a.png", Sha256: shaOf('b'), Size: 1, Mime: "image/png"},                            // 同一行同一 target 取第一条
	}
	f.appendEmbeds(th, orb, 0, embeds, user, asst)

	want := []apigen.EntryEmbed{
		{Target: "a.png", Sha256: shaOf('a'), Size: 3, Mime: "image/png"},
		{Target: "my clip.mp4", Sha256: shaOf('c'), Size: 100 << 20, Mime: "video/mp4"},
	}
	pushed := sink.take()
	assert.ElementsMatch(t, want, pushed["a1"].Embeds, "实时推送带 embeds")
	assert.Empty(t, pushed["u1"].Embeds)

	page, err := f.s.Entries(f.ctx, th.id, 0, 0)
	require.NoError(t, err)
	byID := map[string]Entry{}
	for _, e := range page.Entries {
		byID[e.EntryID] = e
	}
	assert.ElementsMatch(t, want, byID["a1"].Embeds, "REST 分页带 embeds")
	assert.Empty(t, byID["u1"].Embeds)
	b, _ := json.Marshal(byID["u1"])
	assert.NotContains(t, string(b), "embeds", "没有快照时省略字段")

	before, err := f.s.EntriesBefore(f.ctx, th.id, 1<<40, 0)
	require.NoError(t, err)
	require.Len(t, before.Entries, 2)
	assert.ElementsMatch(t, want, before.Entries[1].Embeds)
	rng, err := f.s.EntriesRange(f.ctx, th.id, 0, 1<<40, 10)
	require.NoError(t, err)
	require.Len(t, rng, 2)
	assert.ElementsMatch(t, want, rng[1].Embeds, "WS 订阅补发带 embeds")

	for _, sha := range []string{shaOf('a'), shaOf('c')} {
		orbs, err := f.st.Q.ListBlobRefOrbs(f.ctx, sha)
		require.NoError(t, err)
		assert.Equal(t, []string{orb}, orbs, "快照 sha 登记到线程上")
	}
	orbs, err := f.st.Q.ListBlobRefOrbs(f.ctx, shaOf('b'))
	require.NoError(t, err)
	assert.Empty(t, orbs, "丢弃的 embeds 不登记")
}

// 录屏结果（role=toolResult）带的快照同样入库、推送并登记 blob；重发不覆盖首次的快照。
func TestIngestRecordingEmbed(t *testing.T) {
	f := newFixture(t, Config{})
	sink := &embedSink{}
	f.s.SetSink(sink)
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	const video = "/home/user/recordings/a.mp4"
	line := `{"type":"message","id":"r1","parentId":null,"message":{"role":"toolResult","toolCallId":"c1","toolName":"desktop_record","content":[],"details":{"path":"` + video + `"},"isError":false}}`
	f.appendEmbeds(th, orb, 0, []apigen.LinkCtlEntryEmbed{{Line: 0, Target: video, Sha256: shaOf('a'), Size: 9, Mime: "video/mp4"}}, line)

	want := []apigen.EntryEmbed{{Target: video, Sha256: shaOf('a'), Size: 9, Mime: "video/mp4"}}
	assert.Equal(t, want, sink.take()["r1"].Embeds, "实时推送带录像快照")
	page, err := f.s.Entries(f.ctx, th.id, 0, 0)
	require.NoError(t, err)
	require.Len(t, page.Entries, 1)
	assert.Equal(t, want, page.Entries[0].Embeds)
	orbs, err := f.st.Q.ListBlobRefOrbs(f.ctx, shaOf('a'))
	require.NoError(t, err)
	assert.Equal(t, []string{orb}, orbs, "录像登记到线程上，线程删除前不回收")
}

func TestNewRecordingSavesPosterBeforePlayback(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	data, err := os.ReadFile("../videoposter/testdata/clip.mp4")
	require.NoError(t, err)
	sha := putBlob(f, string(data))
	path := f.s.BlobPath(sha)
	if _, err := videoposter.Extract(t.Context(), path, "video/mp4"); errors.Is(err, videoposter.ErrUnavailable) {
		t.Skip(err)
	}
	const video = "/home/user/recordings/demo.mp4"
	line := `{"type":"message","id":"r1","parentId":null,"message":{"role":"toolResult","toolCallId":"c1","toolName":"desktop_record","content":[],"details":{"path":"` + video + `"},"isError":false}}`
	f.appendEmbeds(th, orb, 0, []apigen.LinkCtlEntryEmbed{{Line: 0, Target: video, Sha256: sha, Size: int64(len(data)), Mime: "video/mp4"}}, line)
	require.Eventually(t, func() bool {
		p, err := os.Open(path + ".poster.jpg")
		if err != nil {
			return false
		}
		defer p.Close()
		img, err := jpeg.DecodeConfig(p)
		return err == nil && img.Width == 160 && img.Height == 90
	}, 5*time.Second, 10*time.Millisecond)
}

func TestMainSpeechLibrarySnapshots(t *testing.T) {
	f := newFixture(t, Config{})
	sink := &embedSink{}
	f.s.SetSink(sink)
	orb := f.orb("ready")
	th := f.coordThread(orb, KindAssistant, StateIdle)
	th.main = true
	lib := &fakeLibrary{sources: map[string]LibrarySource{}}
	f.s.SetLibrary(lib)
	dir := t.TempDir()
	var want []apigen.EntryEmbed
	for _, test := range []struct{ name, mime string }{
		{"图 #1.png", "image/png"}, {"clip.mp4", "video/mp4"}, {"song.mp3", "audio/mpeg"},
		{"out.zip", "application/octet-stream"}, {"hidden.txt", ""},
	} {
		p := filepath.Join(dir, test.name)
		require.NoError(t, os.WriteFile(p, []byte(test.name), 0o600))
		target := "~/library/shared/afl_1/" + test.name
		src := LibrarySource{Path: p, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(test.name))), Size: int64(len(test.name))}
		lib.sources[target] = src
		if test.mime != "" {
			want = append(want, apigen.EntryEmbed{Target: target, Sha256: src.SHA256, Size: src.Size, Mime: test.mime})
		}
	}
	line := `{"type":"message","id":"a","message":{"role":"assistant","content":[
		{"type":"toolCall","name":"other","arguments":{"text":"[隐藏](~/library/shared/afl_1/hidden.txt)"}},
		{"type":"toolCall","name":"tell_owner","arguments":{"text":"![图](<~/library/shared/afl_1/图 #1.png>) ![视频](~/library/shared/afl_1/clip.mp4)"}},
		{"type":"toolCall","name":"tell_owner","arguments":{"text":"![音频](~/library/shared/afl_1/song.mp3) [下载](~/library/shared/afl_1/out.zip) [重复](~/library/shared/afl_1/out.zip)\n\n~~~\n[示例](~/library/shared/afl_1/hidden.txt)\n~~~"}}
	]}}`
	f.appendEmbeds(th, orb, 0, nil, line)
	assert.ElementsMatch(t, want, sink.take()["a"].Embeds)
	require.NoError(t, os.RemoveAll(dir))
	page, err := f.s.Entries(f.ctx, th.id, 0, 0)
	require.NoError(t, err)
	require.Len(t, page.Entries, 1)
	require.ElementsMatch(t, want, page.Entries[0].Embeds)
	for _, e := range want {
		_, p, err := f.s.Blob(f.ctx, e.Sha256)
		require.NoError(t, err)
		data, err := os.ReadFile(p)
		require.NoError(t, err)
		assert.Equal(t, filepath.Base(e.Target), string(data))
	}
	work := f.thread(orb, StateIdle)
	f.appendEmbeds(work, orb, 0, nil, line)
	assert.Empty(t, sink.take()["a"].Embeds)
}

// 第一次快照为准：reset 重发（内容相同或改写）与带新 embeds 的重发都不覆盖；旧 orbd 入库过、没有快照的条目在重发时补上。
func TestIngestEntryEmbedsFirstWins(t *testing.T) {
	f := newFixture(t, Config{})
	sink := &embedSink{}
	f.s.SetSink(sink)
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	a1 := embedMsg("a1", "", "assistant", "![a](a.png)")
	a2 := embedMsg("a2", "a1", "assistant", "![b](b.png)")
	first := apigen.LinkCtlEntryEmbed{Line: 0, Target: "a.png", Sha256: shaOf('1'), Size: 1, Mime: "image/png"}
	f.appendEmbeds(th, orb, 0, []apigen.LinkCtlEntryEmbed{first}, a1)
	f.appendEmbeds(th, orb, int64(len(a1)+1), nil, a2) // 旧 orbd：没有 embeds
	sink.take()

	reset := func() {
		raw, _ := json.Marshal(apigen.LinkCtlEntriesResetParams{ThreadID: th.id, File: "main.jsonl"})
		f.s.onReset(f.ctx, orb, raw)
	}
	reset()
	a1changed := embedMsg("a1", "", "assistant", "![a](a.png) 改写过")
	f.appendEmbeds(th, orb, 0, []apigen.LinkCtlEntryEmbed{
		{Line: 0, Target: "a.png", Sha256: shaOf('2'), Size: 2, Mime: "image/png"},
		{Line: 1, Target: "b.png", Sha256: shaOf('3'), Size: 3, Mime: "image/png"},
	}, a1changed, a2)

	pushed := sink.take()
	assert.Equal(t, []apigen.EntryEmbed{{Target: "a.png", Sha256: shaOf('1'), Size: 1, Mime: "image/png"}}, pushed["a1"].Embeds,
		"改写后重推的条目仍带第一次的快照")
	rows, err := f.st.Q.ListEntryEmbeds(f.ctx, db.ListEntryEmbedsParams{ThreadID: th.id, EntryIds: `["a1","a2"]`})
	require.NoError(t, err)
	got := map[string]string{}
	for _, r := range rows {
		got[r.EntryID+" "+r.Target] = r.Sha256
	}
	assert.Equal(t, map[string]string{"a1 a.png": shaOf('1'), "a2 b.png": shaOf('3')}, got,
		"a1 不被覆盖；内容未变的 a2 在 reset 重发时补上快照")

	page, err := f.s.Entries(f.ctx, th.id, 0, 0)
	require.NoError(t, err)
	for _, e := range page.Entries {
		require.Len(t, e.Embeds, 1, fmt.Sprintf("%s 带快照", e.EntryID))
	}
}

func TestEntryPagesKeepSubagentPayloadAndSnapshots(t *testing.T) {
	f := newFixture(t, Config{})
	const id = "T-embeds"
	f.seedEntries(id, 1)
	payload := json.RawMessage(embedMsg("e0000", "parent", "assistant", strings.Repeat("text", 32<<10)))
	for _, e := range []db.UpsertEntryParams{
		{ThreadID: id, File: "b/sub.jsonl", EntryID: "e0000", Type: "custom", Payload: []byte(`{}`)},
		{ThreadID: id, File: "a/sub.jsonl", EntryID: "e0000", Type: "message", ParentID: new("parent"), Ts: new(int64(42)), Payload: payload},
	} {
		_, err := f.st.Q.UpsertEntry(f.ctx, e)
		require.NoError(t, err)
	}
	for _, target := range []string{"b.png", "a.png"} {
		_, err := f.st.Q.InsertEntryEmbed(f.ctx, db.InsertEntryEmbedParams{ThreadID: id, EntryID: "e0000", Target: target, Sha256: shaOf('a'), Size: 1, Mime: "image/png"})
		require.NoError(t, err)
	}
	embeds := []apigen.EntryEmbed{
		{Target: "a.png", Sha256: shaOf('a'), Size: 1, Mime: "image/png"},
		{Target: "b.png", Sha256: shaOf('a'), Size: 1, Mime: "image/png"},
	}
	want := []Entry{
		{Seq: 1, File: "s.jsonl", EntryID: "e0000", Type: "message", Payload: json.RawMessage(`{"type":"message"}`), Embeds: embeds},
		{Seq: 2, File: "b/sub.jsonl", EntryID: "e0000", Type: "custom", Payload: json.RawMessage(`{}`)},
		{Seq: 3, File: "a/sub.jsonl", EntryID: "e0000", Type: "message", ParentID: new("parent"), TS: new(int64(42)), Payload: payload, Embeds: embeds},
	}
	page, err := f.s.Entries(f.ctx, id, 0, 2)
	require.NoError(t, err)
	assert.True(t, page.HasMore)
	assert.Equal(t, want[:2], page.Entries)
	before, err := f.s.EntriesBefore(f.ctx, id, 4, 3)
	require.NoError(t, err)
	assert.False(t, before.HasMore)
	assert.Equal(t, want, before.Entries)
	rows, err := f.s.EntriesRange(f.ctx, id, 0, 3, 3)
	require.NoError(t, err)
	assert.Equal(t, want, rows)
}

func TestEmbedsOfExactIDs(t *testing.T) {
	f := newFixture(t, Config{})
	const id = "T-exact"
	f.seedEntries(id, 0)
	const key = "引号\"\\\x00尾"
	for _, entry := range []string{"引号\"\\", key, "01", "1"} {
		_, err := f.st.Q.InsertEntryEmbed(f.ctx, db.InsertEntryEmbedParams{ThreadID: id, EntryID: entry, Target: "a.png", Sha256: shaOf('a'), Size: 1, Mime: "image/png"})
		require.NoError(t, err)
	}
	got, err := EmbedsOf(f.ctx, f.st.Reader(), id, []string{key, "01", key})
	require.NoError(t, err)
	snapshot := []apigen.EntryEmbed{{Target: "a.png", Sha256: shaOf('a'), Size: 1, Mime: "image/png"}}
	assert.Equal(t, map[string][]apigen.EntryEmbed{key: snapshot, "01": snapshot}, got)
}

// 快照的文件名随条目带出；旧 orbd 不报、报的不是目标可能指的名字时没有这个字段，快照照常收下。
func TestIngestEntryEmbedNames(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	embed := func(target string, c byte, name *string) apigen.LinkCtlEntryEmbed {
		return apigen.LinkCtlEntryEmbed{Line: 0, Target: target, Sha256: shaOf(c), Size: 1, Mime: "image/png", Name: name}
	}
	f.appendEmbeds(th, orb, 0, []apigen.LinkCtlEntryEmbed{
		embed("out/raw%20a.png", 'a', new("raw%20a.png")),
		embed("out/b%20b.png", 'b', new("b b.png")),
		embed("c%20c.png", 'c', nil),
		embed("d%20d.png", 'd', new("../secret.png")),
	}, embedMsg("a1", "", "assistant", "![](out/raw%20a.png) ![](out/b%20b.png) ![](c%20c.png) ![](d%20d.png)"))
	page, err := f.s.Entries(f.ctx, th.id, 0, 0)
	require.NoError(t, err)
	require.Len(t, page.Entries, 1)
	got := map[string]*string{}
	for _, e := range page.Entries[0].Embeds {
		got[e.Target] = e.Name
	}
	assert.Equal(t, map[string]*string{
		"out/raw%20a.png": new("raw%20a.png"), "out/b%20b.png": new("b b.png"), "c%20c.png": nil, "d%20d.png": nil,
	}, got)
}
