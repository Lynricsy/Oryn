package conv

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

var (
	wavData  = b64("RIFF\x00\x00\x00\x00WAVEfmt ")
	mp3Data  = b64("ID3\x04\x00\x00audio")
	mp4Data  = b64("\x00\x00\x00\x18ftypmp42")
	webmData = b64("\x1a\x45\xdf\xa3webm")
	pdfData  = b64("%PDF-1.7\n")
)

func textPart(s string) ContentPart { return ContentPart{Type: "text", Text: s} }

func audioPart(format, data string) ContentPart {
	return ContentPart{Type: PartAudio, InputAudio: &InputAudio{Data: data, Format: format}}
}

func videoPart(url string) ContentPart {
	return ContentPart{Type: PartVideo, VideoURL: &VideoURL{URL: url}}
}

func filePart(data string) ContentPart {
	return ContentPart{Type: PartFile, File: &FileData{FileData: data, Filename: "secret-name.pdf"}}
}

func partsMsg(role string, parts ...ContentPart) Message {
	return Message{Role: role, Content: PartsContent(parts...)}
}

func TestMediaWire(t *testing.T) {
	t.Parallel()
	var c Content
	require.NoError(t, json.Unmarshal([]byte(`[
		{"type":"text","text":"a"},
		{"type":"input_audio","input_audio":{"data":"`+wavData+`","format":"wav"}},
		{"type":"input_audio","input_audio":{"data":"`+mp3Data+`","format":"mp3"}},
		{"type":"video_url","video_url":{"url":"data:video/mp4;base64,`+mp4Data+`"}},
		{"type":"video_url","video_url":{"url":"data:Video/WebM;codecs=vp9;base64,`+webmData+`"}},
		{"type":"file","file":{"filename":"x.pdf","file_data":"data:application/pdf;base64,`+pdfData+`"}}]`), &c))
	assert.Equal(t, []Block{
		TextBlock("a"),
		{Type: BlockAudio, MimeType: "audio/wav", Data: wavData},
		{Type: BlockAudio, MimeType: "audio/mpeg", Data: mp3Data},
		{Type: BlockVideo, MimeType: "video/mp4", Data: mp4Data},
		{Type: BlockVideo, MimeType: "video/webm", Data: webmData},
		{Type: BlockFile, MimeType: "application/pdf", Data: pdfData},
	}, c.Blocks())
}

func TestMediaBlockRejects(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		part ContentPart
		want error
	}{
		"没有音频对象":   {ContentPart{Type: PartAudio}, ErrMediaMissing},
		"空数据":      {audioPart("wav", ""), ErrMediaMissing},
		"音频格式":     {audioPart("flac", wavData), ErrMediaFormat},
		"坏 base64": {audioPart("wav", "@@@@"), ErrMediaMalformed},
		"远端视频":     {videoPart("https://x/y.mp4"), ErrMediaRemote},
		"视频位置放别的":  {videoPart("data:text/html;base64," + mp4Data), ErrMediaFormat},
		"非 base64": {videoPart("data:video/mp4," + mp4Data), ErrMediaMalformed},
		"非 PDF":    {filePart("data:text/plain;base64," + pdfData), ErrMediaFormat},
		"file_id":  {ContentPart{Type: PartFile, File: &FileData{FileID: "file-1"}}, ErrMediaRemote},
	} {
		_, err := c.part.MediaBlock()
		assert.ErrorIs(t, err, c.want, name)
	}
}

// 合乎协议但送不了的附件换成说明文字，正文里不出现原始数据。
func TestUnsendableMediaBecomesNote(t *testing.T) {
	t.Parallel()
	for name, p := range map[string]ContentPart{
		"QuickTime": videoPart("data:video/quicktime;base64," + mp4Data),
		"内容不符":      audioPart("mp3", mp4Data),
		"坏图片":       {Type: "image_url", ImageURL: &ImageURL{URL: "data:image/png," + mp4Data}},
		"图片位置放视频":   {Type: "image_url", ImageURL: &ImageURL{URL: "data:video/mp4;base64," + mp4Data}},
		"裸 base64":  {Type: "image_url", ImageURL: &ImageURL{URL: strings.Repeat(mp4Data, 1000)}},
	} {
		got := PartsContent(p).Blocks()
		require.Len(t, got, 1, name)
		assert.Equal(t, BlockText, got[0].Type, name)
		assert.Contains(t, got[0].Text, "omitted", name)
		assert.NotContains(t, got[0].Text, mp4Data, name)
	}
}

