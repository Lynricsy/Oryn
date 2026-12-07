package composer

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// env 是一个带所有者的空库与一个时钟可调的服务。
type env struct {
	t       *testing.T
	ctx     context.Context
	st      *store.Store
	s       *Service
	now     time.Time
	changed atomic.Int32
}

const testSecret = "sk-test-0123456789abcdef"

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.Q.CreateOwner(ctx, db.CreateOwnerParams{DisplayName: "o", UserHandle: []byte("h"), CreatedAt: 1}))
	e := &env{t: t, ctx: ctx, st: st, now: time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)}
	e.s = New(Config{
		Store: st,
		Now:   func() time.Time { return e.now },
		Redact: func(_ context.Context, text string) (string, int) {
			n := strings.Count(text, testSecret)
			return strings.ReplaceAll(text, testSecret, "[REDACTED]"), n
		},
		Changed: func() { e.changed.Add(1) },
	})
	return e
}

func (e *env) project(id string) {
	require.NoError(e.t, e.st.Q.CreateProject(e.ctx, db.CreateProjectParams{ID: id, Name: id, CreatedAt: 1, UpdatedAt: 1}))
}

func (e *env) bot(id string) {
	require.NoError(e.t, e.st.Q.InsertBot(e.ctx, db.InsertBotParams{ID: id, Persona: "p", CreatedAt: 1, UpdatedAt: 1,
		CreatedBy: "owner", ComputerBinding: "shared", ShortID: "s" + id}))
}

// thread 建一行线程：kind、项目、Bot 与是否隐藏按参数给。
func (e *env) thread(kind, projectID, botID string, hidden bool) string {
	id := ids.Thread()
	p := db.CreateThreadParams{Kind: kind, ID: id, Title: "t", TitleSource: "user", State: "idle", SessionDir: "/s", CreatedAt: 1, UpdatedAt: 1}
	if projectID != "" {
		p.ProjectID = &projectID
	}
	if botID != "" {
		p.BotID = &botID
	}
	if hidden {
		p.Hidden = new(int64(1))
	}
	require.NoError(e.t, e.st.Q.CreateThread(e.ctx, p))
	return id
}

func (e *env) space(projectID string) string {
	th := e.thread("space", "", "", false)
	var pid *string
	if projectID != "" {
		pid = &projectID
	}
	require.NoError(e.t, e.st.Q.CreateSpace(e.ctx, db.CreateSpaceParams{ID: ids.New("spc"), Name: "sp" + th, ProjectID: pid, ThreadID: th, CreatedAt: 1, UpdatedAt: 1}))
	return th
}

// send 经学习钩子入队一批主人消息（消息时间为当前时钟），随后同步消费队列。
func (e *env) send(threadID string, texts ...string) {
	e.t.Helper()
	e.enqueue(threadID, texts...)
	e.drain()
}

// enqueue 经学习钩子入队（学习开关按入队时判断），不消费。
func (e *env) enqueue(threadID string, texts ...string) {
	var msgs []threads.UserMessage
	for i, t := range texts {
		msgs = append(msgs, threads.UserMessage{Seq: int64(i + 1), TS: e.now.UnixMilli(), Text: t})
	}
	e.s.Learner().(threads.MessageObserver).UserMessagesAppended(threadID, msgs)
}

// drain 同步消费队列里已有的全部批次（同 Run 的一轮）。
func (e *env) drain() {
	e.t.Helper()
	var batch []learnItem
	for {
		select {
		case it := <-e.s.queue:
			batch = append(batch, it)
			continue
		default:
		}
		break
	}
	if len(batch) > 0 {
		require.NoError(e.t, e.s.learn(e.ctx, batch))
	}
}

