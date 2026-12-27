package providerrt

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
)

const fakeDocker = `#!/bin/sh
echo "$*" >> "$FAKE_DOCKER_DIR/log"
# fail.<子命令> 存在时该子命令失败（不产生副作用）。
if [ -f "$FAKE_DOCKER_DIR/fail.$1" ]; then echo "Error: injected $1 failure" >&2; exit 1; fi
for last; do :; done
case "$1 $2" in
"container inspect")
  st=$(cat "$FAKE_DOCKER_DIR/state")
  if [ "$st" = missing ]; then echo "Error: No such container: $5" >&2; exit 1; fi
  case "$4" in
  *oryn-sandbox*) cat "$FAKE_DOCKER_DIR/sandbox-inspect";;
  "{{json .}}") cat "$FAKE_DOCKER_DIR/inspect.json" 2>/dev/null || echo '{}';;
  *Runtime*) echo "$(cat "$FAKE_DOCKER_DIR/runtime" 2>/dev/null || echo runc) $st";;
  *Config.Image*) cat "$FAKE_DOCKER_DIR/config.image";;
  *) echo "$st";;
  esac
  exit 0;;
"image inspect")
  # images/<名称> 第一行 = 「Id RepoDigests 个数」（个数可省）、第二行 = Size；否则 image 标志文件存在时任何镜像都存在。
  f="$FAKE_DOCKER_DIR/images/$5"
  if [ -f "$f" ]; then
    case "$4" in *Size*) sed -n 2p "$f";; *RepoDigests*) sed -n 1p "$f";; *) sed -n 1p "$f" | cut -d' ' -f1;; esac; exit 0
  fi
  if [ -f "$FAKE_DOCKER_DIR/image" ]; then
    case "$4" in *Size*) echo 100;; *) echo sha256:abc;; esac; exit 0
  fi
  echo "Error: No such image: $5" >&2; exit 1;;
esac
if [ "$1" = info ]; then cat "$FAKE_DOCKER_DIR/runtimes" 2>/dev/null; exit 0; fi
if [ "$1" = ps ]; then cat "$FAKE_DOCKER_DIR/ps" 2>/dev/null; exit 0; fi
if [ "$1" = commit ]; then
  while [ -f "$FAKE_DOCKER_DIR/block.commit" ]; do sleep 0.02; done
  mkdir -p "$FAKE_DOCKER_DIR/images"
  printf 'sha256:snap\n%s\n' "$(cat "$FAKE_DOCKER_DIR/commit.size" 2>/dev/null || echo 100)" > "$FAKE_DOCKER_DIR/images/$last"
fi
# pull/<名称> 存在时 pull 把它装成 images/<名称>（模拟标签指向新构建）。
if [ "$1" = pull ] && [ -f "$FAKE_DOCKER_DIR/pull/$last" ]; then
  mkdir -p "$FAKE_DOCKER_DIR/images"
  cp "$FAKE_DOCKER_DIR/pull/$last" "$FAKE_DOCKER_DIR/images/$last"
fi
if [ "$1" = create ]; then
  echo "ENV $ORYN_URL $ORYN_ORB_ID $ORYN_ORB_TOKEN${ORYN_NESTED_DOCKER:+ nested=$ORYN_NESTED_DOCKER}${ORYN_SANDBOX:+ sandbox=$ORYN_SANDBOX}${ORYN_LINK_VIA:+ via=$ORYN_LINK_VIA}" >> "$FAKE_DOCKER_DIR/log"
  if [ -n "${ORYN_ORB_CA_PEM+x}" ]; then printf '%s' "$ORYN_ORB_CA_PEM" > "$FAKE_DOCKER_DIR/ca.pem"; fi
  for a in "$@"; do case "$a" in seccomp=*) cp "${a#seccomp=}" "$FAKE_DOCKER_DIR/seccomp.json"; echo "${a#seccomp=}" > "$FAKE_DOCKER_DIR/seccomp.path";; esac; done
  echo cid
fi
if [ "$1" = cp ] && [ "$2" != -a ]; then
  if [ -f "$FAKE_DOCKER_DIR/tokenfile.tar" ]; then cat "$FAKE_DOCKER_DIR/tokenfile.tar"; exit 0; fi
  echo "Error response from daemon: Could not find the file /home/user/.oryn/orb-token in container x" >&2; exit 1
fi
if [ "$1" = cp ] && [ "$2" = -a ]; then cat > "$FAKE_DOCKER_DIR/cpin.tar"; fi
if [ "$1" = exec ] && [ "$2" = -i ]; then cat > "$FAKE_DOCKER_DIR/stdin"; fi
if [ "$1" = rmi ] && [ ! -f "$FAKE_DOCKER_DIR/image" ]; then echo "Error: No such image: $2" >&2; exit 1; fi
exit 0
`

type fakeDockerEnv struct{ dir string }

func newFakeDocker(t *testing.T) *fakeDockerEnv {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	require.NoError(t, os.MkdirAll(bin, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(bin, "docker"), []byte(fakeDocker), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_DOCKER_DIR", dir)
	return &fakeDockerEnv{dir: dir}
}

func (f *fakeDockerEnv) set(t *testing.T, state string, image bool) {
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, "state"), []byte(state), 0o644))
	for _, n := range []string{"log", "image", "tokenfile.tar", "cpin.tar", "stdin", "seccomp.json", "seccomp.path", "images", "runtimes", "commit.size",
		"runtime", "config.image", "ca.pem", "fail.commit", "fail.stop", "fail.start", "fail.unpause", "sandbox-inspect", "ps", "fail.network", "block.commit",
		"pull", "fail.pull"} {
		_ = os.RemoveAll(filepath.Join(f.dir, n))
	}
	if image {
		require.NoError(t, os.WriteFile(filepath.Join(f.dir, "image"), nil, 0o644))
	}
}

// image 让假 docker 里存在镜像 name（Id 与 Size 由参数给出）。
func (f *fakeDockerEnv) image(t *testing.T, name, id string, size int64) {
	dir := filepath.Join(f.dir, "images")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(id+"\n"+strconv.FormatInt(size, 10)+"\n"), 0o644))
}

// write 写入假 docker 的控制文件（runtimes、commit.size 等）。
func (f *fakeDockerEnv) write(t *testing.T, name, content string) {
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, name), []byte(content), 0o644))
}

// runtimeInspect 是快照前读容器运行时与状态的命令。
const runtimeInspect = "container inspect --format {{.HostConfig.Runtime}} {{.State.Status}} orb-x"

// commitLine 是 orb-x → oryn-snap-1 的 commit：不冻结容器（--pause=false，运行中的 orb 拍快照不停顿），
// spawn 经 -e 下发的变量全部置空（S-P2-3）。
const commitLine = "commit --pause=false --change ENV ORYN_URL= --change ENV ORYN_ORB_ID= --change ENV ORYN_ORB_TOKEN= --change ENV ORYN_ORB_CA_PEM=" +
	" --change ENV ORYN_NESTED_DOCKER= orb-x oryn-snap-1"

// seccompArg 把日志里 seccomp 临时文件的路径换成固定占位符。
var seccompArg = regexp.MustCompile(`seccomp=\S+`)

func (f *fakeDockerEnv) log(t *testing.T) []string {
	b, err := os.ReadFile(filepath.Join(f.dir, "log"))
	require.NoError(t, err)
	return strings.Split(strings.TrimRight(seccompArg.ReplaceAllString(string(b), "seccomp=PROFILE"), "\n"), "\n")
}

