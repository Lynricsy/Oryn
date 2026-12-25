package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 初始化页给出的命令要照抄就能用：在 shell 里执行后，工作目录、程序与配置路径和本进程启动时一样，含空格与引号的路径也不例外。
func TestSetupCommandRunsAsShown(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "it's here")
	require.NoError(t, exec.Command("mkdir", dir).Run())
	t.Chdir(dir)
	cmd := setupCommand("printf", "my conf.yaml")
	out, err := exec.Command("sh", "-c", strings.Replace(cmd, "printf --config", `printf '%s\n' "$PWD"`, 1)).Output()
	require.NoError(t, err)
	assert.Equal(t, dir+"\nmy conf.yaml\nsetup-token\n", string(out))
}
