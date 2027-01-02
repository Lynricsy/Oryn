package orbdrt

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 真跑 oryn-orb.ts 的按需加载工具组（testdata/tool_groups.ts）：开局不激活、目录、load_tools 加载与用法、恢复会话时补回、
// 切换会话时去掉、角色白名单。
func TestToolGroups(t *testing.T) {
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("没有 bun，跳过扩展实跑检查")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bun, "testdata/tool_groups.ts", "assets/oryn-orb.ts").CombinedOutput()
	require.NoError(t, err, "tool_groups.ts 失败：\n%s", string(out))
	assert.True(t, strings.HasSuffix(strings.TrimSpace(string(out)), "\nOK"), "%s", out) // 前面是取不到规矩时记的日志
}
