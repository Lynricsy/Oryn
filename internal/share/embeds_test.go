package share_test

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/share"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M51：分享页能取到范围内公开助手消息登记的快照 blob，公开条目带 embeds；旁支、别的线程、公开内容里已不写该目标的登记，
// 以及没有任何登记或引用的 blob 仍是 404。
func TestPublicEmbedSnapshots(t *testing.T) {
	e := newEnv(t)
	e.thread(tid, "Media", e.orb("orb-01jabcdefghjkmnpqrstvwxyz0"))
	other := "T-01932f6e-8d1a-7c3b-9f2e-ffffffffffff"
	e.thread(other, "Other", nil)
	sha := func(c byte) string { return strings.Repeat(string(c), 64) }
	e.add(tid, "s1.jsonl", "u1", "", "message", msg("user", "录一段"))
	e.add(tid, "s1.jsonl", "a1", "u1", "message", msg("assistant", "录好了：\n\n![录屏](<out/demo clip.mp4>)"))
	e.add(tid, "s1.jsonl", "a2", "u1", "message", msg("assistant", "![旁支](side.png)")) // 旁支
	e.add(tid, "s1.jsonl", "a3", "a1", "message", msg("assistant", "这里只写了 `![x](gone.png)`"))
	e.add(tid, "s1.jsonl", "r1", "a3", "message", map[string]any{"message": map[string]any{
		"role": "toolResult", "toolCallId": "c1", "toolName": "desktop_record", "content": []any{},
		"details": map[string]any{"path": "/home/user/recordings/a.mp4"}, "isError": false,
	}})
	e.leaf(tid, "r1")
	e.add(other, "o.jsonl", "x1", "", "message", msg("assistant", "![o](o.png)"))
	reg := func(thread, entry, target string, c byte, mime string) {
		_, err := e.st.Q.InsertEntryEmbed(e.ctx, db.InsertEntryEmbedParams{ThreadID: thread, EntryID: entry, Target: target, Sha256: sha(c), Size: 4, Mime: mime, CreatedAt: 1})
		require.NoError(t, err)
	}
	reg(tid, "a1", "out/demo clip.mp4", '1', "video/mp4")
	name := "a.mp4"
	_, err := e.st.Q.InsertEntryEmbed(e.ctx, db.InsertEntryEmbedParams{ThreadID: tid, EntryID: "r1", Target: "/home/user/recordings/a.mp4", Sha256: sha('6'), Size: 4, Mime: "video/mp4", Name: &name, CreatedAt: 1})
	require.NoError(t, err)
	reg(tid, "a2", "side.png", '2', "image/png")
	reg(tid, "a3", "gone.png", '3', "image/png") // 目标只在行内代码里：公开内容不再写着它
	reg(other, "x1", "o.png", '4', "image/png")
	reg(tid, "r1", "/home/user/other.mp4", '7', "video/mp4") // 录屏结果里没有这个文件
	for _, c := range []byte("1234567") {
		p := filepath.Join(e.dir, "blob-"+string(c))
		require.NoError(t, os.WriteFile(p, []byte("blob"), 0o600))
		e.th.blobs[sha(c)] = p
	}
	sh, err := e.svc.Create(e.ctx, tid, share.CreateParams{Mode: apigen.ShareModeLive})
	require.NoError(t, err)

	_, f, err := e.svc.PublicBlob(e.ctx, sh.Slug, sha('1'))
	require.NoError(t, err, "范围内公开条目登记的快照")
	data, _ := io.ReadAll(f)
	_ = f.Close()
	assert.Equal(t, "blob", string(data))
	_, f, err = e.svc.PublicBlob(e.ctx, sh.Slug, sha('6'))
	require.NoError(t, err, "录屏结果登记的录像")
	_ = f.Close()
	for _, c := range []byte("23457") {
		_, _, err := e.svc.PublicBlob(e.ctx, sh.Slug, sha(c))
		assert.ErrorIs(t, err, share.ErrNotFound, string(c))
	}

	page, err := e.svc.PublicEntries(e.ctx, sh.Slug, 0, 100)
	require.NoError(t, err)
	got := map[string][]apigen.EntryEmbed{}
	for _, en := range page.Entries {
		got[en.EntryID] = en.Embeds
	}
	assert.Equal(t, map[string][]apigen.EntryEmbed{
		"u1": nil,
		"a1": {{Target: "out/demo clip.mp4", Sha256: sha('1'), Size: 4, Mime: "video/mp4"}},
		"a3": nil,
		"r1": {{Target: "/home/user/recordings/a.mp4", Sha256: sha('6'), Size: 4, Mime: "video/mp4", Name: &name}},
	}, got)
}

func TestInlineMedia(t *testing.T) {
	tests := []struct {
		name, sniffed, embed string
		want                 string
		wantOK               bool
	}{
		{"raster image by content", "image/png", "", "image/png", true},
		{"registered video", "application/octet-stream", "video/mp4", "video/mp4", true},
		{"registered audio", "application/ogg", "audio/ogg", "audio/ogg", true},
		{"sniffed html registered as video", "text/html; charset=utf-8", "video/quicktime", "video/quicktime", true},
		{"svg never inline", "text/xml; charset=utf-8", "image/svg+xml", "", false},
		{"registered image does not override sniffing", "text/html", "image/png", "", false},
		{"unknown registration", "application/octet-stream", "video/x-flv", "", false},
		{"no registration", "video/mp4", "", "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := share.InlineMedia(tc.sniffed, tc.embed)
			if got != tc.want || ok != tc.wantOK {
				t.Errorf("InlineMedia(%q, %q) = (%q, %v), want (%q, %v)", tc.sniffed, tc.embed, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}