// 学习开关以消息入队时为准：入队后关掉学习，已入队的仍学到；关着时入队、随后打开，不学。
func TestLearningSwitchAtEnqueue(t *testing.T) {
	e := newEnv(t)
	th := e.thread("work", "", "", false)
	e.enqueue(th, "入队时开着")
	require.NoError(t, e.s.PutSettings(e.ctx, Settings{Learning: false, Phrases: true}))
	e.enqueue(th, "入队时关着")
	require.NoError(t, e.s.PutSettings(e.ctx, Settings{Learning: true, Phrases: true}))
	e.drain()
	got := e.habits(ScopeOwner)
	assert.Contains(t, got, "入队时开着")
	assert.NotContains(t, got, "入队时关着")

	// 新建的服务从库加载开关
	require.NoError(t, e.s.PutSettings(e.ctx, Settings{Learning: false, Phrases: true}))
	s2 := New(Config{Store: e.st, Now: func() time.Time { return e.now }})
	assert.False(t, s2.learning())
}

// 并发的开 / 关不能让内存开关与库里不一致：「开」写完库、尚未发布时，并发的「关」必须等它发布完再写库并发布，
// 最终库与内存都是关。没有串行化时「关」会在这期间整个做完，随后「开」把内存发布成开（库里是关，钩子照收）。
func TestPutSettingsSerialized(t *testing.T) {
	e := newEnv(t)
	off := Settings{Learning: false, Phrases: true}
	offDone := make(chan error, 1)
	var fired atomic.Bool
	e.s.afterSettingsWrite = func() {
		if !fired.CompareAndSwap(false, true) {
			return
		}
		go func() { offDone <- e.s.PutSettings(e.ctx, off) }()
		// 给「关」足够时间：串行化时它会一直阻塞在锁上，超时后「开」继续发布
		select {
		case err := <-offDone:
			offDone <- err
		case <-time.After(200 * time.Millisecond):
		}
	}
	require.NoError(t, e.s.PutSettings(e.ctx, Settings{Learning: true, Phrases: true}))
	require.NoError(t, <-offDone)

	stored, err := e.s.Settings(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, off, stored)
	assert.Equal(t, off, *e.s.set.Load())
	assert.False(t, e.s.learning(), "库里是关时学习钩子不能再收集")
}

func (e *env) habits(scope string) map[string]db.ComposerHabit {
	e.t.Helper()
	all, err := e.st.Q.ListComposerHabits(e.ctx, scope)
	require.NoError(e.t, err)
	out := map[string]db.ComposerHabit{}
	for _, h := range all {
		out[h.Key] = h
	}
	return out
}

func TestKeyAndSimilarity(t *testing.T) {
	cases := map[string]string{
		"  「跑一下测试」。 ":       "跑一下测试",
		"Run   the\tTESTS!": "run the tests",
		"ＡＢＣ　１２３":           "abc 123",
		`"deploy it?"`:      "deploy it",
		"...":               "",
	}
	for in, want := range cases {
		assert.Equal(t, want, Key(in), "%q", in)
	}
	assert.Equal(t, 1.0, Similarity("跑一下测试", "跑一下测试。"))
	assert.GreaterOrEqual(t, Similarity("帮我跑一下单元测试", "帮我跑一下单元测试吧"), 0.85)
	assert.Less(t, Similarity("帮我跑一下单元测试", "部署到生产环境"), 0.3)
	assert.Equal(t, 0.0, Similarity("", "x"))
}

func TestIsAssistantOffer(t *testing.T) {
	for text, want := range map[string]bool{
		"要不要我一起查一下这个问题":               true,
		"需要我帮你部署吗":                    true,
		"我可以帮你看看":                     true,
		"Would you like me to rerun?": true,
		"Shall I continue":            true,
		"let me check the logs":       true,
		"  “Let me check”":            true,
		"Let me know when it's done":  false,
		"let men in":                  false,
		"letme":                       false,
		"帮我跑一下测试":                     false,
		"我帮你看过了吗":                     true,
		"shallow copy please":         false,
	} {
		assert.Equal(t, want, IsAssistantOffer(text), "%q", text)
	}
}

