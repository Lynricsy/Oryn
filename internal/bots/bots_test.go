package bots

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/identity"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

type fixture struct {
	t        *testing.T
	ctx      context.Context
	st       *store.Store
	svc      *Service
	now      time.Time
	ids      []string // IdentityChanged 收到的 botID
	changed  int      // Changed 的调用次数
	archived []string // OnArchived 收到的 "<id>:<archived>"
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	f := &fixture{t: t, ctx: ctx, st: st, now: time.UnixMilli(1_700_000_000_000)}
	f.svc = New(Config{
		Now:             func() time.Time { return f.now },
		IdentityChanged: func(id string) { f.ids = append(f.ids, id) },
		Changed:         func() { f.changed++ },
		OnArchived: func(id string, archived bool) {
			s := "unarchived"
			if archived {
				s = "archived"
			}
			f.archived = append(f.archived, id+":"+s)
		},
	}, st)
	return f
}

func (f *fixture) create(name string) db.Bot {
	f.t.Helper()
	c, err := f.svc.Create(f.ctx, CreateParams{Name: new(name), Persona: "Handles " + name, CreatedBy: CreatedByOwner})
	require.NoError(f.t, err)
	return c.Bot
}

// thread 插入一个线程行（main、bot_id 可空）。
func (f *fixture) thread(id, kind string, main int, botID *string) db.Thread {
	f.t.Helper()
	_, err := f.st.DB.ExecContext(f.ctx, `INSERT INTO threads (id, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind, main, bot_id)
		VALUES (?, 'auto', 'idle', 0, 'd', 1, 1, ?, ?, ?)`, id, kind, main, botID)
	require.NoError(f.t, err)
	th, err := f.st.Q.GetThread(f.ctx, id)
	require.NoError(f.t, err)
	return th
}

var shortIDRe = regexp.MustCompile(`^[a-z2-7]{8}$`)

func TestCreate(t *testing.T) {
	f := newFixture(t)
	c, err := f.svc.Create(f.ctx, CreateParams{Name: new("  Ada  "), Title: new("Researcher"), Persona: "Reads papers.",
		AvatarIcon: new("🔬"), CreatedBy: CreatedByBot(PrimaryID)})
	require.NoError(t, err)
	b := c.Bot
	assert.Regexp(t, `^bot_[0-9A-Z]{26}$`, b.ID)
	assert.Regexp(t, shortIDRe, ShortID(b))
	assert.Equal(t, "Ada", *b.Name, "名字规范化")
	assert.Equal(t, "Researcher", *b.Title)
	assert.Equal(t, "Reads papers.", b.Persona)
	assert.Equal(t, "bot:bot_primary", b.CreatedBy)
	assert.Equal(t, ComputerShared, b.ComputerBinding)
	assert.False(t, IsPrimary(b))
	assert.Nil(t, b.ArchivedAt)
	assert.Equal(t, f.now.UnixMilli(), b.SpeechSince)
	assert.EqualValues(t, 1, c.Active)
	assert.False(t, c.Crowded())
	assert.Equal(t, 1, f.changed)

	// 校验失败：没有名字、名字含控制字符、persona 过长、created_by 不合法
	for _, p := range []CreateParams{
		{CreatedBy: CreatedByOwner},
		{Name: new("   "), CreatedBy: CreatedByOwner},
		{Name: new("a\x01b"), CreatedBy: CreatedByOwner},
	} {
		_, err := f.svc.Create(f.ctx, p)
		var ie *identity.Error
		require.ErrorAs(t, err, &ie)
		assert.Equal(t, identity.CodeInvalid, ie.Code)
	}
	_, err = f.svc.Create(f.ctx, CreateParams{Name: new("x"), Persona: strings.Repeat("p", identity.MaxPersonaRunes+1), CreatedBy: CreatedByOwner})
	var ie *identity.Error
	require.ErrorAs(t, err, &ie)
	assert.Equal(t, identity.CodeTooLarge, ie.Code)
	for _, by := range []string{"", "bot:", "someone"} {
		_, err = f.svc.Create(f.ctx, CreateParams{Name: new("x"), CreatedBy: by})
		assert.Error(t, err, by)
	}
	assert.Equal(t, 1, f.changed, "失败的新建不通知")
}

