//go:build linux

package main

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
	_ "modernc.org/sqlite"
)

// 独立于升级程序的自描述冷备。路径和单元来自管理员持有的配置，不能取自待恢复的数据目录。
type config struct {
	Backup       string
	Data         string
	Files        []string
	Schema       int
	Units        []string
	UpgradeUnit  string
	ReserveBytes int64
	// 仅升级器绑定。冷备之前已经完整读过，不在正常停机期间再扫大盘。
	Root *rootRecovery `json:",omitempty"`
}

type snapshot struct {
	Config config
	Hashes []string
}

func (c config) paths() []string { return append([]string{c.Data}, c.Files...) }

func (c config) validate() error {
	if c.Schema < 1 || len(c.Files) == 0 || len(c.Units) == 0 || c.ReserveBytes <= 0 {
		return errors.New("配置缺少旧版库号、程序或服务，或未留出恢复余量")
	}
	if slices.Contains(c.Units, c.UpgradeUnit) {
		return errors.New("不能把升级单元当作普通服务")
	}
	paths := c.paths()
	for i, path := range paths {
		if err := canonical(path); err != nil {
			return err
		}
		for _, other := range append(paths[:i:i], c.Backup) {
			if path == other || strings.HasPrefix(path, other+"/") || strings.HasPrefix(other, path+"/") {
				return fmt.Errorf("备份和各个恢复目标必须分开：%s", path)
			}
		}
	}
	return nil
}

func (c config) offline() error {
	return stopped(c.Data, append(slices.Clone(c.Units), c.UpgradeUnit))
}

func stopped(data string, units []string) error {
	return (stopReader{}).inspect("离线检查", data, units, nil).err()
}

// 只接受停机、完成 WAL 合并后的库；immutable 不得用于在线库。
func checkDB(data string, schema int) error {
	path := filepath.Join(data, "oryn.db")
	if err := canonical(path); err != nil {
		return err
	}
	for _, suffix := range []string{"-wal", "-journal"} {
		info, err := os.Lstat(path + suffix)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() != 0 {
			return fmt.Errorf("备份库仍有 %s，不能当作合并完成的冷备", suffix)
		}
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&immutable=1&_pragma=foreign_keys(1)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return err
	}
	defer db.Close()
	var got int
	if err := db.QueryRow("SELECT max(version_id) FROM goose_db_version WHERE is_applied=1").Scan(&got); err != nil {
		return err
	}
	if got != schema {
		return fmt.Errorf("旧库应为 %d，实际 %d", schema, got)
	}
	var ok string
	if err := db.QueryRow("PRAGMA quick_check").Scan(&ok); err != nil {
		return err
	}
	if ok != "ok" {
		return errors.New("冷备数据库检查失败")
	}
	return nil
}

// 目录清单涵盖空目录、相对路径、权限、属主、链接目标和文件内容。不跟随树内链接。
func fingerprint(path string) (string, int64, error) {
	h := sha256.New()
	var bytes int64
	err := filepath.WalkDir(path, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		var s unix.Stat_t
		if err := unix.Lstat(name, &s); err != nil {
			return err
		}
		rel, err := filepath.Rel(path, name)
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%q %o %d %d ", rel, s.Mode, s.Uid, s.Gid)
		bytes += 4096
		switch s.Mode & unix.S_IFMT {
		case unix.S_IFLNK:
			target, err := os.Readlink(name)
			if err != nil {
				return err
			}
			fmt.Fprintf(h, "%q\n", target)
		case unix.S_IFDIR:
			fmt.Fprintln(h)
		case unix.S_IFREG:
			f, err := os.Open(name)
			if err != nil {
				return err
			}
			defer f.Close()
			fmt.Fprintln(h, s.Size)
			n, err := io.Copy(h, f)
			if err != nil {
				return err
			}
			if n != s.Size {
				return fmt.Errorf("复制中大小变化：%s", name)
			}
			bytes += n
		default:
			return fmt.Errorf("不能在离线快照中保留特殊文件：%s", name)
		}
		return nil
	})
	return fmt.Sprintf("%x", h.Sum(nil)), bytes, err
}

func hashes(paths []string) ([]string, int64, error) {
	var sums []string
	var total int64
	for _, p := range paths {
		s, n, err := fingerprint(p)
		if err != nil {
			return nil, 0, err
		}
		sums = append(sums, s)
		total += n
	}
	return sums, total, nil
}

func room(dir string, need, reserve int64) error {
	var s unix.Statfs_t
	if err := unix.Statfs(dir, &s); err != nil {
		return err
	}
	free := int64(s.Bavail) * int64(s.Bsize)
	if need < 0 || reserve > free || need > free-reserve {
		return fmt.Errorf("%s 空间不足：需 %d 字节外加 %d 字节保留", dir, need, reserve)
	}
	return nil
}

func savedPath(base string, i int) string { return filepath.Join(base, fmt.Sprintf("item-%03d", i)) }

func copyChecked(from, to, want string) error {
	if _, err := os.Lstat(to); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("暂存目标已存在或无法核实：%s", to)
	}
	if err := exec.Command("cp", "-aT", "--reflink=auto", "--", from, to).Run(); err != nil {
		return fmt.Errorf("复制 %s 失败: %w", from, err)
	}
	got, _, err := fingerprint(to)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("%s 副本校验失败", from)
	}
	// 只刷本次副本，不能同步宿主机上同盘的其他负载。
	var dirs []string
	err = filepath.WalkDir(to, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			dirs = append(dirs, path)
			return nil
		}
		if entry.Type().IsRegular() {
			return syncPath(path)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, d := range slices.Backward(dirs) {
		if err := syncPath(d); err != nil {
			return err
		}
	}
	return syncPath(filepath.Dir(to))
}

func backup(file string) error {
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	var c config
	if err := decode(data, &c); err != nil {
		return err
	}
	if c.Root != nil {
		return errors.New("独立冷备不能附加未经预验的根盘")
	}
	return coldBackup(c, c.offline)
}

// 升级器只能按自己的已验证配置调用。外部 backup / restore 还必须等升级单元停净。
func coldBackup(c config, idle func() error) error {
	if err := c.validate(); err != nil {
		return err
	}
	if err := canonical(filepath.Dir(c.Backup)); err != nil {
		return err
	}
	if filepath.Clean(c.Backup) != c.Backup || !filepath.IsAbs(c.Backup) {
		return errors.New("备份目标必须是绝对路径")
	}
	if err := idle(); err != nil {
		return err
	}
	if err := checkDB(c.Data, c.Schema); err != nil {
		return err
	}
	paths := c.paths()
	sums, n, err := hashes(paths)
	if err != nil {
		return err
	}
	if err := room(filepath.Dir(c.Backup), n, c.ReserveBytes); err != nil {
		return err
	}
	if err := os.Mkdir(c.Backup, 0700); err != nil {
		return err
	}
	if err := syncPath(filepath.Dir(c.Backup)); err != nil {
		return err
	}
	for i, src := range paths {
		if err := copyChecked(src, savedPath(c.Backup, i), sums[i]); err != nil {
			return err
		}
	}
	if err := idle(); err != nil {
		return err
	}
	if err := checkDB(savedPath(c.Backup, 0), c.Schema); err != nil {
		return err
	}
	if err := idle(); err != nil {
		return err
	}
	if err := publish(filepath.Join(c.Backup, "manifest.json"), snapshot{c, sums}); err != nil {
		return err
	}
	b, err := os.ReadFile(filepath.Join(c.Backup, "manifest.json"))
	if err != nil {
		return err
	}
	fmt.Println(digest(b))
	return nil
}