func TestDockerDriverCommands(t *testing.T) {
	fd := newFakeDocker(t)
	d := NewDocker(config.Docker{
		Image: "oryn-orb:dev", DefaultType: "medium", ExtraRunArgs: []string{"--runtime", "runc"},
		Types: map[string]config.DockerType{"small": {CPUs: 2, Memory: "4g"}, "medium": {CPUs: 4.5, Memory: "8g"}},
	})
	spawn := func(snap string) Job {
		p := &apigen.JobSpawnParams{Type: "small", Env: apigen.JobSpawnEnv{OrynURL: "http://172.17.0.1:7600", OrynOrbID: "orb-x", OrynOrbToken: "oot_tok"}}
		if snap != "" {
			p.SnapshotID = &snap
		}
		return Job{ID: "job_1", Op: "spawn", OrbID: "orb-x", Spawn: p}
	}
	inspect := "container inspect --format {{.State.Status}} orb-x"
	stateInspect := "container inspect --format {{json .}} orb-x" // 启动后恢复 /tmp 上限前读容器状态
	createArgs := func(image, cpus, mem, tmp string) string {
		return "create --init --name orb-x --hostname orb-x --label oryn-orb=1 --cpus " + cpus + " --memory " + mem +
			" --shm-size 1g --tmpfs /tmp:exec,mode=1777,size=" + tmp + " --add-host host.docker.internal:host-gateway --cap-drop NET_RAW --cap-drop NET_ADMIN" +
			" -e ORYN_URL -e ORYN_ORB_ID -e ORYN_ORB_TOKEN --security-opt seccomp=PROFILE --runtime runc " + image + " orbd run"
	}
	cpFrom := "cp orb-x:/home/user/.oryn/orb-token -"
	writeToken := "exec -i orb-x sh -c " + writeTokenScript
	hup := "exec orb-x pkill -HUP -x orbd"
	cases := []struct {
		name  string
		state string
		image bool
		job   Job
		want  []string
	}{
		{"spawn new", "missing", false, spawn(""), []string{inspect, createArgs("oryn-orb:dev", "2", "4294967296", "2147483648"), "ENV http://172.17.0.1:7600 orb-x oot_tok", cpFrom, "start orb-x"}},
		{"spawn new from snapshot, unknown type → default", "missing", true, func() Job {
			j := spawn("oryn-snap-1")
			j.Spawn.Type = "huge"
			return j
		}(), []string{inspect, "image inspect --format {{.Id}} oryn-snap-1", createArgs("oryn-snap-1", "4.5", "8589934592", "4294967296"), "ENV http://172.17.0.1:7600 orb-x oot_tok", cpFrom, "start orb-x"}},
		{"spawn paused", "paused", false, spawn(""), []string{inspect, "unpause orb-x", writeToken, hup}},
		{"spawn exited", "exited", false, spawn(""), []string{inspect, "start orb-x", stateInspect, writeToken}},
		{"spawn running", "running", false, spawn(""), []string{inspect, writeToken, hup}},
		{"pause freeze", "running", false, Job{Op: "pause", OrbID: "orb-x", PauseMode: "freeze"}, []string{inspect, "pause orb-x"}},
		{"pause freeze already paused", "paused", false, Job{Op: "pause", OrbID: "orb-x", PauseMode: "freeze"}, []string{inspect}},
		{"pause stop paused", "paused", false, Job{Op: "pause", OrbID: "orb-x", PauseMode: "stop"}, []string{inspect, "unpause orb-x", "stop -t 30 orb-x"}},
		{"pause stop running", "running", false, Job{Op: "pause", OrbID: "orb-x", PauseMode: "stop"}, []string{inspect, "stop -t 30 orb-x"}},
		{"snapshot", "running", false, Job{Op: "snapshot", OrbID: "orb-x", SnapshotID: "oryn-snap-1"}, []string{"image inspect --format {{.Id}} oryn-snap-1",
			runtimeInspect, commitLine, "image inspect --format {{.Size}} oryn-snap-1", "image inspect --format {{.Size}} oryn-orb:dev"}},
		{"snapshot exists", "running", true, Job{Op: "snapshot", OrbID: "orb-x", SnapshotID: "oryn-snap-1"}, []string{"image inspect --format {{.Id}} oryn-snap-1",
			"image inspect --format {{.Size}} oryn-snap-1", "image inspect --format {{.Size}} oryn-orb:dev"}},
		{"delete", "running", false, Job{Op: "delete", OrbID: "orb-x"}, []string{"rm -f orb-x"}},
		{"delete_snapshot", "running", true, Job{Op: "delete_snapshot", SnapshotID: "oryn-snap-1"}, []string{"rmi oryn-snap-1"}},
		{"delete_snapshot missing is ok", "running", false, Job{Op: "delete_snapshot", SnapshotID: "oryn-snap-1"}, []string{"rmi oryn-snap-1"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fd.set(t, c.state, c.image)
			out := newTailBuffer(1 << 16)
			require.NoError(t, execErr(d, context.Background(), c.job, out), out.String())
			assert.Equal(t, c.want, fd.log(t))
			assert.NotContains(t, out.String(), "oot_tok", "token must not appear in output/argv")
		})
	}

	// X22：sysbox 容器在运行中 commit 拍不到上层：inspect runtime → stop → commit → start。
	t.Run("sysbox snapshot stops, commits, restarts", func(t *testing.T) {
		fd.set(t, "running", false)
		fd.write(t, "runtime", "sysbox-runc")
		require.NoError(t, execErr(d, context.Background(), Job{Op: "snapshot", OrbID: "orb-x", SnapshotID: "oryn-snap-1"}, newTailBuffer(1<<16)))
		assert.Equal(t, []string{"image inspect --format {{.Id}} oryn-snap-1", runtimeInspect, "stop -t 10 orb-x", commitLine, "start orb-x", stateInspect,
			"image inspect --format {{.Size}} oryn-snap-1", "image inspect --format {{.Size}} oryn-orb:dev"}, fd.log(t))
	})

	t.Run("sysbox snapshot restarts the container even when commit fails", func(t *testing.T) {
		fd.set(t, "running", false)
		fd.write(t, "runtime", "sysbox-runc")
		fd.write(t, "fail.commit", "")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		err := execErr(d, ctx, Job{Op: "snapshot", OrbID: "orb-x", SnapshotID: "oryn-snap-1"}, newTailBuffer(1<<16))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "injected commit failure")
		assert.Equal(t, []string{"image inspect --format {{.Id}} oryn-snap-1", runtimeInspect, "stop -t 10 orb-x", commitLine, "start orb-x", stateInspect}, fd.log(t))
	})

	t.Run("sysbox snapshot restarts the container when stop fails, without committing", func(t *testing.T) {
		fd.set(t, "running", false)
		fd.write(t, "runtime", "sysbox-runc")
		fd.write(t, "fail.stop", "")
		require.Error(t, execErr(d, context.Background(), Job{Op: "snapshot", OrbID: "orb-x", SnapshotID: "oryn-snap-1"}, newTailBuffer(1<<16)))
		assert.Equal(t, []string{"image inspect --format {{.Id}} oryn-snap-1", runtimeInspect, "stop -t 10 orb-x", "start orb-x", stateInspect}, fd.log(t))
	})

	t.Run("sysbox snapshot keeps going after the job context is cancelled", func(t *testing.T) {
		fd.set(t, "running", false)
		fd.write(t, "runtime", "sysbox-runc")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		// 停机后任务 ctx 被取消（模拟任务超时）：任务返回错误，但快照流程不随之中断——
		// dockerd 不会因客户端断开停下 commit，中途放弃只会让重试再叠加一份；容器照样重新拉起。
		hd := NewDocker(d.Cfg)
		hd.hookSnapshotStopped = cancel
		err := execErr(hd, ctx, Job{Op: "snapshot", OrbID: "orb-x", SnapshotID: "oryn-snap-1"}, newTailBuffer(1<<16))
		require.ErrorIs(t, err, context.Canceled)
		eventually(t, func() bool { return hd.snapshotOp("oryn-snap-1") == nil }, "后台快照流程应完成")
		assert.Equal(t, []string{"image inspect --format {{.Id}} oryn-snap-1", runtimeInspect, "stop -t 10 orb-x", commitLine, "start orb-x", stateInspect}, fd.log(t))
	})

	// waiting 等到 n 个等待者在等快照 snap：之后再让它们离开，不靠真实时限（机器慢时假 docker 会先被时限杀掉）。
	waiting := func(t *testing.T, hd *Docker, snap string, n int) {
		t.Helper()
		eventually(t, func() bool {
			hd.snapMu.Lock()
			defer hd.snapMu.Unlock()
			op := hd.snapOps[snap]
			return op != nil && op.waiters == n
		}, snap+" 应有人在等")
	}
	// starter 返回在后台跑任务的函数。子用例结束时（包括中途失败）放开 commit、让等待者都离开，等任务与快照流程全部退出：
	// 不把还在跑的假 docker 留给后面的子用例。
	starter := func(t *testing.T, hd *Docker) func(context.Context, Job, *tailBuffer) <-chan error {
		var wg sync.WaitGroup
		base, stop := context.WithCancel(context.Background())
		t.Cleanup(func() {
			stop()
			_ = os.Remove(filepath.Join(fd.dir, "block.commit"))
			wg.Wait()
			eventually(t, func() bool {
				hd.snapMu.Lock()
				defer hd.snapMu.Unlock()
				return len(hd.snapOps) == 0
			}, "快照流程应全部结束")
		})
		return func(ctx context.Context, j Job, out *tailBuffer) <-chan error {
			ctx, cancel := context.WithCancel(ctx)
			unhook := context.AfterFunc(base, cancel)
			done := make(chan error, 1)
			wg.Go(func() {
				defer cancel()
				defer unhook()
				done <- execErr(hd, ctx, j, out)
			})
			return done
		}
	}
	t.Run("snapshot retries join the in-flight commit instead of committing again", func(t *testing.T) {
		fd.set(t, "running", false)
		fd.write(t, "block.commit", "")
		hd := NewDocker(d.Cfg)
		start := starter(t, hd)
		job := Job{Op: "snapshot", OrbID: "orb-x", SnapshotID: "oryn-snap-1"}
		for range 2 {
			ctx, cancel := context.WithCancel(context.Background())
			done := start(ctx, job, newTailBuffer(1<<16))
			waiting(t, hd, "oryn-snap-1", 1)
			eventually(t, func() bool { return slices.Contains(fd.log(t), commitLine) }, "应已进入 commit 并阻塞")
			cancel()
			require.ErrorIs(t, <-done, context.Canceled)
		}
		// 在途时删除快照要等它结束，不能先删个空、随后 commit 落下孤儿镜像。
		dctx, dcancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		require.Error(t, execErr(hd, dctx, Job{Op: "delete_snapshot", SnapshotID: "oryn-snap-1"}, newTailBuffer(1<<16)))
		dcancel()

		require.NoError(t, os.Remove(filepath.Join(fd.dir, "block.commit")))
		out := newTailBuffer(1 << 16)
		require.NoError(t, execErr(hd, context.Background(), job, out), out.String())
		assert.Contains(t, out.String(), "等待它完成而不重新提交")
		commits := 0
		for _, l := range fd.log(t) {
			if l == commitLine {
				commits++
			}
		}
		assert.Equal(t, 1, commits, "任务超时与重试期间 dockerd 里只能有一份 commit")
		assert.NotContains(t, fd.log(t), "rmi oryn-snap-1")
	})

	// PR1-04：快照 A 的 commit 长时间不返回、占着提交资格；另一台 orb 的快照 B（不同 id）在排队时等待者全部超时离开
	// （jobs.DefaultMaxAttempts 次尝试都超时，控制面已终态失败）。B 不得留在队列里、也不得在 A 释放后停机/提交/重启 orb-b；
	// 仍有人在等的排队项（C）照常在 A 之后执行。
	t.Run("queued snapshot abandoned by all waiters never runs", func(t *testing.T) {
		fd.set(t, "running", false)
		fd.write(t, "runtime", "sysbox-runc")
		fd.write(t, "log", "")
		fd.write(t, "block.commit", "")
		hd := NewDocker(d.Cfg)
		hasLine := func(pred func(string) bool) bool { return slices.ContainsFunc(fd.log(t), pred) }
		committed := func(orb, snap string) func(string) bool {
			return func(l string) bool { return strings.HasPrefix(l, "commit ") && strings.HasSuffix(l, orb+" "+snap) }
		}

		start := starter(t, hd)

		aDone := start(context.Background(), Job{Op: "snapshot", OrbID: "orb-a", SnapshotID: "oryn-snap-a"}, newTailBuffer(1<<16))
		eventually(t, func() bool { return hasLine(committed("orb-a", "oryn-snap-a")) }, "A 应已进入 commit 并阻塞")

		jobB := Job{Op: "snapshot", OrbID: "orb-b", SnapshotID: "oryn-snap-b"}
		// 排队期间到达的重试加入同一排队项（不重新排队）；还有等待者时排队项保留。
		firstCtx, firstCancel := context.WithCancel(context.Background())
		firstDone := start(firstCtx, jobB, newTailBuffer(1<<16))
		waiting(t, hd, "oryn-snap-b", 1)
		op := hd.snapshotOp("oryn-snap-b")
		ctx, cancel := context.WithCancel(context.Background())
		out := newTailBuffer(1 << 16)
		retryDone := start(ctx, jobB, out)
		waiting(t, hd, "oryn-snap-b", 2)
		cancel()
		require.ErrorIs(t, <-retryDone, context.Canceled)
		assert.Contains(t, out.String(), "等待它完成而不重新提交")
		assert.Same(t, op, hd.snapshotOp("oryn-snap-b"), "仍有等待者时排队项保留")
		firstCancel()
		require.ErrorIs(t, <-firstDone, context.Canceled)
		assert.Nil(t, hd.snapshotOp("oryn-snap-b"), "全部等待者离开后排队项应撤销")

		for range 3 {
			ctx, cancel := context.WithCancel(context.Background())
			done := start(ctx, jobB, newTailBuffer(1<<16))
			waiting(t, hd, "oryn-snap-b", 1)
			cancel()
			require.ErrorIs(t, <-done, context.Canceled)
			assert.Nil(t, hd.snapshotOp("oryn-snap-b"), "终态失败的快照不得留在提交队列")
		}

		// C 有人一直在等：A 释放后照常提交。
		cDone := start(context.Background(), Job{Op: "snapshot", OrbID: "orb-c", SnapshotID: "oryn-snap-c"}, newTailBuffer(1<<16))
		eventually(t, func() bool { return hd.snapshotOp("oryn-snap-c") != nil }, "C 应已排队")

		require.NoError(t, os.Remove(filepath.Join(fd.dir, "block.commit")))
		for _, ch := range []<-chan error{aDone, cDone} {
			select {
			case err := <-ch:
				require.NoError(t, err)
			case <-time.After(5 * time.Second):
				t.Fatal("快照未完成")
			}
		}
		eventually(t, func() bool { return hd.snapshotOp("oryn-snap-b") == nil }, "B 不得残留在提交队列")
		assert.True(t, hasLine(committed("orb-c", "oryn-snap-c")), "仍有等待者的排队项照常提交")
		assert.False(t, hasLine(func(l string) bool { return l == "stop -t 10 orb-b" }), "已放弃的快照不得停机源 orb")
		assert.False(t, hasLine(committed("orb-b", "oryn-snap-b")), "已放弃的快照不得提交")
	})

	t.Run("paused sysbox container: unpause, stop, commit, stays stopped", func(t *testing.T) {
		fd.set(t, "paused", false)
		fd.write(t, "runtime", "sysbox-runc")
		require.NoError(t, execErr(d, context.Background(), Job{Op: "snapshot", OrbID: "orb-x", SnapshotID: "oryn-snap-1"}, newTailBuffer(1<<16)))
		assert.Equal(t, []string{"image inspect --format {{.Id}} oryn-snap-1", runtimeInspect, "unpause orb-x", "stop -t 10 orb-x", commitLine,
			"image inspect --format {{.Size}} oryn-snap-1", "image inspect --format {{.Size}} oryn-orb:dev"}, fd.log(t))
	})

	t.Run("stopped sysbox container commits directly", func(t *testing.T) {
		fd.set(t, "exited", false)
		fd.write(t, "runtime", "sysbox-runc")
		require.NoError(t, execErr(d, context.Background(), Job{Op: "snapshot", OrbID: "orb-x", SnapshotID: "oryn-snap-1"}, newTailBuffer(1<<16)))
		assert.Equal(t, []string{"image inspect --format {{.Id}} oryn-snap-1", runtimeInspect, commitLine,
			"image inspect --format {{.Size}} oryn-snap-1", "image inspect --format {{.Size}} oryn-orb:dev"}, fd.log(t))
	})

	t.Run("non-sysbox paused container commits without stop/start", func(t *testing.T) {
		fd.set(t, "paused", false)
		require.NoError(t, execErr(d, context.Background(), Job{Op: "snapshot", OrbID: "orb-x", SnapshotID: "oryn-snap-1"}, newTailBuffer(1<<16)))
		assert.Equal(t, []string{"image inspect --format {{.Id}} oryn-snap-1", runtimeInspect, commitLine,
			"image inspect --format {{.Size}} oryn-snap-1", "image inspect --format {{.Size}} oryn-orb:dev"}, fd.log(t))
	})

	t.Run("existing container receives the rotated token on stdin", func(t *testing.T) {
		fd.set(t, "paused", false)
		require.NoError(t, execErr(d, context.Background(), spawn(""), newTailBuffer(1024)))
		b, err := os.ReadFile(filepath.Join(fd.dir, "stdin"))
		require.NoError(t, err)
		assert.Equal(t, "oot_tok", string(b))
	})

	t.Run("snapshot image carrying the source orb token file gets it replaced before start", func(t *testing.T) {
		fd.set(t, "missing", true)
		var src bytes.Buffer
		tw := tar.NewWriter(&src)
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: "orb-token", Mode: 0o600, Size: 8, Uid: 1000, Gid: 1000, Uname: "user", Gname: "user"}))
		_, _ = tw.Write([]byte("oot_srcx"))
		require.NoError(t, tw.Close())
		require.NoError(t, os.WriteFile(filepath.Join(fd.dir, "tokenfile.tar"), src.Bytes(), 0o644))
		out := newTailBuffer(1 << 16)
		require.NoError(t, execErr(d, context.Background(), spawn("oryn-snap-1"), out), out.String())
		log := fd.log(t)
		assert.Equal(t, []string{cpFrom, "cp -a - orb-x:/home/user/.oryn", "start orb-x"}, log[len(log)-3:], "替换发生在 start 之前")
		f, err := os.Open(filepath.Join(fd.dir, "cpin.tar"))
		require.NoError(t, err)
		defer f.Close()
		tr := tar.NewReader(f)
		hdr, err := tr.Next()
		require.NoError(t, err)
		assert.Equal(t, "orb-token", hdr.Name)
		assert.EqualValues(t, 0o600, hdr.Mode)
		assert.Equal(t, 1000, hdr.Uid, "沿用镜像内文件的属主")
		body, _ := io.ReadAll(tr)
		assert.Equal(t, "oot_tok", string(body))
		assert.NotContains(t, out.String(), "oot_tok")
	})

	t.Run("new containers get the userns-enabled seccomp profile; the temp file is removed", func(t *testing.T) {
		fd.set(t, "missing", false)
		require.NoError(t, execErr(d, context.Background(), spawn(""), newTailBuffer(1<<16)))
		b, err := os.ReadFile(filepath.Join(fd.dir, "seccomp.json"))
		require.NoError(t, err)
		assert.Equal(t, orbSeccompProfile, b)
		var prof struct {
			DefaultAction string `json:"defaultAction"`
			Syscalls      []struct {
				Names    []string        `json:"names"`
				Action   string          `json:"action"`
				Args     json.RawMessage `json:"args"`
				Includes json.RawMessage `json:"includes"`
				Excludes json.RawMessage `json:"excludes"`
			} `json:"syscalls"`
		}
		require.NoError(t, json.Unmarshal(b, &prof))
		assert.Equal(t, "SCMP_ACT_ERRNO", prof.DefaultAction)
		unconditional := map[string]bool{}
		for _, s := range prof.Syscalls {
			if s.Action == "SCMP_ACT_ALLOW" && s.Args == nil && s.Includes == nil && s.Excludes == nil {
				for _, n := range s.Names {
					unconditional[n] = true
				}
			}
		}
		assert.True(t, unconditional["clone"] && unconditional["unshare"], "clone / unshare allowed without CAP_SYS_ADMIN")
		assert.False(t, unconditional["mount"] || unconditional["setns"], "the rest stays as in Docker's default profile")
		p, err := os.ReadFile(filepath.Join(fd.dir, "seccomp.path"))
		require.NoError(t, err)
		_, err = os.Stat(strings.TrimSpace(string(p)))
		assert.ErrorIs(t, err, os.ErrNotExist, "temp profile removed after spawn")
	})

	t.Run("extra_run_args with their own seccomp option win", func(t *testing.T) {
		fd.set(t, "missing", false)
		own := NewDocker(config.Docker{Image: "oryn-orb:dev", DefaultType: "small", ExtraRunArgs: []string{"--security-opt", "seccomp=unconfined"},
			Types: map[string]config.DockerType{"small": {CPUs: 2, Memory: "4g"}}})
		require.NoError(t, execErr(own, context.Background(), spawn(""), newTailBuffer(1<<16)))
		raw, err := os.ReadFile(filepath.Join(fd.dir, "log"))
		require.NoError(t, err)
		assert.Contains(t, string(raw), "-e ORYN_ORB_TOKEN --security-opt seccomp=unconfined oryn-orb:dev orbd run")
		assert.Equal(t, 1, strings.Count(string(raw), "seccomp="))
	})

	t.Run("pause missing container fails", func(t *testing.T) {
		fd.set(t, "missing", false)
		assert.Error(t, execErr(d, context.Background(), Job{Op: "pause", OrbID: "orb-x", PauseMode: "freeze"}, newTailBuffer(1024)))
	})
}

