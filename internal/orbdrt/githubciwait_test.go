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

// 真跑 oryn-orb.ts 的 github_ci_wait / github_ci_ack（testdata/github_ci_wait.ts）：长轮询循环、进度推送与各结束条件。
func TestGithubCIWaitTool(t *testing.T) {
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("没有 bun，跳过扩展实跑检查")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bun, "testdata/github_ci_wait.ts", "assets/oryn-orb.ts").CombinedOutput()
	require.NoError(t, err, "github_ci_wait.ts 失败：\n%s", string(out))
	assert.Equal(t, "OK", strings.TrimSpace(string(out)))
}
