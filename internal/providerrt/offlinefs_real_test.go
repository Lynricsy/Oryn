package providerrt

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
)

// 真实 docker cp：家目录里很大的缓存排在 workspace 前面时，停机后仍读得到代码；没有 workspace 的容器照常列出家目录。
func TestRealDockerOfflineWorkspace(t *testing.T) {
	if os.Getenv("ORYN_TEST_DOCKER") != "1" {
		t.Skip("未设置 ORYN_TEST_DOCKER=1")
	}
	setTestVar(t, &offlineDockerIndexMaxBytes, 1<<20)
	setTestVar(t, &offlineIndexWait, time.Minute)
	ctx := context.Background()
	d := NewDocker(config.Docker{})
	container := func(name, script string) {
		t.Helper()
		t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", name).Run() })
		out, err := exec.Command("docker", "run", "--name", name, "alpine:3", "sh", "-c", script).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	do := func(orb string, op apigen.ProviderFsRequestOp, p string) (int, string) {
		st, _, body := readReply(t, d.OfflineFS(ctx, ctx, apigen.ProviderFsRequest{ID: "r", OrbID: orb, Op: op, Path: &p, Workdirs: []string{"/home/user/workspace/repo"}}))
		return st, strings.TrimSpace(body)
	}

	container("orb-offline-ws", "mkdir -p /home/user/.cache /home/user/workspace/repo && dd if=/dev/zero of=/home/user/.cache/big bs=1M count=16 && echo 'package main' > /home/user/workspace/repo/main.go && ln /home/user/workspace/repo/main.go /home/user/workspace/repo/hard.go && echo n > /home/user/zz.txt")
	st, body := do("orb-offline-ws", apigen.Roots, "")
	require.Equal(t, http.StatusOK, st, body)
	assert.Contains(t, body, `"workdir":"/home/user/workspace/repo"`)
	st, body = do("orb-offline-ws", apigen.List, "/home/user/workspace/repo")
	require.Equal(t, http.StatusOK, st, body)
	assert.Contains(t, body, `"main.go"`)
	assert.Equal(t, 2, strings.Count(body, `"size":13`), "硬链接带着原文件的大小：%s", body)
	st, body = do("orb-offline-ws", apigen.Read, "/home/user/workspace/repo/main.go")
	assert.Equal(t, http.StatusOK, st)
	assert.Equal(t, "package main", body)
	st, body = do("orb-offline-ws", apigen.Stat, "/home/user/zz.txt")
	assert.Equal(t, http.StatusConflict, st)
	assert.Contains(t, body, "offline_incomplete")

	container("orb-offline-bare", "mkdir -p /home/user && echo n > /home/user/a.txt")
	st, body = do("orb-offline-bare", apigen.List, "~")
	require.Equal(t, http.StatusOK, st, body)
	assert.Contains(t, body, `"a.txt"`)
}
