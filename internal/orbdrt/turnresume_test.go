package orbdrt

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// wake 是收尾之后又动起来的一段：重开、拍这一段的开头、动手、再收尾。
func (f *undoFixture) wake(id string, act func()) {
	f.t.Helper()
	f.reopen(id)
	act()
	f.shoot(id, "end", turnOthers{})
}

func (f *undoFixture) reopen(id string) {
	f.t.Helper()
	for _, repo := range f.repos {
		require.NoError(f.t, f.r.reopenSnapshot(f.t.Context(), repo.top, id))
	}
	f.shoot(id, "resume", turnOthers{})
}

func (f *undoFixture) unavailable(turn string) string {
	f.t.Helper()
	p := f.preview(turn)
	require.Len(f.t, p.Repos[0].Unavailable, 1)
	return string(p.Repos[0].Unavailable[0].Reason)
}

const tenLines = "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n"

// 撤回一次撤完几段，两段之间主人写的一个字节都不动。
func TestTurnResumeUndo(t *testing.T) {
	f := newUndoFixture(t, map[string]string{"a": tenLines, "both": tenLines, "gone": "g\n"})
	before := f.disk()
	f.turn("t", func() {
		f.write("a", "agent\n2\n3\n4\n5\n6\n7\n8\n9\n10\n")
		f.write("tmp", "x\n")
	})
	f.write("mine", "主人\n")
	f.write("both", "1\n2\n3\n4\n5\n6\n7\n8\n9\n主人\n")
	f.wake("t", func() {
		f.write("new", "补充\n")
		f.write("both", "补充\n2\n3\n4\n5\n6\n7\n8\n9\n主人\n")
		f.remove("tmp")
	})
	f.wake("t", func() { f.remove("gone") })

	assert.Equal(t, map[string]string{"a": "modify ready", "both": "modify ready+", "gone": "create ready", "new": "delete ready"}, status(f.preview("t")))
	f.undo("t")
	before["mine"], before["both"] = f.disk()["mine"], f.disk()["both"]
	assert.Equal(t, before, f.disk())
	assert.Equal(t, "主人\n", f.read("mine"))
	assert.Equal(t, "1\n2\n3\n4\n5\n6\n7\n8\n9\n主人\n", f.read("both"))
}

// 撤回之后 agent 又动：原来那次撤回照样能恢复，恢复之后这一轮也还能整个撤掉。
func TestTurnResumeAfterUndo(t *testing.T) {
	f := newUndoFixture(t, map[string]string{"a": tenLines, "again": tenLines})
	before := f.disk()
	f.turn("t", func() {
		f.write("a", "agent\n")
		f.write("again", "第一次\n2\n3\n4\n5\n6\n7\n8\n9\n10\n")
	})
	rec := f.undo("t")
	f.wake("t", func() {
		f.write("b", "补充\n")
		f.write("again", "1\n2\n3\n4\n5\n6\n7\n8\n9\n第二次\n")
	})
	assert.Equal(t, map[string]string{"a": "modify done", "again": "modify ready+", "b": "delete ready"}, status(f.preview("t")))

	res := f.restore(rec.ID)
	assert.Equal(t, 2, res.Restored)
	assert.Equal(t, "agent\n", f.read("a"))
	assert.Equal(t, "第一次\n2\n3\n4\n5\n6\n7\n8\n9\n第二次\n", f.read("again"))
	assert.Equal(t, "补充\n", f.read("b"))

	p := f.preview("t")
	require.Empty(t, p.Repos[0].Unavailable)
	assert.Equal(t, "modify ready", status(p)["a"])
	f.undo("t")
	assert.Equal(t, before, f.disk())
}

