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

// 真 omp 加假模型端（testdata/rules_real.ts）：新线程、插话、排队、两种压缩、恢复、崩溃续跑、重试、分叉、子 agent 里，模型收到的
// 每个请求都带着此刻该照做的规矩，不缺不重；没有规矩时请求和以前逐字节一样。
func TestProjectRulesRealOmp(t *testing.T) {
	omp := coretest.SharedNatives(t, coretest.PinnedOmp(t, "../.."))
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("没有 bun，跳过真 omp 检查")
	}
	ext, err := filepath.Abs("assets/oryn-orb.ts")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, bun, "testdata/rules_real.ts", omp, ext).CombinedOutput()
	require.NoError(t, err, "rules_real.ts 失败：\n%s", out)
	require.True(t, strings.HasSuffix(strings.TrimSpace(string(out)), "OK"), "%s", out)
	t.Logf("%s", out)
}
