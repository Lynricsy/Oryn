package threads

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// attID 由名字得到附件 id：同一个名字在一个用例里总是同一张图。
func attID(name string) string {
	return "att_" + strings.Repeat("0", 26-len(name)) + strings.ToUpper(name)
}

// lineageScene 按前端的顺序操作一个输入框：上传原图、登记副本来源并上传、打码。版本以短名字指代，条目 key 是 k-<名字>。
type lineageScene struct {
	*fixture
	scope string
}

func (f *fixture) scene() lineageScene {
	return lineageScene{f, f.thread(f.orb("ready"), StateIdle).id}
}

func itemKey(name string) string { return "k-" + name }

func (l lineageScene) refs(name string) []string { return []string{itemKey(name), attID(name)} }

// upload 同 attachments.UploadItem：插入行与登记在一个事务里。
func (l lineageScene) upload(name, fileName string) {
	l.t.Helper()
	owner := withheldScope(l.scope)
	assert.NoError(l.t, l.st.Tx(l.ctx, func(q *db.Queries) error {
		if err := q.InsertAttachment(l.ctx, db.InsertAttachmentParams{ID: attID(name), ThreadID: owner, Name: fileName, Mime: "image/png", Size: 1, Sha256: name, CreatedAt: 1}); err != nil {
			return err
		}
		return RecordUpload(l.ctx, q, l.scope, itemKey(name), attID(name), fileName, 1)
	}))
}

func (l lineageScene) derive(child, parent string, redacted bool, seenRev int64) (apigen.WithheldAttachments, error) {
	return l.s.RecordDerivation(l.ctx, l.scope, DerivationInput{
		Child: itemKey(child), Parents: l.refs(parent), Redacted: redacted, Name: child + annotatedSuffix, SeenRev: seenRev, Device: "devA",
	})
}

// annotate 登记来源后上传。
func (l lineageScene) annotate(child, parent string, redacted bool) {
	l.t.Helper()
	_, err := l.derive(child, parent, redacted, 0)
	assert.NoError(l.t, err)
	l.upload(child, child+annotatedSuffix)
}

// redact 画着时登记标记，画完登记打码副本并上传。
func (l lineageScene) redact(child, parent, mark string) {
	l.t.Helper()
	l.mark(parent, mark)
	l.finish(child, parent, mark)
}

func (l lineageScene) finish(child, parent, mark string) {
	l.t.Helper()
	_, err := l.s.RecordDerivation(l.ctx, l.scope, DerivationInput{
		Child: itemKey(child), Parents: l.refs(parent), Redacted: true, Marks: []string{mark}, Name: child + annotatedSuffix, Device: "devA",
	})
	assert.NoError(l.t, err)
	l.upload(child, child+annotatedSuffix)
}

func (l lineageScene) abandon(name string, marks ...string) error {
	_, err := l.s.SetWithheld(l.ctx, l.scope, WithheldInput{Refs: l.refs(name), Marks: marks, Device: "devA", Release: true, Withdraw: true})
	return err
}

// shown 是确认框打开时看到的：这一份缺的全部标记与记录版本。
func (l lineageScene) shown(name string) WithheldInput {
	l.t.Helper()
	rec := l.composer(l.scope).Withheld
	in := WithheldInput{Refs: l.refs(name), Device: "devA", Release: true, SeenRev: rec.Rev}
	for _, it := range rec.Items {
		for _, m := range it.Marks {
			if slices.Contains(in.Refs, it.Ref) && !slices.Contains(in.Marks, m) {
				in.Marks = append(in.Marks, m)
			}
		}
	}
	require.NotEmpty(l.t, in.Marks, name)
	return in
}

func (l lineageScene) mark(name, mark string) {
	l.t.Helper()
	_, err := l.setWithheld(l.scope, false, l.refs(name), []string{mark})
	assert.NoError(l.t, err)
}

// restore 是主人看过之后确认发送这一份。
func (l lineageScene) restore(name string) apigen.WithheldAttachments {
	l.t.Helper()
	out, err := l.s.SetWithheld(l.ctx, l.scope, l.shown(name))
	require.NoError(l.t, err)
	return out
}

// held 是这些版本里附件 id 不可发送的；条目 key 必须与 id 一致。
func (l lineageScene) held(names ...string) []string {
	l.t.Helper()
	out := []string{}
	for _, n := range names {
		id, key := len(l.withheldAmong(attID(n))) > 0, len(l.withheldAmong(itemKey(n))) > 0
		assert.Equal(l.t, id, key, "%s：条目与附件不一致", n)
		if id {
			out = append(out, n)
		}
	}
	return out
}

// 打码任一版本：原图、上级、同级与它们的后代都不可发送；打码副本与在它上面继续标注的照常可以发送。
// 在副本上再打码之后，只有最后那一份包含两次打码。
func TestLineageRedactionCoversFamily(t *testing.T) {
	all := []string{"o", "crop", "arrow", "copy", "copyarrow", "sib", "sibchild", "other"}
	for _, target := range []string{"o", "crop", "arrow", "sibchild"} {
		t.Run(target, func(t *testing.T) {
			l := newFixture(t, Config{}).scene()
			l.upload("o", "shot.png")
			l.upload("other", "shot.png") // 另选的同名图片
			l.annotate("crop", "o", false)
			l.annotate("arrow", "crop", false)
			l.annotate("sib", "o", false)
			l.annotate("sibchild", "sib", false)
			assert.Empty(t, l.held(all[:3]...), "只裁剪、画箭头的都能发送")
			l.redact("copy", target, "m1")
			l.annotate("copyarrow", "copy", false)
			assert.Equal(t, []string{"o", "crop", "arrow", "sib", "sibchild"}, l.held(all...))

			// 打码副本再打码：它自己与它没打码的后代也不能发了，第二份打码副本可以
			l.redact("copy2", "copyarrow", "m2")
			assert.Equal(t, []string{"o", "crop", "arrow", "copy", "copyarrow", "sib", "sibchild"}, l.held(append(all, "copy2")...))
		})
	}
}

