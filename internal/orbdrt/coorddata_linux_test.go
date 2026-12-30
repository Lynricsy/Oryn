//go:build linux

package orbdrt

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

func runCoordHome(t *testing.T, home string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	r := &Runtime{home: home, cfg: Config{Coordinator: true, AgentBin: fakeompBin}, log: slog.Default()}
	require.NoError(t, r.prepareCoordinatorHome(ctx))
}

func fixtureDB(t *testing.T, path, marker string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	defer db.Close()
	_, err = db.Exec("CREATE TABLE marker(value TEXT); INSERT INTO marker VALUES(?)", marker)
	require.NoError(t, err)
}

func expectDB(t *testing.T, path, want string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	defer db.Close()
	var v string
	require.NoError(t, db.QueryRow("SELECT value FROM marker").Scan(&v))
	require.Equal(t, want, v)
}

func TestCoordinatorHelloBeforePrepare(t *testing.T) {
	rt, cp, done, _ := startUnpreparedCoordinator(t)
	cp.waitNotif(t, 0, "hello", nil)
	require.NoFileExists(t, filepath.Join(rt.coordinatorDir(), "xdg-v1"))
	require.NoError(t, os.MkdirAll(rt.ompAgentDir(), 0700))
	path := filepath.Join(rt.ompAgentDir(), "agent.db")
	f, err := os.Create(path)
	require.NoError(t, err)
	defer f.Close()
	finished := make(chan error, 1)
	go func() { finished <- cp.call(t, "setup.run", apigen.LinkCtlSetupRunParams{}, nil) }()
	_, raw := cp.waitNotif(t, 0, "setup.log", nil)
	require.Contains(t, string(raw), "正在等它关闭")
	for _, method := range []string{"agent.start", "omphome.apply", "blob.fetch", "entries.flush"} {
		err := cp.call(t, method, map[string]any{}, nil)
		require.Equal(t, "busy", ctlCode(err), "%s: %v", method, err)
	}
	require.NoError(t, f.Close())
	require.NoError(t, <-finished)
	require.FileExists(t, filepath.Join(rt.coordinatorDir(), "xdg-v1"))
	cp.killLink()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("断链后仍未结束")
	}
}

func TestCoordinatorCancelPreparation(t *testing.T) {
	rt, cp, done, _ := startUnpreparedCoordinator(t)
	cp.waitNotif(t, 0, "hello", nil)
	require.NoError(t, os.MkdirAll(rt.ompAgentDir(), 0700))
	path := filepath.Join(rt.ompAgentDir(), "agent.db")
	f, err := os.Create(path)
	require.NoError(t, err)
	defer f.Close()
	finished := make(chan error, 1)
	go func() { finished <- cp.call(t, "resume.run", apigen.LinkCtlSetupRunParams{}, nil) }()
	cp.waitNotif(t, 0, "setup.log", nil)
	cp.killLink()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("断链后仍未结束")
	}
	require.Error(t, <-finished)
	require.NoError(t, f.Close())
	runCoordHome(t, rt.home)
	require.FileExists(t, filepath.Join(rt.coordinatorDir(), "xdg-v1"))
}
func TestCoordinatorWaitsForClosedDB(t *testing.T) {
	h := t.TempDir()
	r := &Runtime{home: h, cfg: Config{Coordinator: true, AgentBin: fakeompBin}, log: slog.Default()}
	a := r.ompAgentDir()
	require.NoError(t, os.MkdirAll(a, 0700))
	path := filepath.Join(a, "agent.db")
	fixtureDB(t, path, "kept")
	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	defer db.Close()
	_, err = db.Exec("PRAGMA journal_mode=WAL; UPDATE marker SET value='committed'")
	require.NoError(t, err)
	require.Error(t, r.prepareCoordinatorHome(t.Context()))
	require.NoFileExists(t, filepath.Join(r.coordState(), "agent.db"))
	// 把含有已提交变更的 WAL 和对应主库作为断电夹具，验证不能只搬主文件。
	for _, part := range []string{"", "-wal"} {
		b, err := os.ReadFile(path + part)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(a, "models.db")+part, b, 0600))
	}
	require.NoError(t, db.Close())
	require.NoError(t, r.prepareCoordinatorHome(t.Context()))
	for _, name := range []string{"models.db", "agent.db"} {
		expectDB(t, filepath.Join(r.coordState(), name), "committed")
	}
}

