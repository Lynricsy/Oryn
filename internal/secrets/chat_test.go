package secrets_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
)

func newChatSecrets(t *testing.T) (*secrets.ChatSecrets, *store.Store) {
	t.Helper()
	st, err := store.Open(context.Background(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	box, err := secrets.New(make([]byte, 32))
	require.NoError(t, err)
	return secrets.NewChatSecrets(st, box), st
}

func createThread(t *testing.T, st *store.Store, id string, project *string) {
	t.Helper()
	_, err := st.DB.ExecContext(context.Background(), `INSERT INTO threads (id, project_id, title_source, state, state_changed_at,
		session_dir, created_at, updated_at, kind) VALUES (?, ?, 'auto', 'idle', 0, '/a', 1, 1, 'work')`, id, project)
	require.NoError(t, err)
}

// 名字规范化与 omp normalizeSecretId 一致；保留前缀与非法名字在 Create 里拒绝。
func TestNormalizeChatSecretID(t *testing.T) {
	for in, want := range map[string]string{
		"GitHub Token":                  "github-token",
		"  --My__Key..  ":               "my__key",
		"a  /  b":                       "a-b",
		"API.Key-1":                     "api.key-1",
		"中文":                            "",
		"---":                           "",
		strings.Repeat("a", 63) + "-bc": strings.Repeat("a", 63),
		strings.Repeat("x", 70):         strings.Repeat("x", 64),
	} {
		assert.Equal(t, want, secrets.NormalizeChatSecretID(in), in)
	}
}

// @s:<id> 的识别规则同 Core 的 SECRET_MENTION_RE：前导边界、id 字符集、最长 64、后面不能紧跟 id 字符。
func TestChatMentions(t *testing.T) {
	long := strings.Repeat("a", 65)
	got := secrets.ChatMentions("@s:first and (@s:second) x@s:glued \"@s:q\" =@s:eq @s:first <@s:lt " +
		"@s:" + long + " @s:UPPER\u3000@s:wide @s:e-abc123")
	assert.Equal(t, []string{"first", "second", "q", "eq", "lt", "wide", "e-abc123"}, got)
	assert.Nil(t, secrets.ChatMentions("no mentions here"))
}

// 创建：线程级 id 形如 e-xxxxxx；同值复用（命名的项目先于全局；同线程的线程级）；同名不同值 409，overwrite 覆盖保留 id；
// 名字非法 / 保留 / 缺字段 → ErrChatInvalid；项目 / 线程不存在 → ErrNoProject / ErrNoThread。
func TestChatSecretsCreate(t *testing.T) {
	ctx := context.Background()
	c, st := newChatSecrets(t)
	createProject(t, st, "prj_a", "a")
	pa := "prj_a"
	createThread(t, st, "T-1", &pa)
	createThread(t, st, "T-2", nil)

	// 线程级，未绑定
	m, reused, err := c.Create(ctx, secrets.ChatCreate{Value: "tok-unbound", Label: "GitHub token"})
	require.NoError(t, err)
	assert.False(t, reused)
	assert.Regexp(t, `^e-[0-9a-z]{6}$`, m.ID)
	assert.Equal(t, secrets.ChatScopeThread, m.Scope)
	assert.Empty(t, m.ThreadID)
	assert.Equal(t, "GitHub token", m.Label)
	assert.Equal(t, int64(len("tok-unbound")), m.Length)
	// 未绑定的同值不复用（之后会绑到哪个线程不确定）
	m2, reused, err := c.Create(ctx, secrets.ChatCreate{Value: "tok-unbound"})
	require.NoError(t, err)
	assert.False(t, reused)
	assert.NotEqual(t, m.ID, m2.ID)

	// 绑定到线程的同值复用；别的线程不复用
	bound, _, err := c.Create(ctx, secrets.ChatCreate{Value: "tok-t1", ThreadID: "T-1"})
	require.NoError(t, err)
	assert.Equal(t, "T-1", bound.ThreadID)
	again, reused, err := c.Create(ctx, secrets.ChatCreate{Value: "tok-t1", ThreadID: "T-1"})
	require.NoError(t, err)
	assert.True(t, reused)
	assert.Equal(t, bound.ID, again.ID)
	other, reused, err := c.Create(ctx, secrets.ChatCreate{Value: "tok-t1", ThreadID: "T-2"})
	require.NoError(t, err)
	assert.False(t, reused)
	assert.NotEqual(t, bound.ID, other.ID)

	// 命名：全局与项目同值时项目优先；线程的项目由 threadId 推出
	g, _, err := c.Create(ctx, secrets.ChatCreate{Value: "shared", Scope: secrets.ChatScopeGlobal, Name: "Shared Key"})
	require.NoError(t, err)
	assert.Equal(t, "shared-key", g.ID)
	p, reused, err := c.Create(ctx, secrets.ChatCreate{Value: "proj-val", Scope: secrets.ChatScopeProject, Name: "proj", ProjectID: "prj_a"})
	require.NoError(t, err)
	assert.False(t, reused)
	assert.Equal(t, "prj_a", p.ProjectID)
	got, reused, err := c.Create(ctx, secrets.ChatCreate{Value: "shared", ThreadID: "T-1"})
	require.NoError(t, err)
	assert.True(t, reused, "同值的全局密钥复用，不建线程级")
	assert.Equal(t, "shared-key", got.ID)
	got, reused, err = c.Create(ctx, secrets.ChatCreate{Value: "proj-val", ThreadID: "T-1"})
	require.NoError(t, err)
	assert.True(t, reused)
	assert.Equal(t, secrets.ChatScopeProject, got.Scope)
	_, reused, err = c.Create(ctx, secrets.ChatCreate{Value: "proj-val", ThreadID: "T-2"})
	require.NoError(t, err)
	assert.False(t, reused, "别的项目的密钥不复用")
	// 命名的不复用线程级：主人要的是一个有名字的
	named, reused, err := c.Create(ctx, secrets.ChatCreate{Value: "tok-t1", Scope: secrets.ChatScopeGlobal, Name: "t1", ThreadID: "T-1"})
	require.NoError(t, err)
	assert.False(t, reused)
	assert.Equal(t, "t1", named.ID)

	// 同名不同值：409；overwrite 覆盖、保留 id 与 createdAt
	_, _, err = c.Create(ctx, secrets.ChatCreate{Value: "other", Scope: secrets.ChatScopeGlobal, Name: "shared-key"})
	require.ErrorIs(t, err, secrets.ErrChatExists)
	ow, reused, err := c.Create(ctx, secrets.ChatCreate{Value: "other!", Scope: secrets.ChatScopeGlobal, Name: "SHARED key", Overwrite: true})
	require.NoError(t, err)
	assert.False(t, reused)
	assert.Equal(t, "shared-key", ow.ID)
	assert.Equal(t, g.CreatedAt, ow.CreatedAt)
	assert.Equal(t, int64(6), ow.Length)
	// 同 id 的项目密钥与全局密钥并存
	_, _, err = c.Create(ctx, secrets.ChatCreate{Value: "p-shared", Scope: secrets.ChatScopeProject, Name: "shared-key", ProjectID: "prj_a"})
	require.NoError(t, err)

	for _, bad := range []secrets.ChatCreate{
		{Value: ""},
		{Value: strings.Repeat("x", secrets.ChatValueMax+1)},
		{Value: "v", Label: strings.Repeat("l", 65)},
		{Value: "v", Scope: "bogus"},
		{Value: "v", Scope: secrets.ChatScopeGlobal},
		{Value: "v", Scope: secrets.ChatScopeGlobal, Name: "中文"},
		{Value: "v", Scope: secrets.ChatScopeGlobal, Name: "e-abc123"},
		{Value: "v", Scope: secrets.ChatScopeProject, Name: "x"},
	} {
		_, _, err := c.Create(ctx, bad)
		assert.ErrorIs(t, err, secrets.ErrChatInvalid, "%+v", bad.Name)
	}
	_, _, err = c.Create(ctx, secrets.ChatCreate{Value: "v", Scope: secrets.ChatScopeProject, Name: "x", ProjectID: "prj_nope"})
	assert.ErrorIs(t, err, secrets.ErrNoProject)
	_, _, err = c.Create(ctx, secrets.ChatCreate{Value: "v", ThreadID: "T-nope"})
	assert.ErrorIs(t, err, secrets.ErrNoThread)

	// 列表只有命名密钥（全局 + 给定项目），按更新时间降序；删除按作用域
	list, err := c.ListNamed(ctx, "")
	require.NoError(t, err)
	var ids []string
	for _, x := range list {
		ids = append(ids, x.Scope+":"+x.ID)
		assert.NotEqual(t, secrets.ChatScopeThread, x.Scope)
	}
	assert.ElementsMatch(t, []string{"global:shared-key", "global:t1"}, ids)
	list, err = c.ListNamed(ctx, "prj_a")
	require.NoError(t, err)
	require.Len(t, list, 4)
	for i := 1; i < len(list); i++ {
		assert.GreaterOrEqual(t, list[i-1].UpdatedAt, list[i].UpdatedAt)
	}
	ok, _, err := c.Delete(ctx, secrets.ChatScopeProject, "prj_a", "shared-key")
	require.NoError(t, err)
	assert.True(t, ok)
	ok, _, err = c.Delete(ctx, secrets.ChatScopeProject, "prj_a", "shared-key")
	require.NoError(t, err)
	assert.False(t, ok)
	ok, _, err = c.Delete(ctx, secrets.ChatScopeGlobal, "", "shared-key")
	require.NoError(t, err)
	assert.True(t, ok)
}

// 解析 @s:<id>：本线程的线程级（未绑定的绑定过来）→ 项目 → 全局；别的线程的不解析；引用持久，之后不提也返回；
// 值随覆盖更新；ephemeral 只给线程级。
func TestChatSecretsThreadSecrets(t *testing.T) {
	ctx := context.Background()
	c, st := newChatSecrets(t)
	createProject(t, st, "prj_a", "a")
	pa := "prj_a"
	createThread(t, st, "T-1", &pa)
	createThread(t, st, "T-2", nil)

	unbound, _, err := c.Create(ctx, secrets.ChatCreate{Value: "eph-1"})
	require.NoError(t, err)
	foreign, _, err := c.Create(ctx, secrets.ChatCreate{Value: "eph-2", ThreadID: "T-2"})
	require.NoError(t, err)
	_, _, err = c.Create(ctx, secrets.ChatCreate{Value: "global-k", Scope: secrets.ChatScopeGlobal, Name: "k"})
	require.NoError(t, err)
	_, _, err = c.Create(ctx, secrets.ChatCreate{Value: "project-k", Scope: secrets.ChatScopeProject, Name: "k", ProjectID: "prj_a"})
	require.NoError(t, err)
	_, _, err = c.Create(ctx, secrets.ChatCreate{Value: "global-g", Scope: secrets.ChatScopeGlobal, Name: "g"})
	require.NoError(t, err)

	none, err := c.ThreadSecrets(ctx, "T-1", nil)
	require.NoError(t, err)
	assert.Empty(t, none)

	vals, err := c.ThreadSecrets(ctx, "T-1", []string{unbound.ID, foreign.ID, "k", "missing"})
	require.NoError(t, err)
	assert.Equal(t, []secrets.ChatValue{
		{ID: unbound.ID, Value: "eph-1", Ephemeral: true},
		{ID: "k", Value: "project-k"},
	}, vals, "同一时刻记入的引用按 id 排序（e- 在 k 之前）")

	// 绑定后别的线程不能再用
	vals, err = c.ThreadSecrets(ctx, "T-2", []string{unbound.ID, "k"})
	require.NoError(t, err)
	assert.Equal(t, []secrets.ChatValue{{ID: "k", Value: "global-k"}}, vals, "T-2 没有项目：k 解析到全局")

	// 引用持久：不提也返回；新提到的追加
	vals, err = c.ThreadSecrets(ctx, "T-1", []string{"g"})
	require.NoError(t, err)
	assert.ElementsMatch(t, []secrets.ChatValue{
		{ID: unbound.ID, Value: "eph-1", Ephemeral: true}, {ID: "k", Value: "project-k"}, {ID: "g", Value: "global-g"},
	}, vals)

	// 覆盖值后注册的是新值
	_, _, err = c.Create(ctx, secrets.ChatCreate{Value: "global-g2", Scope: secrets.ChatScopeGlobal, Name: "g", Overwrite: true})
	require.NoError(t, err)
	vals, err = c.ThreadSecrets(ctx, "T-1", nil)
	require.NoError(t, err)
	require.Len(t, vals, 3)
	assert.Contains(t, vals, secrets.ChatValue{ID: "g", Value: "global-g2"})

	// 项目密钥删掉后同 id 回落到全局
	_, _, err = c.Delete(ctx, secrets.ChatScopeProject, "prj_a", "k")
	require.NoError(t, err)
	vals, err = c.ThreadSecrets(ctx, "T-1", nil)
	require.NoError(t, err)
	assert.Contains(t, vals, secrets.ChatValue{ID: "k", Value: "global-k"})
}

// Space 的协调线程自己没有项目：项目密钥按 Space 的项目解析、复用与注销；Space 换项目后不再解析到旧项目的。
func TestChatSecretsSpaceProject(t *testing.T) {
	ctx := context.Background()
	c, st := newChatSecrets(t)
	createProject(t, st, "prj_a", "a")
	createProject(t, st, "prj_b", "b")
	createThread(t, st, "T-space", nil)
	createThread(t, st, "T-none", nil)
	_, err := st.DB.ExecContext(ctx, `INSERT INTO spaces (id, name, project_id, thread_id, created_at, updated_at)
		VALUES ('spc_a', 'S', 'prj_a', 'T-space', 1, 1)`)
	require.NoError(t, err)
	for _, in := range []secrets.ChatCreate{
		{Value: "value-of-a", Scope: secrets.ChatScopeProject, Name: "k", ProjectID: "prj_a"},
		{Value: "value-of-b", Scope: secrets.ChatScopeProject, Name: "k", ProjectID: "prj_b"},
	} {
		_, _, err := c.Create(ctx, in)
		require.NoError(t, err)
	}

	vals, err := c.ThreadSecrets(ctx, "T-space", []string{"k"})
	require.NoError(t, err)
	assert.Equal(t, []secrets.ChatValue{{ID: "k", Value: "value-of-a"}}, vals)
	vals, err = c.ThreadSecrets(ctx, "T-none", []string{"k"})
	require.NoError(t, err)
	assert.Empty(t, vals, "不属于 Space 的无项目线程解析不到项目密钥")

	// 在协调对话里粘贴同一个值：复用 Space 项目的命名密钥
	m, reused, err := c.Create(ctx, secrets.ChatCreate{Value: "value-of-a", ThreadID: "T-space"})
	require.NoError(t, err)
	assert.True(t, reused)
	assert.Equal(t, "k", m.ID)

	_, err = st.DB.ExecContext(ctx, `UPDATE spaces SET project_id = 'prj_b' WHERE id = 'spc_a'`)
	require.NoError(t, err)
	vals, err = c.ThreadSecrets(ctx, "T-space", nil)
	require.NoError(t, err)
	assert.Equal(t, []secrets.ChatValue{{ID: "k", Value: "value-of-b"}}, vals)

	_, revoked, err := c.Delete(ctx, secrets.ChatScopeProject, "prj_b", "k")
	require.NoError(t, err)
	assert.Equal(t, []secrets.ChatRevoked{{ThreadID: "T-space"}}, revoked)
}

// 未绑定的线程级密钥 24 小时后由清理回收；绑定过的、命名的保留。
func TestChatSecretsUnboundCleanup(t *testing.T) {
	ctx := context.Background()
	c, st := newChatSecrets(t)
	createThread(t, st, "T-1", nil)
	stale, _, err := c.Create(ctx, secrets.ChatCreate{Value: "stale"})
	require.NoError(t, err)
	kept, _, err := c.Create(ctx, secrets.ChatCreate{Value: "kept"})
	require.NoError(t, err)
	_, err = c.ThreadSecrets(ctx, "T-1", []string{kept.ID})
	require.NoError(t, err)
	_, _, err = c.Create(ctx, secrets.ChatCreate{Value: "named", Scope: secrets.ChatScopeGlobal, Name: "named"})
	require.NoError(t, err)

	n, err := st.Q.DeleteUnboundChatSecretsBefore(ctx, time.Now().Add(-24*time.Hour).UnixMilli())
	require.NoError(t, err)
	assert.Zero(t, n, "未满 24 小时不回收")
	n, err = st.Q.DeleteUnboundChatSecretsBefore(ctx, time.Now().Add(time.Hour).UnixMilli())
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)
	vals, err := c.ThreadSecrets(ctx, "T-1", []string{stale.ID})
	require.NoError(t, err)
	assert.Equal(t, []secrets.ChatValue{{ID: kept.ID, Value: "kept", Ephemeral: true}}, vals)
	list, err := c.ListNamed(ctx, "")
	require.NoError(t, err)
	assert.Len(t, list, 1)

	// 线程删除时它的线程级密钥与引用一并删除
	_, err = st.DB.ExecContext(ctx, `DELETE FROM threads WHERE id = 'T-1'`)
	require.NoError(t, err)
	var cnt int
	require.NoError(t, st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM chat_secrets WHERE scope = 'thread'`).Scan(&cnt))
	assert.Zero(t, cnt)
	require.NoError(t, st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM thread_chat_secret_refs`).Scan(&cnt))
	assert.Zero(t, cnt)
}

