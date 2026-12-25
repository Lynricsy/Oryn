package providerrt

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/ids"
)

// 真实 Docker 上量得出环境的磁盘占用，运行中与停机的都算；两种镜像存储（overlay2、containerd）都要过。
// 需要 root 与 ORYN_TEST_DOCKER=1。
func TestRealDockerOrbDiskUsage(t *testing.T) {
	if os.Getenv("ORYN_TEST_DOCKER") != "1" {
		t.Skip("未设置 ORYN_TEST_DOCKER=1")
	}
	if os.Geteuid() != 0 {
		t.Skip("需要 root")
	}
	name := ids.Orb()
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", name).Run() })
	out, err := exec.Command("docker", "run", "-d", "--name", name, "--label", "oryn-orb=1", "alpine:3",
		"sh", "-c", "dd if=/dev/urandom of=/big bs=1M count=16 && sync && exec sleep 600").CombinedOutput()
	require.NoError(t, err, string(out))
	d := NewDocker(config.Docker{})
	var used int64
	require.Eventually(t, func() bool {
		_, byOrb, ok := d.OrbDiskUsage(context.Background())
		used = byOrb[name]
		return ok && used >= 16<<20
	}, 30*time.Second, time.Second, "%d", used)
	assert.Less(t, used, int64(32<<20), "只算可写层，不算镜像")

	out, err = exec.Command("docker", "stop", "-t", "1", name).CombinedOutput()
	require.NoError(t, err, string(out))
	_, byOrb, ok := NewDocker(config.Docker{}).OrbDiskUsage(context.Background())
	require.True(t, ok)
	assert.GreaterOrEqual(t, byOrb[name], int64(16<<20), "停机的也量得出")
}
