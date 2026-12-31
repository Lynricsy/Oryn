//go:build linux

package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"golang.org/x/sys/unix"
)

// 原件在原盘上保留两道：替换前的完整另存，以及每次原子交换换下的对象。
// 中断恢复只看本次清单和内容，不以出错时的进度提示作为权威。
type transaction struct {
	Manifest string
	Before   []string
}

func restore(dir, want string, apply bool) error {
	if err := canonical(dir); err != nil {
		return err
	}
	lock, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fmt.Errorf("其他恢复正在进行: %w", err)
	}
	var snap snapshot
	if err := verified(filepath.Join(dir, "manifest.json"), want, &snap); err != nil {
		return err
	}
	c := snap.Config
	paths := c.paths()
	if c.Backup != dir || len(snap.Hashes) != len(paths) {
		return errors.New("备份来源或数量不符")
	}
	if err := c.validate(); err != nil {
		return err
	}
	if err := c.offline(); err != nil {
		return err
	}
	root, err := c.Root.inspect()
	if err != nil {
		return err
	}
	before, currentBytes, err := hashes(paths)
	if err != nil {
		return err
	}
	keep := filepath.Join(dir, "before-restore")
	journal := filepath.Join(keep, "ready.json")
	finished := filepath.Join(keep, "complete.json")
	// 解码旧快照时不能复用 before 的底层数组：它是本次开工前的独立实测值。
	var tx transaction
	b, err := os.ReadFile(journal)
	resuming := err == nil
	if resuming {
		if err := decode(b, &tx); err != nil {
			return err
		}
		if tx.Manifest != want || len(tx.Before) != len(paths) {
			return errors.New("另存目录不属于这次恢复")
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	} else {
		if _, err := os.Lstat(keep); !errors.Is(err, fs.ErrNotExist) {
			return errors.New("另存目录已存在，但没有有效的回执；请保留现场")
		}
		tx = transaction{want, before}
	}
	done, err := os.ReadFile(finished)
	if err == nil {
		var sealed string
		if !resuming || root != nil || decode(done, &sealed) != nil || sealed != want || !slices.Equal(before, snap.Hashes) {
			return errors.New("已完成过恢复，现场有新内容或记录不符")
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	// 预检汇总同一文件系统上的暂存需求。所有目标都是独立的文件或完整目录。
	type budget struct {
		path  string
		bytes int64
	}
	need := map[uint64]budget{}
	add := func(path string, n int64) error {
		var st unix.Stat_t
		if err := unix.Stat(path, &st); err != nil {
			return err
		}
		key := uint64(st.Dev)
		d := need[key]
		d.path = path
		d.bytes += n
		need[key] = d
		return nil
	}
	if !resuming {
		if err := add(dir, currentBytes); err != nil {
			return err
		}
	}
	for i, dst := range paths {
		src := savedPath(dir, i)
		if err := canonical(src); err != nil {
			return err
		}
		got, n, err := fingerprint(src)
		if err != nil {
			return err
		}
		if got != snap.Hashes[i] {
			return fmt.Errorf("冷备缺失或内容不一致：%s", src)
		}
		if before[i] != got {
			if before[i] != tx.Before[i] {
				return fmt.Errorf("中断后 %s 有新内容，保持现场", dst)
			}
			if err := add(filepath.Dir(dst), n); err != nil {
				return err
			}
		}
		if resuming {
			kept, _, err := fingerprint(savedPath(keep, i))
			if err != nil {
				return err
			}
			if kept != tx.Before[i] {
				return errors.New("另存副本已变化")
			}
		}
	}
	if err := checkDB(savedPath(dir, 0), c.Schema); err != nil {
		return err
	}
	for _, n := range need {
		if err := room(n.path, n.bytes, c.ReserveBytes); err != nil {
			return err
		}
	}
	if err := c.offline(); err != nil {
		return err
	}
	if !apply {
		fmt.Println("预检通过；没有更换文件")
		return nil
	}
	if done != nil {
		fmt.Println("本次已完成恢复，未再写入")
		return nil
	}
	if !resuming {
		// 在全部另存完成之前不改原件。部分副本留在独立临时目录，不当成可用备份。
		tmp, err := os.MkdirTemp(dir, ".saving-")
		if err != nil {
			return err
		}
		for i, p := range paths {
			if err := copyChecked(p, savedPath(tmp, i), before[i]); err != nil {
				return err
			}
		}
		if err := publish(filepath.Join(tmp, "ready.json"), tx); err != nil {
			return err
		}
		if err := unix.Renameat2(unix.AT_FDCWD, tmp, unix.AT_FDCWD, keep, unix.RENAME_NOREPLACE); err != nil {
			return err
		}
		if err := syncPath(dir); err != nil {
			return err
		}
	}
	for i, dst := range paths {
		if before[i] == snap.Hashes[i] {
			continue
		}
		// 暂存文件可能带有旧密钥；目录保留为 0700，失败时也不自动删除现场。
		stage, err := os.MkdirTemp(filepath.Dir(dst), ".oryn-swap-")
		if err != nil {
			return err
		}
		candidate := filepath.Join(stage, "item")
		if err := copyChecked(savedPath(dir, i), candidate, snap.Hashes[i]); err != nil {
			return err
		}
		if err := c.offline(); err != nil {
			return err
		}
		now, _, err := fingerprint(dst)
		if err != nil {
			return err
		}
		if now != tx.Before[i] {
			return fmt.Errorf("另存后原件发生变化：%s", dst)
		}
		if err := unix.Renameat2(unix.AT_FDCWD, candidate, unix.AT_FDCWD, dst, unix.RENAME_EXCHANGE); err != nil {
			return err
		}
		if err := syncPath(stage); err != nil {
			return err
		}
		if err := syncPath(filepath.Dir(dst)); err != nil {
			return err
		}
		fmt.Println("换下的原件：", candidate)
	}
	got, _, err := hashes(paths)
	if err != nil {
		return err
	}
	if !slices.Equal(got, snap.Hashes) {
		return errors.New("恢复后的内容不一致，请保持停机")
	}
	if err := checkDB(c.Data, c.Schema); err != nil {
		return err
	}
	if root != nil {
		if err := c.offline(); err != nil {
			return err
		}
		if err := root.exchange(); err != nil {
			return err
		}
	}
	if err := c.offline(); err != nil {
		return err
	}
	if err := publish(finished, want); err != nil {
		return err
	}
	fmt.Println("旧版文件已恢复，服务仍停止。恢复前数据：", keep)
	return nil
}