// execErr 执行任务并丢弃结构化结果（多数用例只关心命令序列与错误）。
func execErr(d Driver, ctx context.Context, j Job, out io.Writer) error {
	_, err := d.Exec(ctx, j, out)
	return err
}

func TestDockerInfo(t *testing.T) {
	d := NewDocker(config.Docker{DefaultType: "medium"})
	info := d.Info()
	assert.Equal(t, apigen.Docker, info.Driver)
	assert.True(t, info.Capabilities.Freeze)
	assert.Equal(t, []apigen.OrbType{
		{Name: "large", Cpus: 8, MemoryMB: 16384},
		{Name: "medium", Cpus: 4, MemoryMB: 8192},
		{Name: "small", Cpus: 2, MemoryMB: 4096},
	}, info.Types)
	assert.Empty(t, info.BaseImageID, "没有配置镜像 → 未知")

	nested := NewDocker(config.Docker{DefaultType: "small", Types: map[string]config.DockerType{
		"small": {CPUs: 2, Memory: "4g"},
		"dind":  {CPUs: 4, Memory: "8g", Runtime: config.SysboxRuntime, NestedDocker: true},
		"sys":   {CPUs: 2, Memory: "4g", Runtime: config.SysboxRuntime},
		"free":  {Memory: "0"},
	}})
	assert.Equal(t, []apigen.OrbType{
		{Name: "dind", Cpus: 4, MemoryMB: 8192, Features: []string{"docker"}},
		{Name: "free", Cpus: 0, MemoryMB: 0},
		{Name: "small", Cpus: 2, MemoryMB: 4096},
		{Name: "sys", Cpus: 2, MemoryMB: 4096},
	}, nested.Info().Types, "只有 nested_docker 的类型声明 docker 特性；不限资源的类型报 0")
}

