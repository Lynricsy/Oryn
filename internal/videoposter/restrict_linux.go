package videoposter

import (
	"errors"

	seccomp "github.com/elastic/go-seccomp-bpf"

	"github.com/Lynricsy/Oryn/internal/sandbox"
)

func restrict(path string, programs []string) error {
	// ABI 3 才能拦截 truncate。只允许执行 ffmpeg 和 ELF 解释器，库目录只读。
	abi, err := sandbox.Probe()
	if err != nil {
		return err
	}
	if abi < 3 {
		return errors.New("landlock ABI 3 required")
	}
	if err := sandbox.RestrictThread([]string{"/dev/null"}, []string{
		path, "/etc/ld.so.cache", "/lib", "/lib64", "/usr/lib", "/usr/lib64",
	}, programs); err != nil {
		return err
	}
	// 不用 TSYNC：只约束当前线程及其子进程，不能影响控制面本身的网络。
	return seccomp.LoadFilter(seccomp.Filter{Policy: seccomp.Policy{
		DefaultAction: seccomp.ActionAllow,
		Syscalls: []seccomp.SyscallGroup{{
			Action: seccomp.ActionErrno,
			Names:  []string{"socket", "socketpair", "connect", "io_uring_setup", "ptrace", "process_vm_readv", "process_vm_writev", "pidfd_getfd"},
		}},
	}})
}