func TestLearnable(t *testing.T) {
	long := strings.Repeat("长", MaxTextRunes+1)
	cases := []struct {
		name   string
		text   string
		images int
		want   string // 空 = 不学
	}{
		{"普通短句", "跑一下测试", 0, "跑一下测试"},
		{"空白折叠", "  run\n the   tests ", 0, "run the tests"},
		{"控制面代发", "[Oryn schedule · automatic] 早报", 0, ""},
		{"引用回复去掉引用块", "> 上一条回复的原文\n> 第二行\n\n就按这个改", 0, "就按这个改"},
		{"一行式回复前缀", "[In reply to #12] 好的，合并吧", 0, "好的，合并吧"},
		{"只有引用块", "> 只有引用", 0, ""},
		{"正文里的引用块", "看这段\n> 引用\n怎么理解", 0, ""},
		{"刚好 120 字", strings.Repeat("字", MaxTextRunes), 0, strings.Repeat("字", MaxTextRunes)},
		{"超过 120 字", long, 0, ""},
		{"内联图片", "看看这张图", 1, ""},
		{"附件块", "看看这个文件\n\n<oryn-attachments>\nThe user attached these files.\n- a.txt (text/plain, 3 bytes)\n</oryn-attachments>", 0, ""},
		{"改稿块", "按改稿修订\n\n<oryn-draft-edits>\n…\n</oryn-draft-edits>", 0, ""},
		{"# 引用 issue", "修一下 issue://42", 0, ""},
		{"# 引用 PR", "review pr://owner/repo/7", 0, ""},
		{"助手口吻", "要不要我顺便更新文档", 0, ""},
		{"let me 口吻", "Let me take a look", 0, ""},
		{"let me know 例外", "Let me know when it's done", 0, "Let me know when it's done"},
		{"只有标点", "？？？", 0, ""},
	}
	for _, c := range cases {
		got, ok := Learnable(c.text, c.images)
		assert.Equal(t, c.want != "", ok, c.name)
		assert.Equal(t, c.want, got, c.name)
	}
}

func TestScopeOf(t *testing.T) {
	e := newEnv(t)
	e.project("prj_a")
	e.bot("bot_x")
	primary, err := e.st.Q.GetPrimaryBot(e.ctx)
	require.NoError(t, err)

	cases := []struct {
		name   string
		thread string
		scope  string
		ok     bool
	}{
		{"专职 Bot 对话", e.thread("assistant", "", "bot_x", false), "bot:bot_x", true},
		{"没有 bot_id 的助手对话归主 Bot", e.thread("assistant", "", "", false), "bot:" + primary.ID, true},
		{"项目里的工作线程", e.thread("work", "prj_a", "", false), "project:prj_a", true},
		{"没有项目的工作线程", e.thread("work", "", "", false), "owner", true},
		{"绑定项目的 Space", e.space("prj_a"), "project:prj_a", true},
		{"没有项目的 Space", e.space(""), "owner", true},
		{"隐藏对话", e.thread("assistant", "", "bot_x", true), "", false},
	}
	for _, c := range cases {
		scope, ok, err := e.s.ScopeOf(e.ctx, c.thread)
		require.NoError(t, err, c.name)
		assert.Equal(t, c.ok, ok, c.name)
		assert.Equal(t, c.scope, scope, c.name)
	}
	_, _, err = e.s.ScopeOf(e.ctx, ids.Thread())
	assert.ErrorIs(t, err, ErrThreadNotFound)
}