// hello 的 baseImageId：docker 驱动读基础镜像 id，成功结果缓存 60 秒，失败给空串且不缓存。
func TestDockerBaseImageID(t *testing.T) {
	fd := newFakeDocker(t)
	fd.set(t, "missing", false)
	now := time.Unix(1_000_000, 0)
	d := NewDocker(config.Docker{Image: "oryn-orb:dev", DefaultType: "medium"})
	d.Now = func() time.Time { return now }
	inspectID := "image inspect --format {{.Id}} oryn-orb:dev"
	count := func() int {
		b, _ := os.ReadFile(filepath.Join(fd.dir, "log"))
		return strings.Count(string(b), inspectID)
	}

	assert.Empty(t, d.Info().BaseImageID, "镜像不存在 → 空串")
	assert.Equal(t, 1, count())
	fd.image(t, "oryn-orb:dev", "sha256:base1", 1000)
	assert.Equal(t, "sha256:base1", d.Info().BaseImageID, "失败不缓存：下一次 hello 重读")
	assert.Equal(t, 2, count())

	fd.image(t, "oryn-orb:dev", "sha256:base2", 1000)
	now = now.Add(BaseImageIDTTL - time.Second)
	assert.Equal(t, "sha256:base1", d.Info().BaseImageID, "60 秒内用缓存")
	assert.Equal(t, 2, count())
	now = now.Add(2 * time.Second)
	assert.Equal(t, "sha256:base2", d.Info().BaseImageID, "过期后重读")
	assert.Equal(t, 3, count())
}

