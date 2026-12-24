package server

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// M44 端到端（计划步骤 10，S10）：真实的 orynd、协调宿主（沙箱里的 fakeomp），假 Hindsight 与假时钟。
// 主人经 REST 建第二个 Bot → 两条主线各自用 tell_owner 说话 → 交给第二个 Bot 的定时，收件只进它的主线 →
// 它写的技能只出现在它对话的 --skills 白名单与下发文件里 → remember scope=self 进它的私有 bank →
// 归档后它的定时暂停（bot_archived）、主线归档，取消归档后恢复。
//
// fakeomp 的 `hosttool <工具> <json>` 行发起一次宿主工具调用，回合最后的 assistant 文本是
// `host:<工具>:<ok|error>:<结果前 200 字符>`。协调宿主里 agent 的转储写在协调 orb 的 HOME 下的
// .fakeomp-dump/<线程 id>.json（每次启动覆盖）。

// m44Env 是一套 M44 栈。
type m44Env struct {
	*stack
	clk   *schedClock
	hs    *m44Hindsight
	home  string // 协调 orb 的 HOME（omp-home 在 .omp/agent 下）
	dumps string
	mainA string // 主 Bot 的主线
	bot   apigen.Bot
	mainB string // 第二个 Bot 的主线
	// 定时：交给第二个 Bot 的 new_thread、第二个 Bot 主线上的提醒、交给主 Bot 的对照组
	schedB, remindB, schedA string
}

func TestE2EM44(t *testing.T) {
	activateMemory(t)
	useM19Notify(t)
	clk := useSchedClock(t)
	s, coordDir := newM9Stack(t)
	e := &m44Env{stack: s, clk: clk, hs: newM44Hindsight(t)}
	e.setup(t, coordDir)

	steps := []struct {
		name string
		fn   func(*testing.T)
	}{
		{"主人建第二个Bot", e.stepCreateBot},
		{"两条主线各自说话", e.stepTellOwner},
		{"定时交给第二个Bot", e.stepScheduleHandOff},
		{"技能隔离", e.stepSkills},
		{"私有记忆", e.stepRememberSelf},
		{"归档与取消归档", e.stepArchive},
	}
	for _, st := range steps {
		ok := t.Run(st.name, func(sub *testing.T) {
			e.stack.t = sub
			defer func() { e.stack.t = t }()
			st.fn(sub)
		})
		if !ok {
			t.Fatalf("%s 失败，后续步骤依赖它，停止", st.name)
		}
	}
}

// setup：配置 M16 记忆（假 Hindsight）并打开助手记忆（remember 只在助手记忆运行时可用）；取主 Bot 的主线，
// 在协调 orb 的 HOME 下建 fakeomp 的转储目录。
func (e *m44Env) setup(t *testing.T, coordDir string) {
	e.rest("PUT", "/api/v1/memory/settings", map[string]any{"enabled": true, "hindsightUrl": e.hs.srv.URL}, nil, 200)
	e.rest("POST", "/api/v1/memory/env-file", nil, nil, 200)
	e.rest("PUT", "/api/v1/owner-memory/settings", map[string]any{"enabled": true, "ownerNames": []string{"阿岚"}}, nil, 200)

	var main apigen.ThreadEnvelope
	e.rest("GET", "/api/v1/assistant/main", nil, &main, 200)
	e.mainA = main.Thread.ID
	row := e.threadRow(e.mainA)
	require.NotNil(t, row.OrbID)
	e.home = filepath.Join(coordDir, "homes", *row.OrbID)
	// HOME 由协调宿主建（属主可能是降权账号）：等它出现再在里面建转储目录
	require.Eventually(t, func() bool {
		fi, err := os.Stat(e.home)
		return err == nil && fi.IsDir()
	}, 60*time.Second, 50*time.Millisecond, "协调 orb 的 HOME 出现")
	e.dumps = filepath.Join(e.home, ".fakeomp-dump")
	require.NoError(t, os.Mkdir(e.dumps, 0o777))
	require.NoError(t, os.Chmod(e.dumps, 0o777))
}