// 登记来源本身就让未打码版本不可发送：不依赖打码时那次登记先到。
func TestLineageRedactedDerivationAloneWithholds(t *testing.T) {
	l := newFixture(t, Config{}).scene()
	l.upload("o", "shot.png")
	l.annotate("arrow", "o", false)
	l.annotate("copy", "arrow", true)
	assert.Equal(t, []string{"o", "arrow"}, l.held("o", "arrow", "copy"))
}

// 先打码，之后另一台设备才登记、上传由未打码版本来的副本。
func TestLineageLateCopies(t *testing.T) {
	l := newFixture(t, Config{}).scene()
	l.upload("o", "shot.png")
	l.redact("copy", "o", "m1")
	_, err := l.st.Q.DeleteAttachment(l.ctx, attID("o")) // 打码的那台设备删掉了原图的上传
	require.NoError(t, err)

	_, err = l.derive("late", "o", false, 0)
	requireCode(t, err, "attachment_not_found")
	out, err := l.s.RecordDerivation(l.ctx, l.scope, DerivationInput{Child: itemKey("late"), Parents: []string{itemKey("o")}, Name: "shot-annotated.png", Device: "devB"})
	require.NoError(t, err)
	assert.True(t, slices.ContainsFunc(out.Items, func(i apigen.WithheldAttachment) bool { return i.Ref == itemKey("late") }), "应答里就能看到")
	l.upload("late", "shot-annotated.png")
	l.annotate("later", "late", false)
	assert.Equal(t, []string{"late", "later"}, l.held("copy", "late", "later"))

	// 副本上传途中又打了码：上传完成的那一刻就不可发送
	_, err = l.derive("mid", "copy", false, 0)
	require.NoError(t, err)
	_, err = l.setWithheld(l.scope, false, []string{itemKey("mid")}, []string{"m2"})
	require.NoError(t, err)
	l.upload("mid", "x.png")
	assert.Equal(t, []string{"copy", "mid"}, l.held("copy", "mid"))
}

// 恢复只放行那一个版本；之后才出现的同源版本仍不可发送，主人在恢复过的图上新标注的可以。
func TestLineageRestoreIsPerVersion(t *testing.T) {
	l := newFixture(t, Config{}).scene()
	l.upload("o", "shot.png")
	l.annotate("arrow", "o", false)
	l.redact("copy", "arrow", "m1")
	require.Equal(t, []string{"o", "arrow"}, l.held("o", "arrow"))
	seen := l.restore("o").Rev
	assert.Equal(t, []string{"arrow"}, l.held("o", "arrow", "copy"))

	// 另一台设备在不知道恢复的时候画的
	l.annotate("late", "o", false)
	// 看到恢复之后标注的，以及再往下标注的
	out, err := l.derive("mine", "o", false, seen)
	require.NoError(t, err)
	l.upload("mine", "shot-annotated.png")
	_, err = l.derive("mine2", "mine", false, out.Rev)
	require.NoError(t, err)
	l.upload("mine2", "shot-annotated.png")
	assert.Equal(t, []string{"arrow", "late"}, l.held("o", "arrow", "late", "mine", "mine2"))

	// 之后的打码照旧覆盖全家
	l.mark("mine2", "m2")
	assert.Equal(t, []string{"o", "arrow", "late", "mine", "mine2"}, l.held("o", "arrow", "late", "mine", "mine2"))
	// 旧标记的重放不会让恢复过的重新不可发送
	l.restore("o")
	l.mark("arrow", "m1")
	_, err = l.derive("copy", "arrow", true, 0)
	require.NoError(t, err)
	assert.Empty(t, l.held("o"))
}

// 撤销打码：标记从它传到过的全部版本上撤回；已经完成的打码不受影响，重放也不复活。
func TestLineageWithdraw(t *testing.T) {
	l := newFixture(t, Config{}).scene()
	l.upload("o", "shot.png")
	l.annotate("arrow", "o", false)
	l.annotate("sib", "o", false)
	l.mark("arrow", "m1")
	require.Len(t, l.held("o", "arrow", "sib"), 3)
	require.NoError(t, l.abandon("arrow", "m1"))
	assert.Empty(t, l.held("o", "arrow", "sib"))
	l.mark("arrow", "m1")
	l.annotate("late", "arrow", false)
	assert.Empty(t, l.held("o", "arrow", "sib", "late"), "作废的标记不再传递")
	// 撤回先到、登记后到
	require.NoError(t, l.abandon("arrow", "m2"))
	l.mark("arrow", "m2")
	assert.Empty(t, l.held("o", "arrow", "sib", "late"))

	l.redact("copy", "arrow", "m3")
	require.NoError(t, l.abandon("arrow", "m3"))
	assert.Len(t, l.held("o", "arrow", "sib", "late"), 4, "打码已经完成")
	requireCode(t, l.abandon("arrow", copyMark+itemKey("copy")), CodeInvalidComposerDraft)
}

