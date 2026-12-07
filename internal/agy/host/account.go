package host

import (
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
)

// agy 的降权账号（计划默认 24）：orynd 以 root 运行时，agy 降权到只属于本实例的系统账号。缺省（antigravity.user 为空、
// nobody、nfsnobody）用 `oryn-agy-<8 位十六进制>`，后缀取 fnv32a(antigravity 目录的绝对路径)，不存在时由 useradd
// 创建（号由 passwd 分配）；规则同协调宿主的 oryn-coord-<后缀>（internal/coordhost/uid.go）。显式写了别的账号则用它。
// orynd 不是 root 时不换账号，agy 与 orynd 同 uid 运行，文件隔离全靠 Landlock（见 Check）。

// sharedUID 是 nobody 的 uid：与系统里其它服务共用的身份，不能作为隔离用的账号。
const sharedUID = 65534

// account 是 agy 运行的账号；uid < 0 表示不换账号（orynd 不是 root）。
type account struct {
	name     string
	uid, gid int
}

// sameUser 表示不切换账号。
var sameUser = account{uid: -1, gid: -1}

// switching 报告是否要换账号。
func (a account) switching() bool { return a.uid >= 0 }

// own 在换账号时把路径交给该账号；不换账号时什么也不做。
func (a account) own(paths ...string) error {
	if !a.switching() {
		return nil
	}
	for _, p := range paths {
		if err := os.Lchown(p, a.uid, a.gid); err != nil {
			return fmt.Errorf("antigravity: 把 %s 交给账号 %s：%w", p, a.name, err)
		}
	}
	return nil
}

// AutoUserName 返回 antigravity 目录 dir 对应的专用账号名：oryn-agy-<fnv32a(dir 的绝对路径) 的 8 位十六进制>。
func AutoUserName(dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = dir
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(abs))
	return fmt.Sprintf("oryn-agy-%08x", h.Sum32())
}

// sharedSetting 报告 antigravity.user 的写法是否表示「自动」（空串，或共享身份 nobody / nfsnobody）。
func sharedSetting(name string) bool { return name == "" || name == "nobody" || name == "nfsnobody" }

// account 返回 agy 运行的账号（成功的结果缓存）：orynd 不是 root 时为 sameUser；否则按 antigravity.user 解析，
// 「自动」时用（必要时创建）本实例的专用账号。root 与 nobody 的 uid 一律拒绝。
func (h *Host) account() (account, error) {
	if os.Geteuid() != 0 {
		return sameUser, nil
	}
	h.acctMu.Lock()
	defer h.acctMu.Unlock()
	if h.acct != nil {
		return *h.acct, nil
	}
	name, auto := h.cfg.User, AutoUserName(h.cfg.Dir)
	if sharedSetting(name) {
		name = auto
	}
	uid, gid, err := h.lookupUser(name)
	if err != nil {
		var unknown user.UnknownUserError
		if name != auto || !errors.As(err, &unknown) {
			return account{}, fmt.Errorf("antigravity 账号 %q：%v", name, err)
		}
		if err := h.addUser(name); err != nil {
			return account{}, fmt.Errorf("建不了 agy 的专用账号 %q：%v；请手工执行 `%s`，或把 antigravity.user 设成一个专用账号", name, err, manualUseradd(name))
		}
		if uid, gid, err = h.lookupUser(name); err != nil {
			return account{}, fmt.Errorf("useradd 之后仍解析不了 agy 账号 %q：%v", name, err)
		}
		h.log.Info("已创建 agy 的专用账号", "account", name, "uid", uid)
	}
	switch uid {
	case 0:
		return account{}, fmt.Errorf("antigravity 账号 %q 不能是 root", name)
	case sharedUID:
		return account{}, fmt.Errorf("antigravity 账号 %q 的 uid 是共享的 %d；换一个专用账号", name, sharedUID)
	}
	a := account{name: name, uid: uid, gid: gid}
	h.acct = &a
	return a, nil
}

// lookupUser 是 Host.lookupUser 的缺省实现：按账号名查 uid / gid。
func lookupUser(name string) (uid, gid int, err error) {
	u, err := user.Lookup(name)
	if err != nil {
		return 0, 0, err
	}
	uid, err1 := strconv.Atoi(u.Uid)
	gid, err2 := strconv.Atoi(u.Gid)
	if err1 != nil || err2 != nil {
		return 0, 0, fmt.Errorf("账号 %q 的 uid / gid 不是数字：%s/%s", name, u.Uid, u.Gid)
	}
	return uid, gid, nil
}

// nologinShells 是专用账号登录 shell 的候选（取第一个存在的）。
var nologinShells = []string{"/usr/sbin/nologin", "/sbin/nologin", "/usr/bin/nologin", "/bin/false"}

func nologinShell() string {
	for _, p := range nologinShells {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return "/bin/false"
}

// useraddArgs 是创建专用账号的 useradd 参数。
func useraddArgs(name string) []string {
	return []string{"--system", "--no-create-home", "--home-dir", "/nonexistent", "--shell", nologinShell(), "--user-group", name}
}

// manualUseradd 是给管理员手工执行的同一条命令。
func manualUseradd(name string) string { return "useradd " + strings.Join(useraddArgs(name), " ") }

// runUseradd 是 Host.addUser 的缺省实现：执行 useradd，失败时错误里带它的输出。
func runUseradd(name string) error {
	bin, err := exec.LookPath("useradd")
	if err != nil {
		for _, p := range []string{"/usr/sbin/useradd", "/sbin/useradd", "/usr/bin/useradd"} {
			if _, serr := os.Stat(p); serr == nil {
				bin, err = p, nil
				break
			}
		}
	}
	if err != nil {
		return errors.New("找不到 useradd")
	}
	out, err := exec.Command(bin, useraddArgs(name)...).CombinedOutput()
	if err != nil {
		if s := strings.TrimSpace(string(out)); s != "" {
			return fmt.Errorf("%v: %s", err, s)
		}
		return err
	}
	return nil
}
