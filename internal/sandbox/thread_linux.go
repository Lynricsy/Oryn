package sandbox

import (
	"errors"
	"fmt"
	"os"

	"github.com/landlock-lsm/go-landlock/landlock"
	ll "github.com/landlock-lsm/go-landlock/landlock/syscall"
	"golang.org/x/sys/unix"
)

// RestrictThread 用 Landlock 把当前 OS 线程（及它之后创建的子进程）的文件访问限制到给定路径，不影响进程的其它线程：
// readWrite 目录可读写，readOnly 目录或文件只读，exec 目录或文件可读可执行；不存在的路径跳过。与进程已有的限制叠加，
// 两边都放行才算放行。不可逆：调用方要先 runtime.LockOSThread，并且不再解锁，让线程随 goroutine 一起结束。
// 规则跟着目录本身走，放行的目录删掉重建后就不再放行。收紧不了时返回错误，调用方不得继续。
func RestrictThread(readWrite, readOnly, exec []string) error {
	abi, err := Probe()
	if err != nil {
		return fmt.Errorf("landlock unavailable: %w", err)
	}
	const (
		readFile = landlock.AccessFSSet(ll.AccessFSReadFile)
		readDir  = readFile | landlock.AccessFSSet(ll.AccessFSReadDir)
		execute  = landlock.AccessFSSet(ll.AccessFSExecute)
		rwFile   = readFile | landlock.AccessFSSet(ll.AccessFSWriteFile|ll.AccessFSTruncate)
	)
	handled := landlockPreset(abi).HandledAccessFS & (readWriteRights | execute)
	rules, err := ll.LandlockCreateRuleset(&ll.RulesetAttr{HandledAccessFS: uint64(handled)}, 0)
	if err != nil {
		return fmt.Errorf("landlock_create_ruleset: %w", err)
	}
	defer unix.Close(rules)
	add := func(paths []string, dirRights, fileRights landlock.AccessFSSet) error {
		for _, p := range paths {
			if err := allowBeneath(rules, p, dirRights&handled, fileRights&handled); err != nil {
				return fmt.Errorf("landlock: %s: %w", p, err)
			}
		}
		return nil
	}
	if err := errors.Join(
		add(readWrite, readWriteRights, rwFile),
		add(readOnly, readDir, readFile),
		add(exec, readDir|execute, readFile|execute),
	); err != nil {
		return err
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("no_new_privs: %w", err)
	}
	if err := ll.LandlockRestrictSelf(rules, 0); err != nil {
		return fmt.Errorf("landlock_restrict_self: %w", err)
	}
	if _, err := os.ReadDir("/"); err == nil {
		return errors.New("landlock not enforced")
	}
	return nil
}

// allowBeneath 放行一条路径；目录与文件能给的权限不同，按实际类型取。
func allowBeneath(rules int, path string, dirRights, fileRights landlock.AccessFSSet) error {
	fd, err := unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	rights := fileRights
	if st.Mode&unix.S_IFMT == unix.S_IFDIR {
		rights = dirRights
	}
	return ll.LandlockAddPathBeneathRule(rules, &ll.PathBeneathAttr{AllowedAccess: uint64(rights), ParentFd: fd}, 0)
}
