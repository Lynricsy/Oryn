package library

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

func TestSandboxPath(t *testing.T) {
	f := File{ID: "afl_1", Name: "a b.txt", Scope: ScopeConversation, ThreadID: "T-1"}
	assert.Equal(t, "~/library/threads/T-1/afl_1/a b.txt", SandboxPath(f))
	f.Scope = ScopeShared
	assert.Equal(t, "~/library/shared/afl_1/a b.txt", SandboxPath(f))
}

func TestSnapshotSourceRequiresVisibleBoundLibraryPath(t *testing.T) {
	s, st, _, _ := newSvc(t)
	ctx := t.Context()
	tid, other := ids.Thread(), ids.Thread()
	mkThread(t, st, tid)
	mkThread(t, st, other)
	f, err := s.Put(ctx, PutParams{Name: "交付 1.zip", ThreadID: tid, Source: SourceAssistant, R: strings.NewReader("archive")})
	require.NoError(t, err)
	tf := ThreadFiles{S: s}
	p := SandboxPath(f)
	src, err := tf.SnapshotSource(ctx, tid, p)
	require.NoError(t, err)
	assert.Equal(t, s.path(f.ID), src.Path)
	assert.Equal(t, f.Sha256, src.SHA256)
	_, err = tf.SnapshotSource(ctx, other, p)
	require.ErrorIs(t, err, ErrForbidden)
	for _, invalid := range []string{p + ".png", strings.Replace(p, tid, other, 1), "~/library/shared/" + f.ID + "/" + f.Name} {
		_, err = tf.SnapshotSource(ctx, tid, invalid)
		require.Error(t, err, invalid)
	}
	require.NoError(t, s.SetScope(ctx, f.ID, ScopeShared))
	f.Scope = ScopeShared
	_, err = tf.SnapshotSource(ctx, other, SandboxPath(f))
	require.NoError(t, err)
	upload, err := s.Upload(ctx, "draft.txt", tid, strings.NewReader("draft"))
	require.NoError(t, err)
	_, err = tf.SnapshotSource(ctx, tid, SandboxPath(upload))
	require.ErrorIs(t, err, ErrForbidden)
}

// 回复里能显示的文件由归属决定，不看路径写的是哪个对话；共享状态变化后，附件块给过的旧写法继续认。
func TestReplySource(t *testing.T) {
	s, st, _, _ := newSvc(t)
	ctx := t.Context()
	tid, other := ids.Thread(), ids.Thread()
	mkThread(t, st, tid)
	mkThread(t, st, other)
	put := func(p PutParams) File {
		t.Helper()
		p.Source, p.R = SourceAssistant, strings.NewReader(p.Name)
		f, err := s.Put(ctx, p)
		require.NoError(t, err)
		return f
	}
	own := put(PutParams{Name: "图 #1.png", ThreadID: tid})
	foreign := put(PutParams{Name: "secret.png", ThreadID: other})
	shared := put(PutParams{Name: "logo.png", ThreadID: other, Scope: ScopeShared})
	loose := put(PutParams{Name: "loose.png", Scope: ScopeShared})
	tf := ThreadFiles{S: s}
	source := func(thread, target string) (threads.LibrarySource, bool) {
		t.Helper()
		src, ok, err := tf.ReplySource(ctx, thread, target)
		require.NoError(t, err)
		return src, ok
	}
	for _, c := range []struct {
		target string
		f      File
	}{
		{"~/library/threads/" + tid + "/" + own.ID + "/图 #1.png", own},
		{"~/library/shared/" + shared.ID + "/logo.png", shared},
		{"~/library/threads/" + tid + "/" + own.ID + "/%E5%9B%BE%20%231.png", own},
		{"~/library/threads/" + other + "/" + shared.ID + "/logo.png", shared},
		{"~/library/shared/" + loose.ID + "/loose.png", loose},
	} {
		src, ok := source(tid, c.target)
		require.True(t, ok, c.target)
		assert.Equal(t, threads.LibrarySource{Path: s.path(c.f.ID), SHA256: c.f.Sha256, Size: c.f.Size}, src)
	}
	for _, target := range []string{
		"~/library/threads/" + other + "/" + foreign.ID + "/secret.png",
		// 把别的文件 id 放进自己的目录、共享目录
		"~/library/threads/" + tid + "/" + foreign.ID + "/secret.png",
		"~/library/shared/" + foreign.ID + "/secret.png",
		"~/library/threads/" + tid + "/../" + other + "/" + foreign.ID + "/secret.png",
		// 借自己或共享文件的 id 指向别处
		"~/library/threads/" + other + "/" + own.ID + "/图 #1.png",
		"~/library/threads/" + tid + "/" + own.ID + "/../" + own.ID + "/图 #1.png",
		"~/library/threads/" + tid + "/" + own.ID + "/secret.png",
		"~/library/threads//" + loose.ID + "/loose.png",
		"/etc/" + own.ID + "/图 #1.png",
		"/home/oryn/library/threads/" + tid + "/" + own.ID + "/图 #1.png",
		"file:///home/oryn/library/shared/" + shared.ID + "/logo.png",
		"~/library/SHARED/" + shared.ID + "/logo.png",
		"~/library/shared/" + strings.ToUpper(shared.ID) + "/logo.png",
		"~/library/shared/" + shared.ID + "/%256Cogo.png",
		"~/library/shared/" + shared.ID + "/%2E%2E/" + shared.ID + "/logo.png",
		"~/library%2Fshared/" + shared.ID + "/logo.png",
		"~/library/shared/" + ids.New("afl") + "/none.png",
		"", ".", "/",
	} {
		src, ok := source(tid, target)
		assert.False(t, ok, target)
		assert.Zero(t, src, target)
	}

	// 共享之后，附件块里给过的对话路径仍能显示；收回共享后只有所属对话能看
	target := SandboxPath(own)
	require.NoError(t, s.SetScope(ctx, own.ID, ScopeShared))
	for _, thread := range []string{tid, other} {
		_, ok := source(thread, target)
		assert.True(t, ok, thread)
	}
	require.NoError(t, s.SetScope(ctx, own.ID, ScopeConversation))
	_, ok := source(tid, "~/library/shared/"+own.ID+"/图 #1.png")
	assert.True(t, ok)
	_, ok = source(other, target)
	assert.False(t, ok)

	// 上传了还没发出的、已删除的都不能显示
	draft, err := s.Upload(ctx, "draft.png", tid, strings.NewReader("draft"))
	require.NoError(t, err)
	_, ok = source(tid, SandboxPath(draft))
	assert.False(t, ok)
	require.NoError(t, s.Delete(ctx, own.ID))
	_, ok = source(tid, target)
	assert.False(t, ok)
}