func TestLearnFilters(t *testing.T) {
	e := newEnv(t)
	e.project("prj_a")
	th := e.thread("work", "prj_a", "", false)
	e.send(th,
		"跑一下测试",
		"跑一下测试。",
		"[Oryn auto-resume · automatic] resumed",
		"> 引用\n\n好的继续",
		strings.Repeat("长", MaxTextRunes+1),
		"要不要我帮你",
		"Let me know when done",
		"token 是 "+testSecret,
	)
	got := e.habits("project:prj_a")
	require.Len(t, got, 3, "%v", got)
	assert.Equal(t, int64(2), got["跑一下测试"].Count, "归一化后同键计数")
	assert.Equal(t, "跑一下测试。", got["跑一下测试"].Text, "取最近一次的原文")
	assert.Contains(t, got, "好的继续")
	assert.Contains(t, got, "let me know when done")

	// 隐藏对话不学
	hidden := e.thread("assistant", "", "", true)
	e.send(hidden, "隐藏对话里的话")
	var n int
	require.NoError(t, e.st.DB.QueryRowContext(e.ctx, `SELECT COUNT(*) FROM composer_habits WHERE text = '隐藏对话里的话'`).Scan(&n))
	assert.Zero(t, n)

	// 消息时间太早（fork 等重放的旧转录）不学
	old := []threads.UserMessage{{Seq: 1, TS: e.now.Add(-time.Hour).UnixMilli(), Text: "旧消息"}}
	require.NoError(t, e.s.learn(e.ctx, []learnItem{{threadID: th, msgs: old}}))
	assert.NotContains(t, e.habits("project:prj_a"), "旧消息")

	// 线程已不存在：跳过，不报错
	require.NoError(t, e.s.learn(e.ctx, []learnItem{{threadID: ids.Thread(), msgs: old}}))

	// 主人关闭学习：不写入
	require.NoError(t, e.s.PutSettings(e.ctx, Settings{Learning: false, Phrases: true}))
	e.send(th, "关掉以后说的话")
	assert.NotContains(t, e.habits("project:prj_a"), "关掉以后说的话")
	sg, err := e.s.Suggestions(e.ctx, th)
	require.NoError(t, err)
	assert.Empty(t, sg.Habits, "学习关着时不给习惯候选")
}

func TestScoreRankAndRetire(t *testing.T) {
	e := newEnv(t)
	th := e.thread("work", "", "", false)
	day := 24 * time.Hour

	// 「旧但多」：60 天前发过 10 次；「新但够」：刚发过 3 次（刚到门槛）；「只两次」：刚发过 2 次，不到门槛不给出
	e.now = e.now.Add(-60 * day)
	for range 10 {
		e.send(th, "旧但多")
	}
	e.now = e.now.Add(60 * day)
	e.send(th, "新但够", "新但够", "新但够", "只两次", "只两次")
	h := e.habits(ScopeOwner)
	now := e.now.UnixMilli()
	assert.InDelta(t, 10*(0.35+math.Pow(0.5, 60.0/21)), baseScore(h["旧但多"], now), 1e-9)
	assert.InDelta(t, 3*1.35, baseScore(h["新但够"], now), 1e-9)
	assert.Equal(t, int64(2), h["只两次"].Count, "不到门槛的照样记录计数")

	sg, err := e.s.Suggestions(e.ctx, th)
	require.NoError(t, err)
	assert.Equal(t, ScopeOwner, sg.Scope)
	require.Len(t, sg.Habits, 2, "出现不到 MinHabitCount 次的不给出：%v", sg.Habits)
	assert.Equal(t, "旧但多", sg.Habits[0].Text, "10 × (0.35 + 0.138) > 3 × 1.35")

	// 第三次出现：到门槛，给出
	e.send(th, "只两次")
	sg, err = e.s.Suggestions(e.ctx, th)
	require.NoError(t, err)
	require.Len(t, sg.Habits, 3)
	_, err = e.st.DB.ExecContext(e.ctx, `DELETE FROM composer_habits WHERE key = '只两次'`)
	require.NoError(t, err)
	// 忽略 4 次、从没接受 → 淘汰；接受过一次的仍保留并加分
	_, err = e.st.Q.AddComposerHabitStats(e.ctx, db.AddComposerHabitStatsParams{Ignores: 4, Scope: ScopeOwner, Keys: []string{"旧但多"}})
	require.NoError(t, err)
	sg, err = e.s.Suggestions(e.ctx, th)
	require.NoError(t, err)
	require.Len(t, sg.Habits, 1)
	assert.Equal(t, "新但够", sg.Habits[0].Text)
	_, err = e.st.Q.AddComposerHabitStats(e.ctx, db.AddComposerHabitStatsParams{Taps: 1, Scope: ScopeOwner, Keys: []string{"旧但多"}})
	require.NoError(t, err)
	sg, err = e.s.Suggestions(e.ctx, th)
	require.NoError(t, err)
	require.Len(t, sg.Habits, 2)
	want := 10*(0.35+math.Pow(0.5, 60.0/21)) + 1.5 - 4*0.6
	assert.InDelta(t, want, sg.Habits[1].Score, 1e-3)

	// 与常用语同键的习惯不重复给出；常用语开关关掉时常用语为空、习惯照给
	_, err = e.s.CreatePhrase(e.ctx, "新但够！")
	require.NoError(t, err)
	sg, err = e.s.Suggestions(e.ctx, th)
	require.NoError(t, err)
	assert.Equal(t, []string{"新但够！"}, sg.Phrases)
	require.Len(t, sg.Habits, 1)
	assert.Equal(t, "旧但多", sg.Habits[0].Text)
	require.NoError(t, e.s.PutSettings(e.ctx, Settings{Learning: true, Phrases: false}))
	sg, err = e.s.Suggestions(e.ctx, th)
	require.NoError(t, err)
	assert.Empty(t, sg.Phrases)
	assert.Len(t, sg.Habits, 2)

	// 不给线程（首页）：只有常用语，没有 scope
	require.NoError(t, e.s.PutSettings(e.ctx, Settings{Learning: true, Phrases: true}))
	sg, err = e.s.Suggestions(e.ctx, "")
	require.NoError(t, err)
	assert.Empty(t, sg.Scope)
	assert.Equal(t, []string{"新但够！"}, sg.Phrases)
	assert.Empty(t, sg.Habits)
}

