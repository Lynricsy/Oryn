// Package coretest 给依赖真实 omp 行为的测试找出钉住的那一个。仅供测试使用。
package coretest

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/core"
)

// PinnedOmp 返回真实 omp 的绝对路径（ORYN_REAL_OMP，缺省为 root 下的 build/core；没有时跳过），并核对它就是
// core/source.json 钉住的那一个，不是则失败：用别的版本测出来的行为不算数。同一版本号可以有多次构建，所以比 sha256。
func PinnedOmp(t *testing.T, root string) string {
	t.Helper()
	arch := map[string]string{"amd64": "x64", "arm64": "arm64"}[runtime.GOARCH]
	p := os.Getenv("ORYN_REAL_OMP")
	if p == "" {
		p = filepath.Join(root, "build", "core", arch, "omp")
	}
	p, err := filepath.Abs(p)
	require.NoError(t, err)
	f, err := os.Open(p)
	if err != nil {
		t.Skipf("没有真实 omp（scripts/fetch-core.sh，或设 ORYN_REAL_OMP）：%v", err)
	}
	defer f.Close()
	h := sha256.New()
	_, err = io.Copy(h, f)
	require.NoError(t, err)
	out, err := exec.Command(p, "--version").Output()
	require.NoError(t, err)
	src, version := core.Source(), strings.TrimSpace(string(out))
	require.Equal(t, src.SHA256[runtime.GOOS+"-"+arch], hex.EncodeToString(h.Sum(nil)),
		"%s（%s）不是 core/source.json 钉住的 %s：用 scripts/fetch-core.sh 重新取", p, version, src.Tag)
	t.Logf("omp：%s，%s，sha256 与 source.json 一致", version, src.Tag)
	return p
}