// 定时拉取基础镜像：本机构建（没有 RepoDigests）的不去仓库查；拉到新构建后 baseImageId 立即重读并清理旧镜像；拉取失败不清理。
func TestDockerRefreshImage(t *testing.T) {
	fd := newFakeDocker(t)
	ctx := context.Background()
	baseInspect := "image inspect --format {{.Id}} oryn-orb:1"
	inspect := "image inspect --format {{.Id}} {{len .RepoDigests}} oryn-orb:1"
	pull := "pull -q oryn-orb:1"
	prune := "image prune -f --filter label=" + orbImageSourceLabel
	d := NewDocker(config.Docker{Image: "oryn-orb:1", DefaultType: "medium"})

	fd.set(t, "missing", false)
	fd.image(t, "oryn-orb:1", "sha256:local 0", 100)
	d.refreshImage(ctx)
	assert.Equal(t, []string{inspect}, fd.log(t), "本机构建的镜像不拉取")

	fd.set(t, "missing", false)
	fd.image(t, "oryn-orb:1", "sha256:old 1", 100)
	assert.Equal(t, "sha256:old", d.baseImageID())
	require.NoError(t, os.MkdirAll(filepath.Join(fd.dir, "pull"), 0o755))
	fd.write(t, "pull/oryn-orb:1", "sha256:new 1\n100\n")
	d.refreshImage(ctx)
	assert.Equal(t, "sha256:new", d.baseImageID(), "不等 baseImageId 缓存过期")
	assert.Equal(t, []string{baseInspect, inspect, pull, inspect, prune, baseInspect}, fd.log(t))

	fd.set(t, "missing", false)
	fd.image(t, "oryn-orb:1", "sha256:new 1", 100)
	fd.write(t, "fail.pull", "")
	d.refreshImage(ctx)
	assert.Equal(t, []string{inspect, pull}, fd.log(t), "拉取失败不清理")
}

// 嵌套 Docker 的类型：加 --runtime 与 -e ORYN_NESTED_DOCKER（值经调用方环境传入），不加 --cap-drop；
// 只换 runtime 的类型保留 --cap-drop；普通类型的 argv 与改动前逐字相同（见 TestDockerDriverCommands 的 createArgs）。
func TestDockerNestedDockerArgs(t *testing.T) {
	fd := newFakeDocker(t)
	d := NewDocker(config.Docker{Image: "oryn-orb:dev", DefaultType: "small", Types: map[string]config.DockerType{
		"small": {CPUs: 2, Memory: "4g"},
		"dind":  {CPUs: 4, Memory: "8g", Runtime: config.SysboxRuntime, NestedDocker: true},
		"sys":   {CPUs: 2, Memory: "4g", Runtime: config.SysboxRuntime},
		"free":  {CPUs: 0, Memory: "0"},
		"bad":   {CPUs: 1, Memory: "0.5"}, // 绕过配置校验的非零小值
	}})
	spawn := func(typ string) Job {
		return Job{Op: "spawn", OrbID: "orb-x", Spawn: &apigen.JobSpawnParams{Type: typ, Env: apigen.JobSpawnEnv{OrynURL: "http://u", OrynOrbID: "orb-x", OrynOrbToken: "oot_tok"}}}
	}
	head := "create --init --name orb-x --hostname orb-x --label oryn-orb=1 --cpus "

	fd.set(t, "missing", false)
	require.NoError(t, execErr(d, context.Background(), spawn("dind"), newTailBuffer(1<<16)))
	log := fd.log(t)
	assert.Equal(t, head+"4 --memory 8589934592 --shm-size 1g --tmpfs /tmp:exec,mode=1777,size=4294967296 --add-host host.docker.internal:host-gateway"+
		" -e ORYN_URL -e ORYN_ORB_ID -e ORYN_ORB_TOKEN -e ORYN_NESTED_DOCKER --runtime sysbox-runc --security-opt seccomp=PROFILE oryn-orb:dev orbd run", log[1])
	assert.Equal(t, "ENV http://u orb-x oot_tok nested=1", log[2])
	assert.NotContains(t, strings.Join(log, "\n"), "--cap-drop")

	fd.set(t, "missing", false)
	require.NoError(t, execErr(d, context.Background(), spawn("sys"), newTailBuffer(1<<16)))
	log = fd.log(t)
	assert.Equal(t, head+"2 --memory 4294967296 --shm-size 1g --tmpfs /tmp:exec,mode=1777,size=2147483648 --add-host host.docker.internal:host-gateway --cap-drop NET_RAW --cap-drop NET_ADMIN"+
		" -e ORYN_URL -e ORYN_ORB_ID -e ORYN_ORB_TOKEN --runtime sysbox-runc --security-opt seccomp=PROFILE oryn-orb:dev orbd run", log[1])
	assert.Equal(t, "ENV http://u orb-x oot_tok", log[2])

	fd.set(t, "missing", false)
	require.NoError(t, execErr(d, context.Background(), spawn("small"), newTailBuffer(1<<16)))
	log = fd.log(t)
	assert.Equal(t, head+"2 --memory 4294967296 --shm-size 1g --tmpfs /tmp:exec,mode=1777,size=2147483648 --add-host host.docker.internal:host-gateway --cap-drop NET_RAW --cap-drop NET_ADMIN"+
		" -e ORYN_URL -e ORYN_ORB_ID -e ORYN_ORB_TOKEN --security-opt seccomp=PROFILE oryn-orb:dev orbd run", log[1])

	// 不限资源的类型：不传 --cpus / --memory（docker 缺省即不限），/tmp 不写 size，其余参数不变
	fd.set(t, "missing", false)
	require.NoError(t, execErr(d, context.Background(), spawn("free"), newTailBuffer(1<<16)))
	log = fd.log(t)
	assert.Equal(t, "create --init --name orb-x --hostname orb-x --label oryn-orb=1 --shm-size 1g --tmpfs /tmp:exec,mode=1777 --add-host host.docker.internal:host-gateway --cap-drop NET_RAW --cap-drop NET_ADMIN"+
		" -e ORYN_URL -e ORYN_ORB_ID -e ORYN_ORB_TOKEN --security-opt seccomp=PROFILE oryn-orb:dev orbd run", log[1])

	// 非零内存解析不过（0.5 字节截断后是 0）：spawn 直接报错、不 create，绝不静默变成不限
	fd.set(t, "missing", false)
	err := execErr(d, context.Background(), spawn("bad"), newTailBuffer(1<<16))
	assert.ErrorContains(t, err, "至少为 6m")
	assert.NotContains(t, strings.Join(fd.log(t), "\n"), "create ")
}

