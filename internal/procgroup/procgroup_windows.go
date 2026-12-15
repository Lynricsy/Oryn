//go:build windows

package procgroup

import (
	"errors"
	"fmt"
	"os/exec"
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

// Kill 结束 pid 及其全部后代：按进程快照建父子表，先子后父逐个 TerminateProcess。
// pid 本身打不开（已退出）时返回错误；后代结束失败只跳过（它们可能已自行退出）。
func Kill(pid int) error {
	tree, err := descendants(uint32(pid))
	if err != nil {
		return err
	}
	// tree 按广度优先排列（pid 在最前），倒序即先子后父。
	for i := len(tree) - 1; i > 0; i-- {
		_ = terminate(tree[i])
	}
	return terminate(uint32(pid))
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

// descendants 返回 root 与它的全部后代（广度优先，root 在最前）。
func descendants(root uint32) ([]uint32, error) {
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
	out := []uint32{root}
	seen := map[uint32]bool{root: true}
	for i := 0; i < len(out); i++ {
		for _, c := range children[out[i]] {
			if !seen[c] {
				seen[c] = true
				out = append(out, c)
			}
		}
	}
	return out, nil
}