// 来源由服务端校验：不能引用别的线程的附件，登记过的不能改写，也不能靠登记来源解除已有的不可发送。
func TestLineageRejectsForgedSources(t *testing.T) {
	f := newFixture(t, Config{})
	l, other := f.scene(), f.scene()
	other.upload("theirs", "shot.png")
	l.upload("o", "shot.png")
	l.annotate("arrow", "o", false)
	l.mark("o", "m1")
	try := func(in DerivationInput) error {
		in.Name, in.Device = "x.png", "d"
		_, err := l.s.RecordDerivation(l.ctx, l.scope, in)
		return err
	}
	err := try(DerivationInput{Child: "new", Parents: []string{itemKey("o"), attID("theirs")}})
	requireCode(t, err, "attachment_not_found")
	var te *Error
	require.ErrorAs(t, err, &te)
	assert.Equal(t, []string{attID("theirs")}, te.Body.(apigen.AttachmentRefsError).AttachmentIds)

	for _, in := range []DerivationInput{
		{Child: itemKey("arrow"), Parents: []string{itemKey("o")}, Redacted: true}, // 改口说是打码副本
		{Child: itemKey("arrow")},                                                  // 改口说没有来源
		{Child: itemKey("arrow"), Image: sumOf("Z")},                               // 改口说来自聊天里的另一张图
		{Child: itemKey("o"), Parents: []string{itemKey("arrow")}, Redacted: true}, // 给已经上传的原图补一个来源
		{Child: attID("o"), Parents: []string{itemKey("arrow")}},                   // 直接指名附件
		{Child: "new", Parents: []string{"new"}},
		{Child: "a b", Parents: []string{itemKey("o")}},
		{Child: "new", Parents: make([]string, maxWithheldRefs+1)},
	} {
		requireCode(t, try(in), CodeInvalidComposerDraft)
	}
	_, err = l.derive("arrow", "o", false, 0)
	assert.NoError(t, err, "重放同一请求")
	assert.Equal(t, []string{"o", "arrow"}, l.held("o", "arrow"))
	assert.Empty(t, other.held("theirs"))

	// 谎称看到过恢复：没有恢复过的标记照样传过来
	_, err = l.derive("liar", "o", false, 1<<60)
	require.NoError(t, err)
	l.upload("liar", "x.png")
	assert.Equal(t, []string{"liar"}, l.held("liar"))
}

// 首页上传、随建线程归了线程的附件：来源关系跨输入框仍然有效，相同的条目 key 在别的输入框里没有关系。
func TestLineageAcrossComposers(t *testing.T) {
	f := newFixture(t, Config{})
	home := lineageScene{f, HomeComposerID}
	home.upload("o", "shot.png")
	home.annotate("arrow", "o", false)
	l := f.scene()
	_, err := f.st.Q.BindAttachment(f.ctx, db.BindAttachmentParams{ThreadID: &l.scope, ID: attID("o")})
	require.NoError(t, err)
	rec := &composerSinkRec{}
	f.s.SetSink(rec)
	_, err = l.setWithheld(l.scope, false, []string{attID("o"), itemKey("elsewhere")}, []string{"m1"})
	require.NoError(t, err)
	assert.Equal(t, []string{"o", "arrow"}, home.held("o", "arrow"))
	refs := []string{}
	for _, it := range home.composer(HomeComposerID).Withheld.Items {
		refs = append(refs, it.Ref)
	}
	assert.Subset(t, refs, []string{itemKey("o"), itemKey("arrow"), attID("arrow")}, "首页看得到")
	assert.Len(t, rec.take(), 2, "两个输入框都收到推送")

	th2 := f.scene()
	_, _, err = f.s.PutComposerDraft(f.ctx, th2.scope, ComposerDraftInput{State: `{"attachments":[{"key":"k-elsewhere","name":"a.png","size":1}]}`, Device: "d"})
	require.NoError(t, err)
	assert.Empty(t, th2.composer(th2.scope).Withheld.Items)
}

func legacyState(items ...string) string {
	var out []string
	for _, it := range items {
		name, file, _ := strings.Cut(it, "=")
		out = append(out, fmt.Sprintf(`{"key":%q,"name":%q,"size":1,"attachment":{"id":%q,"mime":"image/png"}}`, itemKey(name), file, attID(name)))
	}
	return `{"attachments":[` + strings.Join(out, ",") + `],"tokens":[]}`
}

// draft 像旧版页面那样保存草稿：附件上传时没有登记条目。
func (l lineageScene) draft(device string, items ...string) {
	l.t.Helper()
	for _, it := range items {
		name, file, _ := strings.Cut(it, "=")
		if _, err := l.st.Q.GetAttachment(l.ctx, attID(name)); err != nil {
			owner := l.scope
			require.NoError(l.t, l.st.Q.InsertAttachment(l.ctx, db.InsertAttachmentParams{ID: attID(name), ThreadID: &owner, Name: file, Mime: "image/png", CreatedAt: 1}))
		}
	}
	_, _, err := l.s.PutComposerDraft(l.ctx, l.scope, ComposerDraftInput{Text: device, State: legacyState(items...), Device: device})
	require.NoError(l.t, err)
}

