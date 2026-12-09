package host

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// root 部署换到专用账号时，0700 的父目录（典型是 data_dir）让它进不去自己的目录：要在启动前说清楚，
// 目录本身是 0700 不算（它归专用账号）。
func TestParentsReachable(t *testing.T) {
	base := t.TempDir()
	// t.TempDir 的上一级是测试私有的 0700 目录，放开它与 base 的 x 位
	require.NoError(t, os.Chmod(filepath.Dir(base), 0o711))
	require.NoError(t, os.Chmod(base, 0o755))
	open := filepath.Join(base, "open", "antigravity")
	require.NoError(t, os.MkdirAll(open, 0o700))
	require.NoError(t, os.Chmod(filepath.Dir(open), 0o711))
	assert.NoError(t, parentsReachable(open, "oryn-agy-x"))

	private := filepath.Join(base, "data")
	require.NoError(t, os.MkdirAll(filepath.Join(private, "antigravity"), 0o700))
	require.NoError(t, os.Chmod(private, 0o700))
	err := parentsReachable(filepath.Join(private, "antigravity"), "oryn-agy-x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), private)
}
