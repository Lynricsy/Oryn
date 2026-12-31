package ownermem_test

import (
	"context"
	"database/sql"
	"fmt"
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

func TestLegacyForgottenEntryRenumberedDuringExclusion(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	e.enable(t)
	e.thread(t, "x", "assistant", "idle", 0, time.Hour)
	c := chain{e: e}
	quote := "记住旧话"
	c.say(t, "user", quote)
	c.say(t, "assistant", "旧答复")
	c.say(t, "user", "水位后的新话")
	e.exec(t, `INSERT INTO owner_memory_sources(thread_id,kind,created_at,updated_at,progress) VALUES ('x','conv',1,1,'{"forgot":3}')`)
	_, err := e.svc.PutExclusion(ctx, apigen.OwnerMemoryExclusionThread, "x")
	require.NoError(t, err)

	// 模拟重发：条目 id 沿用，重新分配的 seq 已全部超过旧水位。
	e.exec(t, `DELETE FROM entries WHERE thread_id = 'x'`)
	c = chain{e: e}
	c.say(t, "user", quote)
	c.say(t, "assistant", "旧答复")
	c.say(t, "user", "水位后的新话")
	require.NoError(t, e.svc.DeleteExclusion(ctx, apigen.OwnerMemoryExclusionThread, "x", new(false)))
	require.Equal(t, 1, c.scan(t))
	assert.Equal(t, "主人：水位后的新话", e.retainedText(0))
	got, err := e.svc.Remember(ctx, "x", quote, &quote)
	require.NoError(t, err)
	assert.Equal(t, apigen.OwnerMemoryExplicitPending, got.Status)
}

func TestLegacyForgottenBeforeReplay(t *testing.T) {
	ctx := context.Background()
	for _, stage := range []string{"启动", "关闭时启动", "写入", "核对原话"} {
		t.Run(stage, func(t *testing.T) {
			e := newEnv(t, true)
			if stage != "关闭时启动" {
				e.enable(t)
			}
			if stage == "写入" || stage == "核对原话" {
				require.Zero(t, e.scan(t)) // 首次扫描结束后才遇到旧进度
			}
			e.thread(t, "x", "assistant", "idle", 0, time.Hour)
			c := chain{e: e}
			q := "记住旧要求"
			c.skill(t, "技能正文", q)
			e.exec(t, `INSERT INTO owner_memory_sources(thread_id,kind,created_at,updated_at,progress) VALUES ('x','conv',1,1,'{"forgot":2}')`)
			checkQuote := func() {
				t.Helper()
				got, err := e.svc.Remember(ctx, "x", q, &q)
				require.NoError(t, err)
				assert.Equal(t, apigen.OwnerMemoryExplicitPending, got.Status)
			}
			switch stage {
			case "核对原话":
				checkQuote()
			case "写入":
				require.Equal(t, 1, e.scan(t))
			default:
				e.exec(t, `UPDATE owner_memory_sources SET last_message_at = (SELECT last_message_at FROM threads WHERE id = 'x')`)
				require.Zero(t, e.scan(t)) // 还没到期的来源也要补
			}
			require.Zero(t, e.retainCount())
			e.exec(t, `DELETE FROM entries WHERE thread_id = 'x'`)
			c = chain{e: e}
			c.skill(t, "技能正文", q)
			if stage == "关闭时启动" {
				e.enable(t)
			}
			c.say(t, "user", "升级后新话")
			require.Equal(t, 1, c.scan(t))
			assert.Equal(t, "主人：升级后新话", e.retainedText(0))
			checkQuote()
		})
	}
}

func TestLegacyForgottenResumeAfterFailure(t *testing.T) {
	var cfg ownermem.Config
	e := newEnv(t, true, func(c *ownermem.Config) { cfg = *c })
	// 跨过一页，在第二页模拟写失败；第一批不能回滚，失败的来源下次仍要补。
	for i := range 22 {
		id := fmt.Sprintf("t%02d", i)
		e.thread(t, id, "assistant", "idle", 1, time.Hour)
		e.exec(t, `INSERT INTO owner_memory_sources(thread_id,kind,created_at,updated_at,progress) VALUES (?,'conv',1,1,'{"forgot":3}')`, id)
	}
	e.exec(t, `CREATE TRIGGER fail_once BEFORE UPDATE OF progress ON owner_memory_sources
		WHEN NEW.thread_id = 't20' BEGIN SELECT RAISE(FAIL, '中断补齐'); END`)
	_, err := e.svc.Scan(context.Background())
	require.ErrorContains(t, err, "中断补齐")
	e.exec(t, `DROP TRIGGER fail_once`)
	// 成功的来源已经重排。重启后即使旧序号下什么都没有，也不能把补好的界限覆盖成空。
	e.exec(t, `DELETE FROM entries WHERE thread_id = 't00'`)
	e.turns(t, "t00", 0, 1)
	e.svc = ownermem.New(cfg)
	require.Zero(t, e.scan(t))
	for _, id := range []string{"t00", "t20", "t21"} {
		e.exec(t, `DELETE FROM entries WHERE thread_id = ?`, id)
		e.turns(t, id, 0, 2)
	}
	e.enable(t)
	require.Equal(t, 22, e.scan(t)+e.scan(t))
	body := e.retainedText(0)
	assert.NotContains(t, body, "第 0 个问题")
	assert.Equal(t, 3, strings.Count(body, "第 1 个问题"))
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