// M49：FirstRun 写进 bots.first_run；EndFirstRun 只清一次（清了才通知），不在首轮的 Bot 清不了。
func TestFirstRun(t *testing.T) {
	f := newFixture(t)
	on, err := f.svc.Create(f.ctx, CreateParams{Name: new("On"), CreatedBy: CreatedByOwner, FirstRun: true})
	require.NoError(t, err)
	assert.EqualValues(t, 1, on.Bot.FirstRun)
	off := f.create("Off")
	assert.Zero(t, off.FirstRun, "缺省不带首轮")
	before := f.changed

	ended, err := f.svc.EndFirstRun(f.ctx, on.Bot.ID)
	require.NoError(t, err)
	assert.True(t, ended)
	assert.Equal(t, before+1, f.changed)
	got, err := f.svc.Get(f.ctx, on.Bot.ID)
	require.NoError(t, err)
	assert.Zero(t, got.FirstRun)

	for _, id := range []string{on.Bot.ID, off.ID, PrimaryID, "bot_missing"} {
		ended, err = f.svc.EndFirstRun(f.ctx, id)
		require.NoError(t, err, id)
		assert.False(t, ended, id)
	}
	assert.Equal(t, before+1, f.changed, "没清到不通知")
}

func TestCreateShortIDRetry(t *testing.T) {
	f := newFixture(t)
	first := f.create("one")
	// 前两次生成的短 id 都撞上已有的，第三次才是新的
	seq := []string{ShortID(first), ShortID(first), "abcdefgh"}
	f.svc.newShortID = func() string { s := seq[0]; seq = seq[1:]; return s }
	b := f.create("two")
	assert.Equal(t, "abcdefgh", ShortID(b))
	assert.Empty(t, seq)

	// 一直撞车：重试有上限，返回错误
	f.svc.newShortID = func() string { return "abcdefgh" }
	_, err := f.svc.Create(f.ctx, CreateParams{Name: new("three"), CreatedBy: CreatedByOwner})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "UNIQUE")
}

func TestNewShortID(t *testing.T) {
	seen := map[string]bool{}
	for range 100 {
		s := NewShortID()
		assert.Regexp(t, shortIDRe, s)
		seen[s] = true
	}
	assert.Greater(t, len(seen), 95)
}

func TestCreateCrowded(t *testing.T) {
	f := newFixture(t)
	for i := range MaxSpecialBots {
		f.create("bot" + string(rune('a'+i)))
	}
	c, err := f.svc.Create(f.ctx, CreateParams{Name: new("extra"), CreatedBy: CreatedByOwner})
	require.NoError(t, err, "超过上限只提醒、不拦截")
	assert.EqualValues(t, MaxSpecialBots+1, c.Active)
	assert.True(t, c.Crowded())
	// 已归档的不计：归档两个之后再建一个，回到上限以内
	_, err = f.svc.Archive(f.ctx, c.Bot.ID)
	require.NoError(t, err)
	list, err := f.svc.List(f.ctx, false)
	require.NoError(t, err)
	_, err = f.svc.Archive(f.ctx, list[1].ID)
	require.NoError(t, err)
	c, err = f.svc.Create(f.ctx, CreateParams{Name: new("last"), CreatedBy: CreatedByOwner})
	require.NoError(t, err)
	assert.EqualValues(t, MaxSpecialBots, c.Active)
	assert.False(t, c.Crowded())
}

