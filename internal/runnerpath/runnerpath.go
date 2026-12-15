// Package runnerpath 处理 runner 上目录的线上形式：控制面、Web 与 thread.cwd 都用它。
// POSIX 系统就是 path.Clean 后的绝对路径；Windows 一律正斜杠、盘符大写（`C:/Users/a/proj`），UNC 记作 `//srv/share/…`。
// 控制面不在 runner 的系统上运行，所以不能用 filepath，只能按 runner 上报的 os 显式选择语义。
package runnerpath

import (
	"path"
	"strings"
)

// Clean 把 runner 上的绝对目录规范化成线上形式；ok=false 表示 p 不是该系统上的绝对路径或含 NUL。
// goos == "windows"：接受 `X:\…`、`X:/…` 与 UNC（`\\srv\share\…`、`//srv/share/…`），结果一律正斜杠、盘符大写、
// 消去 `.` / `..` 与重复分隔符、去掉结尾分隔符（盘根保留为 `C:/`）。其余系统：path.IsAbs + path.Clean。
func Clean(goos, p string) (clean string, ok bool) {
	if strings.IndexByte(p, 0) >= 0 {
		return "", false
	}
	if goos != "windows" {
		if !path.IsAbs(p) {
			return "", false
		}
		return path.Clean(p), true
	}
	s := strings.ReplaceAll(p, `\`, "/")
	if len(s) >= 3 && isLetter(s[0]) && s[1] == ':' && s[2] == '/' {
		// path.Clean 以 `/` 开头的结果不会越过根（`/..` → `/`）
		return strings.ToUpper(s[:1]) + ":" + path.Clean(s[2:]), true
	}
	if !strings.HasPrefix(s, "//") {
		return "", false
	}
	parts := strings.SplitN(strings.TrimLeft(s, "/"), "/", 3)
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" || isDots(parts[0]) || isDots(parts[1]) {
		return "", false
	}
	out := "//" + parts[0] + "/" + parts[1]
	if len(parts) == 3 {
		if rest := path.Clean("/" + parts[2]); rest != "/" {
			out += rest
		}
	}
	return out, true
}

// Within 报告 p 是否等于 root 或位于其下（两者都是 Clean 的结果）；windows 不区分大小写。
func Within(goos, root, p string) bool {
	if goos == "windows" {
		root, p = strings.ToLower(root), strings.ToLower(p)
	}
	if p == root {
		return true
	}
	return strings.HasPrefix(p, strings.TrimSuffix(root, "/")+"/")
}

// Base 返回最后一段（`C:/` → `C:/`，`/` → `/`）。
func Base(p string) string {
	if p == "/" || strings.HasSuffix(p, ":/") {
		return p
	}
	return path.Base(p)
}

func isLetter(c byte) bool { return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' }

func isDots(s string) bool { return s == "." || s == ".." }