func TestSuggestionsLimit(t *testing.T) {
	e := newEnv(t)
	th := e.thread("work", "", "", false)
	var texts []string
	for i := range MaxSuggestions + 5 {
		texts = append(texts, fmt.Sprintf("习惯 %02d", i))
	}
	for range MinHabitCount {
		e.send(th, texts...)
	}
	sg, err := e.s.Suggestions(e.ctx, th)
	require.NoError(t, err)
	assert.Len(t, sg.Habits, MaxSuggestions)
}

func TestCapacityTrim(t *testing.T) {
	e := newEnv(t)
	th := e.thread("work", "", "", false)
	// 先有一条常发的，再灌入超出容量的一次性短句：常发的保留，最旧的一次性短句被修剪
	e.send(th, "常发", "常发", "常发")
	var texts []string
	for i := range MaxHabitsPerScope + 5 {
		texts = append(texts, fmt.Sprintf("一次性 %03d", i))
		e.now = e.now.Add(time.Second)
	}
	for _, t := range texts {
		e.send(th, t)
		e.now = e.now.Add(time.Second)
	}
	got := e.habits(ScopeOwner)
	assert.Len(t, got, MaxHabitsPerScope)
	assert.Contains(t, got, "常发")
	assert.NotContains(t, got, "一次性 000", "分数最低（同分时最早出现）的被修剪")
	assert.Contains(t, got, fmt.Sprintf("一次性 %03d", MaxHabitsPerScope+4))
}

func TestExpiry(t *testing.T) {
	e := newEnv(t)
	th := e.thread("work", "", "", false)
	e.send(th, "很久以前")
	e.now = e.now.Add(HabitTTL - time.Minute)
	e.send(th, "最近")
	e.now = e.now.Add(2 * time.Minute)
	e.s.prune(e.ctx)
	got := e.habits(ScopeOwner)
	assert.NotContains(t, got, "很久以前")
	assert.Contains(t, got, "最近")
}