func TestListGetArchive(t *testing.T) {
	f := newFixture(t)
	a := f.create("Alpha")
	f.now = f.now.Add(time.Second)
	b := f.create("Beta")

	list, err := f.svc.List(f.ctx, false)
	require.NoError(t, err)
	require.Len(t, list, 3)
	assert.Equal(t, PrimaryID, list[0].ID, "主 Bot 在前")
	assert.Equal(t, PrimaryShortID, ShortID(list[0]))
	assert.Equal(t, []string{a.ID, b.ID}, []string{list[1].ID, list[2].ID}, "专职 Bot 按创建先后")

	_, err = f.svc.Get(f.ctx, "bot_nope")
	assert.ErrorIs(t, err, ErrNotFound)

	// 主 Bot 不能归档、取消归档
	_, err = f.svc.Archive(f.ctx, PrimaryID)
	assert.ErrorIs(t, err, ErrPrimary)
	_, err = f.svc.Unarchive(f.ctx, PrimaryID)
	assert.ErrorIs(t, err, ErrPrimary)
	_, err = f.svc.Archive(f.ctx, "bot_nope")
	assert.ErrorIs(t, err, ErrNotFound)
	f.changed = 0

	f.now = f.now.Add(time.Minute)
	got, err := f.svc.Archive(f.ctx, a.ID)
	require.NoError(t, err)
	require.NotNil(t, got.ArchivedAt)
	assert.Equal(t, f.now.UnixMilli(), *got.ArchivedAt)
	assert.Equal(t, []string{a.ID + ":archived"}, f.archived)
	assert.Equal(t, 1, f.changed)
	// 再归档一次：原样返回，不再回调
	_, err = f.svc.Archive(f.ctx, a.ID)
	require.NoError(t, err)
	assert.Len(t, f.archived, 1)
	assert.Equal(t, 1, f.changed)

	list, err = f.svc.List(f.ctx, false)
	require.NoError(t, err)
	assert.Equal(t, []string{PrimaryID, b.ID}, botIDs(list), "缺省不含已归档的")
	list, err = f.svc.List(f.ctx, true)
	require.NoError(t, err)
	assert.Equal(t, []string{PrimaryID, a.ID, b.ID}, botIDs(list))

	got, err = f.svc.Unarchive(f.ctx, a.ID)
	require.NoError(t, err)
	assert.Nil(t, got.ArchivedAt)
	assert.Equal(t, []string{a.ID + ":archived", a.ID + ":unarchived"}, f.archived)
	assert.Equal(t, 2, f.changed)
	_, err = f.svc.Unarchive(f.ctx, a.ID)
	require.NoError(t, err)
	assert.Len(t, f.archived, 2, "未归档时取消归档不回调")
}

func botIDs(bs []db.Bot) []string {
	out := make([]string, len(bs))
	for i, b := range bs {
		out[i] = b.ID
	}
	return out
}

func TestIdentityPerBot(t *testing.T) {
	f := newFixture(t)
	a := f.create("Alpha")

	p, err := f.svc.SetIdentity(f.ctx, a.ID, identity.Profile{Name: new(" Alpha2 "), Title: new("Ops"), Persona: "Runs ops."})
	require.NoError(t, err)
	assert.Equal(t, "Alpha2", *p.Name)
	got, err := f.svc.Get(f.ctx, a.ID)
	require.NoError(t, err)
	assert.Equal(t, "Alpha2", *got.Name)
	assert.Equal(t, "Ops", *got.Title)
	assert.Equal(t, "Runs ops.", got.Persona)
	assert.Equal(t, []string{a.ID}, f.ids)

	// 主 Bot 不受影响；主 Bot 的薄封装带主 Bot 的 id
	prim, err := f.svc.Primary(f.ctx)
	require.NoError(t, err)
	assert.NotEqual(t, "Ops", ptrVal(prim.Title))
	_, err = f.svc.SetPrimaryIdentity(f.ctx, identity.Profile{Title: new("Chief")})
	require.NoError(t, err, "主 Bot 可以没有名字（跟随 agent 身份）")
	prim, err = f.svc.Primary(f.ctx)
	require.NoError(t, err)
	assert.Equal(t, "Chief", *prim.Title)
	assert.Equal(t, []string{a.ID, PrimaryID}, f.ids)

	// 专职 Bot 的名字不能清掉；不存在 → ErrNotFound；校验失败不通知
	_, err = f.svc.SetIdentity(f.ctx, a.ID, identity.Profile{})
	var ie *identity.Error
	require.ErrorAs(t, err, &ie)
	_, err = f.svc.SetIdentity(f.ctx, "bot_nope", identity.Profile{Name: new("x")})
	assert.ErrorIs(t, err, ErrNotFound)
	assert.Len(t, f.ids, 2)
}

