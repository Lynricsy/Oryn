package providerrt

import (
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/Lynricsy/Oryn/internal/ids"
)

// 实例锁：<StateDir>/<令牌哈希>.lock。进程活着时一直持有 flock，文件里记着持有者的实例 id。进程无论怎样结束，内核都会放开锁，
// 所以拿到锁就说明文件里的那些实例已经不在，可以随 hello 申报，控制面立即重排它们没做完的任务。拿不到锁（同机另有实例在运行）或
// 状态目录不可用时什么也不申报，由认领租约到期兜底。
//
// 连上控制面之前又被重启时，前任的前任也还没有申报过，所以新实例先把自己追加进去，hello 成功后才只留自己。
type instanceLock struct {
	f        *os.File
	replaces []string
}

// openInstanceLock 取锁并登记 id，返回的锁带着前任实例。
func openInstanceLock(dir, token, id string) (instanceLock, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return instanceLock{}, err
	}
	f, err := os.OpenFile(filepath.Join(dir, ids.Hash(token)+".lock"), os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return instanceLock{}, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			err = errors.New("同一令牌的另一个 provider 正在本机运行")
		}
		return instanceLock{}, err
	}
	b, err := io.ReadAll(f)
	if err == nil {
		_, err = f.WriteString(id + "\n")
	}
	if err == nil {
		err = f.Sync()
	}
	if err != nil {
		_ = f.Close()
		return instanceLock{}, err
	}
	return instanceLock{f: f, replaces: strings.Fields(string(b))}, nil
}

// settle 在控制面收下申报之后只留下自己的 id。写不成时保留原样：下次多申报几个早已处理过的实例，没有影响。
func (l *instanceLock) settle(id string) {
	if len(l.replaces) == 0 {
		return
	}
	l.replaces = nil
	if err := l.f.Truncate(0); err != nil {
		slog.Warn("provider 实例锁清理失败", "err", err)
		return
	}
	if _, err := l.f.WriteString(id + "\n"); err != nil {
		slog.Warn("provider 实例锁写入失败", "err", err)
	}
}

func (l *instanceLock) close() {
	if l.f != nil {
		_ = l.f.Close()
	}
}
