//go:build !linux && !darwin

package orbdrt

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGitContentVersionWithoutChangeTime(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a"), "one")
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	defer root.Close()
	scan := gitBlobScan{root: root, cache: &gitBlobCache{}, remaining: 3}
	fi, err := root.Lstat("a")
	require.NoError(t, err)
	require.NotNil(t, scan.version(t.Context(), "a", fi))
	// 没有可靠的变更时间，读预算耗尽时不得复用旧版本。
	require.Nil(t, scan.version(t.Context(), "a", fi))
}