// 回归：项目里的线程创建 thread / global 作用域密钥（请求带 projectId）、覆盖全局密钥（请求带 projectId）后都能解析出真值。
// 附加数据按落库的行构造（这两种行的 project_id 为空），请求里的 projectId 只用于复用查找。
// 同时覆盖一次解析多个 id（含只在项目里有的）：sqlc.slice 展开的占位符不能顶掉线程 id 参数。
func TestChatSecretsAADUsesStoredRow(t *testing.T) {
	ctx := context.Background()
	c, st := newChatSecrets(t)
	createProject(t, st, "prj_a", "a")
	pa := "prj_a"
	createThread(t, st, "T-1", &pa)

	th, _, err := c.Create(ctx, secrets.ChatCreate{Value: "thread-v", ProjectID: "prj_a", ThreadID: "T-1"})
	require.NoError(t, err)
	assert.Empty(t, th.ProjectID)
	g, _, err := c.Create(ctx, secrets.ChatCreate{Value: "global-v", Scope: secrets.ChatScopeGlobal, Name: "g", ProjectID: "prj_a"})
	require.NoError(t, err)
	assert.Empty(t, g.ProjectID)
	_, _, err = c.Create(ctx, secrets.ChatCreate{Value: "project-only", Scope: secrets.ChatScopeProject, Name: "p", ProjectID: "prj_a"})
	require.NoError(t, err)

	vals, err := c.ThreadSecrets(ctx, "T-1", []string{th.ID, "g", "p"})
	require.NoError(t, err)
	assert.ElementsMatch(t, []secrets.ChatValue{
		{ID: th.ID, Value: "thread-v", Ephemeral: true}, {ID: "g", Value: "global-v"}, {ID: "p", Value: "project-only"},
	}, vals)

	_, _, err = c.Create(ctx, secrets.ChatCreate{Value: "global-v2", Scope: secrets.ChatScopeGlobal, Name: "g", ProjectID: "prj_a", Overwrite: true})
	require.NoError(t, err)
	vals, err = c.ThreadSecrets(ctx, "T-1", nil)
	require.NoError(t, err)
	assert.Contains(t, vals, secrets.ChatValue{ID: "g", Value: "global-v2"})
	// 覆盖后同值复用也能解开新密文
	got, reused, err := c.Create(ctx, secrets.ChatCreate{Value: "global-v2", ThreadID: "T-1"})
	require.NoError(t, err)
	assert.True(t, reused)
	assert.Equal(t, "g", got.ID)
}

