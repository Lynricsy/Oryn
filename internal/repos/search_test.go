package repos

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/contentsearch"
)

func TestSearchMirror(t *testing.T) {
	const path = "docs[1]/a:\n中文.txt"
	var old string
	e, id, _ := readEnv(t, nil, func(bare string) {
		commitTo(t, bare, "main", map[string]string{
			path:               "前言\n中-n[X] -n[X]\r\n-n[x]\n",
			"docs[1]/data.bin": "\x00-n[x]",
			"docs1/b":          "-n[x]",
		}, "old")
		old = headOf(t, bare, "main")
		gitCmd(t, bare, "--git-dir", bare, "tag", "before", old)
		commitTo(t, bare, "main", map[string]string{path: strings.Repeat("界", 50000) + "MARK\nmark"}, "new")
	})
	ctx := t.Context()
	opt := contentsearch.Options{Query: "-n[x]", Path: "docs[1]", Limit: 2}
	want := apigen.ContentSearchResult{Files: []apigen.ContentSearchFile{{Path: path, Matches: []apigen.ContentSearchMatch{
		{Line: 2, Col: 4, Text: "中-n[X] -n[X]"}, {Line: 3, Col: 1, Text: "-n[x]"},
	}}}}
	for _, ref := range []string{old, "before"} {
		got, err := e.svc.Search(ctx, id, ref, opt)
		require.NoError(t, err)
		require.Equal(t, want, got, "ref=%s", ref)
	}

	// 同一文件超限与下一文件才超限，均需看到额外的一行才标记截断。
	opt.Limit = 1
	got, err := e.svc.Search(ctx, id, old, opt)
	require.NoError(t, err)
	require.True(t, got.Truncated)
	require.Len(t, got.Files, 1)
	require.Equal(t, want.Files[0].Matches[:1], got.Files[0].Matches)
	opt.Case, opt.Path = true, ""
	got, err = e.svc.Search(ctx, id, old, opt)
	require.NoError(t, err)
	require.True(t, got.Truncated)
	require.Len(t, got.Files, 1)
	require.Equal(t, "docs1/b", got.Files[0].Path)

	opt.Limit, opt.Case, opt.Path = 2, false, "docs[1]"
	got, err = e.svc.Search(ctx, id, "main", opt)
	require.NoError(t, err)
	require.Equal(t, apigen.ContentSearchResult{Files: []apigen.ContentSearchFile{}}, got)
	opt.Query, opt.Regex = "ma(r|x)k$", true
	got, err = e.svc.Search(ctx, id, "main", opt)
	require.NoError(t, err)
	require.Equal(t, []apigen.ContentSearchFile{{Path: path, Matches: []apigen.ContentSearchMatch{
		{Line: 1, Col: 150001, Text: strings.Repeat("界", 400)}, {Line: 2, Col: 1, Text: "mark"},
	}}}, got.Files)
	opt.Case = true
	got, err = e.svc.Search(ctx, id, "main", opt)
	require.NoError(t, err)
	require.Equal(t, []apigen.ContentSearchFile{{Path: path, Matches: []apigen.ContentSearchMatch{{Line: 2, Col: 1, Text: "mark"}}}}, got.Files)
}

func TestSearchErrors(t *testing.T) {
	e, id, _ := readEnv(t, nil, func(bare string) {
		commitTo(t, bare, "main", map[string]string{"docs/a": "contents"}, "docs")
	})
	for _, tc := range []struct{ name, ref, path, query, code string }{
		{"空提交", "", "", "a", "invalid_request"},
		{"选项", "--all", "", "a", "invalid_request"},
		{"修订表达式", "main~1", "", "a", "invalid_request"},
		{"越界", "main", "docs/..", "a", "invalid_request"},
		{"文件不是目录", "main", "docs/a", "a", "invalid_request"},
		{"无效正则", "main", "", "[", "invalid_request"},
		{"未知目录", "main", "missing", "a", "path_not_found"},
		{"未知提交", "nonexistent", "", "a", "ref_not_found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := e.svc.Search(t.Context(), id, tc.ref, contentsearch.Options{Query: tc.query, Path: tc.path, Regex: true, Limit: 10})
			var repoErr *Error
			require.ErrorAs(t, err, &repoErr)
			require.Equal(t, tc.code, repoErr.Code)
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := e.svc.Search(ctx, id, "main", contentsearch.Options{Query: "a", Limit: 10})
	require.ErrorIs(t, err, context.Canceled)
}

func TestSearchNeverSyncsOrReconciles(t *testing.T) {
	e := newTestEnv(t, nil, nil, nil)
	id := e.project(t, widgetsURL)
	opt := contentsearch.Options{Query: "x", Limit: 10}
	_, err := e.svc.Search(t.Context(), id, "main", opt)
	require.ErrorIs(t, err, errNotReady)
	e.waitIdle(t, id)
	require.Zero(t, e.infoRefs())
	require.Nil(t, e.row(t, id))

	require.Equal(t, StateReady, e.settle(t, id).State)
	before, row := e.infoRefs(), e.row(t, id)
	e.clock.Advance(2 * time.Minute)
	_, err = e.svc.Search(t.Context(), id, "main", opt)
	require.NoError(t, err)
	e.waitIdle(t, id)
	require.Equal(t, before, e.infoRefs())

	// 地址已改但镜像尚未核对：不得返回旧仓库数据，也不能顺带删除旧镜像。
	e.exec(t, `UPDATE projects SET repo_url = 'https://github.com/acme/other' WHERE id = ?`, id)
	_, err = e.svc.Search(t.Context(), id, "main", opt)
	require.ErrorIs(t, err, errNotReady)
	require.Equal(t, row, e.row(t, id))
	require.DirExists(t, e.svc.dir(id))
}
