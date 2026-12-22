package orbdrt

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/core"
)

// pinnedOmp 返回真实 omp 的路径（ORYN_REAL_OMP 或 build/core，没有时跳过），并核对它就是 core/source.json 钉住的那一个：
// 防误停依赖 Core 换回合与排队的行为，用别的版本测出来的结果不算数。同一版本号可以有多次构建，所以比 sha256。
func pinnedOmp(t *testing.T) string {
	t.Helper()
	arch := map[string]string{"amd64": "x64", "arm64": "arm64"}[runtime.GOARCH]
	p := os.Getenv("ORYN_REAL_OMP")
	if p == "" {
		p = filepath.Join("..", "..", "build", "core", arch, "omp")
	}
	f, err := os.Open(p)
	if err != nil {
		t.Skipf("没有真实 omp（scripts/fetch-core.sh，或设 ORYN_REAL_OMP）：%v", err)
	}
	defer f.Close()
	h := sha256.New()
	_, err = io.Copy(h, f)
	require.NoError(t, err)
	version, err := exec.Command(p, "--version").Output()
	require.NoError(t, err)
	src := core.Source()
	got, want := hex.EncodeToString(h.Sum(nil)), src.SHA256[runtime.GOOS+"-"+arch]
	require.Equal(t, want, got, "%s（%s）不是 core/source.json 钉住的 %s：用 scripts/fetch-core.sh 重新取", p, strings.TrimSpace(string(version)), src.Tag)
	t.Logf("omp：%s，%s，sha256 与 source.json 一致", strings.TrimSpace(string(version)), src.Tag)
	abs, err := filepath.Abs(p)
	require.NoError(t, err)
	return abs
}

// 真 omp 加假模型端（testdata/stop_turn_real.ts）：核对后换了回合不误停，中止后排队的消息继续执行，中止记录不进模型上下文。
func TestStopTurnRealOmp(t *testing.T) {
	omp := pinnedOmp(t)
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