// ThreadFiles 在调用方的事务里绑定，按顺序返回沙箱路径；业务错误转成 *threads.Error，出错时全部不绑定。
func TestThreadFilesBindTx(t *testing.T) {
	s, st, _, _ := newSvc(t)
	ctx := context.Background()
	tid, other := ids.Thread(), ids.Thread()
	mkThread(t, st, tid)
	mkThread(t, st, other)
	a, err := s.Upload(ctx, "a.txt", "", strings.NewReader("aaa"))
	require.NoError(t, err)
	b, err := s.Put(ctx, PutParams{Name: "b.md", ThreadID: other, Scope: ScopeShared, Source: SourceOrb, R: strings.NewReader("b")})
	require.NoError(t, err)
	mine, err := s.Upload(ctx, "c.txt", other, strings.NewReader("c"))
	require.NoError(t, err)

	tf := ThreadFiles{S: s}
	var got []threads.DeliveredAttachment
	require.NoError(t, st.Tx(ctx, func(q *db.Queries) error {
		var err error
		got, err = tf.BindTx(ctx, q, tid, []string{a.ID, b.ID})
		return err
	}))
	assert.Equal(t, []threads.DeliveredAttachment{
		{ID: a.ID, Name: "a.txt", Mime: a.Mime, Size: 3, Path: "~/library/threads/" + tid + "/" + a.ID + "/a.txt"},
		{ID: b.ID, Name: "b.md", Mime: b.Mime, Size: 1, Path: "~/library/shared/" + b.ID + "/b.md"},
	}, got)
	f, err := s.Get(ctx, a.ID)
	require.NoError(t, err)
	assert.True(t, f.Bound)
	assert.Equal(t, tid, f.ThreadID)

	fresh, err := s.Upload(ctx, "d.txt", "", strings.NewReader("d"))
	require.NoError(t, err)
	for id, code := range map[string]string{mine.ID: "invalid", "afl_00000000000000000000000000": "not_found"} {
		err := st.Tx(ctx, func(q *db.Queries) error {
			_, err := tf.BindTx(ctx, q, tid, []string{fresh.ID, id})
			return err
		})
		var te *threads.Error
		require.ErrorAs(t, err, &te, id)
		assert.Equal(t, code, te.Code, id)
	}
	f, err = s.Get(ctx, fresh.ID)
	require.NoError(t, err)
	assert.False(t, f.Bound, "出错时全部不绑定")
}
