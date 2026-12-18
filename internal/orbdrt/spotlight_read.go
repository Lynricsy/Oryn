package orbdrt

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
)

var spotlightLog = regexp.MustCompile(`^[0-9]+\.log$`)

// 协调宿主不能浏览文件，runner 的文件面板也不能越过工作目录。只开放会话自己的数字日志，不接受客户端路径。
func (r *Runtime) spotlightRead(p apigen.LinkCtlSpotlightReadParams) (apigen.SpotlightText, error) {
	var out apigen.SpotlightText
	if !validThreadID(p.ThreadID) || !validThreadID(p.Session) || strings.ContainsAny(p.ThreadID+p.Session, ":") || !spotlightLog.MatchString(p.Log) {
		return out, ctlErr(link.CodeInvalidParams, "invalid spotlight reference")
	}
	missing := ctlErr("not_found", "spotlight log unavailable")
	root, err := os.OpenRoot(r.threadsDir())
	if err != nil {
		return out, missing
	}
	defer root.Close()
	// 每层都禁止重定向到其他会话；OpenRoot 还限制并发替换路径时的解析范围。
	name := ""
	for _, part := range []string{p.ThreadID, p.Session, "local", p.Log} {
		name = filepath.Join(name, part)
		fi, err := root.Lstat(name)
		if err != nil || fi.Mode()&os.ModeSymlink != 0 {
			return out, missing
		}
	}
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return out, missing
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return out, missing
	}
	const limit = 4 << 20
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return out, ctlErr("failed", "reading spotlight log")
	}
	if len(b) > limit {
		out.Truncated = true
		end := limit
		for end > limit-utf8.UTFMax && !utf8.RuneStart(b[end]) {
			end--
		}
		b = b[:end]
	}
	out.Text = string(b)
	return out, nil
}