func TestCoordLeaseFallback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "store")
	require.NoError(t, os.WriteFile(path, []byte("test"), 0600))
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	require.NoError(t, err)
	defer f.Close()
	for _, code := range []error{syscall.EAGAIN, syscall.EBUSY, syscall.EINVAL, syscall.EOPNOTSUPP, syscall.ENOLCK, syscall.EACCES, syscall.EPERM} {
		probe := func(int, int) error { return code }
		err := checkCoordIdle(path, false, probe, "/proc")
		require.ErrorContains(t, err, fmt.Sprintf("pid=%d", os.Getpid()))
		require.ErrorContains(t, err, "orbdrt.test")
		err = checkCoordIdle(path, false, probe, t.TempDir()+"/missing")
		if code == syscall.EAGAIN || code == syscall.EBUSY {
			require.Error(t, err)
		} else {
			require.NoError(t, err)
		}
	}
}

func TestCoordinatorReadersAndStableDB(t *testing.T) {
	r := &Runtime{home: t.TempDir(), cfg: Config{Coordinator: true, AgentBin: fakeompBin}, log: slog.Default()}
	a := r.ompAgentDir()
	require.NoError(t, os.MkdirAll(a, 0700))
	path := filepath.Join(a, "models.db")
	fixtureDB(t, path, "original")
	reader, err := os.Open(path)
	require.NoError(t, err)
	defer reader.Close()
	require.NoError(t, r.prepareCoordinatorHome(t.Context()), "只读备份不妨碍迁移")
	writer, err := os.OpenFile(path, os.O_RDWR, 0)
	require.NoError(t, err)
	defer writer.Close()
	require.NoError(t, r.prepareCoordinatorHome(t.Context()), "稳定库不应检查占用")
	require.NoError(t, os.Remove(path))
	fixtureDB(t, path, "replacement")
	require.ErrorContains(t, r.prepareCoordinatorHome(t.Context()), "pid=")
	expectDB(t, path, "replacement")
}

