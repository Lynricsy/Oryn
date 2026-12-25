package orbdrt

import (
	"context"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 真跑 oryn-orb.ts 的 desktop_record（testdata/desktop_record_tool.ts）。
func TestDesktopRecordNeedsCaption(t *testing.T) {
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("没有 bun，跳过扩展实跑检查")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bun, "testdata/desktop_record_tool.ts", "assets/oryn-orb.ts").CombinedOutput()
	require.NoError(t, err, string(out))
	assert.Equal(t, "OK", strings.TrimSpace(string(out)))
}

// M25：oryn-orb.ts 注册录屏工具 desktop_record（写法同 internal/github/presets_test.go 的 registeredOrbTools），
// 经 orbd.sock 发 desktop.record.start / stop，桌面指引里写明何时录屏。
func TestDesktopRecordTool(t *testing.T) {
	src, err := os.ReadFile("assets/oryn-orb.ts")
	require.NoError(t, err)
	var names []string
	for _, m := range regexp.MustCompile(`name:\s*"([a-z_]+)"`).FindAllStringSubmatch(string(src), -1) {
		names = append(names, m[1])
	}
	require.Contains(t, names, "desktop_ask_user", "oryn-orb.ts 里应能解析出桌面工具")
	assert.Contains(t, names, "desktop_record")
	assert.Contains(t, names, "browser_login")
	assert.Contains(t, string(src), "registerBrowserLogin(pi)")
	for _, s := range []string{`"desktop.record.start"`, `"desktop.record.stop"`, "registerDesktopRecord(pi)", "desktop_record start"} {
		assert.Contains(t, string(src), s)
	}
}
