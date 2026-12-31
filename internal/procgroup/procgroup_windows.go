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
	output
	p  *os.Process
	mu sync.Mutex
	h  windows.Handle // 0：已关闭，或没能取得
}

// Open 在进程启动之后、Wait 之前调用；用完要 Close。
func Open(p *os.Process) *Group {
	g := &Group{p: p}
	_ = p.WithHandle(func(h uintptr) {
		cur := windows.CurrentProcess()
		if err := windows.DuplicateHandle(cur, windows.Handle(h), cur, &g.h, 0, false, windows.DUPLICATE_SAME_ACCESS); err != nil {
			g.h = 0
		}
	})
	return g
}

// Kill 结束进程及其全部后代；进程自己已经退出时结束它留下的后代。没有句柄时只结束进程自己，它已经被 Wait 就什么也不做。
func (g *Group) Kill() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.interruptDrain()
	if g.h == 0 {
		err := g.p.Kill()
		if errors.Is(err, syscall.EINVAL) { // 已经被 Wait；os/exec 只认 ErrProcessDone，别的错误会让成功的命令变成失败
			return os.ErrProcessDone
		}
		return err
	}
	return killTree(g.h)
}

// Terminate 在 Windows 上没有可投递的 SIGTERM，同 Kill。
func (g *Group) Terminate() error { return g.Kill() }

// Wait 在 Windows 上通过保留的进程句柄清理后代。
func (g *Group) Wait(cmd *exec.Cmd) error {
	return g.waitCommand(cmd, true)
}

func (g *Group) waitCommand(cmd *exec.Cmd, cleanup bool) error {
	if !cleanup {
		// 排空期间仍须让 os/exec 的取消回调生效，不能提前调用 cmd.Wait。
		// 等待失败时仍由 cmd.Wait 回收并报告错误。
		_ = cmd.Process.WithHandle(func(h uintptr) {
			if _, err := windows.WaitForSingleObject(windows.Handle(h), windows.INFINITE); err == nil {
				g.drain(cmd.WaitDelay, false)
			}
		})
	}
	err := cmd.Wait()
	if cleanup {
		g.drain(cmd.WaitDelay, true)
		_ = g.Kill()
	}
	g.Close()
	pipeErr := g.finishPipes()
	if err != nil {
		return err
	}
	return pipeErr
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

// TerminateOne 只通过原进程句柄结束组长。
func (g *Group) TerminateOne() error { return g.p.Kill() }

// Suspend 在 Windows 上不支持。
func (g *Group) Suspend() error { return errors.ErrUnsupported }

// Resume 在 Windows 上不支持。
func (g *Group) Resume() error { return errors.ErrUnsupported }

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

// memberAccess 是核对并结束一个进程要的权限。
const memberAccess = windows.PROCESS_TERMINATE | windows.PROCESS_QUERY_LIMITED_INFORMATION

// process 是一个进程的身份：pid 会分给别的进程，pid 加创建时间（FILETIME，100 纳秒）不会。
type process struct {
	pid, ppid uint32
	created   int64
}

func createdAt(h windows.Handle) (int64, error) {
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return 0, fmt.Errorf("procgroup: process times: %w", err)
	}
	return int64(created.HighDateTime)<<32 | int64(created.LowDateTime), nil
}

// killTree 结束 root 及其全部后代，先子后父。后代先按同一份快照算好，再逐个打开句柄，创建时间对得上才用这个句柄结束：
// 快照之后 pid 换了主人的不动。
func killTree(root windows.Handle) error {
	pid, err := windows.GetProcessId(root)
	if err != nil {
		return fmt.Errorf("procgroup: process id: %w", err)
	}
	created, err := createdAt(root)
	if err != nil {
		return err
	}
	all, err := processes()
	if err == nil {
		tree := descendants(process{pid: pid, created: created}, all)
		for i := len(tree) - 1; i >= 0; i-- {
			terminateExact(tree[i])
		}
	}
	return errors.Join(err, windows.TerminateProcess(root, 1))
}

// terminateExact 结束 p；它已经退出、或 pid 换了主人时什么也不做。
func terminateExact(p process) {
	h, err := windows.OpenProcess(memberAccess, false, p.pid)
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	if created, err := createdAt(h); err == nil && created == p.created {
		_ = windows.TerminateProcess(h, 1)
	}
}

// descendants 从 all 里找出 root 的全部后代（广度优先，不含 root）。Windows 只记下父进程的 pid，父进程退出后这个 pid 会分给
// 别的进程：比父进程还早创建的，是那个 pid 从前的主人留下的，不是它的子进程。
func descendants(root process, all []process) []process {
	children := map[uint32][]process{}
	for _, p := range all {
		children[p.ppid] = append(children[p.ppid], p)
	}
	tree, seen := []process{root}, map[uint32]bool{root.pid: true}
	for i := 0; i < len(tree); i++ {
		for _, c := range children[tree[i].pid] {
			if !seen[c.pid] && c.created >= tree[i].created {
				seen[c.pid] = true
				tree = append(tree, c)
			}
		}
	}
	return tree[1:]
}

// processes 取当前全部进程的一份快照，pid、父 pid 与创建时间是同一时刻的（Toolhelp 的快照不带创建时间）。
func processes() ([]process, error) {
	for size := uint32(512 << 10); ; {
		buf := make([]uint64, size/8) // 按 8 字节对齐
		var need uint32
		err := windows.NtQuerySystemInformation(windows.SystemProcessInformation, unsafe.Pointer(&buf[0]), size, &need)
		if errors.Is(err, windows.STATUS_INFO_LENGTH_MISMATCH) {
			size = max(need, size) + 64<<10 // 两次之间可能又多了进程
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("procgroup: list processes: %w", err)
		}
		var out []process
		for off := uint32(0); ; {
			e := (*windows.SYSTEM_PROCESS_INFORMATION)(unsafe.Add(unsafe.Pointer(&buf[0]), off))
			out = append(out, process{pid: uint32(e.UniqueProcessID), ppid: uint32(e.InheritedFromUniqueProcessID), created: e.CreateTime})
			if e.NextEntryOffset == 0 {
				return out, nil
			}
			off += e.NextEntryOffset
		}
	}
}