// ---------------------------------------------------------------- 步骤

// 1. 主人经 REST 建第二个 Bot：createdBy = owner、8 位短 id；建好即有自己的主线，与主 Bot 的主线不同；
// 旧路径 /assistant/main 仍是主 Bot 的主线。
func (e *m44Env) stepCreateBot(t *testing.T) {
	var created apigen.BotCreated
	e.rest("POST", "/api/v1/bots", map[string]any{"name": "侦察兵", "title": "调研员", "persona": "只做调研，结论先行。"}, &created, 201)
	b := created.Bot
	e.bot = b
	assert.False(t, b.IsPrimary)
	assert.Equal(t, "owner", b.CreatedBy)
	assert.Regexp(t, regexp.MustCompile(`^[a-z2-7]{8}$`), b.ShortID)
	assert.Nil(t, created.Warning, "1 个专职 Bot 不提醒")
	require.NotNil(t, b.Name)
	assert.Equal(t, "侦察兵", *b.Name)

	var list apigen.BotList
	e.rest("GET", "/api/v1/bots", nil, &list, 200)
	require.Len(t, list.Bots, 2)
	assert.Equal(t, "bot_primary", list.Bots[0].ID, "主 Bot 在前")
	assert.Equal(t, b.ID, list.Bots[1].ID)

	var mb apigen.ThreadEnvelope
	e.rest("GET", "/api/v1/bots/"+b.ID+"/main", nil, &mb, 200)
	e.mainB = mb.Thread.ID
	require.NotNil(t, mb.Thread.Main)
	assert.True(t, *mb.Thread.Main)
	require.NotNil(t, mb.Thread.BotID)
	assert.Equal(t, b.ID, *mb.Thread.BotID)
	assert.NotEqual(t, e.mainA, e.mainB, "两条主线是不同的线程")

	var ma apigen.ThreadEnvelope
	e.rest("GET", "/api/v1/assistant/main", nil, &ma, 200)
	assert.Equal(t, e.mainA, ma.Thread.ID, "旧路径仍是主 Bot 的主线")
	require.NotNil(t, ma.Thread.BotID)
	assert.Equal(t, "bot_primary", *ma.Thread.BotID)
	e.rest("GET", "/api/v1/bots/bot_primary/main", nil, &ma, 200)
	assert.Equal(t, e.mainA, ma.Thread.ID)
	// 再取一次不新建
	e.rest("GET", "/api/v1/bots/"+b.ID+"/main", nil, &mb, 200)
	assert.Equal(t, e.mainB, mb.Thread.ID)
}

// 2. 两条主线各自说话：各自 tell_owner 的内容只出现在自己主线的消息里。
func (e *m44Env) stepTellOwner(t *testing.T) {
	const sayA, sayB = "主Bot：夜间构建通过了", "侦察兵：竞品周报写好了"
	e.prompt(e.mainA, `hosttool tell_owner {"text":"`+sayA+`"}`)
	require.True(t, strings.HasPrefix(lastAssistant(t, e.stack, e.mainA), "host:tell_owner:ok:"), lastAssistant(t, e.stack, e.mainA))
	e.prompt(e.mainB, `hosttool tell_owner {"text":"`+sayB+`"}`)
	require.True(t, strings.HasPrefix(lastAssistant(t, e.stack, e.mainB), "host:tell_owner:ok:"), lastAssistant(t, e.stack, e.mainB))

	textsA, textsB := e.mainMessages(e.mainA), e.mainMessages(e.mainB)
	assert.Contains(t, textsA, sayA)
	assert.NotContains(t, textsA, sayB, "第二个 Bot 的话不进主 Bot 的主线")
	assert.Contains(t, textsB, sayB)
	assert.NotContains(t, textsB, sayA, "主 Bot 的话不进第二个 Bot 的主线")
	assert.True(t, e.threadRow(e.mainB).Unread, "说了话才置未读")
}

