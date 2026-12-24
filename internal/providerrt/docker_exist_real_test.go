package providerrt

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/ids"
)

// 真实 dockerd 上的「机器不见了」用例：自己起一个 dockerd，数据放在 ORYN_DOCKERD_TEST_DIR（最好是内存盘）。需要 root 与可用的
// dockerd，不设这个变量时跳过。

// dockerdRig 是一个可以停、可以换数据目录的 dockerd。
type dockerdRig struct {
	t         *testing.T
	dir, sock string
	cmd       *exec.Cmd
	state     string
}

const rigImage = `set -e
rm -rf "$1/img"; mkdir -p "$1/img"; cd "$1/img"
for b in sh sleep mkdir mv cat rm ln chmod xargs id chown pkill; do p=$(command -v $b); mkdir -p usr/bin; cp -L "$p" usr/bin/$b
  ldd "$p" 2>/dev/null | grep -o '/[^ ]*' | while read l; do mkdir -p ".$(dirname $l)"; cp -Ln "$l" ".$l"; done; done
mkdir -p usr/local/bin home/user/repo tmp etc opt data; ln -s usr/bin bin
printf '#!/bin/sh\nmkdir -p /home/user/.oryn; echo boot >> /home/user/.oryn/boots\nexec sleep 100000\n' > usr/local/bin/orbd; chmod 755 usr/local/bin/orbd
echo a > home/user/repo/keep; echo b > home/user/repo/gone; echo img > opt/tool
chown -R 1000:1000 home/user data; tar -c . | docker import --change 'USER 1000:1000' --change 'ENV PATH=/usr/local/bin:/usr/bin:/bin:/usr/sbin' --change 'ENV HOME=/home/user' - rig:1`

func newDockerdRig(t *testing.T) *dockerdRig {
	base := os.Getenv("ORYN_DOCKERD_TEST_DIR")
	if base == "" {
		t.Skip("未设置 ORYN_DOCKERD_TEST_DIR")
	}
	dir, err := os.MkdirTemp(base, "rig")
	require.NoError(t, err)
	r := &dockerdRig{t: t, dir: dir, sock: filepath.Join(dir, "sock"), state: filepath.Join(dir, "state")}
	t.Setenv("DOCKER_HOST", "unix://"+r.sock)
	t.Cleanup(func() {
		if t.Failed() {
			out, _ := exec.Command("sh", "-c", `for c in $(docker ps -aq); do docker inspect -f '{{.Name}} {{json .State}}' $c; docker logs --tail 5 $c; done`).CombinedOutput()
			t.Logf("容器：\n%s", out)
		}
		out, _ := exec.Command("docker", "ps", "-aq").Output()
		if ids := strings.Fields(string(out)); len(ids) > 0 {
			_ = exec.Command("docker", append([]string{"rm", "-f"}, ids...)...).Run()
		}
		r.down()
		_ = os.RemoveAll(dir)
	})
	r.up("d1")
	r.sh(rigImage, dir)
	return r
}