// 「回到这里编辑」把一条消息的几张图一起放回草稿：只有打过码的那一家不可发送，无关的图、同名的另一张图照常，不论谁排在前面。
func TestLineageRestoredTogether(t *testing.T) {
	src := newFixture(t, Config{}).scene()
	files := []string{"shot=shot.png", "cat=cat.png", "dog=dog.png", "same=shot.png"}
	ids, inline := []string{}, []string{}
	for _, f := range files {
		name, file, _ := strings.Cut(f, "=")
		src.upload(name, file)
		ids, inline = append(ids, attID(name)), append(inline, strings.ToUpper(name))
	}
	src.chat("m1", inline, ids)
	fork := src.fork("m1")
	fork.chat("m1", inline, ids)
	grand := fork.fork("m1")
	src.annotate("x", "shot", true)
	put := func(l lineageScene, device string, order ...int) {
		items := make([]string, len(order))
		for i, n := range order {
			name, file, _ := strings.Cut(files[n], "=")
			items[i] = fmt.Sprintf(`{"key":%q,"name":%q,"size":1,"attachment":{"id":%q,"mime":"image/png"}}`, itemKey(device+name), file, attID(name))
		}
		_, _, err := l.s.PutComposerDraft(l.ctx, l.scope, ComposerDraftInput{Text: device, State: `{"attachments":[` + strings.Join(items, ",") + `],"tokens":[]}`, Device: device})
		require.NoError(t, err)
		// 同一条消息再放回一次；基于旧版本的保存进冲突副本
		assert.Equal(t, []string{attID("shot")}, l.withheldAmong(ids...), device)
		assert.Equal(t, []string{itemKey(device + "shot")}, l.withheldAmong(itemKey(device+"shot"), itemKey(device+"cat"), itemKey(device+"dog"), itemKey(device+"same")), device)
	}
	for i, l := range []lineageScene{src, fork, grand} {
		put(l, fmt.Sprintf("p%d", i), 0, 1, 2, 3)
		put(l, fmt.Sprintf("q%d", i), 3, 2, 1, 0)
	}
}

// 没有来源记录的旧副本：名字对得上的先不发送、由主人确认；名字对不上的不受影响。
func TestLineageUnknownSources(t *testing.T) {
	unsure := func(l lineageScene, name string) bool {
		for _, it := range l.composer(l.scope).Withheld.Items {
			if it.Ref == attID(name) {
				return !slices.ContainsFunc(it.Marks, func(m string) bool { return !strings.HasPrefix(m, unsureMark) })
			}
		}
		return false
	}
	t.Run("打码旧原图", func(t *testing.T) {
		l := newFixture(t, Config{}).scene()
		l.draft("devA", "o=shot.png", "old=shot-annotated.png", "cat=cat.png", "same=shot.png")
		l.draft("devB", "deep=shot-annotated-annotated.png", "dog=dog-annotated.png")
		assert.Empty(t, l.held("o", "old"))
		l.mark("o", "m1")
		assert.Equal(t, []string{"o", "old", "deep"}, l.held("o", "old", "deep", "cat", "dog", "same"))
		assert.True(t, unsure(l, "old") && unsure(l, "deep"))
		assert.False(t, unsure(l, "o"))
		// 主人确认无关之后，同一张图再打码不重复问
		l.restore("old")
		l.finish("copy", "o", "m1")
		l.redact("copy2", "copy", "m2")
		assert.Equal(t, []string{"o", "deep", "copy"}, l.held("o", "old", "deep", "copy", "copy2"))
	})
	t.Run("打码旧副本", func(t *testing.T) {
		l := newFixture(t, Config{}).scene()
		l.draft("devA", "o=shot.png", "old=shot-annotated.png", "cat=cat.png")
		l.mark("old", "m1")
		assert.Equal(t, []string{"o", "old"}, l.held("o", "old", "cat"))
		assert.True(t, unsure(l, "o"))
		// 放弃打码：由它引起的「无法确认」一并撤回
		_, err := l.s.SetWithheld(l.ctx, l.scope, WithheldInput{Refs: l.refs("old"), Marks: []string{"m1"}, Device: "d", Release: true, Withdraw: true})
		require.NoError(t, err)
		assert.Empty(t, l.held("o", "old", "cat"))
	})
	t.Run("打码之后才同步来", func(t *testing.T) {
		l := newFixture(t, Config{}).scene()
		l.upload("o", "shot.png")
		l.redact("copy", "o", "m1")
		l.draft("devB", "late=shot-annotated.png", "copy=shot-annotated.png", "cat=cat-annotated.png")
		assert.Equal(t, []string{"o", "late"}, l.held("o", "late", "copy", "cat"))
	})
	t.Run("来源都有记录", func(t *testing.T) {
		l := newFixture(t, Config{}).scene()
		l.upload("o", "image.png")
		l.upload("p", "image.png")
		l.annotate("parrow", "p", false)
		_, err := l.s.RecordDerivation(l.ctx, l.scope, DerivationInput{Child: itemKey("chat"), Name: "image-annotated.png", Device: "d"})
		require.NoError(t, err)
		l.upload("chat", "image-annotated.png")
		l.draft("devA", "o=image.png", "p=image.png", "parrow=image-annotated.png", "chat=image-annotated.png")
		l.mark("o", "m1")
		assert.Equal(t, []string{"o"}, l.held("o", "p", "parrow", "chat"))
	})
}