func TestFeedbackAndPending(t *testing.T) {
	e := newEnv(t)
	e.bot("bot_x")
	th := e.thread("assistant", "", "bot_x", false)
	scope := "bot:bot_x"
	e.send(th, "帮我跑一下单元测试", "部署到预发", "看看日志")

	// 展示 → 记一次展示并登记待结算
	shown := []string{"帮我跑一下单元测试", "部署到预发", "Core 的预测"}
	require.NoError(t, e.s.Shown(e.ctx, th, shown))
	h := e.habits(scope)
	assert.Equal(t, int64(1), h["帮我跑一下单元测试"].Shown)
	assert.Equal(t, int64(1), h["部署到预发"].Shown)
	assert.Zero(t, h["看看日志"].Shown)

	// 接受（Tab）：相似度 ≥ 0.85 的第一条 taps+1，其余 ignores+1；待结算的展示被丢弃
	require.NoError(t, e.s.Feedback(e.ctx, th, "帮我跑一下单元测试吧", shown))
	h = e.habits(scope)
	assert.Equal(t, int64(1), h["帮我跑一下单元测试"].Taps)
	assert.Zero(t, h["帮我跑一下单元测试"].Ignores)
	assert.Equal(t, int64(1), h["部署到预发"].Ignores)
	_, err := e.st.Q.TakeComposerPending(e.ctx, scope)
	assert.True(t, isNoRows(err), "Feedback 丢弃了待结算的展示")

	// 随后发出接受的那条：没有待结算的展示，不重复结算
	e.send(th, "帮我跑一下单元测试吧")
	h = e.habits(scope)
	assert.Equal(t, int64(1), h["帮我跑一下单元测试"].Taps)
	assert.Equal(t, int64(1), h["部署到预发"].Ignores)

	// 展示后主人直接打字发了别的：学习钩子取出待结算的展示，全部记忽略
	require.NoError(t, e.s.Shown(e.ctx, th, []string{"部署到预发", "看看日志"}))
	e.send(th, "今天先到这里")
	h = e.habits(scope)
	assert.Equal(t, int64(2), h["部署到预发"].Ignores)
	assert.Equal(t, int64(1), h["看看日志"].Ignores)
	assert.Contains(t, h, "今天先到这里")

	// 展示后直接打出与候选几乎一样的话：算接受
	require.NoError(t, e.s.Shown(e.ctx, th, []string{"看看日志", "部署到预发"}))
	e.send(th, "看看日志。")
	h = e.habits(scope)
	assert.Equal(t, int64(1), h["看看日志"].Taps)
	assert.Equal(t, int64(3), h["部署到预发"].Ignores)

	// 控制面代发的消息不结算
	require.NoError(t, e.s.Shown(e.ctx, th, []string{"部署到预发"}))
	e.send(th, "[Oryn schedule · automatic] 早报")
	assert.Equal(t, int64(3), e.habits(scope)["部署到预发"].Ignores)
	_, err = e.st.Q.TakeComposerPending(e.ctx, scope)
	require.NoError(t, err, "代发消息不取走待结算的展示")

	// 参数校验
	assert.IsType(t, &InvalidError{}, e.s.Feedback(e.ctx, th, " ", nil))
	tooMany := make([]string, MaxShown+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprint(i)
	}
	assert.IsType(t, &InvalidError{}, e.s.Shown(e.ctx, th, tooMany))
	assert.ErrorIs(t, e.s.Shown(e.ctx, ids.Thread(), []string{"x"}), ErrThreadNotFound)

	// 学习关着：展示与反馈都不写
	require.NoError(t, e.s.PutSettings(e.ctx, Settings{Learning: false, Phrases: true}))
	require.NoError(t, e.s.Feedback(e.ctx, th, "看看日志", []string{"看看日志"}))
	assert.Equal(t, int64(1), e.habits(scope)["看看日志"].Taps)
}

func TestClearAndForgetProject(t *testing.T) {
	e := newEnv(t)
	e.project("prj_a")
	e.project("prj_b")
	a := e.thread("work", "prj_a", "", false)
	b := e.thread("work", "prj_b", "", false)
	e.send(a, "甲")
	e.send(b, "乙")
	e.s.ForgetProject(e.ctx, "prj_a")
	assert.Empty(t, e.habits("project:prj_a"))
	assert.Len(t, e.habits("project:prj_b"), 1)

	require.NoError(t, e.s.Shown(e.ctx, b, []string{"乙"}))
	before := e.changed.Load()
	require.NoError(t, e.s.ClearHabits(e.ctx))
	assert.Empty(t, e.habits("project:prj_b"))
	_, err := e.st.Q.TakeComposerPending(e.ctx, "project:prj_b")
	assert.True(t, isNoRows(err))
	assert.Equal(t, before+1, e.changed.Load())
}

