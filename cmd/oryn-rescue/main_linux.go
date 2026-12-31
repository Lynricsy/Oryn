//go:build linux

// oryn-rescue 的升级和离线恢复各有独立的授权入口，检查命令不执行切换。
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(exitCode(err))
	}
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var status *upgradeError
	if errors.As(err, &status) {
		switch status.outcome {
		case "HOLD_STOPPED":
			return 20
		case "HOLD_BLOCKED":
			return 21
		}
	}
	return 1
}

func run(args []string) error {
	unix.Umask(0077)
	switch {
	case len(args) == 3 && args[0] == "upgrade-check":
		return executeUpgrade(args[1], args[2], false)
	case len(args) == 4 && args[0] == "upgrade" && args[3] == "START-APPROVED":
		return executeUpgrade(args[1], args[2], true)
	case len(args) == 3 && args[0] == "disk-read":
		return readDisk(args[1], args[2])
	case len(args) == 3 && args[0] == "disk-check":
		return checkDisks(args[1], args[2])
	case len(args) == 2 && args[0] == "backup":
		return backup(args[1])
	case len(args) == 3 && args[0] == "check":
		return restore(args[1], args[2], false)
	case len(args) == 4 && args[0] == "restore" && args[3] == "LOSE-NEW-CONTENT":
		return restore(args[1], args[2], true)
	default:
		return errors.New("用法：upgrade-check 计划 摘要 | upgrade 计划 摘要 START-APPROVED | disk-read 盘文件 记录 | disk-check 清单 清单摘要 | backup 配置 | check 备份目录 摘要 | restore 备份目录 摘要 LOSE-NEW-CONTENT")
	}
}

func decode(data []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("JSON 尾部存在多余内容")
	}
	return nil
}

func digest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func verified(path, want string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if digest(data) != want {
		return fmt.Errorf("%s 摘要不符", path)
	}
	return decode(data, v)
}

func syncPath(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// 已有清单不覆盖。只有内容和目录项都持久化才对外提供摘要。
func publish(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".partial-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if err := unix.Renameat2(unix.AT_FDCWD, f.Name(), unix.AT_FDCWD, path, unix.RENAME_NOREPLACE); err != nil {
		return err
	}
	return syncPath(dir)
}

func canonical(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" || strings.ContainsAny(path, "\r\n") {
		return fmt.Errorf("需使用绝对路径且不能是 /：%q", path)
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	if real != path {
		return fmt.Errorf("路径包含链接：%s", path)
	}
	return nil
}