// 角色头像：服务端配上静态小头像；其余字段照旧整体替换，换成别的头像后角色清掉。
func TestIdentityCharacter(t *testing.T) {
	f := newFixture(t)
	a := f.create("Alpha")
	stale := "data:image/png;base64,iVBORw0KGgo="

	_, err := f.svc.SetIdentity(f.ctx, a.ID, identity.Profile{Name: new("Alpha"), AvatarImage: &stale, AvatarCharacter: new("fox")})
	require.NoError(t, err)
	got, err := f.svc.Get(f.ctx, a.ID)
	require.NoError(t, err)
	assert.Equal(t, "fox", ptrVal(got.AvatarCharacter))
	assert.True(t, strings.HasPrefix(ptrVal(got.AvatarImage), "data:image/webp;base64,"), "静态小头像由服务端给，不用传来的图片")
	fox := *got.AvatarImage

	next := Profile(got)
	next.AvatarCharacter = new("owl")
	_, err = f.svc.SetIdentity(f.ctx, a.ID, next)
	require.NoError(t, err)
	got, err = f.svc.Get(f.ctx, a.ID)
	require.NoError(t, err)
	assert.NotEqual(t, fox, ptrVal(got.AvatarImage), "换角色时静态小头像一起换")

	for _, bad := range []identity.Profile{
		{Name: new("Alpha"), AvatarCharacter: new("nobody")},
		{Name: new("Alpha"), AvatarCharacter: new("fox"), AvatarIcon: new("🦊")},
	} {
		var ie *identity.Error
		_, err = f.svc.SetIdentity(f.ctx, a.ID, bad)
		require.ErrorAs(t, err, &ie)
	}

	_, err = f.svc.SetIdentity(f.ctx, a.ID, identity.Profile{Name: new("Alpha"), AvatarIcon: new("🔬")})
	require.NoError(t, err)
	got, err = f.svc.Get(f.ctx, a.ID)
	require.NoError(t, err)
	assert.Nil(t, got.AvatarCharacter)
	assert.Nil(t, got.AvatarImage)

	b, err := f.svc.Create(f.ctx, CreateParams{Name: new("Beta"), AvatarCharacter: new("cat"), CreatedBy: CreatedByOwner})
	require.NoError(t, err)
	assert.Equal(t, "cat", ptrVal(b.Bot.AvatarCharacter))
}