// 3. 定时交给第二个 Bot：handToAssistant + botId 的 new_thread 定时运行结束 → 收件带第二个 Bot 的 bot_id →
// 合并窗口（假时钟）到点后只投进第二个 Bot 的主线。另建一条交给主 Bot 的对照定时（不运行，归档时用）。
func (e *m44Env) stepScheduleHandOff(t *testing.T) {
	ctx := context.Background()
	var sc m44Schedule
	e.rest("POST", "/api/v1/schedules", map[string]any{
		"mode": "new_thread", "name": "digest-b", "kind": "every", "every": "1h", "handToAssistant": true,
		"botId": e.bot.ID, "prompt": "only reply run {{run_number}}",
	}, &sc, 201)
	e.schedB = sc.ID
	assert.True(t, sc.HandToAssistant)
	assert.Equal(t, e.bot.ID, sc.BotID, "响应带归属的 Bot")
	row, err := e.srv.Store.Q.GetSchedule(ctx, sc.ID)
	require.NoError(t, err)
	require.NotNil(t, row.BotID, "定时归第二个 Bot（schedules.bot_id）")
	assert.Equal(t, e.bot.ID, *row.BotID)

	var other m44Schedule
	e.rest("POST", "/api/v1/schedules", map[string]any{
		"mode": "new_thread", "name": "digest-a", "kind": "every", "every": "1h", "handToAssistant": true,
		"prompt": "only reply run {{run_number}}",
	}, &other, 201)
	e.schedA = other.ID
	assert.Equal(t, "bot_primary", other.BotID, "省略 botId = 主 Bot")

	var run apigen.ScheduleRun
	e.rest("POST", "/api/v1/schedules/"+sc.ID+"/run", nil, &run, 200)
	done := e.waitRun(sc.ID, 1, "completed")
	require.NotNil(t, done.ThreadID)
	runThread := *done.ThreadID

	// 结算之后才进收件：等它落库（带第二个 Bot 的 bot_id）再拨过合并窗口
	require.Eventually(t, func() bool {
		rows, err := e.srv.Store.Q.ListPendingAssistantInbox(ctx, 10)
		require.NoError(t, err)
		return len(rows) == 1 && rows[0].ThreadID == runThread && rows[0].BotID != nil && *rows[0].BotID == e.bot.ID
	}, 30*time.Second, 50*time.Millisecond, "运行结果进了第二个 Bot 的收件")
	e.clk.Advance(15 * time.Second)

	e.waitEntry(e.mainB, "[Oryn automation results · automatic] 1 result(s).", 60*time.Second)
	assert.True(t, entriesContain(t, e.stack, e.mainB, runThread), "自动消息带该运行的线程 id")
	e.settledReply(e.mainB)
	assert.False(t, entriesContain(t, e.stack, e.mainA, "[Oryn automation results"), "主 Bot 的主线收不到")
	assert.False(t, entriesContain(t, e.stack, e.mainA, runThread), "主 Bot 的主线里没有这次运行")
	rows, err := e.srv.Store.Q.ListPendingAssistantInbox(ctx, 10)
	require.NoError(t, err)
	assert.Empty(t, rows, "收件已投递")
}

