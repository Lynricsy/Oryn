package orbdrt

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Lynricsy/Oryn/internal/sandbox"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// 用虚拟时钟验证持续出错不会忙等，故障解除后当前 setup 自己完成。
func TestCoordinatorPreparationBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var attempts []time.Duration
		start := time.Now()
		r := &Runtime{log: slog.Default()}
		err := r.retryCoordinator(t.Context(), func() error {
			attempts = append(attempts, time.Since(start)/time.Second)
			if len(attempts) == 9 {
				return nil
			}
			return unix.ENOSPC
		})
		require.NoError(t, err)
		require.Equal(t, []time.Duration{0, 1, 3, 7, 15, 31, 61, 91, 121}, attempts)
	})
}

func TestCoordinatorPreparationErrors(t *testing.T) {
	for _, tc := range []struct {
		err   error
		cause string
	}{
		{errors.Join(errCoordNative, unix.ENOSPC), "清出空间"},
		{errors.Join(errCoordNative, errors.New("sensitive command output")), "安装文件"},
		{errors.Join(errCoordBusy, errors.New("sensitive process details")), "等它关闭"},
		{errors.New("sensitive path"), "文件夹权限"},
	} {
		text := coordFailure(tc.err)
		require.Contains(t, text, tc.cause)
		require.NotContains(t, text, "sensitive")
		require.Contains(t, text, "消息都留着")
	}
}

func TestCoordinatorWarmRetry(t *testing.T) {
	h := t.TempDir()
	rd, wr := io.Pipe()
	defer rd.Close()
	defer wr.Close()
	bin := filepath.Join(h, "omp")
	require.NoError(t, os.Symlink("/bin/false", bin))
	r := &Runtime{cfg: Config{Coordinator: true, AgentBin: bin}, home: h, log: slog.New(slog.NewTextHandler(wr, nil))}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- r.retryCoordinator(ctx, func() error { return r.prepareCoordinatorHome(ctx) }) }()
	line, err := bufio.NewReader(rd).ReadString('\n')
	require.NoError(t, err)
	require.Contains(t, line, "原生模块")
	require.NoDirExists(t, filepath.Join(r.coordinatorDir(), "native-stage"))
	require.NoDirExists(t, r.coordNatives())
	require.NoError(t, os.Remove(bin))
	require.NoError(t, os.Symlink(fakeompBin, bin))
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	require.DirExists(t, r.coordNatives())
}

func TestCoordinatorNativeWarmReadBudget(t *testing.T) {
	h := t.TempDir()
	runCoordHome(t, h)
	files, err := filepath.Glob(filepath.Join(h, ".oryn/coordinator/natives/*/*/*.node"))
	require.NoError(t, err)
	require.Len(t, files, 1)
	path := files[0]
	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	require.NoError(t, err)
	defer unix.Close(fd)
	_, err = unix.InotifyAddWatch(fd, path, unix.IN_ACCESS)
	require.NoError(t, err)
	runCoordHome(t, h)
	var ev [4096]byte
	_, err = unix.Read(fd, ev[:])
	require.ErrorIs(t, err, unix.EAGAIN, "热启动不应重读整份模块")
	info, err := os.Stat(path)
	require.NoError(t, err)
	before, err := os.ReadFile(path)
	require.NoError(t, err)
	changed := append([]byte(nil), before...)
	changed[0] ^= 1
	require.NoError(t, os.WriteFile(path, changed, 0600))
	require.NoError(t, os.Chtimes(path, info.ModTime(), info.ModTime()))
	runCoordHome(t, h)
	restored, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, before, restored)
}

