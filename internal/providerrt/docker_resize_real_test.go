package providerrt

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/ids"
)

// TestDockerRealResize 在 ORYN_TEST_DOCKER=1、以 root 运行且本机有 oryn-orb:dev 时运行：原地升降配都不重启进程，
// 占用放不下时拒绝且什么都不变，停机再启动后规格与 /tmp 的上限都还在。
func TestDockerRealResize(t *testing.T) {
	if os.Getenv("ORYN_TEST_DOCKER") != "1" || os.Geteuid() != 0 {
		t.Skip("需要 ORYN_TEST_DOCKER=1 与 root")
	}
	const image = "oryn-orb:resize-smoke"
	build := exec.Command("docker", "build", "-q", "-t", image, "-")
	build.Stdin = strings.NewReader("FROM oryn-orb:dev\nUSER root\nRUN printf '#!/bin/sh\\necho $$ > /var/tmp/pid\\ntrap \"exit 0\" TERM\\ntrap : HUP\\nwhile :; do sleep 1 & wait $!; done\\n' > /usr/local/bin/orbd && chmod 755 /usr/local/bin/orbd\nUSER user\n")
	if out, err := build.CombinedOutput(); err != nil {
		t.Skipf("造不出测试镜像: %v\n%s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("docker", "rmi", "-f", image).Run() })
	d := NewDocker(config.Docker{Image: image, DefaultType: "small", Types: map[string]config.DockerType{
		"small": {CPUs: 1, Memory: "512m"}, "large": {CPUs: 1.5, Memory: "1g"},
	}})
	assert.NotNil(t, d.Info().Capabilities.Resize)
	orbID := ids.Orb()
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", orbID).Run() })
	ctx := context.Background()
	sh := func(script string) string {
		t.Helper()
		out, err := exec.Command("docker", "exec", orbID, "sh", "-c", script).CombinedOutput()
		require.NoError(t, err, "%s: %s", script, out)
		return strings.TrimSpace(string(out))
	}
	// 进程开始时间不变 = 没有重启过
	state := func() string {
		return sh(`echo "$(cat /sys/fs/cgroup/cpu.max) $(cat /sys/fs/cgroup/memory.max) $(df -k /tmp | awk 'END{print $2}')"`)
	}
	started := func() string { return sh(`awk '{print $22}' /proc/$(cat /var/tmp/pid)/stat`) }
	resize := func(typ string) error {
		return execErr(d, ctx, Job{Op: "resize", OrbID: orbID, ResizeType: typ}, newTailBuffer(1<<16))
	}
	spawn := Job{Op: "spawn", OrbID: orbID, Spawn: &apigen.JobSpawnParams{Type: "small", Env: apigen.JobSpawnEnv{OrynURL: "http://127.0.0.1:9", OrynOrbID: orbID, OrynOrbToken: "oot_x"}}}
	const small, large = "100000 100000 536870912 262144", "150000 100000 1073741824 524288"

	require.NoError(t, execErr(d, ctx, spawn, newTailBuffer(1<<16)))
	require.Equal(t, small, state())
	since := started()
	require.NoError(t, resize("large"))
	assert.Equal(t, large, state())

	// /tmp 里 400 MiB 超过 small 的 /tmp 上限（256 MiB）
	sh("dd if=/dev/zero of=/tmp/big bs=1M count=400 status=none")
	assert.ErrorContains(t, resize("small"), ResizeBusy)
	assert.Equal(t, large, state(), "拒绝之后什么都不变")
	sh("rm /tmp/big")

	// /dev/shm 里 400 MiB：/tmp 放得下，内存放不下（上限 512 MiB 的 70%）
	sh("dd if=/dev/zero of=/dev/shm/big bs=1M count=400 status=none")
	assert.ErrorContains(t, resize("small"), ResizeBusy)
	assert.Equal(t, large, state(), "拒绝之后 /tmp 的上限已还原")
	sh("rm /dev/shm/big")
	assert.Equal(t, since, started(), "进程没有重启过")

	require.NoError(t, execErr(d, ctx, Job{Op: "pause", OrbID: orbID, PauseMode: "stop"}, newTailBuffer(1<<16)))
	require.NoError(t, execErr(d, ctx, spawn, newTailBuffer(1<<16)))
	assert.Equal(t, large, state(), "停机再启动后仍是调整后的规格")

	// 自动恢复发生在冻结的 orb 上：放不下时拒绝，放得下时改好，解冻后进程接着跑
	freeze := func() {
		t.Helper()
		require.NoError(t, execErr(d, ctx, Job{Op: "pause", OrbID: orbID, PauseMode: "freeze"}, newTailBuffer(1<<16)))
	}
	since = started()
	sh("dd if=/dev/zero of=/dev/shm/big bs=1M count=400 status=none")
	freeze()
	assert.ErrorContains(t, resize("small"), ResizeBusy)
	require.NoError(t, execErr(d, ctx, spawn, newTailBuffer(1<<16)))
	assert.Equal(t, large, state())
	sh("rm /dev/shm/big")
	freeze()
	require.NoError(t, resize("small"))
	require.NoError(t, execErr(d, ctx, spawn, newTailBuffer(1<<16)))
	assert.Equal(t, small, state())
	assert.Equal(t, since, started())
}
