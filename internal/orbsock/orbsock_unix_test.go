//go:build unix

package orbsock

import (
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// orbd 重启后残留的 socket 文件不能挡住新监听；活着的监听者则不能被抢占。权限 0600。
func TestListenStaleAndLive(t *testing.T) {
	path := Path(t.TempDir())
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	// 残留：一个已关闭监听者留下的 socket 文件。
	ln, err := net.Listen("unix", path)
	require.NoError(t, err)
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	require.NoError(t, ln.Close())
	require.FileExists(t, path)

	ln2, err := Listen(path)
	require.NoError(t, err, "stale socket must be replaced")
	defer ln2.Close()
	st, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), st.Mode().Perm())

	_, err = Listen(path)
	assert.Error(t, err, "live listener must not be replaced")
}
