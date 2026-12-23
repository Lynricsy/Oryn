package threads

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func sumOf(data string) string {
	h := sha256.Sum256([]byte(data))
	return hex.EncodeToString(h[:])
}

// chat 让一条带内联图片与附件的用户消息进入对话记录。files 是附件块里的 id。
func (l lineageScene) chat(id string, images, files []string) {
	l.t.Helper()
	var d []DeliveredAttachment
	for _, f := range files {
		path := "/home/user/.oryn/attachments/T/"
		if isLibraryRef(f) {
			path = "~/library/threads/T/"
		}
		d = append(d, DeliveredAttachment{ID: f, Path: path + f + "/f.png", Mime: "image/png", Size: 1})
	}
	content := []map[string]string{{"type": "text", "text": "看图" + attachmentBlock(d)}}
	for _, data := range images {
		content = append(content, map[string]string{"type": "image", "mimeType": "image/webp", "data": "blob:sha256:" + sumOf(data)})
	}
	line, _ := json.Marshal(map[string]any{"type": "message", "id": id, "parentId": nil, "message": map[string]any{"role": "user", "content": content, "timestamp": 1}})
	th, err := l.s.get(l.ctx, l.scope)
	require.NoError(l.t, err)
	l.appendLines(th, th.orbID, id+".jsonl", 0, string(line))
}

// fromChat 登记一份从聊天大图标注来的副本，不带附件 id。
func (l lineageScene) fromChat(child, data string, redacted bool, near ...string) (apigen.WithheldAttachments, error) {
	return l.s.RecordDerivation(l.ctx, l.scope, DerivationInput{Child: itemKey(child), Image: sumOf(data), Near: near, Redacted: redacted, Name: child + annotatedSuffix, Device: "devA"})
}

// inline 发一条带内联图片的消息，ref 为空时不写来源。
func (l lineageScene) inline(typ, data, ref string) error {
	img := map[string]string{"type": "image", "mimeType": "image/webp", "data": base64.StdEncoding.EncodeToString([]byte(data))}
	if ref != "" {
		img["orynRef"] = ref
	}
	frame, _ := json.Marshal(map[string]any{"type": typ, "subagentId": "Scout", "message": "x", "images": []any{img}})
	return l.s.Command(l.ctx, l.scope, frame, nil)
}

// 点聊天里的大图打码：图上没有附件 id，由服务端按内容认出它是哪个附件，原图照样不再发送。
func TestChatImageRedactionFindsAttachment(t *testing.T) {
	l := newFixture(t, Config{}).scene()
	l.upload("a", "a.png")
	l.upload("b", "b.png")
	l.chat("m1", []string{"A", "B"}, []string{attID("a"), attID("b")})
	out, err := l.fromChat("bx", "B", true)
	require.NoError(t, err)
	require.NotNil(t, out.Source)
	assert.Equal(t, apigen.SourceMatched, *out.Source)
	assert.Equal(t, []string{attID("b")}, l.withheldAmong(attID("a"), attID("b")), "只拦第二张")
	l.upload("bx", "b-annotated.png")
	assert.Empty(t, l.withheldAmong(attID("bx")), "打码副本可以发送")

	// 不写来源也绕不过：重新生成、旧版页面、引导子 agent
	for _, typ := range []string{"prompt", "steer_subagent"} {
		requireCode(t, l.inline(typ, "B", ""), CodeAttachmentWithheld)
		require.NoError(t, l.inline(typ, "A", ""))
		require.NoError(t, l.inline(typ, "C", ""), "没见过的图")
	}
	// 主人重新上传的同一张图是新附件
	l.upload("again", "b.png")
	require.NoError(t, l.inline("prompt", "B", attID("again")))
}

// 图片与附件个数不等时分不清是哪一个：都先不发送、由主人确认，图的内容本身照样拦住。
func TestChatImageRedactionAmbiguous(t *testing.T) {
	l := newFixture(t, Config{}).scene()
	for _, n := range []string{"a", "b", "c"} {
		l.upload(n, n+".png")
	}
	l.chat("m1", []string{"A"}, []string{attID("a"), attID("b")})
	out, err := l.fromChat("ax", "A", true)
	require.NoError(t, err)
	assert.Equal(t, apigen.SourceAmbiguous, *out.Source)
	assert.Equal(t, []string{attID("a"), attID("b")}, l.withheldAmong(attID("a"), attID("b"), attID("c")))
	for _, it := range out.Items {
		if isAttachmentRef(it.Ref) {
			assert.True(t, strings.HasPrefix(it.Marks[0], unsureMark), it)
		}
	}
	requireCode(t, l.inline("prompt", "A", ""), CodeAttachmentWithheld)
	// 重放不重来
	again, err := l.fromChat("ax", "A", true)
	require.NoError(t, err)
	assert.Equal(t, out.Items, again.Items)

	// 主人看过其中无关的那份，确认后可以发送，另一份不动
	_, err = l.s.SetWithheld(l.ctx, l.scope, WithheldInput{Refs: []string{attID("b")}, Marks: []string{unsureMark + copyMark + itemKey("ax")}, SeenRev: again.Rev, Device: "devA", Release: true})
	require.NoError(t, err)
	assert.Equal(t, []string{attID("a")}, l.withheldAmong(attID("a"), attID("b")))
}