// 4. 技能隔离：两个 Bot 各写一个技能。第二个 Bot 的技能名带 b<短 id>- 前缀，只匹配它对话的 --skills 白名单；
// 下发到协调宿主 omp-home 的文件按全名分目录，主 Bot 的白名单匹配不到它。REST 列表各自只有自己的。
func (e *m44Env) stepSkills(t *testing.T) {
	prefixB := "b" + e.bot.ShortID + "-"
	e.dropDump(e.mainA)
	e.dropDump(e.mainB)
	e.prompt(e.mainA, `hosttool write_skill {"name":"deploy-check","description":"发版前的检查","content":"# 发版检查\n先跑测试。"}`)
	replyA := lastAssistant(t, e.stack, e.mainA)
	require.True(t, strings.HasPrefix(replyA, "host:write_skill:ok:"), replyA)
	assert.Contains(t, replyA, "skill://bot-deploy-check")
	e.prompt(e.mainB, `hosttool write_skill {"name":"scan-notes","description":"调研笔记的格式","content":"# 调研笔记\n来源写在最后。"}`)
	replyB := lastAssistant(t, e.stack, e.mainB)
	require.True(t, strings.HasPrefix(replyB, "host:write_skill:ok:"), replyB)
	assert.Contains(t, replyB, "skill://"+prefixB+"scan-notes")

	assert.Equal(t, []string{"scan-notes"}, e.skillNames("/api/v1/bots/"+e.bot.ID+"/skills"))
	assert.Equal(t, []string{"deploy-check"}, e.skillNames("/api/v1/assistant/skills"))

	// 写技能后对话在静止时重启（下一段带上新技能）：取重启后的启动参数，下发文件随这次启动写进 omp-home
	dumpA, dumpB := e.restartDump(e.mainA), e.restartDump(e.mainB)
	skillsA, ok := dumpA.argValue("--skills")
	require.True(t, ok, "主 Bot 对话的 argv 带 --skills：%v", dumpA.Args)
	skillsB, ok := dumpB.argValue("--skills")
	require.True(t, ok, "第二个 Bot 对话的 argv 带 --skills：%v", dumpB.Args)
	assert.Equal(t, "oryn,oryn-docs,learn-from-demonstration,bot-*", skillsA)
	assert.Equal(t, "oryn,oryn-docs,learn-from-demonstration,"+prefixB+"*", skillsB)

	fullA, fullB := "bot-deploy-check", prefixB+"scan-notes"
	assert.True(t, m44Matches(skillsA, fullA))
	assert.False(t, m44Matches(skillsA, fullB), "主 Bot 的白名单匹配不到第二个 Bot 的技能")
	assert.True(t, m44Matches(skillsB, fullB))
	assert.False(t, m44Matches(skillsB, fullA), "第二个 Bot 的白名单匹配不到主 Bot 的技能")

	files := e.skillFiles(t)
	require.Contains(t, files, fullB, "第二个 Bot 的技能下发到 omp-home：%v", slices.Collect(maps.Keys(files)))
	assert.Contains(t, files[fullB], `name: "`+fullB+`"`, "frontmatter 的 name 同目录名")
	assert.Contains(t, files[fullB], "来源写在最后。")
	require.Contains(t, files, fullA)
	assert.Contains(t, files[fullA], `name: "`+fullA+`"`)
	for name := range files {
		if strings.Contains(files[name], "来源写在最后。") {
			assert.Equal(t, fullB, name, "第二个 Bot 的技能只以自己的前缀下发")
		}
	}
	assert.NotContains(t, files, "bot-scan-notes")
}