// 打码、恢复、登记来源、上传任意交错：结果与顺序无关，恢复的只有主人点名的那个版本。
func TestLineageConcurrentInterleavings(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	for round := range 25 {
		l := lineageScene{f, f.thread(orb, StateIdle).id}
		n := func(name string) string { return fmt.Sprintf("%sx%d", name, round) }
		l.upload(n("o"), "shot.png")
		l.annotate(n("a1"), n("o"), false)
		steps := [][]func(){
			{func() { l.redact(n("copy"), n("a1"), n("m")) }, func() { l.annotate(n("copyarrow"), n("copy"), false) }, func() { l.redact(n("copy2"), n("copyarrow"), n("m2")) }},
			// 另一台设备从原图另遮一处
			{func() { l.redact(n("other"), n("o"), n("w")) }, func() { l.annotate(n("otherarrow"), n("other"), false) }},
			// 画到一半放弃
			{func() { l.mark(n("a1"), n("half")) }, func() { assert.NoError(t, l.abandon(n("a1"), n("half"))) }},
			{func() { l.annotate(n("b1"), n("o"), false) }, func() { l.annotate(n("b2"), n("b1"), false) }, func() { l.annotate(n("b3"), n("b2"), false) }},
			{func() { l.annotate(n("c1"), n("a1"), false) }, func() { _, _ = l.derive(n("c1"), n("a1"), false, 0) }, func() { l.mark(n("a1"), n("m")) }},
			{func() {
				// 迟到的确认：列出的标记还没到，不会预先放行
				_, err := l.setWithheld(l.scope, true, l.refs(n("o")), []string{copyMark + itemKey(n("copy"))})
				if err != nil {
					requireCode(t, err, CodeWithheldChanged)
				}
			}},
		}
		rand.Shuffle(len(steps), func(i, j int) { steps[i], steps[j] = steps[j], steps[i] })
		var wg sync.WaitGroup
		for _, s := range steps {
			wg.Go(func() {
				for _, f := range s {
					f()
				}
			})
		}
		wg.Wait()
		all := []string{n("o"), n("a1"), n("b1"), n("b2"), n("b3"), n("c1"), n("copy"), n("copyarrow"), n("copy2"), n("other"), n("otherarrow")}
		require.Equal(t, all, l.held(all...), "第 %d 轮：两处打码分在两份副本里，没有一份完整", round)
		l.redact(n("full"), n("copy2"), n("m3"))
		// full 补遮之后仍缺 other 那一次，主人确认后才能发送；别的版本不动
		require.Equal(t, []string{copyMark + itemKey(n("other"))}, l.shown(n("full")).Marks, "第 %d 轮", round)
		l.restore(n("full"))
		require.Equal(t, all, l.held(append(all, n("full"))...), "第 %d 轮", round)
	}
}

// 两台设备各自从原图遮了一处：两份都缺另一处，都不可发送；在其中一份上补遮、主人确认之后只有补遮的那一份能发送。
func TestLineageTwoPartialRedactions(t *testing.T) {
	l := newFixture(t, Config{}).scene()
	l.upload("o", "shot.png")
	l.redact("x", "o", "mx")
	assert.Equal(t, []string{"o"}, l.held("o", "x"), "只打过一次码：打码副本能发送")
	l.redact("y", "o", "my")
	l.annotate("xarrow", "x", false)
	assert.Equal(t, []string{"o", "x", "y", "xarrow"}, l.held("o", "x", "y", "xarrow"))
	assert.Equal(t, []string{copyMark + itemKey("y")}, l.shown("x").Marks)
	assert.Equal(t, l.shown("x").Marks, l.shown("xarrow").Marks, "只画箭头：缺的与来源相同，不增不减")
	assert.Equal(t, []string{copyMark + itemKey("x")}, l.shown("y").Marks)

	// 界面据此并排显示：它自己打过码、缺的是哪一份
	rec := l.composer(l.scope).Withheld
	for _, it := range rec.Items {
		assert.Equal(t, !slices.Contains(l.refs("o"), it.Ref), it.Redacted, it.Ref)
	}
	require.Len(t, rec.Redactions, 2)
	for _, r := range rec.Redactions {
		require.NotNil(t, r.Ref)
		assert.True(t, r.Done)
		assert.Contains(t, []string{attID("x"), attID("y")}, *r.Ref)
	}

	l.redact("full", "x", "mfull")
	assert.Equal(t, []string{copyMark + itemKey("y")}, l.shown("full").Marks, "补遮的内容服务端看不到，仍要主人确认")
	seen := l.restore("full").Rev
	assert.Equal(t, []string{"o", "x", "y", "xarrow"}, l.held("o", "x", "y", "xarrow", "full"))
	// 在确认过的那份上接着画、接着打码都沿用确认
	_, err := l.derive("fullarrow", "full", false, seen)
	require.NoError(t, err)
	l.upload("fullarrow", "a.png")
	_, err = l.derive("full2", "fullarrow", true, seen)
	require.NoError(t, err)
	l.upload("full2", "a.png")
	assert.Equal(t, []string{"full", "fullarrow"}, l.held("full", "fullarrow", "full2"))
}

// 在打过码的那份上连续补遮：每次都只有最新的一份能发送，从不需要确认。
func TestLineageRepeatedRedactions(t *testing.T) {
	l := newFixture(t, Config{}).scene()
	l.upload("o", "shot.png")
	names := []string{"o"}
	for i := range 3 {
		next := fmt.Sprintf("p%d", i)
		l.redact(next, names[len(names)-1], "m"+next)
		assert.Equal(t, names, l.held(append(names, next)...))
		names = append(names, next)
	}
}