func TestMediaDigest(t *testing.T) {
	t.Parallel()
	msgs := []Message{
		partsMsg(RoleUser, textPart("q")),
		partsMsg(RoleUser, textPart("q"), audioPart("mp3", mp3Data)),
		partsMsg(RoleUser, textPart("q"), audioPart("mp3", b64("ID3\x04other"))),
		partsMsg(RoleUser, textPart("q"), videoPart("data:video/mp4;base64,"+mp4Data)),
		partsMsg(RoleUser, textPart("q"), filePart("data:application/pdf;base64,"+pdfData)),
	}
	seen := map[string]int{}
	for i, m := range msgs {
		d := EntryOf(m).Digest
		prev, dup := seen[d]
		assert.False(t, dup, "第 %d 条与第 %d 条摘要相同", i, prev)
		seen[d] = i
		assert.True(t, EntryOf(m).Holds(m))
	}
	// 落库的旧账本不能因升级而分叉：图文的摘要是写死的旧值。
	img := partsMsg(RoleUser, textPart("a"), ContentPart{Type: "image_url", ImageURL: &ImageURL{URL: "data:image/png;base64,AAEC"}})
	assert.Equal(t, "833075f73253a069e31c4a6b93ecfa1979ad9159b6dfa7eca6e4fec45b025c00", EntryOf(img).Digest)
}

func TestChunkPromptMovesMediaLast(t *testing.T) {
	t.Parallel()
	audio := Block{Type: BlockAudio, MimeType: "audio/mpeg", Data: mp3Data}
	video := Block{Type: BlockVideo, MimeType: "video/mp4", Data: mp4Data}
	const limit = 4096
	long := TextBlock(strings.Repeat("历史\n", 1500))
	chunks := ChunkPrompt([]Block{audio, long, video, TextBlock("QUESTION")}, limit)
	require.Greater(t, len(chunks), 1)
	for i, c := range chunks {
		assert.LessOrEqual(t, TextBytes(c), limit, "第 %d 块", i)
		if i < len(chunks)-1 {
			for _, b := range c {
				assert.False(t, b.IsMedia(), "播种块 %d 带了媒体", i)
			}
		}
	}
	assert.Contains(t, chunks[0][0].Text, "[media 1 is attached at the end of the final message]")
	last := chunks[len(chunks)-1]
	require.Len(t, last, 4)
	assert.Contains(t, last[0].Text, "QUESTION")
	assert.True(t, strings.HasSuffix(last[0].Text, "[media 1]\n"))
	assert.Equal(t, audio, last[1])
	assert.Equal(t, "\n[media 2]\n", last[2].Text)
	assert.Equal(t, video, last[3])

	// 不用切时留在原位。
	in := []Block{audio, TextBlock("q")}
	assert.Equal(t, [][]Block{in}, ChunkPrompt(in, limit))
}

func TestPromptCostMedia(t *testing.T) {
	t.Parallel()
	assert.Equal(t, imageCostBytes+1, PromptCost([]Block{TextBlock("a"), {Type: BlockAudio, Data: mp3Data}}))
	full := PromptCost([]Block{{Type: BlockVideo, Data: strings.Repeat("A", 20<<20)}})
	assert.Greater(t, full, 100<<10)
	assert.Less(t, full, BudgetBytes(FallbackContextWindow), "满额的附件也得放得进最小的窗口")
}

// 媒体不进 MCP 结果（桥只转文本），一律走 steering。
func TestDeliverResultMedia(t *testing.T) {
	t.Parallel()
	m := partsMsg(RoleTool, textPart("clip"), audioPart("wav", wavData))
	m.ToolCallID = "c1"
	d := Shaper{}.DeliverResult(m, "read")
	require.Len(t, d.MCP, 2)
	assert.Equal(t, "clip", d.MCP[0].Text)
	assert.True(t, strings.HasPrefix(d.MCP[1].Text, "[Attachments delivered"))
	require.Len(t, d.Steer, 3)
	assert.Equal(t, Block{Type: BlockAudio, MimeType: "audio/wav", Data: wavData}, d.Steer[1])
}