func (r *dockerdRig) up(root string) {
	r.t.Helper()
	log, err := os.OpenFile(filepath.Join(r.dir, "dockerd.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	require.NoError(r.t, err)
	defer log.Close()
	r.cmd = exec.Command("dockerd", "--data-root", filepath.Join(r.dir, root), "--exec-root", filepath.Join(r.dir, "exec"),
		"--pidfile", filepath.Join(r.dir, "pid"), "--host", "unix://"+r.sock)
	r.cmd.Stdout, r.cmd.Stderr = log, log
	require.NoError(r.t, r.cmd.Start())
	require.Eventually(r.t, func() bool { return exec.Command("docker", "version").Run() == nil }, 30*time.Second, 100*time.Millisecond)
}

func (r *dockerdRig) down() {
	if r.cmd != nil {
		_ = r.cmd.Process.Signal(os.Interrupt)
		_ = r.cmd.Wait()
		r.cmd = nil
	}
}

func (r *dockerdRig) sh(script string, args ...string) string {
	r.t.Helper()
	out, err := exec.Command("sh", append([]string{"-c", script, "sh"}, args...)...).CombinedOutput()
	require.NoError(r.t, err, "%s", out)
	return strings.TrimSpace(string(out))
}

// provider 是一个刚启动的 provider（重启 = 再要一个）。
func (r *dockerdRig) provider() *Docker {
	d := NewDocker(config.Docker{Image: "rig:1", DefaultType: "s", Types: map[string]config.DockerType{"s": {}}})
	d.SetStateDir(r.state)
	_ = d.rememberAll(r.t.Context())
	return d
}

func spawnJob(orb string, must *bool) Job {
	return Job{ID: "job", Op: "spawn", OrbID: orb, Spawn: &apigen.JobSpawnParams{Type: "s", MustExist: must,
		MinFreeBytes: new(int64(1 << 20)), Env: apigen.JobSpawnEnv{OrynURL: "http://127.0.0.1:1", OrynOrbID: orb, OrynOrbToken: "tok-" + time.Now().String()}}}
}

func spawnErr(d Driver, j Job) (*apigen.JobResult, string) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	res, err := d.Exec(ctx, j, io.Discard)
	var me *machineError
	if errors.As(err, &me) {
		return res, string(me.code) + ":" + me.reason
	}
	if err != nil {
		return res, err.Error()
	}
	return res, ""
}

func (r *dockerdRig) cid(orb string) string {
	r.t.Helper()
	return r.sh(`docker inspect -f '{{.Id}}' "$1"`, orb)
}

// markDead 把停着的容器改成 dead：文件都在，只是 Docker 不肯再启动它。
func (r *dockerdRig) markDead(orb string) {
	r.t.Helper()
	cid := r.cid(orb)
	r.sh(`docker stop -t 1 "$1"`, orb)
	r.down()
	p := filepath.Join(r.dir, "d1", "containers", cid, "config.v2.json")
	b, err := os.ReadFile(p)
	require.NoError(r.t, err)
	require.NoError(r.t, os.WriteFile(p, bytes.Replace(b, []byte(`"Dead":false`), []byte(`"Dead":true`), 1), 0o600))
	r.up("d1")
	require.Equal(r.t, "dead", r.sh(`docker inspect -f '{{.State.Status}}' "$1"`, orb))
}

func TestRealDockerMissing(t *testing.T) {
	r := newDockerdRig(t)
	d := r.provider()
	orb := ids.Orb()
	_, got := spawnErr(d, spawnJob(orb, new(false)))
	require.Empty(t, got)
	cid := r.cid(orb)
	r.sh(`docker exec "$1" sh -c 'echo mine > /home/user/mark'`, orb)
	wake := func(want, why string) {
		t.Helper()
		for _, must := range []*bool{new(true), nil} { // 新旧控制面
			if want == "orb_unavailable:runtime_unreachable" && must == nil {
				continue // 旧控制面的任务会在里面等 dockerd 回来，另测
			}
			_, got := spawnErr(d, spawnJob(orb, must))
			assert.Equal(t, want, got, why)
		}
	}
	same := func(why string) {
		t.Helper()
		assert.Equal(t, cid, r.cid(orb), why)
		assert.Equal(t, "mine", r.sh(`docker exec "$1" cat /home/user/mark`, orb), why)
	}

	r.sh(`docker stop -t 1 "$1"`, orb)
	wake("", "停机后唤醒")
	same("停机后唤醒")

	r.down()
	wake("orb_unavailable:runtime_unreachable", "dockerd 停着")
	legacy := make(chan string)
	go func() { _, got := spawnErr(d, spawnJob(orb, nil)); legacy <- got }()
	time.Sleep(time.Second)
	r.up("d1")
	assert.Empty(t, <-legacy, "旧控制面的任务等到 dockerd 回来")
	same("dockerd 重启")

	r.down()
	r.up("d2")
	wake("orb_unavailable:store_mismatch", "数据目录换错")
	d = r.provider()
	wake("orb_unavailable:store_mismatch", "数据目录换错时 provider 重启")
	assert.Empty(t, r.sh(`docker ps -aq`), "没有新建")
	r.down()
	r.up("d1")
	wake("", "数据目录换回")
	same("数据目录换回")

	// 只有这个容器的配置坏了：Docker 同样说没有它，而数据目录是对的
	r.sh(`docker stop -t 1 "$1"`, orb)
	r.down()
	conf := filepath.Join(r.dir, "d1", "containers", cid, "config.v2.json")
	good, err := os.ReadFile(conf)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(conf, good[:20], 0o600))
	r.up("d1")
	wake("orb_unavailable:files_remain", "容器配置损坏")
	r.down()
	require.NoError(t, os.WriteFile(conf, good, 0o600))
	r.up("d1")
	wake("", "容器配置修好")
	same("容器配置修好")

	r.sh(`docker rm -f "$1"`, orb)
	wake("orb_lost:missing", "容器被删")
	d = r.provider()
	wake("orb_lost:missing", "容器被删之后 provider 重启")
	assert.Empty(t, r.sh(`docker ps -aq`), "没有新建")

	// 没有记录的：开始记录之前就有的说不准，之后才创建的是首次创建
	old := "orb-" + strings.Repeat("0", 26)
	_, got = spawnErr(d, spawnJob(old, new(true)))
	assert.Equal(t, "orb_unavailable:not_recorded", got)
	_, got = spawnErr(d, spawnJob(old, nil))
	assert.Equal(t, "orb_unavailable:not_recorded", got, "旧控制面")
	_, got = spawnErr(d, spawnJob(ids.Orb(), nil))
	assert.Empty(t, got, "旧控制面的首次创建")
}