// 没画完的打码也让整张图不可发送；放弃之后只作废这一次，之前完整的副本恢复可发送，别的打码不动。
func TestLineageUnfinishedRedaction(t *testing.T) {
	l := newFixture(t, Config{}).scene()
	l.upload("o", "shot.png")
	l.redact("x", "o", "mx")
	l.mark("x", "half")
	l.mark("x", "half2")
	assert.Equal(t, []string{"o", "x"}, l.held("o", "x"))
	var open []string
	for _, r := range l.composer(l.scope).Withheld.Redactions {
		if !r.Done {
			open = append(open, r.Mark)
			assert.NotZero(t, r.At)
		}
	}
	assert.ElementsMatch(t, []string{"half", "half2"}, open)
	require.NoError(t, l.abandon("x", "half"))
	assert.Equal(t, []string{"half2"}, l.shown("x").Marks)
	require.NoError(t, l.abandon("x", "half2"))
	assert.Equal(t, []string{"o"}, l.held("o", "x"), "完成的那次仍然有效")

	// 登记了来源、但副本从没进过草稿也没上传（提交途中页面关了）：同样可以放弃
	l.mark("x", "m3")
	_, err := l.s.RecordDerivation(l.ctx, l.scope, DerivationInput{Child: itemKey("lost"), Parents: l.refs("x"), Redacted: true, Marks: []string{"m3"}, Name: "a.png", Device: "d"})
	require.NoError(t, err)
	assert.Equal(t, []string{copyMark + itemKey("lost")}, l.shown("x").Marks)
	// 接着在同一份副本里画的也算在它里面
	l.mark("x", "m4")
	_, err = l.s.RecordDerivation(l.ctx, l.scope, DerivationInput{Child: itemKey("lost"), Parents: l.refs("x"), Redacted: true, Marks: []string{"m4"}, Name: "a.png", Device: "d"})
	require.NoError(t, err)
	assert.Equal(t, []string{copyMark + itemKey("lost")}, l.shown("x").Marks)
	require.NoError(t, l.abandon("x", copyMark+itemKey("lost")))
	assert.Equal(t, []string{"o"}, l.held("o", "x"))
	// 放弃之后副本却还是传上来了：打码其实完成了
	l.upload("lost", "a.png")
	assert.Equal(t, []string{"o", "x"}, l.held("o", "x", "lost"))
	requireCode(t, l.abandon("x", copyMark+itemKey("lost")+lateSuffix), CodeInvalidComposerDraft)

	// 只内联、不上传的打码副本进了草稿就算画完
	l.mark("lost", "m5")
	_, err = l.s.RecordDerivation(l.ctx, l.scope, DerivationInput{Child: itemKey("inline"), Parents: l.refs("lost"), Redacted: true, Marks: []string{"m5"}, Name: "a.png", Device: "d"})
	require.NoError(t, err)
	_, _, err = l.s.PutComposerDraft(l.ctx, l.scope, ComposerDraftInput{Text: "x", State: `{"attachments":[{"key":"k-inline","name":"a.png","size":1,"local":true}]}`, Device: "d"})
	require.NoError(t, err)
	requireCode(t, l.abandon("lost", copyMark+itemKey("inline")), CodeInvalidComposerDraft)
}

// 确认只对确认框里那一份、那组标记生效；之后又有打码就整个不生效，迟到与重放都改变不了结果。
func TestLineageConfirmIsExact(t *testing.T) {
	setup := func(t *testing.T) lineageScene {
		l := newFixture(t, Config{}).scene()
		l.upload("o", "shot.png")
		l.redact("x", "o", "mx")
		l.redact("y", "o", "my")
		return l
	}
	confirm := func(l lineageScene, in WithheldInput) error {
		_, err := l.s.SetWithheld(l.ctx, l.scope, in)
		return err
	}
	t.Run("确认框打开后又打码", func(t *testing.T) {
		l := setup(t)
		old := l.shown("x")
		l.redact("z", "o", "mz")
		for range 3 {
			err := confirm(l, old)
			requireCode(t, err, CodeWithheldChanged)
			var te *Error
			require.ErrorAs(t, err, &te)
			assert.Len(t, te.Body.(apigen.WithheldChangedError).Withheld.Redactions, 3, "带回最新情况")
		}
		assert.ElementsMatch(t, []string{copyMark + itemKey("y"), copyMark + itemKey("z")}, l.shown("x").Marks, "整个不生效")
	})
	t.Run("先确认后打码再重放", func(t *testing.T) {
		l := setup(t)
		old := l.shown("x")
		require.NoError(t, confirm(l, old))
		require.NoError(t, confirm(l, old), "重放已经生效的确认")
		assert.Equal(t, []string{"o", "y"}, l.held("o", "x", "y"))
		l.redact("z", "o", "mz")
		requireCode(t, confirm(l, old), CodeWithheldChanged)
		assert.Equal(t, []string{copyMark + itemKey("z")}, l.shown("x").Marks)
	})
	t.Run("被拒绝过的确认不再生效", func(t *testing.T) {
		l := setup(t)
		old := l.shown("x")
		l.mark("o", "half")
		requireCode(t, confirm(l, old), CodeWithheldChanged)
		require.NoError(t, l.abandon("o", "half"))
		requireCode(t, confirm(l, old), CodeWithheldChanged)
		assert.Equal(t, []string{"o", "x", "y"}, l.held("o", "x", "y"))
	})
	t.Run("不预先放行", func(t *testing.T) {
		l := setup(t)
		in := l.shown("x")
		in.Marks = append(in.Marks, copyMark+itemKey("z"))
		require.NoError(t, confirm(l, in))
		l.redact("z", "o", "mz")
		assert.Equal(t, []string{copyMark + itemKey("z")}, l.shown("x").Marks)
	})
	t.Run("只能是一份", func(t *testing.T) {
		l := setup(t)
		in := l.shown("x")
		in.Refs = append(in.Refs, attID("y"))
		in.Marks = append(in.Marks, l.shown("y").Marks...)
		requireCode(t, confirm(l, in), CodeInvalidComposerDraft)
	})
	// 附件 id 只有一份，条目 key 却夹带了同源的另一份：整个拒绝，两份都不放行
	t.Run("夹带另一份的条目", func(t *testing.T) {
		l := setup(t)
		in := l.shown("x")
		in.Marks = append(in.Marks, l.shown("y").Marks...)
		for _, key := range []string{itemKey("y"), itemKey("o")} {
			for _, refs := range [][]string{{attID("x"), key}, {key, attID("x")}, {itemKey("x"), key}, {itemKey("x"), attID("x"), key}} {
				in.Refs = refs
				requireCode(t, confirm(l, in), CodeInvalidComposerDraft)
			}
		}
		assert.Equal(t, []string{"o", "x", "y"}, l.held("o", "x", "y"))
	})
	// 没有来源记录的也不能顺带认成同一份：别的附件、只给条目 key 时的另一个条目、只作为来源出现过的条目
	t.Run("夹带没有记录的", func(t *testing.T) {
		l := setup(t)
		require.NoError(t, l.st.Q.InsertAttachment(l.ctx, db.InsertAttachmentParams{ID: attID("bare"), ThreadID: withheldScope(l.scope), Name: "b.png", Mime: "image/png", Size: 1, Sha256: "bare", CreatedAt: 1}))
		_, err := l.s.RecordDerivation(l.ctx, l.scope, DerivationInput{Child: "k-child", Parents: []string{"k-source"}, Name: "c.png", Device: "d"})
		require.NoError(t, err)
		in := l.shown("x")
		for _, refs := range [][]string{{attID("x"), attID("bare")}, {itemKey("x"), "k-other"}, {attID("x"), "k-source"}} {
			in.Refs = refs
			requireCode(t, confirm(l, in), CodeInvalidComposerDraft)
		}
		assert.Equal(t, []string{"o", "x", "y"}, l.held("o", "x", "y"))
	})
	// 附件刚放回输入框、草稿还没保存：新的条目 key 服务端没见过，确认照常生效，之后别的版本不能借它放行
	t.Run("还没保存的条目", func(t *testing.T) {
		l := setup(t)
		in := l.shown("x")
		in.Refs = []string{"k-fresh", attID("x")}
		require.NoError(t, confirm(l, in))
		assert.Equal(t, []string{"o", "y"}, l.held("o", "x", "y"))
		y := l.shown("y")
		y.Refs = append(y.Refs, "k-fresh")
		requireCode(t, confirm(l, y), CodeInvalidComposerDraft)
	})
}

