package ownermem_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ownermem"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func (e *env) retainedText(from int) string {
	e.hs.mu.Lock()
	defer e.hs.mu.Unlock()
	var lines []string
	for _, batch := range e.hs.retains[from:] {
		for _, item := range batch {
			lines = append(lines, item["content"].(string))
		}
	}
	return strings.Join(lines, "\n")
}

func TestConfirmedRestoreOnlyAfterLastExclusion(t *testing.T) {
	ctx := context.Background()
	const thread = apigen.OwnerMemoryExclusionThread
	for _, tc := range []struct {
		name                          string
		both, confirmFirst, scanFirst bool
	}{
		{name: "清理前确认"},
		{name: "清理后确认", scanFirst: true},
		{name: "先取消普通排除", both: true, scanFirst: true},
		{name: "先确认恢复", both: true, confirmFirst: true, scanFirst: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, true)
			e.enable(t)
			e.thread(t, "x", "assistant", "idle", 0, time.Hour)
			c := chain{e: e}
			q := "记住旧话"
			c.say(t, "user", q)
			require.Equal(t, 1, c.scan(t))
			_, err := e.svc.ForgetSource(ctx, "x")
			require.NoError(t, err)
			_, err = e.mem.ForgetThread(ctx, "x")
			require.NoError(t, err)
			if tc.both {
				_, err = e.svc.PutExclusion(ctx, thread, "x")
				require.NoError(t, err)
			}
			if tc.scanFirst {
				require.Zero(t, e.scan(t))
			}
			if tc.both {
				require.NoError(t, e.svc.DeleteExclusion(ctx, thread, "x", &tc.confirmFirst))
				require.Zero(t, e.scan(t))
			}
			got, err := e.svc.Remember(ctx, "x", q, &q)
			require.NoError(t, err)
			assert.Equal(t, apigen.OwnerMemoryExplicitPending, got.Status, "未完全恢复时旧话不能直接生效")
			before := e.retainCount()
			require.NoError(t, e.svc.DeleteExclusion(ctx, thread, "x", new(!tc.confirmFirst)))
			e.scan(t)
			assert.Equal(t, "主人："+q, e.retainedText(before))
			got, err = e.svc.Remember(ctx, "x", q, &q)
			require.NoError(t, err)
			assert.Equal(t, apigen.OwnerMemoryExplicitActive, got.Status)
			// 上一次确认的重试不能解除后来新设的水位。
			_, err = e.svc.ForgetSource(ctx, "x")
			require.NoError(t, err)
			require.NoError(t, e.svc.DeleteExclusion(ctx, thread, "x", new(true)))
			got, err = e.svc.Remember(ctx, "x", q, &q)
			require.NoError(t, err)
			assert.Equal(t, apigen.OwnerMemoryExplicitPending, got.Status)
		})
	}
}

// 旧版本只记录了本线程的序号水位。副本生成时仍要从父线程找出水位前的条目。
func TestForkFromLegacyForgottenSource(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	e.enable(t)
	e.thread(t, "src", "work", "idle", 1, time.Hour)
	e.thread(t, "x", "work", "idle", 0, time.Hour)
	e.exec(t, `INSERT INTO owner_memory_sources(thread_id,kind,created_at,updated_at,progress) VALUES ('src','thread',1,1,'{"forgot":3}')`)
	require.NoError(t, e.st.Q.InheritOwnerMemoryBoundary(ctx, db.InheritOwnerMemoryBoundaryParams{Source: "src", Fork: "x", Now: 1}))
	e.exec(t, `DELETE FROM threads WHERE id = 'src'`)
	e.turns(t, "x", 0, 2)
	e.scan(t)
	body := e.retainedText(0)
	assert.NotContains(t, body, "第 0 个问题")
	assert.Contains(t, body, "第 1 个问题")
}

func TestForgottenEntryRenumbered(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	e.enable(t)
	e.thread(t, "x", "assistant", "idle", 0, time.Hour)
	c := chain{e: e}
	q := "记住旧话"
	c.say(t, "user", q)
	require.Equal(t, 1, c.scan(t))
	_, err := e.svc.ForgetSource(ctx, "x")
	require.NoError(t, err)
	// 转录重发时原条目可能换到新的序号。
	e.exec(t, `DELETE FROM entries WHERE thread_id = 'x'`)
	c = chain{e: e}
	c.say(t, "user", q)
	c.say(t, "user", "重发后的新话")
	before := e.retainCount()
	require.Equal(t, 1, c.scan(t))
	assert.Equal(t, "主人：重发后的新话", e.retainedText(before))
	got, err := e.svc.Remember(ctx, "x", q, &q)
	require.NoError(t, err)
	assert.Equal(t, apigen.OwnerMemoryExplicitPending, got.Status)
}