func TestCoordinatorNativeRepair(t *testing.T) {
	h := t.TempDir()
	runCoordHome(t, h)
	base := filepath.Join(h, ".oryn/coordinator/natives")
	files, err := filepath.Glob(filepath.Join(base, "*/*/*.node"))
	require.NoError(t, err)
	require.Len(t, files, 1)
	f := files[0]
	before, err := os.ReadFile(f)
	require.NoError(t, err)
	info, _ := os.Stat(f)
	runCoordHome(t, h)
	same, err := os.Stat(f)
	require.NoError(t, err)
	require.True(t, os.SameFile(info, same))
	// 仅修改 fakeomp 的文本夹具，没有已运行的子进程。
	changed := append([]byte(nil), before...)
	changed[0] ^= 1
	require.NoError(t, os.WriteFile(f, changed, 0600))
	runCoordHome(t, h)
	after, err := os.ReadFile(f)
	require.NoError(t, err)
	require.Equal(t, before, after)
}

func TestCoordinatorManagedPermissions(t *testing.T) {
	abi, err := sandbox.Probe()
	if err != nil || abi < sandbox.MinABI {
		t.Skip("需要 Landlock")
	}
	h := t.TempDir()
	runCoordHome(t, h)
	r := &Runtime{home: h, cfg: Config{Coordinator: true, AgentBin: fakeompBin}}
	const id = "T-probe"
	home := r.conversationHome(id)
	require.NoError(t, r.prepareConversationHome(home))
	tmp := filepath.Join(home, "tmp")
	a := r.ompAgentDir()
	require.NoError(t, os.MkdirAll(filepath.Join(a, "skills/other"), 0700))
	var paths []string
	for _, name := range []string{"models.yml", "config.yml", "mcp.json", "skills/other/SKILL.md"} {
		path := filepath.Join(a, name)
		require.NoError(t, os.WriteFile(path, []byte("kept"), 0600))
		paths = append(paths, path)
	}
	native := filepath.Join(r.coordinatorDir(), "natives", "marker")
	require.NoError(t, os.MkdirAll(filepath.Dir(native), 0700))
	require.NoError(t, os.WriteFile(native, []byte("kept"), 0600))
	paths = append(paths, native)
	for _, db := range coordDBs {
		paths = append(paths, filepath.Join(a, db))
	}
	link := filepath.Join(tmp, "link")
	require.NoError(t, os.Symlink(paths[0], link))
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread()
		require.NoError(t, r.confineCoordinator(id, filepath.Join(h, ".oryn/threads", id)))
		for _, target := range paths {
			for _, op := range []string{"write", "truncate", "rename", "delete", "symlink", "hardlink"} {
				var err error
				switch op {
				case "write", "truncate":
					// 三库内容允许写；这里检查的是旧入口本身。O_NOFOLLOW 确保没有在写新库。
					flags := unix.O_WRONLY | unix.O_NOFOLLOW
					if op == "truncate" {
						flags |= unix.O_TRUNC
					}
					var fd int
					fd, err = unix.Open(target, flags, 0)
					if err == nil {
						unix.Close(fd)
					}
				case "rename":
					err = os.Rename(target, target+".moved")
				case "delete":
					err = os.Remove(target)
				case "symlink":
					err = os.Symlink(tmp, target+".new")
				case "hardlink":
					err = os.Link(target, filepath.Join(tmp, "alias"))
				}
				// Landlock 拒绝跨目录 REFER 返回 EXDEV，其它创建或删除返回 EACCES。
				require.True(t, os.IsPermission(err) || op == "hardlink" && errors.Is(err, unix.EXDEV) ||
					(op == "write" || op == "truncate") && linkedCoordFile(target) && errors.Is(err, unix.ELOOP), "%s %s: %v", op, target, err)
			}
		}
		require.ErrorIs(t, os.WriteFile(link, []byte("other"), 0600), os.ErrPermission)
		if abi >= 3 {
			require.ErrorIs(t, os.Truncate(native, 0), os.ErrPermission)
		}
		for _, dir := range []string{"state/omp", "state/omp/blobs", "logs", "debug", "run/daemon", "agent/custom-session-files"} {
			file := filepath.Join(h, ".omp", dir, "new")
			require.NoError(t, os.WriteFile(file, []byte("ok"), 0600))
			require.NoError(t, os.Rename(file, file+"2"))
			require.NoError(t, os.Remove(file+"2"))
		}
	}()
	<-done
}
