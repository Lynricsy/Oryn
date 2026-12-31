package videoposter

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/Lynricsy/Oryn/internal/sandbox"
)

func TestRestrict(t *testing.T) {
	if abi, err := sandbox.Probe(); err != nil || abi < 3 {
		t.Skip("需要 Landlock ABI ≥ 3")
	}
	dir := t.TempDir()
	video, other := filepath.Join(dir, "video"), filepath.Join(dir, "other")
	require.NoError(t, os.WriteFile(video, []byte("video"), 0o600))
	require.NoError(t, os.WriteFile(other, []byte("other"), 0o600))
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread()
		if !assert.NoError(t, restrict(video, nil)) {
			return
		}
		data, err := os.ReadFile(video)
		assert.NoError(t, err)
		assert.Equal(t, "video", string(data))
		assert.ErrorIs(t, os.Truncate(video, 0), os.ErrPermission)
		_, err = os.ReadFile(other)
		assert.ErrorIs(t, err, os.ErrPermission)
		fd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM, 0)
		if err == nil {
			unix.Close(fd)
		}
		assert.ErrorIs(t, err, unix.EPERM)
	}()
	<-done
	// 控制面的其它线程仍能访问文件和建立套接字。
	data, err := os.ReadFile(other)
	require.NoError(t, err)
	require.Equal(t, "other", string(data))
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM, 0)
	require.NoError(t, err)
	require.NoError(t, unix.Close(fd))
}
