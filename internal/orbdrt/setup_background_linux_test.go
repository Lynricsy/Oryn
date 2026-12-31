package orbdrt

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 脚本返回之后，已重定向输出的后台程序仍须能处理请求。
func TestSetupAndResumeKeepBackgroundProcess(t *testing.T) {
	for _, method := range []string{"setup.run", "resume.run"} {
		t.Run(method, func(t *testing.T) {
			cp := newFakeCP(t)
			r := startRuntime(t, cp, nil)
			gate := filepath.Join(r.home, "gate")
			require.NoError(t, syscall.Mkfifo(gate, 0o600))
			fd, err := os.OpenFile(gate, os.O_RDWR, 0)
			require.NoError(t, err)
			defer fd.Close()
			script := `nohup sh -c 'read -r line < "$HOME/gate" && echo "$line" > "$HOME/answer"' </dev/null >/dev/null 2>&1 &`
			var p apigen.LinkCtlSetupRunParams
			if method == "setup.run" {
				p.Scripts.Setup = &script
			} else {
				p.Scripts.Resume = &script
			}
			var res apigen.LinkCtlSetupRunResult
			require.NoError(t, cp.call(t, method, p, &res))
			require.True(t, res.Ok)
			_, err = fd.WriteString("ping\n")
			require.NoError(t, err)
			require.Eventually(t, func() bool {
				b, _ := os.ReadFile(filepath.Join(r.home, "answer"))
				return string(b) == "ping\n"
			}, 2*time.Second, 5*time.Millisecond, "脚本退出后后台程序没有回应")
		})
	}
}