// 助手对话的文件在文件库里：同一条消息里的库图片与点开的大图分不清时，同样先不发送、由主人确认。
func TestChatImageRedactionAmbiguousLibrary(t *testing.T) {
	l := newFixture(t, Config{}).scene()
	for _, id := range []string{aflShot, aflCat} {
		require.NoError(t, l.st.Q.InsertAssistantFile(l.ctx, db.InsertAssistantFileParams{ID: id, Name: "shot.png", Mime: "image/png", Size: 1, Sha256: id, Scope: "conversation", ThreadID: &l.scope, Source: "upload", CreatedAt: 1}))
	}
	l.chat("m1", []string{"A"}, []string{aflShot})
	l.chat("m2", nil, []string{aflCat})
	out, err := l.fromChat("ax", "A", true)
	require.NoError(t, err)
	assert.Equal(t, apigen.SourceAmbiguous, *out.Source)
	assert.Equal(t, []string{aflShot}, l.withheldAmong(aflShot, aflCat), "别的消息里的图不受影响")
	requireCode(t, l.inline("prompt", "A", ""), CodeAttachmentWithheld)
}

// 对话记录里还没有这条消息、也没有它的图：客户端给出的候选先不发送；没有候选时如实说没认到。
func TestChatImageRedactionUnmatched(t *testing.T) {
	l := newFixture(t, Config{}).scene()
	l.upload("a", "a.png")
	other := l.thread(l.orb("ready"), StateIdle).id
	l.attachment(attCat, &other)
	out, err := l.fromChat("x1", "A", true, attID("a"), attCat)
	require.NoError(t, err)
	assert.Equal(t, apigen.SourceAmbiguous, *out.Source)
	assert.Equal(t, []string{attID("a")}, l.withheldAmong(attID("a"), attCat), "别的对话的附件不受影响")

	out, err = l.fromChat("x2", "Z", true)
	require.NoError(t, err)
	assert.Equal(t, apigen.SourceUnmatched, *out.Source)
	requireCode(t, l.inline("prompt", "Z", ""), CodeAttachmentWithheld)

	// 别的对话里字节相同的图互不相干
	o := lineageScene{l.fixture, other}
	require.NoError(t, o.inline("prompt", "Z", ""))
}

// 打码之后再从聊天里引用原图、放回输入框：副本由那张图的内容而来，同样不可发送；只画箭头、裁剪不受影响。
func TestChatImageQuotedAfterRedaction(t *testing.T) {
	l := newFixture(t, Config{}).scene()
	l.upload("a", "a.png")
	l.chat("m1", []string{"A"}, []string{attID("a")})
	_, err := l.fromChat("arrow", "A", false)
	require.NoError(t, err)
	l.upload("arrow", "a-annotated.png")
	assert.Empty(t, l.withheldAmong(attID("a"), attID("arrow")), "没打过码")
	_, err = l.fromChat("ax", "A", true)
	require.NoError(t, err)
	_, err = l.fromChat("quoted", "A", false)
	require.NoError(t, err)
	assert.Equal(t, []string{attID("a"), attID("arrow"), itemKey("quoted")}, l.withheldAmong(attID("a"), attID("arrow"), itemKey("quoted"), itemKey("ax")))
}

// 同一张图发过两次、每次是不同的附件：分不清点的是哪一份，两份都先不发送。
func TestChatImageSentTwice(t *testing.T) {
	l := newFixture(t, Config{}).scene()
	l.upload("a", "a.png")
	l.upload("b", "a.png")
	l.chat("m1", []string{"A"}, []string{attID("a")})
	l.chat("m2", []string{"A"}, []string{attID("b")})
	out, err := l.fromChat("ax", "A", true)
	require.NoError(t, err)
	assert.Equal(t, apigen.SourceAmbiguous, *out.Source)
	assert.Equal(t, []string{attID("a"), attID("b")}, l.withheldAmong(attID("a"), attID("b")))
}

// 工作区里的投递副本（字节与附件相同）：预览里打码同样认得出。
func TestChatImageSameBytesAsAttachment(t *testing.T) {
	l := newFixture(t, Config{}).scene()
	require.NoError(t, l.st.Q.InsertAttachment(l.ctx, db.InsertAttachmentParams{ID: attID("a"), ThreadID: &l.scope, Name: "a.png", Mime: "image/png", Size: 1, Sha256: sumOf("A"), CreatedAt: 1}))
	out, err := l.fromChat("ax", "A", true)
	require.NoError(t, err)
	assert.Equal(t, apigen.SourceMatched, *out.Source)
	assert.Equal(t, []string{attID("a")}, l.withheldAmong(attID("a")))
}

// 客户端不能自己给出内容标识。
func TestContentRefNotAccepted(t *testing.T) {
	l := newFixture(t, Config{}).scene()
	ref := contentRef(l.scope, sumOf("A"))
	_, err := l.s.RecordDerivation(l.ctx, l.scope, DerivationInput{Child: itemKey("x"), Parents: []string{ref}, Name: "x", Device: "devA"})
	requireCode(t, err, CodeInvalidComposerDraft)
	_, err = l.setWithheld(l.scope, false, []string{ref}, []string{"m1"})
	requireCode(t, err, CodeInvalidComposerDraft)
}

func BenchmarkIdentifyImage(b *testing.B) {
	data := base64.StdEncoding.EncodeToString([]byte(strings.Repeat(fmt.Sprint("x"), 675_000)))
	for b.Loop() {
		raw, _ := base64.StdEncoding.DecodeString(data)
		_ = sha256.Sum256(raw)
	}
}