func TestRealDockerDead(t *testing.T) {
	r := newDockerdRig(t)
	d := r.provider()
	orb := ids.Orb()
	_, got := spawnErr(d, spawnJob(orb, new(false)))
	require.Empty(t, got)
	r.sh(`docker exec -u 0 "$1" sh -c 'cd /home/user; echo mine > mark; rm -r repo/gone; echo changed > repo/keep; mkdir -p deep/er; ln -s ../mark deep/link; ln mark deep/hard
echo sys > /etc/installed; echo v2 > /opt/tool; echo w > /data/work; chown 1000:1000 mark; chmod 600 mark'`, orb)
	dead := r.cid(orb)
	r.markDead(orb)

	tight := spawnJob(orb, new(true))
	tight.Spawn.MinFreeBytes = new(int64(1 << 50))
	_, got = spawnErr(d, tight)
	assert.Equal(t, "orb_unavailable:rescue_no_space", got)
	assert.Equal(t, "dead", r.sh(`docker inspect -f '{{.State.Status}}' "$1"`, orb), "空间不够时不动原容器")

	// 抢救途中 provider 退出：新容器里只有一部分，不能当成完成的
	r.sh(`echo half > /tmp/half; docker cp /tmp/half "$1":/opt/tool; docker cp /tmp/half "$1":/opt/stray; rm /tmp/half`, orb+rescueSuffix)
	d = r.provider()
	res, got := spawnErr(d, spawnJob(orb, new(true)))
	require.Empty(t, got)
	require.NotNil(t, res)
	require.NotNil(t, res.Rescue)
	assert.Equal(t, deadName(orb, dead), res.Rescue.Container)
	assert.NotEqual(t, dead, r.cid(orb))
	assert.Equal(t, "running", r.sh(`docker inspect -f '{{.State.Status}}' "$1"`, orb))
	assert.Equal(t, "mine\nmine\nchanged\nsys\nv2\nw", r.sh(`docker exec "$1" cat /home/user/mark /home/user/deep/hard /home/user/repo/keep /etc/installed /opt/tool /data/work`, orb), "主目录内外都在")
	assert.Equal(t, "1000/1000\n0/0", r.sh(`for f in /home/user/mark /opt/tool; do docker cp "$1":$f - | tar -tv --numeric-owner | awk '{print $2}'; done`, orb),
		"所有者照旧，不会都变成容器的运行用户")
	assert.Equal(t, "no", r.sh(`docker exec "$1" sh -c '[ -e /home/user/repo/gone ] && echo yes || echo no'`, orb), "删过的文件不会回来")
	assert.Equal(t, "no", r.sh(`docker exec "$1" sh -c '[ -e /opt/stray ] && echo yes || echo no'`, orb), "上次中断留下的")
	assert.Equal(t, dead, r.cid(deadName(orb, dead)), "原容器改名保留")

	// 两次改名之间中断：名字空着，新容器还叫 -rescue
	r.sh(`docker rename "$1" "$1`+rescueSuffix+`"`, orb)
	_, got = spawnErr(r.provider(), spawnJob(orb, new(true)))
	assert.Empty(t, got)
	assert.Equal(t, "mine", r.sh(`docker exec "$1" cat /home/user/mark`, orb))

	// 保留期过了，新容器却不在：原容器不删（在用才删见 TestDropRescuedChecksReplacement）
	rec, _, err := d.ledger.load(orb)
	require.NoError(t, err)
	rec.Rescue.Until = 1
	require.NoError(t, d.ledger.save(orb, rec))
	r.sh(`docker rename "$1" elsewhere`, orb)
	d.dropRescued(t.Context())
	assert.Equal(t, dead, r.cid(deadName(orb, dead)))
	r.sh(`docker rename elsewhere "$1"`, orb)

	_, err = d.Exec(t.Context(), Job{Op: "delete", OrbID: orb}, io.Discard)
	require.NoError(t, err)
	assert.Empty(t, r.sh(`docker ps -aq`), "删除 orb 时连同保留的原容器")
}

// Docker 自己删到一半：可写层已经清空，只剩一个 dead 的容器。
func TestRealDockerDeadEmpty(t *testing.T) {
	r := newDockerdRig(t)
	d := r.provider()
	orb := ids.Orb()
	_, got := spawnErr(d, spawnJob(orb, new(false)))
	require.Empty(t, got)
	r.sh(`docker exec "$1" sh -c 'echo mine > /home/user/mark'`, orb)
	r.markDead(orb)
	r.down()
	r.sh(`u=$(find "$1" -path '*/home/user/mark' | head -1); u=${u%/home/user/mark}; test -n "$u"; rm -rf "$u"/*; mount | grep "$1/d1" | cut -d' ' -f3 | sort -r | xargs -r umount 2>/dev/null; true`, r.dir)
	r.up("d1")
	_, got = spawnErr(d, spawnJob(orb, new(true)))
	assert.Equal(t, "orb_lost:dead_empty", got)
	assert.Equal(t, "dead", r.sh(`docker inspect -f '{{.State.Status}}' "$1"`, orb), "原容器不动")
}
