// Package coretest 给依赖真实 omp 行为的测试找出钉住的那一个。仅供测试使用。
package coretest

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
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

var arch = map[string]string{"amd64": "x64", "arm64": "arm64"}[runtime.GOARCH]

// Omp 返回真实 omp 的绝对路径（ORYN_REAL_OMP，缺省为 root 下的 build/core；没有时跳过）。CI 没有真实 omp，这类用例在那里
// 全部跳过，要靠 scripts/real-omp-tests.sh 按名字找出来跑，所以名字里必须有 RealOmp：没有就失败，在 CI 里也是。
//
// omp 在每个新的 HOME 里第一次启动都要把约 160 MB 的原生模块解压进去，而用例每次都用新的 HOME。Omp 设好 PI_NATIVES_DIR，
// 继承测试环境的 omp 共用同一份；被测代码从零构造子进程环境时传不到，改用 SharedNatives 返回的脚本。
func Omp(t *testing.T, root string) string {
	t.Helper()
	require.Contains(t, t.Name(), "RealOmp", "要用真实 omp 的用例名字里必须有 RealOmp，否则 scripts/real-omp-tests.sh 会漏掉它")
	p := os.Getenv("ORYN_REAL_OMP")
	if p == "" {
		p = filepath.Join(root, "build", "core", arch, "omp")
	}
	p, err := filepath.Abs(p)
	require.NoError(t, err)
	fi, err := os.Stat(p)
	if err != nil {
		t.Skipf("没有真实 omp（scripts/fetch-core.sh，或设 ORYN_REAL_OMP）：%v", err)
	}
	if os.Getenv(nativesEnv) == "" {
		// 目录名随二进制变：换了 omp 就用新目录
		t.Setenv(nativesEnv, filepath.Join(os.TempDir(), fmt.Sprintf("oryn-e2e-natives-%d-%d", fi.Size(), fi.ModTime().UnixNano())))
	}
	// 本机（例如 orb 里）设了这些时，omp 会拿着真密钥连真的服务
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); strings.HasPrefix(k, "STENCIL_") {
			t.Setenv(k, "")
		}
	}
	return p
}

// nativesEnv 是 omp 解压原生模块的目录。
const nativesEnv = "PI_NATIVES_DIR"

// SharedNatives 返回一个启动 omp（Omp 或 PinnedOmp 的返回值）的脚本，由它设好 PI_NATIVES_DIR：给会清空子进程环境的被测代码用。
func SharedNatives(t *testing.T, omp string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "omp")
	require.NoError(t, os.WriteFile(p, []byte("#!/bin/sh\nexport "+nativesEnv+"='"+os.Getenv(nativesEnv)+"'\nexec '"+omp+"' \"$@\"\n"), 0o755))
	return p
}

// PinnedOmp 同 Omp，并核对它就是 core/source.json 钉住的那一个，不是则失败：用别的版本测出来的行为不算数。
// 同一版本号可以有多次构建，所以比 sha256。
func PinnedOmp(t *testing.T, root string) string {
	t.Helper()
	p := Omp(t, root)
	f, err := os.Open(p)
	require.NoError(t, err)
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
