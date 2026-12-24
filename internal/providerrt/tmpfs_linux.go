package providerrt

import (
	"errors"
	"fmt"
	"strconv"

	"golang.org/x/sys/unix"
)

const tmpfsResizable = true

// setTmpfsSize 改挂在 p 的 tmpfs 的上限，不重挂、不动里面的文件。p 是经 /proc/<pid>/root 看到的容器内路径。
//
// 直接调内核接口：不进容器的命名空间，也不执行容器里的程序。agent 在容器里有 root，能替换 mount 这类程序，
// 由宿主的 root 去执行它们等于给它逃逸的机会。p 不是挂载点或不是 tmpfs 时报错。
func setTmpfsSize(p string, size int64) error {
	fd, err := unix.Fspick(unix.AT_FDCWD, p, unix.FSPICK_CLOEXEC|unix.FSPICK_SYMLINK_NOFOLLOW|unix.FSPICK_NO_AUTOMOUNT)
	if err != nil {
		return fmt.Errorf("fspick %s: %w", p, err)
	}
	defer unix.Close(fd)
	var st unix.Statfs_t
	if err := unix.Statfs(p, &st); err != nil {
		return fmt.Errorf("statfs %s: %w", p, err)
	}
	if st.Type != unix.TMPFS_MAGIC {
		return fmt.Errorf("%s 不是 tmpfs", p)
	}
	if err := unix.FsconfigSetString(fd, "size", strconv.FormatInt(size, 10)); err != nil {
		return fmt.Errorf("设置 %s 的 size: %w", p, err)
	}
	if err := unix.FsconfigReconfigure(fd); err != nil {
		if errors.Is(err, unix.EINVAL) {
			return errTmpfsInUse
		}
		return fmt.Errorf("调整 %s 的上限: %w", p, err)
	}
	return nil
}