// 包含哪些打码以服务端记录为准：条目引用别的附件、列出多个来源，都不能让没打码的内容算作打过码。
func TestLineageForgedCoverage(t *testing.T) {
	l := newFixture(t, Config{}).scene()
	l.upload("o", "shot.png")
	l.upload("rewound", "shot.png")
	l.redact("x", "o", "mx")
	state := func(key, id string) string {
		return fmt.Sprintf(`{"attachments":[{"key":%q,"name":"a.png","size":1,"attachment":{"id":%q}}]}`, key, id)
	}
	put := func(key, id string) {
		_, _, err := l.s.PutComposerDraft(l.ctx, l.scope, ComposerDraftInput{Text: key, State: state(key, id), Device: "d"})
		require.NoError(t, err)
	}
	put(itemKey("x"), attID("o")) // 打码副本的条目指向原图
	put(itemKey("o"), attID("x")) // 原图的条目指向打码副本
	put("k-back", attID("x"))     // 回退放回来的打码副本：条目是新的
	l.redact("x2", "x", "mx2")    // 触发一次全家族重算
	assert.Equal(t, []string{"o", "x"}, l.held("o", "x", "x2"))
	assert.NotEmpty(t, l.withheldAmong("k-back"))

	// 从放回来的那份接着画：条目还没保存，只有附件 id 有记录
	put("k-back2", attID("x2"))
	_, err := l.s.RecordDerivation(l.ctx, l.scope, DerivationInput{Child: itemKey("fromback"), Parents: []string{"k-unsaved", attID("x2")}, Name: "a.png", Device: "d"})
	require.NoError(t, err)
	l.upload("fromback", "a.png")
	assert.Empty(t, l.held("fromback"))
	assert.Empty(t, l.withheldAmong("k-back2"))

	// 同时声称由原图和打码副本而来：只算两边都包含的
	_, err = l.s.RecordDerivation(l.ctx, l.scope, DerivationInput{Child: itemKey("liar"), Parents: []string{attID("x2"), attID("o")}, Name: "a.png", Device: "d"})
	require.NoError(t, err)
	l.upload("liar", "a.png")
	assert.Equal(t, []string{"liar"}, l.held("liar"))

	for _, in := range []DerivationInput{
		{Child: "new", Parents: l.refs("o"), Marks: []string{"m"}},                                     // 没打码却声称完成了打码
		{Child: "new", Parents: l.refs("o"), Redacted: true, Marks: []string{copyMark + itemKey("x")}}, // 接替别人完成的打码
	} {
		in.Name, in.Device = "a.png", "d"
		_, err := l.s.RecordDerivation(l.ctx, l.scope, in)
		requireCode(t, err, CodeInvalidComposerDraft)
	}
}