// snapshotOptional：快照镜像不存在时退回基础镜像；没有 optional 时报错且不 create。
func TestDockerSpawnSnapshotOptional(t *testing.T) {
	fd := newFakeDocker(t)
	d := NewDocker(config.Docker{Image: "oryn-orb:dev", DefaultType: "small", Types: map[string]config.DockerType{"small": {CPUs: 2, Memory: "4g"}}})
	spawn := func(optional *bool) Job {
		snap := "oryn-snap-9"
		return Job{Op: "spawn", OrbID: "orb-x", Spawn: &apigen.JobSpawnParams{Type: "small", SnapshotID: &snap, SnapshotOptional: optional,
			Env: apigen.JobSpawnEnv{OrynURL: "http://u", OrynOrbID: "orb-x", OrynOrbToken: "oot_tok"}}}
	}
	yes, no := true, false

	fd.set(t, "missing", false)
	out := newTailBuffer(1 << 16)
	require.NoError(t, execErr(d, context.Background(), spawn(&yes), out), out.String())
	log := fd.log(t)
	assert.Equal(t, "image inspect --format {{.Id}} oryn-snap-9", log[1])
	assert.True(t, strings.HasPrefix(log[2], "create "), log[2])
	assert.True(t, strings.HasSuffix(log[2], " oryn-orb:dev orbd run"), "create 用基础镜像: %s", log[2])
	assert.Contains(t, out.String(), "oryn: 快照 oryn-snap-9 不存在，改用基础镜像")

	for _, opt := range []*bool{nil, &no} {
		fd.set(t, "missing", false)
		out = newTailBuffer(1 << 16)
		err := execErr(d, context.Background(), spawn(opt), out)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "oryn-snap-9")
		assert.NotContains(t, strings.Join(fd.log(t), "\n"), "create ")
	}

	fd.set(t, "missing", false)
	fd.image(t, "oryn-snap-9", "sha256:snap", 2000)
	require.NoError(t, execErr(d, context.Background(), spawn(&yes), newTailBuffer(1<<16)))
	assert.True(t, strings.HasSuffix(fd.log(t)[2], " oryn-snap-9 orbd run"), "快照存在时照常使用")
}

// S-P1-1：spawn 结果的 snapshotUsed 由 provider 判定；没请求快照时不给。
func TestDockerSpawnSnapshotUsed(t *testing.T) {
	fd := newFakeDocker(t)
	d := NewDocker(config.Docker{Image: "oryn-orb:dev", DefaultType: "small", Types: map[string]config.DockerType{"small": {CPUs: 2, Memory: "4g"}}})
	yes := true
	spawn := func(snap string) Job {
		p := &apigen.JobSpawnParams{Type: "small", SnapshotOptional: &yes, Env: apigen.JobSpawnEnv{OrynURL: "http://u", OrynOrbID: "orb-x", OrynOrbToken: "oot_tok"}}
		if snap != "" {
			p.SnapshotID = &snap
		}
		return Job{Op: "spawn", OrbID: "orb-x", Spawn: p}
	}
	used := func(t *testing.T, res *apigen.JobResult) bool {
		t.Helper()
		require.NotNil(t, res)
		require.NotNil(t, res.SnapshotUsed)
		return *res.SnapshotUsed
	}

	fd.set(t, "missing", false)
	fd.image(t, "oryn-snap-9", "sha256:snap", 2000)
	res, err := d.Exec(context.Background(), spawn("oryn-snap-9"), newTailBuffer(1<<16))
	require.NoError(t, err)
	assert.True(t, used(t, res), "快照镜像存在 → 用了快照")

	fd.set(t, "missing", false)
	res, err = d.Exec(context.Background(), spawn("oryn-snap-9"), newTailBuffer(1<<16))
	require.NoError(t, err)
	assert.False(t, used(t, res), "快照缺失、optional → 退回基础镜像")

	fd.set(t, "missing", false)
	res, err = d.Exec(context.Background(), spawn(""), newTailBuffer(1<<16))
	require.NoError(t, err)
	assert.Nil(t, res, "没请求快照 → 不给 snapshotUsed")

	// 已有容器（唤醒）：看它创建时所用的镜像。
	for _, c := range []struct {
		state, image string
		want         bool
	}{{"paused", "oryn-snap-9", true}, {"exited", "oryn-orb:dev", false}, {"running", "oryn-snap-1", false}} {
		fd.set(t, c.state, false)
		fd.write(t, "config.image", c.image+"\n")
		res, err = d.Exec(context.Background(), spawn("oryn-snap-9"), newTailBuffer(1<<16))
		require.NoError(t, err)
		assert.Equal(t, c.want, used(t, res), "%s 容器，镜像 %s", c.state, c.image)
		log := fd.log(t)
		assert.Equal(t, "container inspect --format {{.Config.Image}} orb-x", log[len(log)-1])
	}
	fd.set(t, "paused", false)
	res, err = d.Exec(context.Background(), spawn(""), newTailBuffer(1<<16))
	require.NoError(t, err)
	assert.Nil(t, res)
	assert.NotContains(t, strings.Join(fd.log(t), "\n"), "Config.Image", "没请求快照时不多查")
}

// S-P2-6：pids_limit > 0 时所有类型都带 --pids-limit；TLS：orbCaPem 经调用方环境下发，不进 argv / 输出。
func TestDockerSpawnPidsLimitAndCA(t *testing.T) {
	fd := newFakeDocker(t)
	d := NewDocker(config.Docker{Image: "oryn-orb:dev", DefaultType: "small", PidsLimit: 4096, Types: map[string]config.DockerType{
		"small": {CPUs: 2, Memory: "4g"},
		"dind":  {CPUs: 4, Memory: "8g", Runtime: config.SysboxRuntime, NestedDocker: true},
	}})
	pem := "-----BEGIN CERTIFICATE-----\nMIIBsecret\n-----END CERTIFICATE-----\n"
	spawn := func(typ string, ca *string) Job {
		return Job{Op: "spawn", OrbID: "orb-x", Spawn: &apigen.JobSpawnParams{Type: typ, OrbCaPem: ca,
			Env: apigen.JobSpawnEnv{OrynURL: "https://u", OrynOrbID: "orb-x", OrynOrbToken: "oot_tok"}}}
	}
	head := "create --init --name orb-x --hostname orb-x --label oryn-orb=1 --cpus "

	fd.set(t, "missing", false)
	out := newTailBuffer(1 << 16)
	require.NoError(t, execErr(d, context.Background(), spawn("small", &pem), out))
	log := fd.log(t)
	assert.Equal(t, head+"2 --memory 4294967296 --pids-limit 4096 --shm-size 1g --tmpfs /tmp:exec,mode=1777,size=2147483648 --add-host host.docker.internal:host-gateway --cap-drop NET_RAW --cap-drop NET_ADMIN"+
		" -e ORYN_URL -e ORYN_ORB_ID -e ORYN_ORB_TOKEN -e ORYN_ORB_CA_PEM --security-opt seccomp=PROFILE oryn-orb:dev orbd run", log[1])
	b, err := os.ReadFile(filepath.Join(fd.dir, "ca.pem"))
	require.NoError(t, err)
	assert.Equal(t, pem, string(b), "CA 经调用方环境交给 docker CLI")
	assert.NotContains(t, out.String(), "MIIBsecret", "CA 不进 argv / 输出")

	fd.set(t, "missing", false)
	require.NoError(t, execErr(d, context.Background(), spawn("dind", nil), newTailBuffer(1<<16)))
	log = fd.log(t)
	assert.Equal(t, head+"4 --memory 8589934592 --pids-limit 4096 --shm-size 1g --tmpfs /tmp:exec,mode=1777,size=4294967296 --add-host host.docker.internal:host-gateway"+
		" -e ORYN_URL -e ORYN_ORB_ID -e ORYN_ORB_TOKEN -e ORYN_NESTED_DOCKER --runtime sysbox-runc --security-opt seccomp=PROFILE oryn-orb:dev orbd run", log[1])
	_, err = os.Stat(filepath.Join(fd.dir, "ca.pem"))
	assert.ErrorIs(t, err, os.ErrNotExist, "没有 orbCaPem 时不下发 ORYN_ORB_CA_PEM")

	empty := ""
	fd.set(t, "missing", false)
	require.NoError(t, execErr(d, context.Background(), spawn("small", &empty), newTailBuffer(1<<16)))
	assert.NotContains(t, fd.log(t)[1], "ORYN_ORB_CA_PEM", "空 orbCaPem 等同没有")
}

