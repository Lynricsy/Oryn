package threads

import (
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

func (l lineageScene) mark(name, mark string) {
	l.t.Helper()
	_, err := l.setWithheld(l.scope, false, l.refs(name), []string{mark})
	assert.NoError(l.t, err)
}

// restore 撤销主人眼下看得到的全部标记（附件条上的「恢复」）。
func (l lineageScene) restore(name string) apigen.WithheldAttachments {
	l.t.Helper()
	var marks []string
	for _, it := range l.composer(l.scope).Withheld.Items {
		if slices.Contains(l.refs(name), it.Ref) {
			marks = append(marks, it.Marks...)
		}
	}
	require.NotEmpty(l.t, marks, name)
	out, err := l.setWithheld(l.scope, true, l.refs(name), marks)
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
			l.mark(target, "m1")
			l.annotate("copy", target, true)
			l.annotate("copyarrow", "copy", false)
			assert.Equal(t, []string{"o", "crop", "arrow", "sib", "sibchild"}, l.held(all...))

			// 打码副本再打码：它自己与它没打码的后代也不能发了，第二份打码副本可以
			l.mark("copyarrow", "m2")
			l.annotate("copy2", "copyarrow", true)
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
	l.mark("o", "m1")
	l.annotate("copy", "o", true)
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
	l.mark("arrow", "m1")
	l.annotate("copy", "arrow", true)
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
	assert.Empty(t, l.held("o"))
}

// 撤销打码：标记从它传到过的全部版本上撤回；已经完成的打码不受影响，重放也不复活。
func TestLineageWithdraw(t *testing.T) {
	l := newFixture(t, Config{}).scene()
	l.upload("o", "shot.png")
	l.annotate("arrow", "o", false)
	l.annotate("sib", "o", false)
	withdraw := func(name string, marks ...string) error {
		_, err := l.s.SetWithheld(l.ctx, l.scope, WithheldInput{Refs: l.refs(name), Marks: marks, Device: "devA", Release: true, Withdraw: true})
		return err
	}
	l.mark("arrow", "m1")
	require.Len(t, l.held("o", "arrow", "sib"), 3)
	require.NoError(t, withdraw("arrow", "m1"))
	assert.Empty(t, l.held("o", "arrow", "sib"))
	l.mark("arrow", "m1")
	l.annotate("late", "arrow", false)
	assert.Empty(t, l.held("o", "arrow", "sib", "late"), "作废的标记不再传递")
	// 撤回先到、登记后到
	require.NoError(t, withdraw("arrow", "m2"))
	l.mark("arrow", "m2")
	assert.Empty(t, l.held("o", "arrow", "sib", "late"))

	l.mark("arrow", "m3")
	l.annotate("copy", "arrow", true)
	require.NoError(t, withdraw("arrow", "m3"))
	assert.Len(t, l.held("o", "arrow", "sib", "late"), 4, "打码已经完成")
	requireCode(t, withdraw("arrow", copyMark+itemKey("copy")), CodeInvalidComposerDraft)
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
		{Child: itemKey("arrow")}, // 改口说没有来源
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
		l.annotate("copy", "o", true)
		l.mark("o", "m2")
		assert.Equal(t, []string{"o", "deep"}, l.held("o", "old", "deep", "copy"))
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
		l.mark("o", "m1")
		l.annotate("copy", "o", true)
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
			{func() { l.mark(n("a1"), "m1") }, func() { l.annotate(n("copy"), n("a1"), true) }},
			{func() { l.annotate(n("b1"), n("o"), false) }, func() { l.annotate(n("b2"), n("b1"), false) }, func() { l.annotate(n("b3"), n("b2"), false) }},
			{func() { l.annotate(n("c1"), n("a1"), false) }, func() { _, _ = l.derive(n("c1"), n("a1"), false, 0) }, func() { l.mark(n("a1"), "m1") }},
			{func() {
				// 恢复 o，可能先于登记到达
				_, err := l.setWithheld(l.scope, true, l.refs(n("o")), []string{"m1", copyMark + itemKey(n("copy"))})
				assert.NoError(t, err)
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
		require.Equal(t, []string{n("a1"), n("b1"), n("b2"), n("b3"), n("c1")},
			l.held(n("o"), n("a1"), n("b1"), n("b2"), n("b3"), n("c1"), n("copy")), "第 %d 轮", round)
	}
}