// 重开之后、收尾之前，以及哪一步没做成，都不能拿前一段当整轮。
func TestTurnResumeUnfinished(t *testing.T) {
	setup := func(t *testing.T) *undoFixture {
		f := newUndoFixture(t, map[string]string{"a": "0\n"})
		f.turn("t", func() { f.write("a", "1\n") })
		require.NoError(t, f.r.reopenSnapshot(t.Context(), f.top, "t"))
		return f
	}
	save := func(f *undoFixture, phase, reason string) {
		f.t.Helper()
		require.NoError(f.t, f.r.saveSnapshot(f.t.Context(), f.top, "t", phase, "", reason, turnNote{}))
	}
	t.Run("重开后被强杀", func(t *testing.T) {
		assert.Equal(t, "incomplete", setup(t).unavailable("t"))
	})
	t.Run("动手时被强杀", func(t *testing.T) {
		f := setup(t)
		f.shoot("t", "resume", turnOthers{})
		f.write("a", "2\n")
		assert.Equal(t, "incomplete", f.unavailable("t"))
		// 再起来接着记：都算进来，但说不清中断期间是谁改的
		f.wake("t", func() { f.write("b", "3\n") })
		p := f.preview("t")
		assert.Equal(t, map[string]string{"a": "modify ready", "b": "delete ready"}, status(p))
		assert.True(t, p.Repos[0].Mixed)
		assert.True(t, p.Repos[0].Items[0].Saved)
	})
	t.Run("第一段就被强杀", func(t *testing.T) {
		f := newUndoFixture(t, map[string]string{"a": "0\n"})
		f.shoot("t", "start", turnOthers{})
		f.write("a", "1\n")
		f.wake("t", func() { f.write("b", "3\n") })
		p := f.preview("t")
		assert.Equal(t, map[string]string{"a": "modify ready", "b": "delete ready"}, status(p))
		assert.True(t, p.Repos[0].Mixed)
	})
	t.Run("开头没拍成", func(t *testing.T) {
		f := setup(t)
		save(f, "resume", "timeout")
		f.write("b", "2\n")
		f.shoot("t", "end", turnOthers{})
		assert.Equal(t, "timeout", f.unavailable("t"))
	})
	t.Run("开头没记下就收尾", func(t *testing.T) {
		f := setup(t)
		f.shoot("t", "end", turnOthers{})
		assert.Equal(t, "incomplete", f.unavailable("t"))
	})
	t.Run("结尾没拍成", func(t *testing.T) {
		f := setup(t)
		f.shoot("t", "resume", turnOthers{})
		save(f, "end", "git_error")
		assert.Equal(t, "git_error", f.unavailable("t"))
	})
	t.Run("没起过拍", func(t *testing.T) {
		f := newUndoFixture(t, nil)
		f.wake("t", func() { f.write("a", "1\n") })
		assert.Equal(t, "incomplete", f.unavailable("t"))
	})
}

// 两段之间主人动过同一处，agent 接着又改、改回或删掉：合不出这一轮自己的结尾，整轮不撤，不能把主人的盖掉。
func TestTurnResumeOverlap(t *testing.T) {
	for _, tc := range []struct {
		name                string
		agent, owner, again func(f *undoFixture)
	}{
		{"接着改", func(f *undoFixture) { f.write("a", "1\n") }, func(f *undoFixture) { f.write("a", "主人\n") },
			func(f *undoFixture) { f.write("a", "主人和 agent\n") }},
		{"整个改回", func(f *undoFixture) { f.write("a", "1\n") }, func(f *undoFixture) { f.write("a", "主人\n") },
			func(f *undoFixture) { f.write("a", "1\n") }},
		{"只改回那一处", func(f *undoFixture) { f.write("a", strings.Replace(tenLines, "1\n", "甲\n", 1)) },
			func(f *undoFixture) { f.write("a", strings.Replace(f.read("a"), "5\n", "主人\n", 1)) },
			func(f *undoFixture) {
				f.write("a", strings.NewReplacer("主人\n", "5\n", "10\n", "乙\n").Replace(f.read("a")))
			}},
		{"删掉主人新建的", func(f *undoFixture) { f.write("a", "1\n") }, func(f *undoFixture) { f.write("own", "主人\n") },
			func(f *undoFixture) { f.remove("own") }},
		{"主人删掉的文件换成目录", func(f *undoFixture) { f.write("b", "1\n") }, func(f *undoFixture) { f.remove("a") },
			func(f *undoFixture) { f.write("a/b", "2\n") }},
		{"主人删掉的目录换成文件", func(f *undoFixture) { f.write("b", "1\n") }, func(f *undoFixture) { f.remove("dir") },
			func(f *undoFixture) { f.write("dir", "2\n") }},
		{"露出主人被忽略的", func(f *undoFixture) { f.write(".gitignore", "*.local\n") }, func(f *undoFixture) { f.write("own.local", "主人\n") },
			func(f *undoFixture) { f.remove(".gitignore") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newUndoFixture(t, map[string]string{"a": tenLines, "dir/x": "x\n"})
			f.turn("t", func() { tc.agent(f) })
			tc.owner(f)
			f.wake("t", func() { tc.again(f) })
			assert.Equal(t, "misaligned", f.unavailable("t"))
		})
	}
}

