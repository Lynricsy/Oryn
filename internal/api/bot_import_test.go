package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/bots/importer"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/schedule"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// fakeBotMemory 是专职 Bot 私有记忆的替身：按短 id 存日志；block 非 nil 时每次写入先报到 entered 再等 block。
type fakeBotMemory struct {
	mu        sync.Mutex
	available bool
	journal   map[string][]string
	entered   chan struct{}
	block     chan struct{}
}

func (m *fakeBotMemory) Available(context.Context) bool { return m.available }

func (m *fakeBotMemory) WriteBotJournal(_ context.Context, shortID, _, text string) (string, error) {
	if m.block != nil {
		m.entered <- struct{}{}
		<-m.block
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.journal[shortID] = append(m.journal[shortID], text)
	return "journal:x", nil
}

func (m *fakeBotMemory) BotJournalEntries(_ context.Context, shortID string, limit int) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.journal[shortID]
	return l[:min(len(l), limit)], nil
}

type importEnv struct {
	t     *testing.T
	st    *store.Store
	bots  *bots.Service
	sched *schedule.Service
	mem   *fakeBotMemory
	srv   *httptest.Server
	// changed 是 bots.changed 的广播次数。
	changed int
}

func newImportEnv(t *testing.T) *importEnv {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	e := &importEnv{t: t, st: st, mem: &fakeBotMemory{available: true, journal: map[string][]string{}}}
	e.bots = bots.New(bots.Config{}, st)
	e.sched = schedule.New(schedule.Config{}, st, schedThreads{st}, nopOrbs{}, nil)
	cfg := config.DefaultOrynd()
	cfg.PublicURL, cfg.DataDir = h2PublicURL, dir
	s := &api.Server{Deps: api.Deps{Config: cfg, Store: st}}
	s.Schedules = &api.ScheduleDeps{Service: e.sched}
	s.Bots = &api.BotsDeps{Service: e.bots, Import: importer.New(importer.Config{
		Store: st, Bots: e.bots, Schedules: e.sched, Memory: e.mem, Changed: func() { e.changed++ },
	})}
	e.srv = httptest.NewServer(api.NewRouter(s))
	t.Cleanup(e.srv.Close)
	return e
}

