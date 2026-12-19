package links

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

type env struct {
	st      *store.Store
	s       *Service
	changed []string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	st, err := store.Open(context.Background(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	e := &env{st: st}
	e.s = New(Config{Changed: func(id string) { e.changed = append(e.changed, id) }}, st)
	return e
}

// project 建一个项目：repo 为空且 hosted 为假时没有仓库。
func (e *env) project(t *testing.T, id, name, repo string, hosted bool) {
	t.Helper()
	ctx := context.Background()
	var r *string
	if repo != "" {
		r = &repo
	}
	require.NoError(t, e.st.Q.CreateProject(ctx, db.CreateProjectParams{ID: id, Name: name, RepoUrl: r, CreatedAt: 1, UpdatedAt: 1}))
	if hosted {
		_, err := e.st.DB.ExecContext(ctx, `UPDATE projects SET hosted = 1 WHERE id = ?`, id)
		require.NoError(t, err)
	}
}

func code(err error) string {
	var le *Error
	if errors.As(err, &le) {
		return le.Code
	}
	return ""
}

func TestDefaultMountNameAndSuffix(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.project(t, "prj_a", "A", "https://github.com/acme/a", false)
	e.project(t, "prj_core", "Core", "https://github.com/acme/Oryn-Core.git", false)
	e.project(t, "prj_core2", "Core2", "git@gitlab.com:other/oryn-core.git", false)
	e.project(t, "prj_core3", "Core3", "https://example.com/x/oryn_core", false)
	e.project(t, "prj_host", "我的 Hosted 项目", "", true)

	l, err := e.s.Put(ctx, "prj_a", "prj_core", apigen.PutProjectLinkRequest{})
	require.NoError(t, err)
	assert.Equal(t, "oryn-core", l.MountName, "仓库地址最后一段、去 .git、转小写")
	assert.Equal(t, "acme/Oryn-Core", *l.Repo, "GitHub 仓库展示 owner/repo")
	assert.False(t, l.AutoMount)
	assert.True(t, l.Available)

	l, err = e.s.Put(ctx, "prj_a", "prj_core2", apigen.PutProjectLinkRequest{})
	require.NoError(t, err)
	assert.Equal(t, "oryn-core-2", l.MountName, "同名加后缀")
	assert.Equal(t, "git@gitlab.com:other/oryn-core.git", *l.Repo)

	l, err = e.s.Put(ctx, "prj_a", "prj_core3", apigen.PutProjectLinkRequest{})
	require.NoError(t, err)
	assert.Equal(t, "oryn_core-3", l.MountName, "oryn_core 与 oryn-core、oryn_core-2 与 oryn-core-2 的环境变量名相同，也算冲突")

	l, err = e.s.Put(ctx, "prj_a", "prj_host", apigen.PutProjectLinkRequest{})
	require.NoError(t, err)
	assert.Equal(t, "hosted---", l.MountName, "托管项目用项目名：非法字符换成 -、去掉开头的非字母数字")
	assert.Nil(t, l.Repo, "托管仓库省略 repo")
	require.NotNil(t, l.Hosted)
	assert.True(t, *l.Hosted)
}

func TestPutConflictsAndValidation(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.project(t, "prj_a", "A", "https://github.com/acme/a", false)
	e.project(t, "prj_b", "B", "https://github.com/acme/b", false)
	e.project(t, "prj_c", "C", "https://github.com/acme/c", false)
	e.project(t, "prj_none", "None", "", false)
	e.project(t, "prj_arch", "Arch", "https://github.com/acme/arch", false)
	_, err := e.st.DB.ExecContext(ctx, `UPDATE projects SET archived_at = 5 WHERE id = 'prj_arch'`)
	require.NoError(t, err)

	_, err = e.s.Put(ctx, "prj_a", "prj_b", apigen.PutProjectLinkRequest{MountName: new("my.repo")})
	require.NoError(t, err)
	_, err = e.s.Put(ctx, "prj_a", "prj_c", apigen.PutProjectLinkRequest{MountName: new("my-repo")})
	assert.Equal(t, CodeMountNameConflict, code(err), "环境变量名换算后相同")
	_, err = e.s.Put(ctx, "prj_a", "prj_c", apigen.PutProjectLinkRequest{MountName: new("my.repo")})
	assert.Equal(t, CodeMountNameConflict, code(err))
	_, err = e.s.Put(ctx, "prj_a", "prj_b", apigen.PutProjectLinkRequest{MountName: new("my.repo"), Note: new("同一条关联改自己的名字不算冲突")})
	require.NoError(t, err)

	for name, in := range map[string]apigen.PutProjectLinkRequest{
		"大写":   {MountName: new("Repo")},
		"开头点":  {MountName: new(".repo")},
		"超长":   {MountName: new(strings.Repeat("a", 41))},
		"说明超长": {Note: new(strings.Repeat("字", 501))},
	} {
		_, err := e.s.Put(ctx, "prj_a", "prj_c", in)
		assert.Equal(t, CodeInvalid, code(err), name)
	}
	_, err = e.s.Put(ctx, "prj_a", "prj_a", apigen.PutProjectLinkRequest{})
	assert.Equal(t, CodeInvalid, code(err), "自己关联自己")
	_, err = e.s.Put(ctx, "prj_a", "prj_none", apigen.PutProjectLinkRequest{})
	assert.Equal(t, CodeInvalid, code(err), "对方没有仓库")
	_, err = e.s.Put(ctx, "prj_a", "prj_arch", apigen.PutProjectLinkRequest{})
	assert.Equal(t, CodeInvalid, code(err), "对方已归档")
	_, err = e.s.Put(ctx, "prj_a", "prj_missing", apigen.PutProjectLinkRequest{})
	assert.Equal(t, CodeNotFound, code(err))
	_, err = e.s.Put(ctx, "prj_missing", "prj_b", apigen.PutProjectLinkRequest{})
	assert.Equal(t, CodeNotFound, code(err))

	// 更新时省略的字段不变
	l, err := e.s.Put(ctx, "prj_a", "prj_b", apigen.PutProjectLinkRequest{AutoMount: new(true)})
	require.NoError(t, err)
	assert.Equal(t, "my.repo", l.MountName)
	assert.Equal(t, "同一条关联改自己的名字不算冲突", l.Note)
	assert.True(t, l.AutoMount)
}

func TestPutLimitAndReverse(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.project(t, "prj_a", "A", "https://github.com/acme/a", false)
	e.project(t, "prj_b", "B", "https://github.com/acme/b", false)
	e.project(t, "prj_full", "Full", "https://github.com/acme/full", false)
	for i := range MaxPerProject {
		id := "prj_x" + string(rune('0'+i))
		e.project(t, id, id, "https://github.com/acme/x"+string(rune('0'+i)), false)
		_, err := e.s.Put(ctx, "prj_full", id, apigen.PutProjectLinkRequest{})
		require.NoError(t, err)
	}
	_, err := e.s.Put(ctx, "prj_full", "prj_a", apigen.PutProjectLinkRequest{})
	assert.Equal(t, CodeLimit, code(err), "第 9 条")
	_, err = e.s.Put(ctx, "prj_full", "prj_x0", apigen.PutProjectLinkRequest{Note: new("已有的照常能改")})
	require.NoError(t, err)

	// 对方没有 → 建一条（autoMount 关、缺省名、说明为空）
	e.changed = nil
	_, err = e.s.Put(ctx, "prj_a", "prj_b", apigen.PutProjectLinkRequest{AutoMount: new(true), Note: new("n"), Reverse: new(true)})
	require.NoError(t, err)
	assert.Equal(t, []string{"prj_a", "prj_b"}, e.changed, "两端各通知一次")
	back, err := e.st.Q.GetProjectLink(ctx, db.GetProjectLinkParams{ProjectID: "prj_b", LinkedProjectID: "prj_a"})
	require.NoError(t, err)
	assert.Equal(t, db.ProjectLink{ProjectID: "prj_b", LinkedProjectID: "prj_a", MountName: "a", CreatedAt: back.CreatedAt, UpdatedAt: back.UpdatedAt}, back)

	// 对方已有 → 不动
	_, err = e.s.Put(ctx, "prj_b", "prj_a", apigen.PutProjectLinkRequest{MountName: new("aa"), AutoMount: new(true)})
	require.NoError(t, err)
	_, err = e.s.Put(ctx, "prj_a", "prj_b", apigen.PutProjectLinkRequest{Reverse: new(true)})
	require.NoError(t, err)
	back, err = e.st.Q.GetProjectLink(ctx, db.GetProjectLinkParams{ProjectID: "prj_b", LinkedProjectID: "prj_a"})
	require.NoError(t, err)
	assert.Equal(t, "aa", back.MountName)
	assert.True(t, back.AutoMount)

	// 对方已满 → 整个请求失败，本侧也不写入
	_, err = e.s.Put(ctx, "prj_a", "prj_full", apigen.PutProjectLinkRequest{Reverse: new(true)})
	assert.Equal(t, CodeLimit, code(err))
	_, err = e.st.Q.GetProjectLink(ctx, db.GetProjectLinkParams{ProjectID: "prj_a", LinkedProjectID: "prj_full"})
	require.Error(t, err, "事务回滚")

	// List：links 按挂载名，linkedBy 按名字；删除只删一个方向
	links, by, err := e.s.List(ctx, "prj_a")
	require.NoError(t, err)
	require.Len(t, links, 1)
	assert.Equal(t, "prj_b", links[0].LinkedProjectID)
	assert.Equal(t, []apigen.ProjectLinkRef{{ProjectID: "prj_b", ProjectName: "B", MountName: "aa"}}, by)
	require.NoError(t, e.s.Delete(ctx, "prj_a", "prj_b"))
	assert.Equal(t, CodeNotFound, code(e.s.Delete(ctx, "prj_a", "prj_b")))
	_, by, err = e.s.List(ctx, "prj_a")
	require.NoError(t, err)
	assert.Len(t, by, 1, "另一方向还在")
}

func TestResolve(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.project(t, "prj_a", "A", "https://github.com/acme/a", false)
	e.project(t, "prj_b", "B", "https://github.com/acme/b", false)
	e.project(t, "prj_c", "C", "https://github.com/acme/c", false)
	e.project(t, "prj_d", "D", "https://github.com/acme/d", false)
	_, err := e.s.Put(ctx, "prj_a", "prj_b", apigen.PutProjectLinkRequest{AutoMount: new(true)})
	require.NoError(t, err)
	_, err = e.s.Put(ctx, "prj_a", "prj_c", apigen.PutProjectLinkRequest{})
	require.NoError(t, err)
	_, err = e.s.Put(ctx, "prj_a", "prj_d", apigen.PutProjectLinkRequest{AutoMount: new(true)})
	require.NoError(t, err)
	_, err = e.st.DB.ExecContext(ctx, `UPDATE projects SET archived_at = 5 WHERE id = 'prj_d'`)
	require.NoError(t, err)

	got, err := e.s.Resolve(ctx, "prj_a", nil)
	require.NoError(t, err)
	assert.Equal(t, []orbs.LinkedMount{{ProjectID: "prj_b", MountName: "b"}}, got, "省略 = autoMount 且可用")

	got, err = e.s.Resolve(ctx, "prj_a", &[]string{})
	require.NoError(t, err)
	assert.Empty(t, got, "[] = 不挂")

	got, err = e.s.Resolve(ctx, "prj_a", &[]string{"prj_c", "prj_c"})
	require.NoError(t, err)
	assert.Equal(t, []orbs.LinkedMount{{ProjectID: "prj_c", MountName: "c"}}, got)

	_, err = e.s.Resolve(ctx, "prj_a", &[]string{"prj_d"})
	assert.Equal(t, CodeInvalid, code(err), "对方已归档")
	_, err = e.s.Resolve(ctx, "prj_a", &[]string{"prj_x"})
	assert.Equal(t, CodeInvalid, code(err), "不在关联里")

	got, err = e.s.ResolveNames(ctx, "prj_a", &[]string{"c", "b"})
	require.NoError(t, err)
	assert.Equal(t, []orbs.LinkedMount{{ProjectID: "prj_c", MountName: "c"}, {ProjectID: "prj_b", MountName: "b"}}, got)
	_, err = e.s.ResolveNames(ctx, "prj_a", &[]string{"zzz"})
	assert.Equal(t, CodeInvalid, code(err))
}