func TestCoordinatorDirectoryInDBSlot(t *testing.T) {
	r := &Runtime{home: t.TempDir(), cfg: Config{Coordinator: true, AgentBin: fakeompBin}, log: slog.Default()}
	for _, path := range []string{filepath.Join(r.ompAgentDir(), "agent.db"), filepath.Join(r.coordState(), "models.db"), filepath.Join(r.coordState(), "history.db-shm"), filepath.Join(r.ompAgentDir(), "history.db-wal")} {
		require.NoError(t, os.MkdirAll(path, 0700))
		require.NoError(t, os.WriteFile(filepath.Join(path, "keep"), []byte("data"), 0600))
	}
	fixtureDB(t, filepath.Join(r.ompAgentDir(), "models.db"), "old")
	require.NoError(t, r.prepareCoordinatorHome(t.Context()))
	expectDB(t, filepath.Join(r.coordState(), "models.db"), "old")
	files, err := filepath.Glob(filepath.Join(r.coordinatorDir(), "db-backups", "*", "*", "keep"))
	require.NoError(t, err)
	require.Len(t, files, 4)
}
func TestCoordinatorUnexpectedDB(t *testing.T) {
	h := t.TempDir()
	r := &Runtime{home: h, cfg: Config{Coordinator: true, AgentBin: fakeompBin}, log: slog.Default()}
	require.NoError(t, r.prepareCoordinatorHome(t.Context()))
	old := filepath.Join(r.ompAgentDir(), "agent.db")
	dst := filepath.Join(r.coordState(), "agent.db")
	other := filepath.Join(h, "other")
	fixtureDB(t, other, "outside")
	fixtureDB(t, dst, "inside")
	for range 5 {
		require.NoError(t, os.Remove(old))
		require.NoError(t, os.Symlink(other, old))
		require.NoError(t, r.prepareCoordinatorHome(t.Context()))
		expectDB(t, old, "inside")
	}
	backups, err := os.ReadDir(filepath.Join(r.coordinatorDir(), "db-backups"))
	require.NoError(t, err)
	require.Len(t, backups, 3)
	require.NoError(t, os.Remove(old))
	require.NoError(t, os.Link(other, old))
	require.NoError(t, r.prepareCoordinatorHome(t.Context()))
	x, _ := os.Stat(other)
	y, _ := os.Stat(dst)
	require.False(t, os.SameFile(x, y))
	expectDB(t, old, "outside")
	require.NoError(t, os.Remove(old))
	require.NoError(t, os.WriteFile(dst, []byte("bad"), 0600))
	require.NoError(t, r.prepareCoordinatorHome(t.Context()))
	require.NoFileExists(t, dst)
}
func TestCoordinatorOldAliases(t *testing.T) {
	h := t.TempDir()
	a := filepath.Join(h, ".omp/agent")
	state := filepath.Join(h, ".omp/state/omp")
	legacy := filepath.Join(h, ".omp/natives/previous/embedded-test/pi_natives.linux-x64.node")
	for _, dir := range []string{a, state, filepath.Dir(legacy)} {
		require.NoError(t, os.MkdirAll(dir, 0700))
	}
	outside := filepath.Join(state, "shared")
	require.NoError(t, os.WriteFile(outside, []byte("old"), 0600))
	require.NoError(t, os.Link(outside, filepath.Join(a, "models.yml")))
	require.NoError(t, os.Symlink(state, filepath.Join(a, "skills")))
	require.NoError(t, os.Symlink(a, filepath.Join(state, "blobs")))
	require.NoError(t, os.WriteFile(legacy, []byte("fixture"), 0600))
	held, err := os.Open(legacy)
	require.NoError(t, err)
	defer held.Close()
	r := &Runtime{home: h, cfg: Config{Coordinator: true, AgentBin: fakeompBin}, log: slog.Default()}
	require.NoError(t, r.prepareCoordinatorHome(t.Context()))
	require.FileExists(t, legacy)
	require.NoError(t, held.Close())
	require.NoError(t, r.prepareCoordinatorHome(t.Context()))
	require.NoFileExists(t, legacy)
	require.NoError(t, r.writeOmpHome([]apigen.LinkCtlOmpHomeFile{ompFile("models.yml", "old"), ompFile("skills/checked/SKILL.md", "trusted")}))
	require.NoError(t, os.WriteFile(outside, []byte("changed"), 0600))
	b, err := os.ReadFile(filepath.Join(a, "models.yml"))
	require.NoError(t, err)
	require.Equal(t, "old", string(b))
	require.NoDirExists(t, filepath.Join(state, "checked"))
	fi, err := os.Lstat(filepath.Join(state, "blobs"))
	require.NoError(t, err)
	require.True(t, fi.IsDir())
}

func TestCoordinatorDataUpgrade(t *testing.T) {
	h := t.TempDir()
	a := filepath.Join(h, ".omp/agent")
	d := filepath.Join(h, ".omp/state/omp")
	require.NoError(t, os.MkdirAll(filepath.Join(a, "blobs"), 0700))
	require.NoError(t, os.MkdirAll(d, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(a, "blobs/image"), []byte("image"), 0600))
	for _, n := range []string{"agent.db", "models.db", "history.db"} {
		fixtureDB(t, filepath.Join(a, n), "old")
	}
	// 模拟装好新库，但还没切换入口就中断；没有完成标志时原件胜出。
	fixtureDB(t, filepath.Join(d, "agent.db"), "partial")
	runCoordHome(t, h)
	for _, n := range []string{"agent.db", "models.db", "history.db", "blobs"} {
		target, err := os.Readlink(filepath.Join(a, n))
		require.NoError(t, err)
		require.Equal(t, "../state/omp/"+n, target)
	}
	expectDB(t, filepath.Join(d, "agent.db"), "old")
	b, err := os.ReadFile(filepath.Join(d, "blobs/image"))
	require.NoError(t, err)
	require.Equal(t, "image", string(b))
	// 旧版损坏恢复会移除链接并建立普通库。即使新位置时间戳较新也不该丢掉回退期间的记录。
	prior := filepath.Join(a, "history.db")
	require.NoError(t, os.Remove(prior))
	fixtureDB(t, prior, "rollback")
	later := time.Now().Add(time.Hour)
	require.NoError(t, os.Chtimes(filepath.Join(d, "history.db"), later, later))
	runCoordHome(t, h)
	runCoordHome(t, h)
	expectDB(t, filepath.Join(d, "history.db"), "rollback")
	require.NoError(t, os.WriteFile(filepath.Join(a, "blobs/second"), []byte("2"), 0600))
	require.FileExists(t, filepath.Join(d, "blobs/second"))
}