// 升级前的记录：打码副本没有记下完成了哪个标记。只打过一次码的照常能发送；分不清的先不发送，由主人确认。
func TestLineageLegacyRedactions(t *testing.T) {
	legacy := func(l lineageScene, rows ...string) {
		for _, r := range rows {
			f := strings.Fields(r) // 版本 标记
			for _, ref := range l.refs(f[0]) {
				_, err := l.st.DB.ExecContext(l.ctx, `INSERT INTO withheld_attachments (scope, thread_id, ref, mark, rev, created_at, updated_at, legacy) VALUES (?, ?, ?, ?, 1, 1, 1, 1)`, l.scope, l.scope, ref, f[1])
				require.NoError(l.t, err)
			}
		}
	}
	copied := func(l lineageScene, child, parent string) {
		l.upload(child, child+annotatedSuffix)
		for _, p := range l.refs(parent) {
			_, err := l.st.DB.ExecContext(l.ctx, `INSERT INTO attachment_lineage (scope, thread_id, child, parent, kind, name, created_at) VALUES (?, ?, ?, ?, 'redacted', '', 1)`, l.scope, l.scope, itemKey(child), p)
			require.NoError(l.t, err)
		}
	}
	t.Run("一次打码", func(t *testing.T) {
		l := newFixture(t, Config{}).scene()
		l.upload("o", "shot.png")
		copied(l, "x", "o")
		legacy(l, "o m1", "o copy:k-x")
		require.NoError(t, l.s.SettleLegacyRedactions(l.ctx))
		assert.Equal(t, []string{"o"}, l.held("o", "x"))
		// 升级后接着打码
		l.redact("x2", "x", "m2")
		assert.Equal(t, []string{"o", "x"}, l.held("o", "x", "x2"))
	})
	// 升级前画的标注副本没有来源记录：输入框里名字对得上的先不发送，不必等到再打一次码
	t.Run("来源不明的标注副本", func(t *testing.T) {
		l := newFixture(t, Config{}).scene()
		l.upload("o", "shot.png")
		copied(l, "x", "o")
		items := []string{}
		for name, file := range map[string]string{"arrow": "shot-annotated.png", "cat": "cat-annotated.png", "again": "shot.png"} {
			require.NoError(t, l.st.Q.InsertAttachment(l.ctx, db.InsertAttachmentParams{ID: attID(name), ThreadID: withheldScope(l.scope), Name: file, Mime: "image/png", Size: 1, Sha256: name, CreatedAt: 1}))
			items = append(items, fmt.Sprintf(`{"key":%q,"name":%q,"size":1,"attachment":{"id":%q,"mime":"image/png"}}`, itemKey(name), file, attID(name)))
		}
		state := `{"attachments":[` + strings.Join(items, ",") + `]}`
		_, err := l.st.DB.ExecContext(l.ctx, `INSERT INTO thread_composer_drafts (thread_id, rev, text, state, device, updated_at) VALUES (?, 1, '', ?, 'd', 1)`, l.scope, state)
		require.NoError(t, err)
		legacy(l, "o m1", "o copy:k-x")
		for range 2 {
			require.NoError(t, l.s.SettleLegacyRedactions(l.ctx))
			assert.NotEmpty(t, l.withheldAmong(attID("arrow")))
			assert.Empty(t, l.withheldAmong(attID("cat")))
			assert.Empty(t, l.held("x"))
		}
	})
	t.Run("各遮一处", func(t *testing.T) {
		l := newFixture(t, Config{}).scene()
		l.upload("o", "shot.png")
		copied(l, "x", "o")
		copied(l, "y", "o")
		legacy(l, "o m1", "o copy:k-x", "o m2", "o copy:k-y")
		require.NoError(t, l.s.SettleLegacyRedactions(l.ctx))
		require.NoError(t, l.s.SettleLegacyRedactions(l.ctx), "重复启动")
		assert.Equal(t, []string{"o", "x", "y"}, l.held("o", "x", "y"))
		l.restore("x")
		require.NoError(t, l.s.SettleLegacyRedactions(l.ctx))
		assert.Equal(t, []string{"o", "y"}, l.held("o", "x", "y"), "确认过的不再问")
	})
}

// 受理时完整的打码副本，投递前另一台设备又从原图遮了一处：重新判定，不交给 agent。同时到的不论谁先，之后再发一律拒绝。
func TestLineageRecheckedBeforeDelivery(t *testing.T) {
	f := newFixture(t, Config{})
	l := f.scene()
	th, err := f.s.get(f.ctx, l.scope)
	require.NoError(t, err)
	a := fakeAgent(64)
	attach(th, a, apigen.AgentStatusReady)
	begun := make(chan func(), 1)
	hold := true
	f.s.SetAttachments(&stubAttachments{deliver: func(ctx context.Context, ids []string) ([]DeliveredAttachment, error) {
		if hold {
			release := make(chan struct{})
			begun <- func() { close(release) }
			<-release
		}
		if err := CheckWithheld(ctx, f.st.Q, l.scope, ids); err != nil {
			return nil, err
		}
		return []DeliveredAttachment{{Name: ids[0], Path: "/a/" + ids[0], Mime: "image/png"}}, nil
	}})
	send := func(name string) (<-chan json.RawMessage, error) {
		reply := make(chan json.RawMessage, 1)
		return reply, f.s.Command(f.ctx, l.scope, json.RawMessage(`{"type":"prompt","message":"look","orynAttachments":["`+attID(name)+`"]}`), func(b json.RawMessage) { reply <- b })
	}
	l.upload("o", "shot.png")
	l.redact("x", "o", "mx")
	reply, err := send("x")
	require.NoError(t, err)
	release := <-begun
	l.redact("y", "o", "my")
	release()
	assert.Contains(t, string(<-reply), CodeAttachmentWithheld)
	assert.Empty(t, sent(a))

	hold = false
	for i := range 20 {
		n := func(name string) string { return fmt.Sprintf("%sx%d", name, i) }
		l.upload(n("o"), "shot.png")
		l.redact(n("x"), n("o"), n("mx"))
		var wg sync.WaitGroup
		wg.Go(func() { l.redact(n("y"), n("o"), n("my")) })
		wg.Go(func() {
			if _, err := send(n("x")); err != nil {
				requireCode(t, err, CodeAttachmentWithheld)
			}
		})
		wg.Wait()
		_, err := send(n("x"))
		requireCode(t, err, CodeAttachmentWithheld)
	}
}