func TestPhrases(t *testing.T) {
	e := newEnv(t)
	p1, err := e.s.CreatePhrase(e.ctx, "  先跑测试再提交  ")
	require.NoError(t, err)
	assert.Equal(t, "先跑测试再提交", p1.Text)
	assert.Equal(t, int64(0), p1.Position)
	assert.Equal(t, int32(1), e.changed.Load())

	_, err = e.s.CreatePhrase(e.ctx, "「先跑测试再提交。」")
	assert.ErrorIs(t, err, ErrDuplicate, "归一化键相同")
	for _, bad := range []string{"", "   ", "!!!", strings.Repeat("长", MaxTextRunes+1), "a\x00b"} {
		_, err = e.s.CreatePhrase(e.ctx, bad)
		assert.IsType(t, &InvalidError{}, err, "%q", bad)
	}

	p2, err := e.s.CreatePhrase(e.ctx, "Ship it")
	require.NoError(t, err)
	assert.Equal(t, int64(1), p2.Position)
	_, err = e.s.UpdatePhrase(e.ctx, p2.ID, "先跑测试再提交!")
	assert.ErrorIs(t, err, ErrDuplicate, "改成与别的重复")
	up, err := e.s.UpdatePhrase(e.ctx, p2.ID, "SHIP IT!")
	require.NoError(t, err, "改成只差大小写与标点的自己")
	assert.Equal(t, "SHIP IT!", up.Text)
	assert.Equal(t, int64(1), up.Position)
	_, err = e.s.UpdatePhrase(e.ctx, "phr_missing", "x")
	assert.ErrorIs(t, err, ErrNotFound)

	// 重排：必须是全量 id
	for _, bad := range [][]string{{p2.ID}, {p2.ID, p2.ID}, {p2.ID, "phr_x"}, {p1.ID, p2.ID, "phr_x"}} {
		_, err = e.s.ReorderPhrases(e.ctx, bad)
		assert.IsType(t, &InvalidError{}, err, "%v", bad)
	}
	ps, err := e.s.ReorderPhrases(e.ctx, []string{p2.ID, p1.ID})
	require.NoError(t, err)
	require.Len(t, ps, 2)
	assert.Equal(t, []string{p2.ID, p1.ID}, []string{ps[0].ID, ps[1].ID})

	require.NoError(t, e.s.DeletePhrase(e.ctx, p2.ID))
	assert.ErrorIs(t, e.s.DeletePhrase(e.ctx, p2.ID), ErrNotFound)

	// 上限
	for i := range MaxPhrases - 1 {
		_, err = e.s.CreatePhrase(e.ctx, fmt.Sprintf("常用语 %d", i))
		require.NoError(t, err)
	}
	_, err = e.s.CreatePhrase(e.ctx, "第 51 条")
	assert.ErrorIs(t, err, ErrTooMany)
}

func TestSettingsDefaultsAndNoOwner(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	s := New(Config{Store: st})
	v, err := s.Settings(ctx)
	require.NoError(t, err)
	assert.Equal(t, Settings{Learning: true, Phrases: true}, v, "没有所有者时为缺省值")
	assert.ErrorIs(t, s.PutSettings(ctx, Settings{}), ErrNoOwner)

	require.NoError(t, st.Q.CreateOwner(ctx, db.CreateOwnerParams{DisplayName: "o", UserHandle: []byte("h"), CreatedAt: 1}))
	require.NoError(t, s.PutSettings(ctx, Settings{Learning: false, Phrases: true}))
	v, err = s.Settings(ctx)
	require.NoError(t, err)
	assert.Equal(t, Settings{Learning: false, Phrases: true}, v)
}

// 经 threads 的 MessageObserver 入队，由 Run 异步落库。
func TestRunConsumesQueue(t *testing.T) {
	e := newEnv(t)
	th := e.thread("work", "", "", false)
	ctx, cancel := context.WithCancel(e.ctx)
	defer cancel()
	done := make(chan struct{})
	go func() { e.s.Run(ctx); close(done) }()
	mo, ok := e.s.Learner().(threads.MessageObserver)
	require.True(t, ok)
	mo.UserMessagesAppended(th, []threads.UserMessage{{Seq: 1, TS: e.now.UnixMilli(), Text: "异步学到的"}})
	require.Eventually(t, func() bool {
		_, ok := e.habits(ScopeOwner)["异步学到的"]
		return ok
	}, 5*time.Second, 10*time.Millisecond)
	cancel()
	<-done
}
