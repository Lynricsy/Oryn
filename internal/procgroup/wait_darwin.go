package procgroup

import "golang.org/x/sys/unix"

// NOTE_EXIT 不会像 Darwin 的 waitid 那样把暂停误认为退出（Go #19314）。
func waitForExit(pid int) error {
	kq, err := unix.Kqueue()
	if err != nil {
		return err
	}
	defer unix.Close(kq)
	unix.CloseOnExec(kq)
	change := unix.Kevent_t{
		Ident: uint64(pid), Filter: unix.EVFILT_PROC,
		Flags: unix.EV_ADD | unix.EV_ONESHOT, Fflags: unix.NOTE_EXIT,
	}
	if _, err := unix.Kevent(kq, []unix.Kevent_t{change}, nil, nil); err != nil {
		if err == unix.ESRCH {
			// 组长在注册前就已退出；本调用是唯一回收者，组号仍保留。
			return nil
		}
		return err
	}
	var event [1]unix.Kevent_t
	for {
		n, err := unix.Kevent(kq, nil, event[:], nil)
		if err == unix.EINTR {
			continue
		}
		if err != nil || n > 0 && event[0].Fflags&unix.NOTE_EXIT != 0 {
			return err
		}
	}
}