// 记下的情况跨段累计：哪一段里切换过代码、主人存过文件，整轮都算；两段之间的切换不算。
func TestTurnResumeNotes(t *testing.T) {
	setup := func(t *testing.T) *undoFixture {
		f := newUndoFixture(t, map[string]string{"a": "0\n"})
		f.git("switch", "-qc", "other")
		f.write("branch", "别的分支\n")
		f.git("add", "-A")
		f.git("commit", "-qm", "other")
		f.git("switch", "-q", "main")
		f.turn("t", func() { f.write("b", "1\n") })
		return f
	}
	t.Run("段内切换", func(t *testing.T) {
		f := setup(t)
		f.wake("t", func() { f.git("switch", "-q", "other") })
		f.wake("t", func() {})
		assert.Equal(t, string(apigen.TurnUndoHeadMoved), f.unavailable("t"))
	})
	t.Run("段间切换", func(t *testing.T) {
		f := setup(t)
		f.git("switch", "-q", "other")
		f.wake("t", func() { f.write("c", "2\n") })
		assert.Equal(t, map[string]string{"b": "delete ready", "c": "delete ready"}, status(f.preview("t")))
	})
	t.Run("段内存过", func(t *testing.T) {
		f := setup(t)
		f.reopen("t")
		f.write("mine", "1\n")
		f.shoot("t", "end", turnOthers{saved: []string{f.path("mine")}})
		f.wake("t", func() {})
		p := f.preview("t")
		assert.True(t, p.Repos[0].Mixed)
		for _, it := range p.Repos[0].Items {
			assert.Equal(t, it.File.Path == "mine", it.Saved, it.File.Path)
		}
	})
}

// 升级之前拍的快照：没动过的照旧能看能撤；没记切换情况的又动起来，仍然只能看。
func TestTurnResumeOldRecords(t *testing.T) {
	f := newUndoFixture(t, map[string]string{"a": "0\n"})
	f.turn("noted", func() { f.write("a", "1\n") })
	ctx := t.Context()
	start, _ := f.r.captureTree(ctx, f.top)
	require.NoError(t, f.r.saveSnapshot(ctx, f.top, "legacy", "start", start, "", turnNote{}))
	f.write("b", "1\n")
	end, _ := f.r.captureTree(ctx, f.top)
	require.NoError(t, f.r.saveSnapshot(ctx, f.top, "legacy", "end", end, "", turnNote{}))

	assert.Empty(t, f.preview("noted").Repos[0].Unavailable)
	f.wake("legacy", func() { f.write("c", "1\n") })
	assert.Equal(t, "legacy", f.unavailable("legacy"))
	rng, why := f.r.snapshotRange(ctx, f.top, "legacy")
	require.Empty(t, why)
	assert.Equal(t, start, rng.from)
	assert.NotEqual(t, end, rng.to)
	assert.Empty(t, f.preview("noted").Repos[0].Unavailable)
}