// 不可信线程（threads.untrusted）只解析在本线程里粘贴（创建时带了本线程 threadId）的线程级密钥：
// 命名密钥、未绑定的线程级密钥不解析、不绑定、不记引用；以前（可信时）记下的命名引用也不再返回。复用同理。
func TestChatSecretsUntrustedThread(t *testing.T) {
	ctx := context.Background()
	c, st := newChatSecrets(t)
	createThread(t, st, "T-u", nil)

	pasted, _, err := c.Create(ctx, secrets.ChatCreate{Value: "pasted-here", ThreadID: "T-u"})
	require.NoError(t, err)
	unbound, _, err := c.Create(ctx, secrets.ChatCreate{Value: "unbound"})
	require.NoError(t, err)
	_, _, err = c.Create(ctx, secrets.ChatCreate{Value: "global-v", Scope: secrets.ChatScopeGlobal, Name: "g"})
	require.NoError(t, err)
	// 可信时引用过全局 g
	_, err = c.ThreadSecrets(ctx, "T-u", []string{"g"})
	require.NoError(t, err)

	_, err = st.DB.ExecContext(ctx, `UPDATE threads SET untrusted = 1 WHERE id = 'T-u'`)
	require.NoError(t, err)
	vals, err := c.ThreadSecrets(ctx, "T-u", []string{pasted.ID, unbound.ID, "g"})
	require.NoError(t, err)
	assert.Equal(t, []secrets.ChatValue{{ID: pasted.ID, Value: "pasted-here", Ephemeral: true}}, vals)
	var n int
	require.NoError(t, st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM chat_secrets WHERE id = ? AND thread_id IS NULL`, unbound.ID).Scan(&n))
	assert.Equal(t, 1, n, "未绑定的不绑定到不可信线程")
	require.NoError(t, st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM thread_chat_secret_refs WHERE secret_id = ?`, unbound.ID).Scan(&n))
	assert.Zero(t, n)

	// 不可信线程里粘贴同值：不复用全局的，新建本线程的
	got, reused, err := c.Create(ctx, secrets.ChatCreate{Value: "global-v", ThreadID: "T-u"})
	require.NoError(t, err)
	assert.False(t, reused)
	assert.Equal(t, secrets.ChatScopeThread, got.Scope)
	got2, reused, err := c.Create(ctx, secrets.ChatCreate{Value: "pasted-here", ThreadID: "T-u"})
	require.NoError(t, err)
	assert.True(t, reused)
	assert.Equal(t, pasted.ID, got2.ID)
}

