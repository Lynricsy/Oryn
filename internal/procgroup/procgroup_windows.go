//go:build windows

package procgroup

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// stillActive 是 GetExitCodeProcess 对仍在运行的进程返回的退出码（STILL_ACTIVE）。
const stillActive = 259

// Set 让 cmd 在新的进程组里启动且不弹控制台窗口（Start 之前调用）。
func Set(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW
}

// Group 是一个已经启动的进程和它的后代。它一直开着这个进程的句柄：句柄关闭之前系统不会把 pid 分给别的进程，
// 进程退出、被 Wait 之后 Kill 也不会认错。
type Group struct {
	mu sync.Mutex
	h  windows.Handle // 0：已关闭，或 Open 时进程已经被 Wait
}

// Open 在进程启动之后立刻调用；用完要 Close。
func Open(p *os.Process) *Group {
	g := &Group{}
	_ = p.WithHandle(func(h uintptr) {
		cur := windows.CurrentProcess()
		if err := windows.DuplicateHandle(cur, windows.Handle(h), cur, &g.h, 0, false, windows.DUPLICATE_SAME_ACCESS); err != nil {
			g.h = 0
		}
	})
	return g
}

// Kill 结束进程及其全部后代；进程自己已经退出时结束它留下的后代。Close 之后什么也不做。
func (g *Group) Kill() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.h == 0 {
		return os.ErrProcessDone
	}
	return killTree(g.h)
}

// Close 放开句柄，此后 pid 可能被别的进程使用。
func (g *Group) Close() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.h != 0 {
		_ = windows.CloseHandle(g.h)
		g.h = 0
	}
}

// Kill 结束现在占用 pid 的进程及其全部后代。只能在进程被 Wait 之前调用：之后 pid 可能已经是别的进程，要用 Open 或 KillProcess。
// pid 打不开（已退出）时返回错误；后代结束失败只跳过（它们可能已自行退出）。
func Kill(pid int) error {
	h, err := windows.OpenProcess(memberAccess, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	return killTree(h)
}

// Terminate 在 Windows 上没有可投递的 SIGTERM，同 Kill。
func Terminate(pid int) error { return Kill(pid) }

// TerminateOne 只结束 pid 本身。
func TerminateOne(pid int) error { return terminate(uint32(pid)) }

// Suspend 在 Windows 上不支持。
func Suspend(int) error { return errors.ErrUnsupported }

// Resume 在 Windows 上不支持。
func Resume(int) error { return errors.ErrUnsupported }

// Alive 报告 pid 是否仍在运行。
func Alive(pid int) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == stillActive
}

// KillChildrenOnExit 建一个带 KILL_ON_JOB_CLOSE 的 Job Object 并把当前进程放进去：此后派生的子进程默认也在其中，
// 当前进程以任何方式退出（句柄随之关闭）时系统结束整个 Job。句柄刻意不关闭、不可继承。
func KillChildrenOnExit() error {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return fmt.Errorf("procgroup: create job object: %w", err)
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
			LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
		},
	}
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		_ = windows.CloseHandle(job)
		return fmt.Errorf("procgroup: set job limits: %w", err)
	}
	if err := windows.AssignProcessToJobObject(job, windows.CurrentProcess()); err != nil {
		_ = windows.CloseHandle(job)
		return fmt.Errorf("procgroup: assign to job: %w", err)
	}
	return nil
}

func terminate(pid uint32) error {
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	return windows.TerminateProcess(h, 1)
}

// memberAccess 是核对并结束一个进程要的权限。
const memberAccess = windows.PROCESS_TERMINATE | windows.PROCESS_QUERY_LIMITED_INFORMATION

// member 是进程树里的一个进程。核对和结束都经同一个打开的句柄，中间 pid 不会换主。
type member struct {
	h         windows.Handle
	pid, ppid uint32
	created   int64
}

func inspect(h windows.Handle) (member, error) {
	var b windows.PROCESS_BASIC_INFORMATION
	if err := windows.NtQueryInformationProcess(h, windows.ProcessBasicInformation, unsafe.Pointer(&b), uint32(unsafe.Sizeof(b)), nil); err != nil {
		return member{}, fmt.Errorf("procgroup: query process: %w", err)
	}
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return member{}, fmt.Errorf("procgroup: process times: %w", err)
	}
	return member{h: h, pid: uint32(b.UniqueProcessId), ppid: uint32(b.InheritedFromUniqueProcessId), created: created.Nanoseconds()}, nil
}

// childOf 报告 m 是不是 parent 拉起的。Windows 只记下父进程的 pid，父进程退出后这个 pid 会分给别的进程：比 parent 还早创建的，
// 是那个 pid 从前的主人留下的，不是它的子进程。
func (m member) childOf(parent member) bool {
	return m.ppid == parent.pid && m.created >= parent.created
}

// killTree 结束 root 及其全部后代，先子后父。
func killTree(root windows.Handle) error {
	top, err := inspect(root)
	if err != nil {
		return err
	}
	children, err := childPIDs()
	if err != nil {
		return err
	}
	tree, seen := []member{top}, map[uint32]bool{top.pid: true}
	defer func() {
		for _, m := range tree[1:] {
			_ = windows.CloseHandle(m.h)
		}
	}()
	for i := 0; i < len(tree); i++ {
		for _, pid := range children[tree[i].pid] {
			if seen[pid] {
				continue
			}
			h, err := windows.OpenProcess(memberAccess, false, pid)
			if err != nil {
				continue // 已经退出
			}
			// 快照之后 pid 也可能换了主人：以句柄查到的为准
			if m, err := inspect(h); err != nil || !m.childOf(tree[i]) {
				_ = windows.CloseHandle(h)
				continue
			} else {
				seen[pid] = true
				tree = append(tree, m)
			}
		}
	}
	for i := len(tree) - 1; i > 0; i-- {
		_ = windows.TerminateProcess(tree[i].h, 1)
	}
	return windows.TerminateProcess(root, 1)
}

// childPIDs 按快照列出每个 pid 名下的子进程 pid。
func childPIDs() (map[uint32][]uint32, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, fmt.Errorf("procgroup: process snapshot: %w", err)
	}
	defer windows.CloseHandle(snap)
	children := map[uint32][]uint32{}
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		// PID 0（System Idle）的父进程也是 0，跳过以免自环。
		if e.ProcessID != 0 && e.ProcessID != e.ParentProcessID {
			children[e.ParentProcessID] = append(children[e.ParentProcessID], e.ProcessID)
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, fmt.Errorf("procgroup: walk processes: %w", err)
	}
	return children, nil
}
