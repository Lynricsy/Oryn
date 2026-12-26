package store

import (
	"context"
	"io/fs"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 升级时按已有的来源记录补上每条线程的 role；手动选过模型的、没有记录的留空，坏掉的条目不挡升级。
func TestThreadModelRoleMigration(t *testing.T) {
	const version = 192
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	sub, err := fs.Sub(migrationsFS, "migrations")
	require.NoError(t, err)
	p, err := goose.NewProvider(database.DialectSQLite3, s.DB, sub)
	require.NoError(t, err)
	_, err = p.DownTo(ctx, version-1)
	require.NoError(t, err)

	src := func(data string) string {
		return `{"type":"custom","customType":"oryn-model-source","data":` + data + `}`
	}
	slow := src(`{"v":1,"source":"role","model":"p/m","role":"slow","alias":"plan"}`)
	type entry struct{ file, typ, payload string }
	cases := map[string]struct {
		entries     []entry
		role, alias *string
	}{
		"T-none":     {nil, nil, nil},
		"T-start":    {[]entry{{"s.jsonl", "custom", src(`{"v":1,"source":"startup","model":"p/m","role":"default"}`)}, {"s.jsonl", "message", `{}`}}, new("default"), nil},
		"T-role":     {[]entry{{"s.jsonl", "custom", slow}, {"s.jsonl", "model_change", `{"role":"fallback"}`}}, new("slow"), new("plan")},
		"T-manual":   {[]entry{{"s.jsonl", "custom", slow}, {"s.jsonl", "custom", src(`{"v":1,"source":"manual","model":"p/m"}`)}}, nil, nil},
		"T-switched": {[]entry{{"s.jsonl", "custom", slow}, {"s.jsonl", "model_change", `{"model":"p/x"}`}}, nil, nil},
		"T-broken":   {[]entry{{"s.jsonl", "custom", slow}, {"s.jsonl", "model_change", `{`}, {"s.jsonl", "custom", `{"customType":"other","note":"oryn-model-source"}`}}, new("slow"), new("plan")},
		"T-agent":    {[]entry{{"agent/sub.jsonl", "custom", slow}}, nil, nil},
	}
	for id, tc := range cases {
		_, err := s.DB.ExecContext(ctx, `INSERT INTO threads (id, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind)
			VALUES (?, 'auto', 'idle', 0, 'd', 1, 1, 'work')`, id)
		require.NoError(t, err)
		for i, e := range tc.entries {
			_, err := s.DB.ExecContext(ctx, `INSERT INTO entries (thread_id, seq, file, entry_id, type, payload) VALUES (?, ?, ?, ?, ?, ?)`,
				id, i+1, e.file, id+string(rune('a'+i)), e.typ, []byte(e.payload))
			require.NoError(t, err)
		}
	}

	_, err = p.UpTo(ctx, version)
	require.NoError(t, err)
	for id, tc := range cases {
		row, err := s.Q.GetThread(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, tc.role, row.ModelRole, id)
		assert.Equal(t, tc.alias, row.ModelRoleAlias, id)
	}
	_, err = p.DownTo(ctx, version-1)
	require.NoError(t, err)
	_, err = p.UpTo(ctx, version)
	require.NoError(t, err)
}