func (e *importEnv) do(method, path string, body any) (int, []byte) {
	e.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case []byte:
		rd = bytes.NewReader(b)
	default:
		buf, err := json.Marshal(b)
		require.NoError(e.t, err)
		rd = bytes.NewReader(buf)
	}
	req, err := http.NewRequest(method, e.srv.URL+path, rd)
	require.NoError(e.t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(e.t, err)
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

func (e *importEnv) preview(p any) apigen.BotImportPreview {
	e.t.Helper()
	code, b := e.do("POST", "/api/v1/bots/import/preview", p)
	require.Equal(e.t, 200, code, string(b))
	return decode[apigen.BotImportPreview](e.t, b)
}

func (e *importEnv) importAll(p any, sel map[string]any) apigen.BotImportReport {
	e.t.Helper()
	code, b := e.do("POST", "/api/v1/bots/import", map[string]any{"package": p, "selection": map[string]any{"bots": sel}})
	require.Equal(e.t, 200, code, string(b))
	return decode[apigen.BotImportReport](e.t, b)
}

// botSchedules 返回归 botID 的定时。
func (e *importEnv) botSchedules(botID string) []apigen.Schedule {
	e.t.Helper()
	all, err := e.sched.List(context.Background(), schedule.Filter{})
	require.NoError(e.t, err)
	var out []apigen.Schedule
	for _, sc := range all {
		if sc.BotID == botID {
			out = append(out, sc)
		}
	}
	return out
}

func skillNames(t *testing.T, svc *bots.Service, botID string) []string {
	t.Helper()
	list, err := svc.Skills(context.Background(), botID)
	require.NoError(t, err)
	var out []string
	for _, sk := range list {
		out = append(out, sk.Name)
	}
	return out
}

func adaPackage(skills, routines []any) map[string]any {
	return map[string]any{"schema": "oryn.bot", "version": 1, "source": map[string]any{"product": "Grok Bot"},
		"bots": []any{map[string]any{
			"sourceId": "grok-ada", "name": "Ada", "title": "研究员", "duties": "每周整理 AI 芯片论文。", "persona": "你是 Ada。", "avatarIcon": "🔬",
			"notes": "主人关注 AI 芯片", "skills": skills, "routines": routines,
			"memory":  []any{map[string]any{"content": "主人喜欢简短的结论"}, "上周查过 HBM 价格"},
			"secrets": []any{map[string]any{"name": "SERP_API_KEY", "description": "搜索", "value": "sk-abcdefghijklmnopqrstuvwxyz"}},
			"effort":  "high",
		}}}
}

var (
	skillA   = map[string]any{"name": "deep-research", "description": "调研时用", "content": "# 调研\n\n步骤"}
	skillB   = map[string]any{"name": "Source Check", "description": "核实时用", "content": "# 核实"}
	routineA = map[string]any{"name": "早报", "prompt": "出今天的早报", "cron": "0 9 * * 1-5", "timezone": "Asia/Shanghai"}
	routineB = map[string]any{"name": "周报", "prompt": "出周报", "cron": "每周一"}
)

// 预览不写库；导入新建 Bot（主人建、共享电脑）、技能（created_by owner）、暂停的例程（不带守门等）、记忆与备忘，
// 密钥只留名字；再导入只补新增；已导入又被删掉的不复活；同来源的 Bot 合并、不改身份。
func TestBotImportCreateAndMerge(t *testing.T) {
	e := newImportEnv(t)
	ctx := context.Background()
	p := adaPackage([]any{skillA, skillB}, []any{routineA, routineB})

	pv := e.preview(p)
	require.Len(t, pv.Bots, 1)
	pb := pv.Bots[0]
	assert.Equal(t, "id:grok-ada", pb.Key)
	assert.Equal(t, apigen.BotImportNew, pb.Status)
	assert.Nil(t, pb.ExistingBotID)
	assert.Equal(t, "你是 Ada。", pb.Persona)
	assert.Equal(t, 2, pb.MemoryCount)
	require.Len(t, pb.Skills, 2)
	assert.Equal(t, "source-check", pb.Skills[1].Name)
	assert.Equal(t, "# 核实", pb.Skills[1].Content)
	require.Len(t, pb.Routines, 2)
	assert.Equal(t, apigen.BotImportRoutineCron, pb.Routines[0].Kind)
	assert.Equal(t, apigen.BotImportRoutineManual, pb.Routines[1].Kind)
	assert.Contains(t, *pb.Routines[1].Description, "原触发时间：cron 每周一")
	assert.Equal(t, []apigen.BotPackageSecret{{Name: "SERP_API_KEY", Description: new("搜索")}}, pb.Secrets)
	assert.NotContains(t, string(must(json.Marshal(pv))), "sk-abc", "密钥值不回显")
	assert.True(t, hasWarn(pb.Warnings, "bots[0].effort"))
	// 预览不写库
	list, err := e.bots.List(ctx, true)
	require.NoError(t, err)
	assert.Len(t, list, 1, "只有主 Bot")
	_, err = e.st.Q.GetBotImport(ctx, "id:grok-ada")
	assert.Error(t, err)

	rep := e.importAll(p, map[string]any{"id:grok-ada": map[string]any{"include": true, "memory": true}})
	require.Len(t, rep.Bots, 1)
	rb := rep.Bots[0]
	assert.Equal(t, apigen.BotImportCreated, rb.Outcome)
	require.NotNil(t, rb.BotID)
	assert.Equal(t, 1, *rb.Generation)
	assert.Equal(t, []string{"deep-research", "source-check"}, rb.SkillsWritten)
	require.Len(t, rb.RoutinesCreated, 2)
	assert.Equal(t, 2, rb.MemoryWritten)
	assert.Nil(t, rb.MemoryNote)
	assert.Equal(t, "SERP_API_KEY", rb.Secrets[0].Name)
	assert.Equal(t, 1, e.changed)

	ada, err := e.bots.Get(ctx, *rb.BotID)
	require.NoError(t, err)
	assert.Equal(t, "owner", ada.CreatedBy)
	assert.Equal(t, bots.ComputerShared, ada.ComputerBinding)
	assert.Nil(t, ada.Effort)
	assert.Zero(t, ada.FirstRun, "M49：旧助手导入不带首轮")
	assert.Nil(t, pb.Onboarding, "包里没有上手说明")
	assert.Equal(t, "Ada", *ada.Name)
	assert.Equal(t, "🔬", *ada.AvatarIcon)
	notes, err := e.bots.Notes(ctx, ada.ID)
	require.NoError(t, err)
	assert.Equal(t, "主人关注 AI 芯片", notes.Text)
	sk, err := e.bots.SkillVersion(ctx, ada.ID, "deep-research", 0)
	require.NoError(t, err)
	assert.Equal(t, bots.ByOwner, sk.CreatedBy)
	assert.Equal(t, []string{"主人喜欢简短的结论", "上周查过 HBM 价格"}, e.mem.journal[bots.ShortID(ada)])

	scs := e.botSchedules(ada.ID)
	require.Len(t, scs, 2)
	for _, sc := range scs {
		assert.False(t, sc.Enabled, "例程一律暂停")
		assert.Equal(t, apigen.ScheduleModeNewThread, sc.Mode)
		assert.True(t, sc.HandToAssistant)
		assert.Nil(t, sc.Gate)
		assert.Nil(t, sc.Model)
		assert.Nil(t, sc.ProjectID)
		assert.Nil(t, sc.OrbType)
		assert.Nil(t, sc.Role)
	}

	// 主人删掉一个技能和一个例程；包里又多了一个技能和一个例程，persona 也变了
	require.NoError(t, e.bots.DeleteSkill(ctx, ada.ID, "source-check", bots.ByOwner))
	require.NoError(t, e.sched.Delete(ctx, rb.RoutinesCreated[1].ScheduleID))
	skillC := map[string]any{"name": "weekly", "description": "周报时用", "content": "# 周报"}
	routineC := map[string]any{"name": "巡检", "prompt": "看看有没有新论文", "every": "6h", "timezone": "UTC"}
	p2 := adaPackage([]any{skillA, skillB, skillC}, []any{routineA, routineB, routineC})
	p2["bots"].([]any)[0].(map[string]any)["persona"] = "你是新的 Ada。"

	pv = e.preview(p2)
	pb = pv.Bots[0]
	assert.Equal(t, apigen.BotImportImported, pb.Status)
	assert.Equal(t, ada.ID, *pb.ExistingBotID)
	assert.Equal(t, []bool{true, true, false}, []bool{pb.Skills[0].Imported, pb.Skills[1].Imported, pb.Skills[2].Imported})
	assert.Equal(t, []bool{true, true, false}, []bool{pb.Routines[0].Imported, pb.Routines[1].Imported, pb.Routines[2].Imported})

	rep = e.importAll(p2, map[string]any{"id:grok-ada": map[string]any{"include": true, "memory": true}})
	rb = rep.Bots[0]
	assert.Equal(t, apigen.BotImportMerged, rb.Outcome)
	assert.Equal(t, ada.ID, *rb.BotID)
	assert.Equal(t, []string{"weekly"}, rb.SkillsWritten, "只补新增")
	assert.Equal(t, []apigen.BotImportSkipped{{Name: "deep-research", Reason: "已导入过"}, {Name: "source-check", Reason: "已导入过"}}, rb.SkillsSkipped)
	require.Len(t, rb.RoutinesCreated, 1)
	assert.Equal(t, "巡检", rb.RoutinesCreated[0].Name)
	assert.Len(t, rb.RoutinesSkipped, 2)
	assert.Zero(t, rb.MemoryWritten, "记忆同样只补新增")
	assert.Len(t, e.mem.journal[bots.ShortID(ada)], 2)
	assert.True(t, hasWarn(rb.Warnings, "不改现有的身份"))
	assert.Equal(t, []string{"deep-research", "weekly"}, skillNames(t, e.bots, ada.ID), "删掉的技能不复活")
	assert.Len(t, e.botSchedules(ada.ID), 2, "删掉的例程不复活")
	ada, err = e.bots.Get(ctx, ada.ID)
	require.NoError(t, err)
	assert.Equal(t, "你是 Ada。", ada.Persona, "合并不改身份")

	// 台账丢了摘要：与现行版本相同的技能不写新版本
	require.NoError(t, e.st.Q.UpsertBotImport(ctx, db.UpsertBotImportParams{SourceKey: "id:grok-ada", BotID: ada.ID, Generation: 1, Digests: "{}", Now: 1}))
	rep = e.importAll(p2, map[string]any{"id:grok-ada": map[string]any{"include": true, "skills": []string{pv.Bots[0].Skills[0].Key}, "routines": []string{}}})
	rb = rep.Bots[0]
	assert.Empty(t, rb.SkillsWritten)
	assert.Contains(t, rb.SkillsSkipped, apigen.BotImportSkipped{Name: "deep-research", Reason: "与现行版本相同"})
	assert.Contains(t, rb.SkillsSkipped, apigen.BotImportSkipped{Name: "weekly", Reason: "未选择"})
	assert.Empty(t, rb.RoutinesCreated)
	vs, err := e.bots.SkillVersions(ctx, ada.ID, "deep-research")
	require.NoError(t, err)
	assert.Len(t, vs, 1)
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func hasWarn(list []string, sub string) bool {
	for _, w := range list {
		if strings.Contains(w, sub) {
			return true
		}
	}
	return false
}

// 与现有 Bot 同名：预览标出冲突；skip 跳过，rename 改名新建。例程重名时带序号。没选的 Bot 不导入。
func TestBotImportNameConflict(t *testing.T) {
	e := newImportEnv(t)
	ctx := context.Background()
	existing, err := e.bots.Create(ctx, bots.CreateParams{Name: new("ada"), CreatedBy: bots.CreatedByOwner})
	require.NoError(t, err)
	_, err = e.sched.Put(ctx, "", schedule.Input{Mode: schedule.ModeNewThread, Name: "早报", Kind: schedule.KindEvery, Every: "1h", Prompt: "x"}, "user")
	require.NoError(t, err)
	p := map[string]any{"schema": "oryn.bot", "version": 1, "bots": []any{
		map[string]any{"name": "Ada", "routines": []any{routineA}},
		map[string]any{"name": "Bob"},
	}}

	pv := e.preview(p)
	assert.Equal(t, apigen.BotImportNameConflict, pv.Bots[0].Status)
	assert.Equal(t, existing.Bot.ID, *pv.Bots[0].ExistingBotID)
	assert.Equal(t, apigen.BotImportNew, pv.Bots[1].Status)

	rep := e.importAll(p, map[string]any{"name:ada": map[string]any{"include": true, "conflict": "skip"}})
	assert.Equal(t, apigen.BotImportSkippedBot, rep.Bots[0].Outcome)
	assert.True(t, hasWarn(rep.Bots[0].Warnings, "同名"))
	assert.Equal(t, apigen.BotImportSkippedBot, rep.Bots[1].Outcome, "没选的不导入")
	list, err := e.bots.List(ctx, false)
	require.NoError(t, err)
	assert.Len(t, list, 2)

	rep = e.importAll(p, map[string]any{"name:ada": map[string]any{"include": true, "conflict": "rename"}, "name:nobody": map[string]any{"include": true}})
	assert.True(t, hasWarn(rep.Warnings, "name:nobody"))
	rb := rep.Bots[0]
	assert.Equal(t, apigen.BotImportCreated, rb.Outcome)
	assert.Equal(t, "Ada (2)", rb.Name)
	assert.NotEqual(t, existing.Bot.ID, *rb.BotID)
	require.Len(t, rb.RoutinesCreated, 1)
	assert.Equal(t, "早报 (2)", rb.RoutinesCreated[0].Name)
	b, err := e.bots.Get(ctx, *rb.BotID)
	require.NoError(t, err)
	assert.Equal(t, "Ada (2)", *b.Name)
}

// 台账指向的 Bot 被归档后再导入：代数 + 1，新建一个 Bot，技能重新写。
func TestBotImportAfterArchive(t *testing.T) {
	e := newImportEnv(t)
	ctx := context.Background()
	p := adaPackage([]any{skillA}, nil)
	sel := map[string]any{"id:grok-ada": map[string]any{"include": true}}
	first := e.importAll(p, sel).Bots[0]
	_, err := e.bots.Archive(ctx, *first.BotID)
	require.NoError(t, err)

	pv := e.preview(p)
	assert.Equal(t, apigen.BotImportNew, pv.Bots[0].Status)
	assert.True(t, hasWarn(pv.Bots[0].Warnings, "第 2 代"))
	assert.False(t, pv.Bots[0].Skills[0].Imported)

	second := e.importAll(p, sel).Bots[0]
	assert.Equal(t, apigen.BotImportCreated, second.Outcome)
	assert.Equal(t, 2, *second.Generation)
	assert.NotEqual(t, *first.BotID, *second.BotID)
	assert.Equal(t, []string{"deep-research"}, second.SkillsWritten)
	row, err := e.st.Q.GetBotImport(ctx, "id:grok-ada")
	require.NoError(t, err)
	assert.Equal(t, *second.BotID, row.BotID)
	assert.EqualValues(t, 2, row.Generation)
}

// 记忆不可用时不写，报告里写明；包过大 413、格式不对 400；导出不存在的 Bot 404。
func TestBotImportErrorsAndMemoryUnavailable(t *testing.T) {
	e := newImportEnv(t)
	e.mem.available = false
	rep := e.importAll(adaPackage(nil, nil), map[string]any{"id:grok-ada": map[string]any{"include": true, "memory": true}})
	rb := rep.Bots[0]
	assert.Zero(t, rb.MemoryWritten)
	require.NotNil(t, rb.MemoryNote)
	assert.Contains(t, *rb.MemoryNote, "2 条记忆未导入")

	code, b := e.do("POST", "/api/v1/bots/import/preview", []byte(`{"schema":"oryn.bot","version":1,"bots":[{"name":"x","persona":"`+strings.Repeat("p", importer.MaxPackageBytes)+`"}]}`))
	assert.Equal(t, 413, code, string(b))
	code, b = e.do("POST", "/api/v1/bots/import/preview", map[string]any{"schema": "oryn.bot", "version": 2, "bots": []any{}})
	assert.Equal(t, 400, code)
	assert.Equal(t, "invalid_request", errCode(b))
	code, _ = e.do("POST", "/api/v1/bots/import", map[string]any{"package": adaPackage(nil, nil)})
	assert.Equal(t, 400, code, "缺 selection")
	code, b = e.do("GET", "/api/v1/bots/bot_nope/export", nil)
	assert.Equal(t, 404, code, string(b))
}

// 导出再导入（另一台 Oryn）等价：身份、技能、例程、备忘与记忆都在；不含电脑绑定与思考档位。
func TestBotExportImportRoundTrip(t *testing.T) {
	src := newImportEnv(t)
	ctx := context.Background()
	orig := src.importAll(adaPackage([]any{skillA, skillB}, []any{routineA, routineB}),
		map[string]any{"id:grok-ada": map[string]any{"include": true, "memory": true}}).Bots[0]
	require.NoError(t, src.bots.SetComputerBinding(ctx, *orig.BotID, bots.ComputerNone))
	require.NoError(t, src.bots.SetEffort(ctx, *orig.BotID, new("high")))

	code, b := src.do("GET", "/api/v1/bots/"+*orig.BotID+"/export", nil)
	require.Equal(t, 200, code, string(b))
	assert.Empty(t, decode[apigen.BotPackage](t, b).Bots[0].Memory, "缺省不带记忆")
	code, b = src.do("GET", "/api/v1/bots/"+*orig.BotID+"/export?memory=1", nil)
	require.Equal(t, 200, code, string(b))
	assert.NotContains(t, string(b), "computerBinding")
	assert.NotContains(t, string(b), "effort")
	exp := decode[apigen.BotPackage](t, b)
	require.Len(t, exp.Bots, 1)
	eb := exp.Bots[0]
	assert.Equal(t, *orig.BotID, *eb.SourceID)
	assert.Len(t, eb.Memory, 2)
	assert.Len(t, eb.Routines, 2)

	dst := newImportEnv(t)
	pv := dst.preview(json.RawMessage(b))
	assert.Empty(t, pv.Warnings)
	assert.Empty(t, pv.Bots[0].Warnings)
	key := "id:" + *orig.BotID
	rb := dst.importAll(json.RawMessage(b), map[string]any{key: map[string]any{"include": true, "memory": true}}).Bots[0]
	require.Equal(t, apigen.BotImportCreated, rb.Outcome)

	a, err := src.bots.Get(ctx, *orig.BotID)
	require.NoError(t, err)
	c, err := dst.bots.Get(ctx, *rb.BotID)
	require.NoError(t, err)
	assert.Equal(t, a.Name, c.Name)
	assert.Equal(t, a.Title, c.Title)
	assert.Equal(t, a.Persona, c.Persona)
	assert.Equal(t, "每周整理 AI 芯片论文。", c.Duties)
	assert.Equal(t, a.AvatarIcon, c.AvatarIcon)
	assert.Equal(t, bots.ComputerShared, c.ComputerBinding)
	assert.Nil(t, c.Effort)
	assert.Equal(t, skillNames(t, src.bots, a.ID), skillNames(t, dst.bots, c.ID))
	for _, n := range skillNames(t, src.bots, a.ID) {
		x, _ := src.bots.SkillVersion(ctx, a.ID, n, 0)
		y, _ := dst.bots.SkillVersion(ctx, c.ID, n, 0)
		assert.Equal(t, x.Content, y.Content)
		assert.Equal(t, x.Description, y.Description)
	}
	type rt struct{ Name, Prompt, Kind, Spec, TZ string }
	view := func(list []apigen.Schedule) []rt {
		var out []rt
		for _, sc := range list {
			out = append(out, rt{sc.Name, sc.Prompt, string(sc.Kind), deref(sc.Cron) + deref(sc.Every), sc.Timezone})
		}
		return out
	}
	assert.ElementsMatch(t, view(src.botSchedules(a.ID)), view(dst.botSchedules(c.ID)))
	n1, _ := src.bots.Notes(ctx, a.ID)
	n2, _ := dst.bots.Notes(ctx, c.ID)
	assert.Equal(t, n1.Text, n2.Text)
	assert.Equal(t, src.mem.journal[bots.ShortID(a)], dst.mem.journal[bots.ShortID(c)])
}

// 内置模板经同一预览与导入建成 Bot（带首轮，M49）；例程一律暂停（每日简报是工作日早 9 点）。模板带分类，包与预览带上手说明。
// 提示词两种语言。
func TestBotTemplatesImport(t *testing.T) {
	e := newImportEnv(t)
	code, b := e.do("GET", "/api/v1/bots/templates", nil)
	require.Equal(t, 200, code, string(b))
	list := decode[apigen.BotTemplateList](t, b)
	require.Len(t, list.Templates, 14)
	var names []string
	for _, tpl := range list.Templates {
		names = append(names, tpl.Name)
	}
	assert.Equal(t, []string{"研究员", "写手", "代码审查", "每日简报", "PR 评审", "CI 失败分诊", "Issue 分诊", "Bug 复现", "依赖升级",
		"安全巡检", "发布说明", "发布就绪", "文档同步", "周报"}, names)
	for _, tpl := range list.Templates {
		assert.NotEmpty(t, tpl.Category, tpl.ID)
		require.Len(t, tpl.Package.Bots, 1)
		require.NotNil(t, tpl.Package.Bots[0].Onboarding, tpl.ID)
		pv := e.preview(tpl.Package)
		require.Len(t, pv.Bots, 1)
		assert.Empty(t, pv.Bots[0].Warnings, tpl.ID)
		require.NotNil(t, pv.Bots[0].Onboarding, tpl.ID)
		assert.Equal(t, tpl.Package.Bots[0].Onboarding.Reports, pv.Bots[0].Onboarding.Reports, tpl.ID)
		rb := e.importAll(tpl.Package, map[string]any{pv.Bots[0].Key: map[string]any{"include": true}}).Bots[0]
		require.Equal(t, apigen.BotImportCreated, rb.Outcome, tpl.ID)
		assert.NotEmpty(t, rb.SkillsWritten, tpl.ID)
		bot, err := e.bots.Get(context.Background(), *rb.BotID)
		require.NoError(t, err)
		assert.EqualValues(t, 1, bot.FirstRun, "模板创建的 Bot 带首轮：%s", tpl.ID)
		code, b := e.do("GET", "/api/v1/bots/"+*rb.BotID, nil)
		require.Equal(t, 200, code, string(b))
		got := decode[apigen.Bot](t, b)
		require.NotNil(t, got.FirstRun, tpl.ID)
		require.NotNil(t, got.Onboarding, "首轮的模板 Bot 带上手说明：%s", tpl.ID)
		assert.Equal(t, tpl.Package.Bots[0].Onboarding.FirstChat, got.Onboarding.FirstChat, tpl.ID)
		for _, sc := range e.botSchedules(*rb.BotID) {
			assert.False(t, sc.Enabled, "例程一律暂停：%s", tpl.ID)
		}
		if tpl.ID == "daily-briefing" {
			scs := e.botSchedules(*rb.BotID)
			require.Len(t, scs, 1)
			assert.Equal(t, "0 9 * * 1-5", *scs[0].Cron)
			assert.Equal(t, "Asia/Shanghai", scs[0].Timezone)
		}
		if tpl.ID == "pr-review" {
			tr := pv.Bots[0].Onboarding.Triggers
			require.Len(t, tr, 1)
			assert.Equal(t, apigen.BotOnboardingPullRequestOpened, tr[0].Event)
		}
	}

	code, b = e.do("GET", "/api/v1/bots/import/prompt", nil)
	require.Equal(t, 200, code)
	zh := decode[apigen.BotImportPrompt](t, b)
	assert.Equal(t, apigen.BotImportPromptZh, zh.Lang)
	assert.Contains(t, zh.Text, "oryn.bot")
	assert.Contains(t, zh.Text, "不要写入任何密钥")
	code, b = e.do("GET", "/api/v1/bots/import/prompt?lang=en", nil)
	require.Equal(t, 200, code)
	en := decode[apigen.BotImportPrompt](t, b)
	assert.Equal(t, apigen.BotImportPromptEn, en.Lang)
	assert.Contains(t, en.Text, "Never write the value")
}

// 同一来源并发导入：第二个回 409 import_in_progress，第一个照常完成。
func TestBotImportConcurrent(t *testing.T) {
	e := newImportEnv(t)
	e.mem.entered, e.mem.block = make(chan struct{}), make(chan struct{})
	p := adaPackage(nil, nil)
	sel := map[string]any{"id:grok-ada": map[string]any{"include": true, "memory": true}}
	done := make(chan apigen.BotImportReport, 1)
	go func() {
		code, b := e.do("POST", "/api/v1/bots/import", map[string]any{"package": p, "selection": map[string]any{"bots": sel}})
		assert.Equal(t, 200, code, string(b))
		done <- decode[apigen.BotImportReport](t, b)
	}()
	select {
	case <-e.mem.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("第一个导入没有走到记忆写入")
	}
	code, b := e.do("POST", "/api/v1/bots/import", map[string]any{"package": p, "selection": map[string]any{"bots": sel}})
	assert.Equal(t, 409, code, string(b))
	assert.Equal(t, "import_in_progress", errCode(b))
	go func() {
		for range e.mem.entered {
		}
	}()
	close(e.mem.block)
	rep := <-done
	assert.Equal(t, apigen.BotImportCreated, rep.Bots[0].Outcome)
	assert.Equal(t, 2, rep.Bots[0].MemoryWritten)
	close(e.mem.entered)
}
