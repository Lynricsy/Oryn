// Package gitindex 复制 git 索引文件，供 orbd 与 `oryn sync` 在副本上执行 git 命令而不动用户的真实索引。
package gitindex

import (
	"io"
	"os"
)

// Copy 把索引 src 复制为新文件 dst（0600，已存在则报错），沿用 src 的 mtime。git 只对 mtime 不早于索引文件的条目
// （racy-git）复查内容，副本若带着复制时的 mtime，与原索引同一秒写入的等长改动会被当成没改而漏掉。
// src 不存在时返回的错误满足 errors.Is(err, fs.ErrNotExist)。
func Copy(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	// 从已打开的文件取：git 以改名替换索引，按路径再查可能拿到另一份的 mtime。
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Chtimes(dst, fi.ModTime(), fi.ModTime())
}
