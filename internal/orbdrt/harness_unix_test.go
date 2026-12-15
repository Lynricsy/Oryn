//go:build unix

package orbdrt

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
)

// setupFakedesk 在 dir 下构建 cmd/fakedesk、建好 fakedeskDir 并放到 PATH 最前面。
func setupFakedesk(dir string) error {
	fakedeskBin = filepath.Join(dir, "fakedesk")
	cmd := exec.Command("go", "build", "-o", fakedeskBin, "github.com/Lynricsy/Oryn/cmd/fakedesk")
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("build fakedesk: %w", err)
	}
	fakedeskDir = filepath.Join(dir, "deskbin")
	// dbus-daemon、ffmpeg、fakeapp-gui 不在 desktopBinaries 里（缺了桌面照常启用），单独链接。
	if err := linkFakedesk(fakedeskDir, append([]string{"dbus-daemon", "ffmpeg", "fakeapp-gui"}, desktopBinaries...)...); err != nil {
		return err
	}
	return os.Setenv("PATH", fakedeskDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// mkfifo 在 path 建一个命名管道（FIFO）。
func mkfifo(_ *testing.T, path string, mode uint32) error { return syscall.Mkfifo(path, mode) }