// 5. remember scope=self：第二个 Bot 的工作日志写进它的私有 bank oryn-bot-<短 id>（惰性建 bank），不进主人 bank
// oryn-owner、也不产生待批准的显式记忆；主 Bot 没有私有 bank，scope=self 报错。
func (e *m44Env) stepRememberSelf(t *testing.T) {
	const note = "M44日志：竞品价格表在共享盘第三页"
	bank := "oryn-bot-" + e.bot.ShortID
	e.prompt(e.mainB, `hosttool remember {"content":"`+note+`","scope":"self"}`)
	reply := lastAssistant(t, e.stack, e.mainB)
	require.True(t, strings.HasPrefix(reply, "host:remember:ok:"), reply)
	assert.Contains(t, reply, `"id":"journal:`)

	assert.NotEmpty(t, e.hs.find(func(c m44HSCall) bool { return c.method == http.MethodPut && c.bank == bank && c.rest == "" }),
		"首次写入时建私有 bank")
	writes := e.hs.find(func(c m44HSCall) bool {
		return c.method == http.MethodPost && c.bank == bank && c.rest == "/memories"
	})
	require.Len(t, writes, 1, "私有 bank 收到一次写入")
	items := asSlice(writes[0].body["items"])
	require.Len(t, items, 1)
	item, _ := items[0].(map[string]any)
	assert.Contains(t, item["content"], note)
	assert.True(t, strings.HasPrefix(item["document_id"].(string), "journal:"), item["document_id"])
	assert.Contains(t, asSlice(item["tags"]), "src:bot-journal")

	// 主人 bank 与工程记忆 bank 都没有这条日志
	leaked := e.hs.find(func(c m44HSCall) bool {
		if c.bank == bank || c.method != http.MethodPost || !strings.HasPrefix(c.rest, "/memories") {
			return false
		}
		for _, it := range asSlice(c.body["items"]) {
			m, _ := it.(map[string]any)
			id, _ := m["document_id"].(string)
			if strings.HasPrefix(id, "journal:") || slices.Contains(asSlice(m["tags"]), any("src:bot-journal")) {
				return true
			}
		}
		return false
	})
	assert.Empty(t, leaked, "工作日志只进私有 bank")
	var explicit apigen.OwnerMemoryExplicitList
	e.rest("GET", "/api/v1/owner-memory/explicit", nil, &explicit, 200)
	assert.Empty(t, explicit.Items, "scope=self 不经主人的显式记忆")

	e.prompt(e.mainA, `hosttool remember {"content":"随便记一笔","scope":"self"}`)
	replyA := lastAssistant(t, e.stack, e.mainA)
	assert.True(t, strings.HasPrefix(replyA, "host:remember:error:"), replyA)
	assert.Contains(t, replyA, "primary_bot_no_private_memory")
}

// 6. 归档第二个 Bot：它的两条定时（归它的 new_thread、它主线上的提醒）暂停（paused_reason = bot_archived），主线归档，
// 技能不再下发；主 Bot 的定时不受影响。取消归档后恢复。
func (e *m44Env) stepArchive(t *testing.T) {
	ctx := context.Background()
	var rm apigen.Schedule
	e.rest("POST", "/api/v1/schedules", map[string]any{
		"mode": "thread", "threadId": e.mainB, "name": "remind-b", "kind": "every", "every": "1h", "prompt": "看看收件",
	}, &rm, 201)
	e.remindB = rm.ID

	var b apigen.Bot
	e.rest("POST", "/api/v1/bots/"+e.bot.ID+"/archive", nil, &b, 200)
	assert.NotNil(t, b.ArchivedAt)
	for _, id := range []string{e.schedB, e.remindB} {
		row, err := e.srv.Store.Q.GetSchedule(ctx, id)
		require.NoError(t, err)
		assert.False(t, row.Enabled, "定时 %s 暂停", id)
		require.NotNil(t, row.PausedReason, "定时 %s 有暂停原因", id)
		assert.Equal(t, "bot_archived", *row.PausedReason)
	}
	rowA, err := e.srv.Store.Q.GetSchedule(ctx, e.schedA)
	require.NoError(t, err)
	assert.True(t, rowA.Enabled, "主 Bot 的定时不受影响")
	assert.Nil(t, rowA.PausedReason)
	assert.NotNil(t, e.threadRow(e.mainB).ArchivedAt, "主线随 Bot 归档")
	assert.Nil(t, e.threadRow(e.mainA).ArchivedAt)

	var list apigen.BotList
	e.rest("GET", "/api/v1/bots", nil, &list, 200)
	require.Len(t, list.Bots, 1, "缺省不列已归档的")
	e.rest("GET", "/api/v1/bots?archived=true", nil, &list, 200)
	require.Len(t, list.Bots, 2)
	files, err := e.srv.Bots.SkillFiles(ctx)
	require.NoError(t, err)
	assert.NotContains(t, files, "skills/b"+e.bot.ShortID+"-scan-notes/SKILL.md", "已归档 Bot 的技能不再下发")
	assert.Contains(t, files, "skills/bot-deploy-check/SKILL.md")
	var mb apigen.ThreadEnvelope
	e.rest("GET", "/api/v1/bots/"+e.bot.ID+"/main", nil, &mb, 200)
	assert.Equal(t, e.mainB, mb.Thread.ID, "已归档的 Bot 返回它已归档的主线")
	assert.NotNil(t, mb.Thread.ArchivedAt)

	var ub apigen.Bot // 新变量：省略的 archivedAt 不会清掉旧值
	e.rest("POST", "/api/v1/bots/"+e.bot.ID+"/unarchive", nil, &ub, 200)
	assert.Nil(t, ub.ArchivedAt)
	assert.Nil(t, e.threadRow(e.mainB).ArchivedAt, "主线随 Bot 恢复")
	for _, id := range []string{e.schedB, e.remindB} {
		row, err := e.srv.Store.Q.GetSchedule(ctx, id)
		require.NoError(t, err)
		assert.True(t, row.Enabled, "定时 %s 恢复", id)
		assert.Nil(t, row.PausedReason)
		assert.NotNil(t, row.NextRunAt, "恢复后重算下次运行")
	}
	e.rest("GET", "/api/v1/bots", nil, &list, 200)
	assert.Len(t, list.Bots, 2)
}