// 删除：返回引用曾解析到被删行的线程；同 id 没有别的行可回落时删掉引用（Fallback=false），有时保留（Fallback=true）。
// 被同 id 更高优先级的行遮蔽的线程（项目密钥遮住全局）不受删除全局密钥影响。
func TestChatSecretsDeleteRevokes(t *testing.T) {
	ctx := context.Background()
	c, st := newChatSecrets(t)
	createProject(t, st, "prj_a", "a")
	pa := "prj_a"
	createThread(t, st, "T-p", &pa)
	createThread(t, st, "T-g", nil)

	_, _, err := c.Create(ctx, secrets.ChatCreate{Value: "global-k", Scope: secrets.ChatScopeGlobal, Name: "k"})
	require.NoError(t, err)
	_, _, err = c.Create(ctx, secrets.ChatCreate{Value: "project-k", Scope: secrets.ChatScopeProject, Name: "k", ProjectID: "prj_a"})
	require.NoError(t, err)
	eph, _, err := c.Create(ctx, secrets.ChatCreate{Value: "eph", ThreadID: "T-g"})
	require.NoError(t, err)
	for _, th := range []string{"T-p", "T-g"} {
		_, err = c.ThreadSecrets(ctx, th, []string{"k", eph.ID})
		require.NoError(t, err)
	}

	// 删项目 k：T-p 回落到全局 k，引用保留；T-g 不受影响
	ok, revoked, err := c.Delete(ctx, secrets.ChatScopeProject, "prj_a", "k")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, []secrets.ChatRevoked{{ThreadID: "T-p", Fallback: true}}, revoked)
	vals, err := c.ThreadSecrets(ctx, "T-p", nil)
	require.NoError(t, err)
	assert.Equal(t, []secrets.ChatValue{{ID: "k", Value: "global-k"}}, vals)

	// 删全局 k：两个线程都没有回落，引用删除
	_, revoked, err = c.Delete(ctx, secrets.ChatScopeGlobal, "", "k")
	require.NoError(t, err)
	assert.ElementsMatch(t, []secrets.ChatRevoked{{ThreadID: "T-p"}, {ThreadID: "T-g"}}, revoked)
	var n int
	require.NoError(t, st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM thread_chat_secret_refs WHERE secret_id = 'k'`).Scan(&n))
	assert.Zero(t, n)

	// 删线程级：只影响绑定它的线程
	_, revoked, err = c.Delete(ctx, secrets.ChatScopeThread, "", eph.ID)
	require.NoError(t, err)
	assert.Equal(t, []secrets.ChatRevoked{{ThreadID: "T-g"}}, revoked)
	ok, revoked, err = c.Delete(ctx, secrets.ChatScopeThread, "", eph.ID)
	require.NoError(t, err)
	assert.False(t, ok)
	assert.Empty(t, revoked)
}