// snapshot 任务的 result.snapshotBytes = max(0, Size(快照) − Size(基础镜像))。
func TestDockerSnapshotBytes(t *testing.T) {
	fd := newFakeDocker(t)
	d := NewDocker(config.Docker{Image: "oryn-orb:dev", DefaultType: "medium"})
	job := Job{Op: "snapshot", OrbID: "orb-x", SnapshotID: "oryn-snap-1"}

	fd.set(t, "running", false)
	fd.image(t, "oryn-orb:dev", "sha256:base", 1000)
	fd.write(t, "commit.size", "1500")
	res, err := d.Exec(context.Background(), job, newTailBuffer(1<<16))
	require.NoError(t, err)
	require.NotNil(t, res)
	require.NotNil(t, res.SnapshotBytes)
	assert.EqualValues(t, 500, *res.SnapshotBytes)
	assert.Contains(t, fd.log(t), commitLine)

	// 已存在（重试）：不再 commit，照样上报大小。
	res, err = d.Exec(context.Background(), job, newTailBuffer(1<<16))
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.EqualValues(t, 500, *res.SnapshotBytes)
	assert.Equal(t, 1, strings.Count(strings.Join(fd.log(t), "\n"), "commit "))

	fd.set(t, "running", false)
	fd.image(t, "oryn-orb:dev", "sha256:base", 1000)
	fd.image(t, "oryn-snap-1", "sha256:snap", 900)
	res, err = d.Exec(context.Background(), job, newTailBuffer(1<<16))
	require.NoError(t, err)
	assert.EqualValues(t, 0, *res.SnapshotBytes, "不会为负")

	fd.set(t, "running", false)
	out := newTailBuffer(1 << 16)
	res, err = d.Exec(context.Background(), job, out)
	require.NoError(t, err, "读不到基础镜像大小不算失败")
	assert.Nil(t, res)
	assert.Contains(t, out.String(), "读取快照大小失败")
}

// Preflight：配置的 runtime 必须在 docker info 里；extra_run_args 的特权写法只警告；runtime 带 --no-kernel-check 只警告（S-P2-6）。
func TestDockerPreflight(t *testing.T) {
	fd := newFakeDocker(t)
	types := map[string]config.DockerType{
		"small": {CPUs: 2, Memory: "4g"},
		"dind":  {CPUs: 4, Memory: "8g", Runtime: config.SysboxRuntime, NestedDocker: true},
	}
	ctx := context.Background()

	fd.set(t, "missing", false)
	fd.write(t, "runtimes", `{"io.containerd.runc.v2":{"path":"runc"},"runc":{"path":"runc","runtimeArgs":null}}`)
	err := NewDocker(config.Docker{Image: "oryn-orb:dev", Types: types}).Preflight(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sysbox-runc")
	assert.Contains(t, err.Error(), "dind")
	assert.Contains(t, err.Error(), "docs/deploy.md")
	assert.Equal(t, []string{"info --format {{json .Runtimes}}"}, fd.log(t))

	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	fd.write(t, "runtimes", `{"runc":{"path":"runc"},"sysbox-runc":{"path":"/usr/bin/sysbox-runc"}}`)
	require.NoError(t, NewDocker(config.Docker{Image: "oryn-orb:dev", Types: types}).Preflight(ctx))
	assert.Empty(t, buf.String())

	// 本机 daemon.json 的写法：sysbox-runc 带 --no-kernel-check → 只警告，照常启动。
	fd.write(t, "runtimes", `{"runc":{"path":"runc"},"sysbox-runc":{"path":"/usr/bin/sysbox-runc","runtimeArgs":["--no-kernel-check"]}}`)
	require.NoError(t, NewDocker(config.Docker{Image: "oryn-orb:dev", Types: types}).Preflight(ctx))
	assert.Contains(t, buf.String(), "level=WARN")
	assert.Contains(t, buf.String(), "--no-kernel-check")
	assert.Contains(t, buf.String(), "runtime=sysbox-runc")
	assert.Contains(t, buf.String(), "types=dind")
	buf.Reset()

	fd.write(t, "runtimes", "not json")
	assert.ErrorContains(t, NewDocker(config.Docker{Image: "oryn-orb:dev", Types: types}).Preflight(ctx), "not json")

	fd.set(t, "missing", false)
	require.NoError(t, NewDocker(config.Docker{Image: "oryn-orb:dev"}).Preflight(ctx))
	_, err = os.Stat(filepath.Join(fd.dir, "log"))
	assert.ErrorIs(t, err, os.ErrNotExist, "没有类型配置 runtime 时不调用 docker info")

	require.NoError(t, NewDocker(config.Docker{Image: "oryn-orb:dev",
		ExtraRunArgs: []string{"--privileged", "-v", "/var/run/docker.sock:/var/run/docker.sock"}}).Preflight(ctx))
	assert.Contains(t, buf.String(), "--privileged")
	assert.Contains(t, buf.String(), "docker.sock")
	buf.Reset()
	require.NoError(t, NewDocker(config.Docker{Image: "oryn-orb:dev", ExtraRunArgs: []string{"--runtime", "runc"}}).Preflight(ctx))
	assert.Empty(t, buf.String())
}

func TestDispatchEnv(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "dispatch.sh")
	require.NoError(t, os.WriteFile(script, []byte("#!/bin/sh\nenv | grep -E '^(ORB_[A-Z_]*|ORYN_ORB_TOKEN|ORYN_URL)=' | sort > \""+dir+"/env\"\nprintf '%s' \"$ORYN_ORB_CA_PEM\" > \""+dir+"/ca\"\necho hello-from-dispatch\n[ \"$ORB_OPERATION\" != delete ]\n"), 0o755))
	d := NewDispatch(script, config.Docker{Image: "oryn-orb:dev", DefaultType: "small"})
	snap := "oryn-snap-2"
	out := newTailBuffer(1024)
	require.NoError(t, execErr(d, context.Background(), Job{Op: "spawn", OrbID: "orb-y", Spawn: &apigen.JobSpawnParams{
		Type: "small", SnapshotID: &snap, Env: apigen.JobSpawnEnv{OrynURL: "http://u", OrynOrbToken: "oot_z"},
	}}, out))
	assert.Contains(t, out.String(), "hello-from-dispatch")
	b, err := os.ReadFile(filepath.Join(dir, "env"))
	require.NoError(t, err)
	assert.Equal(t, strings.Join([]string{
		"ORB_ID=orb-y", "ORB_IMAGE=oryn-orb:dev", "ORB_MUST_EXIST=", "ORB_OPERATION=spawn", "ORB_PAUSE_MODE=", "ORB_SNAPSHOT_ID=oryn-snap-2",
		"ORB_SNAPSHOT_OPTIONAL=0", "ORB_TYPE=small", "ORYN_ORB_TOKEN=oot_z", "ORYN_URL=http://u",
	}, "\n")+"\n", string(b))
	assert.Equal(t, "ref:oryn-orb:dev", d.Info().BaseImageID)
	assert.Empty(t, NewDispatch(script, config.Docker{}).Info().BaseImageID, "没有配置镜像 → 未知")

	optional := true
	res, err := d.Exec(context.Background(), Job{Op: "spawn", OrbID: "orb-y", Spawn: &apigen.JobSpawnParams{
		Type: "small", SnapshotID: &snap, SnapshotOptional: &optional, Env: apigen.JobSpawnEnv{OrynURL: "http://u", OrynOrbToken: "oot_z"},
	}}, out)
	require.NoError(t, err)
	assert.Nil(t, res, "脚本没有打 ORYN_SNAPSHOT_USED 行 → 未知，不上报")
	ca, err := os.ReadFile(filepath.Join(dir, "ca"))
	require.NoError(t, err)
	assert.Empty(t, string(ca), "没有 orbCaPem 时 ORYN_ORB_CA_PEM 为空")
	b, _ = os.ReadFile(filepath.Join(dir, "env"))
	assert.Contains(t, string(b), "ORB_SNAPSHOT_OPTIONAL=1\n")

	pem := "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"
	require.NoError(t, execErr(d, context.Background(), Job{Op: "spawn", OrbID: "orb-y", Spawn: &apigen.JobSpawnParams{
		Type: "small", OrbCaPem: &pem, Env: apigen.JobSpawnEnv{OrynURL: "https://u", OrynOrbToken: "oot_z"},
	}}, out))
	ca, err = os.ReadFile(filepath.Join(dir, "ca"))
	require.NoError(t, err)
	assert.Equal(t, pem, string(ca), "orbCaPem 原样作为 ORYN_ORB_CA_PEM 交给脚本")

	require.NoError(t, execErr(d, context.Background(), Job{Op: "pause", OrbID: "orb-y", PauseMode: "freeze"}, out))
	b, _ = os.ReadFile(filepath.Join(dir, "env"))
	assert.Contains(t, string(b), "ORB_PAUSE_MODE=freeze")
	assert.Error(t, execErr(d, context.Background(), Job{Op: "delete", OrbID: "orb-y"}, out), "non-zero exit = failure")
}

