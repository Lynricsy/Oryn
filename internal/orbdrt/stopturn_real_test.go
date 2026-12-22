package orbdrt

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/core/coretest"
)

// 真 omp 加假模型端（testdata/stop_turn_real.ts）：核对后换了回合不误停，中止后排队的消息继续执行，中止记录不进模型上下文。
func TestStopTurnRealOmp(t *testing.T) {
	omp := coretest.PinnedOmp(t, "../..")
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("没有 bun，跳过真 omp 检查")
	}
	ext, err := filepath.Abs("assets/oryn-orb.ts")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, bun, "testdata/stop_turn_real.ts", omp, ext).CombinedOutput()
	require.NoError(t, err, "stop_turn_real.ts 失败：\n%s", out)
	require.True(t, strings.HasSuffix(strings.TrimSpace(string(out)), "OK"), "%s", out)
	t.Logf("%s", out)
}