// ---------------------------------------------------------------- 辅助

// m44Schedule 是定时响应里本文件用到的字段（botId 是 M44 加的）。
type m44Schedule struct {
	ID              string `json:"id"`
	BotID           string `json:"botId"`
	HandToAssistant bool   `json:"handToAssistant"`
}

// mainMessages 返回主线发给主人的消息正文（GET threads/{id}/main-messages）。
func (e *m44Env) mainMessages(threadID string) []string {
	e.t.Helper()
	var page apigen.MainMessagePage
	e.rest("GET", "/api/v1/threads/"+threadID+"/main-messages", nil, &page, 200)
	out := make([]string, 0, len(page.Items))
	for _, m := range page.Items {
		out = append(out, m.Text)
	}
	return out
}

// skillNames 返回 REST 技能列表里的名字。
func (e *m44Env) skillNames(p string) []string {
	e.t.Helper()
	var list apigen.BotSkillList
	e.rest("GET", p, nil, &list, 200)
	out := make([]string, 0, len(list.Skills))
	for _, s := range list.Skills {
		out = append(out, s.Name)
	}
	return out
}

func (e *m44Env) dumpPath(threadID string) string { return filepath.Join(e.dumps, threadID+".json") }

// dropDump 删掉线程的转储：之后出现的就是下一次启动的。
func (e *m44Env) dropDump(threadID string) {
	e.t.Helper()
	if err := os.Remove(e.dumpPath(threadID)); err != nil && !os.IsNotExist(err) {
		require.NoError(e.t, err)
	}
}

// readDump 读出线程的转储（写入不是原子的：解析失败按没有处理）。
func (e *m44Env) readDump(threadID string) (m26Dump, bool) {
	var d m26Dump
	b, err := os.ReadFile(e.dumpPath(threadID))
	return d, err == nil && json.Unmarshal(b, &d) == nil && len(d.Args) > 0
}