func TestForgottenSourceSurvivesExclusion(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name                      string
		project, disabled, during bool
	}{
		{name: "对话"},
		{name: "项目", project: true},
		{name: "排除期间发言", during: true},
		{name: "关闭时排除再启动", disabled: true, during: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var cfg ownermem.Config
			e := newEnv(t, true, func(c *ownermem.Config) { cfg = *c })
			e.enable(t)
			e.thread(t, "x", "assistant", "idle", 0, time.Hour)
			kind, target := apigen.OwnerMemoryExclusionThread, "x"
			if tc.project {
				kind, target = apigen.OwnerMemoryExclusionProject, "p"
				require.NoError(t, e.st.Q.CreateProject(ctx, db.CreateProjectParams{ID: target, Name: "项目", CreatedAt: 1, UpdatedAt: 1}))
				e.exec(t, `UPDATE threads SET project_id = 'p' WHERE id = 'x'`)
			}
			c := chain{e: e}
			c.say(t, "user", "记住旧话")
			c.skill(t, "技能正文", "记住旧技能要求")
			require.Equal(t, 1, c.scan(t))
			_, err := e.svc.ForgetSource(ctx, "x")
			require.NoError(t, err)
			if tc.disabled {
				// 遗忘后再形成真正需要清理的新块。
				c.say(t, "user", "遗忘后新话")
				require.Equal(t, 1, c.scan(t))
				_, err = e.svc.PutSettings(ctx, apigen.OwnerMemorySettingsUpdate{Enabled: false})
				require.NoError(t, err)
			}
			_, err = e.svc.PutExclusion(ctx, kind, target)
			require.NoError(t, err)
			if tc.disabled {
				require.Len(t, e.hs.deletes, 1)
				e.enable(t)
			}
			if tc.during {
				c.say(t, "user", "排除期间新话")
			}
			before := e.retainCount()
			require.Zero(t, c.scan(t))
			require.Equal(t, before, e.retainCount())
			if tc.disabled {
				require.Len(t, e.hs.deletes, 2)
			}
			left, err := e.st.Q.ListExcludedOwnerMemorySources(ctx, 1)
			require.NoError(t, err)
			assert.Empty(t, left, "只剩水位的来源不应占用后续清理批次")
			e.svc = ownermem.New(cfg)
			checkOld := func(quote string) {
				t.Helper()
				got, err := e.svc.Remember(ctx, "x", "不能直接生效", &quote)
				require.NoError(t, err)
				assert.Equal(t, apigen.OwnerMemoryExplicitPending, got.Status, quote)
			}
			checkOld("记住旧话")
			require.NoError(t, e.svc.DeleteExclusion(ctx, kind, target, new(false)))
			checkOld("记住旧技能要求")
			before = e.retainCount()
			e.scan(t)
			want := ""
			if tc.disabled {
				want = "主人：遗忘后新话\n"
			}
			if tc.during {
				want += "主人：排除期间新话"
			}
			assert.Equal(t, want, e.retainedText(before), "取消后立即重扫")
			before = e.retainCount()
			c.say(t, "user", "取消后新话")
			e.setFake(func(f *fakeHS) { f.failRetain = true })
			require.Zero(t, c.scan(t))
			e.setFake(func(f *fakeHS) { f.failRetain = false })
			e.exec(t, `UPDATE threads SET transcript_rev = transcript_rev + 1 WHERE id = 'x'`)
			e.now = e.now.Add(time.Minute)
			require.Equal(t, 1, e.scan(t))
			assert.Equal(t, strings.TrimPrefix(want+"\n主人：取消后新话", "\n"), e.retainedText(before), "重试并强制整条重建")
			checkOld("记住旧话")
			require.Zero(t, e.scan(t))
			e.exec(t, `DELETE FROM threads WHERE id = 'x'`)
			e.scan(t)
			_, err = e.st.Q.GetOwnerMemorySource(ctx, "x")
			assert.ErrorIs(t, err, sql.ErrNoRows)
		})
	}
}
