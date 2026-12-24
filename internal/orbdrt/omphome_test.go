package orbdrt

import (
	"encoding/base64"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 配置中移除的文件（如扩展）在下一次 setup/resume 时从 orb 删除；omp 自己写的文件不受影响。
func TestWriteOmpHomePrunesRemovedFiles(t *testing.T) {
	r := &Runtime{home: t.TempDir(), log: slog.New(slog.DiscardHandler)}
	f := func(p string) apigen.LinkCtlOmpHomeFile {
		return apigen.LinkCtlOmpHomeFile{Path: p, Mode: 0o644, ContentB64: base64.StdEncoding.EncodeToString([]byte(p))}
	}
	base := filepath.Join(r.home, ".omp", "agent")
	require.NoError(t, r.writeOmpHome([]apigen.LinkCtlOmpHomeFile{f("config.yml"), f("extensions/notify/index.ts")}))
	require.NoError(t, os.WriteFile(filepath.Join(base, "omp-owned.json"), []byte("x"), 0o644))

	require.NoError(t, r.writeOmpHome([]apigen.LinkCtlOmpHomeFile{f("config.yml")}))
	assert.FileExists(t, filepath.Join(base, "config.yml"))
	assert.NoFileExists(t, filepath.Join(base, "extensions/notify/index.ts"))
	assert.FileExists(t, filepath.Join(base, "omp-owned.json"), "不在清单中的文件不删")
}

// 上次下发的文件在中央被换成同名目录（或反过来）后，已收到旧版本的 orb 能应用新清单，重发同一份也成功（AC1-05）；
// 挡路的若是 omp 自己的文件（不在清单里）则不删、照旧报错。
func TestWriteOmpHomeFileDirSwap(t *testing.T) {
	f := func(p string) apigen.LinkCtlOmpHomeFile {
		return apigen.LinkCtlOmpHomeFile{Path: p, Mode: 0o644, ContentB64: base64.StdEncoding.EncodeToString([]byte(p))}
	}
	manifest := func(r *Runtime) string {
		b, err := os.ReadFile(filepath.Join(r.home, ".oryn", "omp-home.manifest.json"))
		require.NoError(t, err)
		return string(b)
	}

	t.Run("文件换成目录", func(t *testing.T) {
		r := &Runtime{home: t.TempDir(), log: slog.New(slog.DiscardHandler)}
		base := filepath.Join(r.home, ".omp", "agent")
		require.NoError(t, r.writeOmpHome([]apigen.LinkCtlOmpHomeFile{f("config.yml"), f("tools/demo")}))
		next := []apigen.LinkCtlOmpHomeFile{f("config.yml"), f("tools/demo/sub/index.ts")}
		require.NoError(t, r.writeOmpHome(next))
		assert.FileExists(t, filepath.Join(base, "tools/demo/sub/index.ts"))
		assert.JSONEq(t, `["config.yml","tools/demo/sub/index.ts"]`, manifest(r))
		require.NoError(t, r.writeOmpHome(next), "重发同一份配置")
	})

	t.Run("目录换成文件", func(t *testing.T) {
		r := &Runtime{home: t.TempDir(), log: slog.New(slog.DiscardHandler)}
		base := filepath.Join(r.home, ".omp", "agent")
		require.NoError(t, r.writeOmpHome([]apigen.LinkCtlOmpHomeFile{f("tools/demo/a/index.ts"), f("tools/demo/b.ts"), f("tools/keep.ts")}))
		require.NoError(t, r.writeOmpHome([]apigen.LinkCtlOmpHomeFile{f("tools/demo"), f("tools/keep.ts")}))
		st, err := os.Lstat(filepath.Join(base, "tools/demo"))
		require.NoError(t, err)
		assert.True(t, st.Mode().IsRegular())
		assert.FileExists(t, filepath.Join(base, "tools/keep.ts"))
		assert.JSONEq(t, `["tools/demo","tools/keep.ts"]`, manifest(r))
	})

	t.Run("omp 自己的文件挡路", func(t *testing.T) {
		r := &Runtime{home: t.TempDir(), log: slog.New(slog.DiscardHandler)}
		base := filepath.Join(r.home, ".omp", "agent")
		require.NoError(t, r.writeOmpHome([]apigen.LinkCtlOmpHomeFile{f("tools/demo/index.ts")}))
		require.NoError(t, os.WriteFile(filepath.Join(base, "tools/demo/omp-owned.json"), []byte("x"), 0o644))
		require.NoError(t, r.writeOmpHome([]apigen.LinkCtlOmpHomeFile{f("tools/demo")}), "不挡住环境启动")
		st, err := os.Lstat(filepath.Join(base, "tools/demo"))
		require.NoError(t, err)
		assert.True(t, st.Mode().IsRegular())
		held, err := filepath.Glob(filepath.Join(r.home, ".oryn", configHeldDir, "*", "tools/demo/omp-owned.json"))
		require.NoError(t, err)
		require.Len(t, held, 1, "挡路的文件挪走，不删")
		left := r.leftovers()
		require.Len(t, left, 1, "下一轮给它留底")
		assert.Equal(t, "tools/demo/omp-owned.json", left[0].path)
		assert.Equal(t, "x", string(left[0].content))
	})
}