// restartDump 等线程在 dropDump 之后重新启动并返回那次的转储。写技能后 agent 在回合静止时停下：主 Bot 的主线常驻，
// 会自己再起；专职 Bot 的主线按需启动，所以没等到时发一条消息把它拉起来（消息可能落在停下之前的旧 agent 上，
// 那就再发一次）。
func (e *m44Env) restartDump(threadID string) m26Dump {
	e.t.Helper()
	deadline := time.Now().Add(90 * time.Second)
	for {
		wait := time.Now().Add(5 * time.Second)
		for time.Now().Before(wait) {
			if d, ok := e.readDump(threadID); ok {
				return d
			}
			time.Sleep(50 * time.Millisecond)
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("线程 %s 没有重新启动", threadID)
		}
		e.prompt(threadID, "ping")
	}
}

// skillFiles 返回协调宿主 omp-home（~/.omp/agent/skills）里下发的技能：技能目录名 → SKILL.md 内容。
func (e *m44Env) skillFiles(t *testing.T) map[string]string {
	t.Helper()
	root := filepath.Join(e.home, ".omp", "agent", "skills")
	out := map[string]string{}
	require.NoError(t, filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && d.Name() == "SKILL.md" {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			out[filepath.Base(filepath.Dir(p))] = string(b)
		}
		return nil
	}))
	return out
}

// m44Matches 报告 --skills 白名单（逗号分隔的 glob）里有没有一项匹配技能名 name。
func m44Matches(list, name string) bool {
	for _, g := range strings.Split(list, ",") {
		if ok, _ := path.Match(strings.TrimSpace(g), name); ok {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- 假 Hindsight

// m44HSCall 是假 Hindsight 收到的一次 bank 请求：bank 是路径里的 bank id，rest 是 bank 之后的部分。
type m44HSCall struct {
	method, bank, rest string
	body               map[string]any
}

// m44Hindsight 是按 bank 记录调用的假 Hindsight：不校验 key；召回为空、文档列表为空，其余回 `{}`。
type m44Hindsight struct {
	srv   *httptest.Server
	mu    sync.Mutex
	calls []m44HSCall
}

func newM44Hindsight(t *testing.T) *m44Hindsight {
	t.Helper()
	f := &m44Hindsight{}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *m44Hindsight) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/version":
		_, _ = io.WriteString(w, `{"api_version":"1.3.2"}`)
		return
	case "/health/ready":
		_, _ = io.WriteString(w, `{"status":"ready"}`)
		return
	}
	const banks = "/v1/default/banks/"
	c := m44HSCall{method: r.Method}
	if rest, ok := strings.CutPrefix(r.URL.Path, banks); ok {
		c.bank, c.rest, _ = strings.Cut(rest, "/")
		if c.rest != "" {
			c.rest = "/" + c.rest
		}
	} else {
		c.rest = r.URL.Path
	}
	if raw, _ := io.ReadAll(r.Body); len(raw) > 0 {
		_ = json.Unmarshal(raw, &c.body)
	}
	f.mu.Lock()
	f.calls = append(f.calls, c)
	f.mu.Unlock()
	switch {
	case r.Method == http.MethodPost && c.rest == "/memories":
		items := asSlice(c.body["items"])
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "bank_id": c.bank, "items_count": len(items), "async": true, "operation_id": "op-1"})
	case r.Method == http.MethodPost && c.rest == "/memories/recall":
		_, _ = io.WriteString(w, `{"results":[]}`)
	case r.Method == http.MethodGet && c.rest == "/stats":
		_, _ = io.WriteString(w, `{"total_nodes":0,"total_documents":0}`)
	case r.Method == http.MethodGet && (c.rest == "/documents" || c.rest == "/mental-models"):
		_, _ = io.WriteString(w, `{"items":[],"total":0,"limit":100,"offset":0}`)
	default:
		_, _ = io.WriteString(w, `{}`)
	}
}

// find 返回已记录调用里满足 pred 的。
func (f *m44Hindsight) find(pred func(m44HSCall) bool) []m44HSCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []m44HSCall
	for _, c := range f.calls {
		if pred(c) {
			out = append(out, c)
		}
	}
	return out
}