// S-P1-1：dispatch 脚本以 ORYN_SNAPSHOT_USED=1|0 行报告是否用了快照（最后一行为准；没有即未知；只认 spawn）。
func TestDispatchSnapshotUsedMarker(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "dispatch.sh")
	require.NoError(t, os.WriteFile(script, []byte("#!/bin/sh\ncat \""+dir+"/says\"\n"), 0o755))
	d := NewDispatch(script, config.Docker{Image: "oryn-orb:dev"})
	snap := "oryn-snap-2"
	spawn := Job{Op: "spawn", OrbID: "orb-y", Spawn: &apigen.JobSpawnParams{Type: "small", SnapshotID: &snap,
		Env: apigen.JobSpawnEnv{OrynURL: "http://u", OrynOrbToken: "oot_z"}}}
	cases := []struct {
		name string
		says string
		op   string
		want *bool
	}{
		{"used", "starting\nORYN_SNAPSHOT_USED=1\nok\n", "spawn", new(true)},
		{"fell back", "ORYN_SNAPSHOT_USED=0\n", "spawn", new(false)},
		{"last line wins, CRLF and no trailing newline", "ORYN_SNAPSHOT_USED=1\r\nORYN_SNAPSHOT_USED=0", "spawn", new(false)},
		{"no marker = unknown", "started\n", "spawn", nil},
		{"not a whole line", "echo ORYN_SNAPSHOT_USED=1\nORYN_SNAPSHOT_USED=yes\n", "spawn", nil},
		{"overlong line is ignored", strings.Repeat("x", 100) + "ORYN_SNAPSHOT_USED=1\n", "spawn", nil},
		{"only spawn reports", "ORYN_SNAPSHOT_USED=1\n", "pause", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			require.NoError(t, os.WriteFile(filepath.Join(dir, "says"), []byte(c.says), 0o644))
			j := spawn
			j.Op = c.op
			if c.op == "pause" {
				j.PauseMode = "freeze"
			}
			out := newTailBuffer(1 << 16)
			res, err := d.Exec(context.Background(), j, out)
			require.NoError(t, err)
			assert.Equal(t, c.says, out.String(), "输出原样保留")
			if c.want == nil {
				assert.Nil(t, res)
				return
			}
			require.NotNil(t, res)
			require.NotNil(t, res.SnapshotUsed)
			assert.Equal(t, *c.want, *res.SnapshotUsed)
		})
	}
}

func TestParseJob(t *testing.T) {
	j, err := ParseJob(apigen.ProviderJob{ID: "job_1", Op: apigen.Pause, OrbID: "orb-1", Params: map[string]any{"mode": "stop"}})
	require.NoError(t, err)
	assert.Equal(t, "stop", j.PauseMode)
	_, err = ParseJob(apigen.ProviderJob{ID: "job_1", Op: apigen.Pause, OrbID: "orb-1", Params: map[string]any{"mode": "x"}})
	assert.Error(t, err)
	_, err = ParseJob(apigen.ProviderJob{ID: "job_1", Op: apigen.Snapshot, OrbID: "orb-1", Params: map[string]any{}})
	assert.Error(t, err)
	j, err = ParseJob(apigen.ProviderJob{ID: "job_1", Op: apigen.DeleteSnapshot, Params: map[string]any{"snapshotId": "oryn-snap-1"}})
	require.NoError(t, err)
	assert.Equal(t, "oryn-snap-1", j.SnapshotID)

	// M30：set_network 解出 network；取值只有 none / egress，orbId 必填。
	j, err = ParseJob(apigen.ProviderJob{ID: "job_1", Op: apigen.SetNetwork, OrbID: "orb-1", Params: map[string]any{"network": "egress"}})
	require.NoError(t, err)
	assert.Equal(t, Job{ID: "job_1", Op: "set_network", OrbID: "orb-1", Network: "egress"}, j)
	_, err = ParseJob(apigen.ProviderJob{ID: "job_1", Op: apigen.SetNetwork, OrbID: "orb-1", Params: map[string]any{"network": "host"}})
	assert.ErrorContains(t, err, "无效")
	_, err = ParseJob(apigen.ProviderJob{ID: "job_1", Op: apigen.SetNetwork, OrbID: "orb-1", Params: map[string]any{}})
	assert.Error(t, err)
	_, err = ParseJob(apigen.ProviderJob{ID: "job_1", Op: apigen.SetNetwork, Params: map[string]any{"network": "none"}})
	assert.ErrorContains(t, err, "orbId")
}

// CP16：任务超时时整个进程组被终止，且不会因后代进程占着输出管道而挂住 worker。
func TestDispatchTimeoutKillsProcessGroup(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	script := filepath.Join(dir, "dispatch.sh")
	// 子进程继承 stdout 并长时间运行；脚本自己也不退出。
	require.NoError(t, os.WriteFile(script, []byte("#!/bin/sh\nsleep 300 &\necho $! > "+pidFile+"\nwait\n"), 0o755))
	d := NewDispatch(script, config.Docker{})
	d.WaitDelay = 200 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := execErr(d, ctx, Job{Op: "delete", OrbID: "orb-y"}, newTailBuffer(1024))
	assert.Error(t, err)
	assert.Less(t, time.Since(start), 5*time.Second, "超时后应在 WaitDelay 内返回")
	b, rerr := os.ReadFile(pidFile)
	require.NoError(t, rerr)
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	require.Eventually(t, func() bool { return syscall.Kill(pid, 0) != nil }, 5*time.Second, 20*time.Millisecond, "子进程随进程组被终止")
}

// CP16：脚本以 0 退出但留下仍持有输出管道的后台进程（如未重定向输出的 orbd）时，至多 WaitDelay 后按成功返回。
func TestDispatchSuccessWithLingeringChild(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	script := filepath.Join(dir, "dispatch.sh")
	require.NoError(t, os.WriteFile(script, []byte("#!/bin/sh\nsleep 300 &\necho $! > "+pidFile+"\necho spawned\nexit 0\n"), 0o755))
	t.Cleanup(func() {
		if b, err := os.ReadFile(pidFile); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	})
	d := NewDispatch(script, config.Docker{})
	d.WaitDelay = 200 * time.Millisecond
	start := time.Now()
	out := newTailBuffer(1024)
	require.NoError(t, execErr(d, context.Background(), Job{Op: "delete", OrbID: "orb-y"}, out))
	assert.Less(t, time.Since(start), 5*time.Second)
	assert.Contains(t, out.String(), "spawned")
}