func ptrVal(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func TestNotesPerBot(t *testing.T) {
	f := newFixture(t)
	a := f.create("Alpha")

	n, err := f.svc.Notes(f.ctx, a.ID)
	require.NoError(t, err)
	assert.Equal(t, "", n.Text)
	assert.Nil(t, n.UpdatedAt)

	n, err = f.svc.SetNotes(f.ctx, a.ID, "alpha notes", NotesByOwner, "")
	require.NoError(t, err)
	assert.Equal(t, f.now.UnixMilli(), *n.UpdatedAt)
	_, err = f.svc.SetNotes(f.ctx, PrimaryID, "primary notes", NotesByOwner, "")
	require.NoError(t, err)

	n, err = f.svc.Notes(f.ctx, a.ID)
	require.NoError(t, err)
	assert.Equal(t, "alpha notes", n.Text)
	n, err = f.svc.Notes(f.ctx, PrimaryID)
	require.NoError(t, err)
	assert.Equal(t, "primary notes", n.Text)

	// 上限按字符计
	_, err = f.svc.SetNotes(f.ctx, a.ID, strings.Repeat("字", MaxNotesRunes), NotesByOwner, "")
	require.NoError(t, err)
	_, err = f.svc.SetNotes(f.ctx, a.ID, strings.Repeat("字", MaxNotesRunes+1), NotesByOwner, "")
	var ie *identity.Error
	require.ErrorAs(t, err, &ie)
	assert.Equal(t, identity.CodeInvalid, ie.Code)

	_, err = f.svc.Notes(f.ctx, "bot_nope")
	assert.ErrorIs(t, err, ErrNotFound)
	_, err = f.svc.SetNotes(f.ctx, "bot_nope", "x", NotesByOwner, "")
	assert.ErrorIs(t, err, ErrNotFound)
}

// TestNotesVersions（M49）：覆盖前的旧文本入库并记下覆盖方与时间；相同文本、空的旧文本不入库；第 11 次覆盖淘汰最旧的；
// 恢复经 SetNotes（by = restore）把当前文本也存为旧版，所以可以再恢复回来；不属于这个 Bot 的旧版拒绝；删 Bot 级联删除。
func TestNotesVersions(t *testing.T) {
	f := newFixture(t)
	a := f.create("Alpha")
	b := f.create("Beta")
	versions := func(id string) []db.BotNotesVersion {
		t.Helper()
		vs, err := f.svc.NotesVersions(f.ctx, id)
		require.NoError(t, err)
		return vs
	}

	// 第一次写：旧文本为空，不入库
	_, err := f.svc.SetNotes(f.ctx, a.ID, "v1", NotesByOwner, "")
	require.NoError(t, err)
	assert.Empty(t, versions(a.ID))
	t1 := f.now.UnixMilli()

	// Bot 覆盖：旧文本 v1 入库，记下覆盖方、对话、旧文本的写入时间与覆盖时间
	f.now = f.now.Add(time.Minute)
	_, err = f.svc.SetNotes(f.ctx, a.ID, "v2", NotesByBot, "T-main")
	require.NoError(t, err)
	vs := versions(a.ID)
	require.Len(t, vs, 1)
	assert.Equal(t, "v1", vs[0].Text)
	assert.Equal(t, string(NotesByBot), vs[0].Actor)
	require.NotNil(t, vs[0].ThreadID)
	assert.Equal(t, "T-main", *vs[0].ThreadID)
	require.NotNil(t, vs[0].NotesUpdatedAt)
	assert.Equal(t, t1, *vs[0].NotesUpdatedAt)
	assert.Equal(t, f.now.UnixMilli(), vs[0].SavedAt)

	// 相同文本不重复入库
	_, err = f.svc.SetNotes(f.ctx, a.ID, "v2", NotesByOwner, "")
	require.NoError(t, err)
	assert.Len(t, versions(a.ID), 1)

	// 再覆盖 10 次（v3..v12）：共 11 次覆盖，只留最近 10 版，最旧的 v1 被淘汰
	for i := 3; i <= 12; i++ {
		_, err = f.svc.SetNotes(f.ctx, a.ID, fmt.Sprintf("v%d", i), NotesByImport, "")
		require.NoError(t, err)
	}
	vs = versions(a.ID)
	require.Len(t, vs, 10)
	assert.Equal(t, "v11", vs[0].Text, "新的在前")
	assert.Equal(t, "v2", vs[9].Text, "v1 已淘汰")
	assert.Empty(t, versions(b.ID), "各 Bot 互不串")

	// 恢复 v5：当前文本 v12 存为旧版（by = restore），备忘变回 v5
	var v5 db.BotNotesVersion
	for _, v := range vs {
		if v.Text == "v5" {
			v5 = v
		}
	}
	n, err := f.svc.RestoreNotes(f.ctx, a.ID, v5.ID)
	require.NoError(t, err)
	assert.Equal(t, "v5", n.Text)
	vs = versions(a.ID)
	require.Len(t, vs, 10)
	assert.Equal(t, "v12", vs[0].Text)
	assert.Equal(t, string(NotesByRestore), vs[0].Actor)

	// 恢复可以再撤：把 v12 恢复回来
	n, err = f.svc.RestoreNotes(f.ctx, a.ID, vs[0].ID)
	require.NoError(t, err)
	assert.Equal(t, "v12", n.Text)
	got, err := f.svc.Notes(f.ctx, a.ID)
	require.NoError(t, err)
	assert.Equal(t, "v12", got.Text)
	assert.Equal(t, "v5", versions(a.ID)[0].Text)

	// 不属于这个 Bot 的旧版、不存在的 Bot
	_, err = f.svc.RestoreNotes(f.ctx, b.ID, vs[0].ID)
	assert.ErrorIs(t, err, ErrNotesVersionNotFound)
	_, err = f.svc.RestoreNotes(f.ctx, "bot_nope", vs[0].ID)
	assert.ErrorIs(t, err, ErrNotFound)
	_, err = f.svc.NotesVersions(f.ctx, "bot_nope")
	assert.ErrorIs(t, err, ErrNotFound)

	// 删 Bot 时旧版级联删除
	_, err = f.st.DB.ExecContext(f.ctx, `DELETE FROM bots WHERE id = ?`, a.ID)
	require.NoError(t, err)
	var left int
	require.NoError(t, f.st.DB.QueryRowContext(f.ctx, `SELECT COUNT(*) FROM bot_notes_versions WHERE bot_id = ?`, a.ID).Scan(&left))
	assert.Zero(t, left)
}

func TestComputerBinding(t *testing.T) {
	f := newFixture(t)
	a := f.create("Alpha")
	for _, v := range []string{ComputerShared, ComputerNone, "orb-01jcz8m3w4x5y6z7a8b9c0d1e2"} {
		require.NoError(t, f.svc.SetComputerBinding(f.ctx, a.ID, v), v)
		got, err := f.svc.Get(f.ctx, a.ID)
		require.NoError(t, err)
		assert.Equal(t, v, got.ComputerBinding)
	}
	for _, v := range []string{"", "Shared", "orb-123", "orb-01JCZ8M3W4X5Y6Z7A8B9C0D1E2", "T-x"} {
		var ie *identity.Error
		assert.ErrorAs(t, f.svc.SetComputerBinding(f.ctx, a.ID, v), &ie, v)
	}
	assert.ErrorIs(t, f.svc.SetComputerBinding(f.ctx, "bot_nope", ComputerNone), ErrNotFound)
}

func TestOfThread(t *testing.T) {
	f := newFixture(t)
	a := f.create("Alpha")
	f.thread("T-a", "assistant", 0, &a.ID)
	f.thread("T-p", "assistant", 1, new(PrimaryID))
	f.thread("T-w", "work", 0, nil)

	b, err := f.svc.OfThread(f.ctx, "T-a")
	require.NoError(t, err)
	assert.Equal(t, a.ID, b.ID)
	b, err = f.svc.OfThread(f.ctx, "T-p")
	require.NoError(t, err)
	assert.Equal(t, PrimaryID, b.ID)
	_, err = f.svc.OfThread(f.ctx, "T-w")
	assert.ErrorIs(t, err, ErrNoBot)
}

func TestSkillFilesAndPattern(t *testing.T) {
	f := newFixture(t)
	a := f.create("Alpha")
	z := f.create("Zeta")
	_, err := f.svc.WriteSkill(f.ctx, PrimaryID, "tone", "Primary tone.", "Be kind.", ByBot)
	require.NoError(t, err)
	_, err = f.svc.WriteSkill(f.ctx, a.ID, "tone", "Alpha tone.", "Be terse.", ByBot)
	require.NoError(t, err)
	_, err = f.svc.WriteSkill(f.ctx, z.ID, "gone", "Zeta skill.", "Hidden when archived.", ByBot)
	require.NoError(t, err)
	_, err = f.svc.Archive(f.ctx, z.ID)
	require.NoError(t, err)

	prim, err := f.svc.Primary(f.ctx)
	require.NoError(t, err)
	assert.Equal(t, "bot-*", SkillPattern(prim))
	assert.Equal(t, "b"+ShortID(a)+"-*", SkillPattern(a))
	assert.Equal(t, "bot-tone", SkillName(prim, "tone"))
	assert.Equal(t, "b"+ShortID(a)+"-tone", SkillName(a, "tone"))

	files, err := f.svc.SkillFiles(f.ctx)
	require.NoError(t, err)
	aDir := "skills/b" + ShortID(a) + "-tone/SKILL.md"
	require.Len(t, files, 2, "已归档 Bot 的技能不下发")
	require.Contains(t, files, "skills/bot-tone/SKILL.md")
	require.Contains(t, files, aDir)
	assert.Equal(t, "---\nname: \"bot-tone\"\ndescription: \"Primary tone.\"\n---\n\nBe kind.", string(files["skills/bot-tone/SKILL.md"]))
	assert.Equal(t, "---\nname: \"b"+ShortID(a)+"-tone\"\ndescription: \"Alpha tone.\"\n---\n\nBe terse.", string(files[aDir]))

	// 两套前缀互不匹配（omp 按 glob 匹配技能名）
	for p := range files {
		name := strings.TrimSuffix(strings.TrimPrefix(p, "skills/"), "/SKILL.md")
		pm, err := path.Match(SkillPattern(prim), name)
		require.NoError(t, err)
		am, err := path.Match(SkillPattern(a), name)
		require.NoError(t, err)
		assert.True(t, pm != am, "%s 恰好匹配一个 Bot 的白名单", name)
	}
}

func TestSpeechByThreadBot(t *testing.T) {
	f := newFixture(t)
	a := f.create("Alpha") // speech_since = f.now
	_, err := f.st.DB.ExecContext(f.ctx, `UPDATE bots SET speech_since = 42 WHERE id = ?`, PrimaryID)
	require.NoError(t, err)

	ma := f.thread("T-ma", "assistant", 1, &a.ID)
	mp := f.thread("T-mp", "assistant", 1, new(PrimaryID))
	other := f.thread("T-o", "assistant", 0, &a.ID)
	_, err = f.st.Q.InsertMainMessage(f.ctx, db.InsertMainMessageParams{ID: "m1", ThreadID: ma.ID, BotID: a.ID, Text: "hi", Source: "tool",
		ToolCallID: new("call1"), CreatedAt: 1, Class: "agreed"})
	require.NoError(t, err)

	sp, err := Speech(f.ctx, f.st.Q, ma)
	require.NoError(t, err)
	require.NotNil(t, sp)
	assert.Equal(t, f.now.UnixMilli(), sp.Since, "专职 Bot 的主线按它自己的 speech_since")
	assert.Equal(t, map[string]string{"call1": "hi"}, sp.Said)

	sp, err = Speech(f.ctx, f.st.Q, mp)
	require.NoError(t, err)
	assert.EqualValues(t, 42, sp.Since)
	assert.Empty(t, sp.Said)

	// 没有 bot_id 的主线按主 Bot（只构造内存行：库里每个 Bot 至多一条主线）
	legacy := mp
	legacy.BotID = nil
	sp, err = Speech(f.ctx, f.st.Q, legacy)
	require.NoError(t, err)
	assert.EqualValues(t, 42, sp.Since)

	sp, err = Speech(f.ctx, f.st.Q, other)
	require.NoError(t, err)
	assert.Nil(t, sp, "不是主线")
}
