package providerrt

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/link"
)

// M37 S1 技术验证（docs/plan-m37.md 步骤 S1）：同 provider 热换依赖的三条驱动行为——
// running / paused / stopped 三种状态都能拍出完整快照；从快照以另一种类型 spawn 时 CPU / 内存取新类型；
// 磁盘内容（含会话文件）逐字节继承。只跑真机：Docker 门控同 docker_real_test.go，Firecracker 门控同 newFCReal。

// swapRealStates 是快照时来源 orb 的三种状态。
var swapRealStates = []string{"running", "paused", "stopped"}

// swapRealWriteScript 在 orb 里以用户身份写标记文件与会话文件并落盘，输出两者合并后的 sha256 与总字节数。
const swapRealWriteScript = `set -e
head -c 65536 /dev/urandom > "$HOME/swap-marker"
mkdir -p "$HOME/.oryn/threads/x"
for i in $(seq 1 500); do printf '{"type":"message","i":%d}\n' "$i"; done > "$HOME/.oryn/threads/x/s.jsonl"
sync
`

// swapRealDigestScript 输出标记文件与会话文件合并后的 sha256 与总字节数（"<sha> <bytes>"）。
const swapRealDigestScript = `printf '%s %s' "$(cat "$HOME/swap-marker" "$HOME/.oryn/threads/x/s.jsonl" | sha256sum | cut -d' ' -f1)" "$(cat "$HOME/swap-marker" "$HOME/.oryn/threads/x/s.jsonl" | wc -c)"`

// TestSwapRealDocker（V1）在 ORYN_TEST_DOCKER=1 且本机有 oryn-orb:dev 时运行：runc 来源换成另一种 runc 类型与 sysbox 类型，
// sysbox 来源换成 runc 类型（本机 Docker 没登记 sysbox-runc 时只跑 runc ↔ runc）。每种来源分别在三种状态下快照，
// 核对新容器的 NanoCpus / Memory / 运行时取目标类型、标记文件与会话文件的字节与来源一致。
func TestSwapRealDocker(t *testing.T) {
	if os.Getenv("ORYN_TEST_DOCKER") != "1" {
		t.Skip("未设置 ORYN_TEST_DOCKER=1")
	}
	if err := exec.Command("docker", "image", "inspect", "oryn-orb:dev").Run(); err != nil {
		t.Skip("本机没有 oryn-orb:dev 镜像")
	}
	rts, err := exec.Command("docker", "info", "--format", "{{json .Runtimes}}").Output()
	sysbox := err == nil && strings.Contains(string(rts), `"`+config.SysboxRuntime+`"`)
	if !sysbox {
		t.Log("本机 Docker 没有登记 sysbox-runc：只验证 runc ↔ runc")
	}
	// 以常驻脚本替换 orbd（不连控制面），只验证驱动的 docker 命令。
	image := "oryn-orb:driver-swap-" + strings.ToLower(ids.Snapshot()[len("oryn-snap-"):])
	build := exec.Command("docker", "build", "-q", "-t", image, "-")
	build.Stdin = strings.NewReader("FROM oryn-orb:dev\nUSER root\n" +
		"RUN printf '#!/bin/sh\\ntrap \"exit 0\" TERM\\nwhile :; do sleep 1 & wait $!; done\\n' > /usr/local/bin/orbd && chmod 755 /usr/local/bin/orbd\n" +
		"USER user\n")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("构建测试镜像失败: %v\n%s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("docker", "rmi", image).Run() })
	types := map[string]config.DockerType{
		"small": {CPUs: 1, Memory: "1g"},
		"large": {CPUs: 2, Memory: "2g"},
	}
	pairs := map[string][]string{"small": {"large"}}
	if sysbox {
		types["dind"] = config.DockerType{CPUs: 1.5, Memory: "1536m", Runtime: config.SysboxRuntime, NestedDocker: true}
		pairs["small"] = append(pairs["small"], "dind")
		pairs["dind"] = []string{"small"}
	}
	d := NewDocker(config.Docker{Image: image, DefaultType: "small", PidsLimit: 512, Types: types})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	inspect := func(id, format string) string {
		out, err := exec.Command("docker", "container", "inspect", "--format", format, id).Output()
		if err != nil {
			return "missing"
		}
		return strings.TrimSpace(string(out))
	}
	run := func(t *testing.T, j Job) *apigen.JobResult {
		t.Helper()
		out := newTailBuffer(1 << 16)
		res, err := d.Exec(ctx, j, out)
		require.NoError(t, err, out.String())
		t.Logf("%s %s %s → %s\n%s", j.Op, j.PauseMode, j.OrbID, inspect(j.OrbID, "{{.State.Status}}"), out.String())
		return res
	}
	spawn := func(id, typ string, snap *string) Job {
		return Job{Op: "spawn", OrbID: id, Spawn: &apigen.JobSpawnParams{Type: typ, SnapshotID: snap,
			Env: apigen.JobSpawnEnv{OrynURL: "http://127.0.0.1:9", OrynOrbID: id, OrynOrbToken: "oot_swap"}}}
	}
	execUser := func(t *testing.T, id, script string) string {
		t.Helper()
		out, err := exec.Command("docker", "exec", "-u", "1000", id, "sh", "-c", script).CombinedOutput()
		require.NoError(t, err, string(out))
		return strings.TrimSpace(string(out))
	}

	for _, from := range []string{"small", "dind"} {
		targets, ok := pairs[from]
		if !ok {
			continue
		}
		for _, state := range swapRealStates {
			t.Run(from+"/"+state, func(t *testing.T) {
				orbID, snap := ids.Orb(), ids.Snapshot()
				t.Cleanup(func() {
					_ = exec.Command("docker", "rm", "-f", orbID).Run()
					_ = exec.Command("docker", "rmi", snap).Run()
				})
				run(t, spawn(orbID, from, nil))
				require.Equal(t, "running", inspect(orbID, "{{.State.Status}}"))
				execUser(t, orbID, swapRealWriteScript)
				want := execUser(t, orbID, swapRealDigestScript)
				switch state {
				case "paused":
					run(t, Job{Op: "pause", OrbID: orbID, PauseMode: "freeze"})
					require.Equal(t, "paused", inspect(orbID, "{{.State.Status}}"))
				case "stopped":
					run(t, Job{Op: "pause", OrbID: orbID, PauseMode: "stop"})
					require.Equal(t, "exited", inspect(orbID, "{{.State.Status}}"))
				}
				run(t, Job{Op: "snapshot", OrbID: orbID, SnapshotID: snap})
				require.NoError(t, exec.Command("docker", "image", "inspect", snap).Run())

				for _, to := range targets {
					cloneID := ids.Orb()
					t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", cloneID).Run() })
					res := run(t, spawn(cloneID, to, &snap))
					require.NotNil(t, res)
					require.NotNil(t, res.SnapshotUsed)
					assert.True(t, *res.SnapshotUsed, "%s → %s 用上了快照", from, to)
					require.Equal(t, "running", inspect(cloneID, "{{.State.Status}}"))
					typ := types[to]
					mem, err := typ.MemoryBytes()
					require.NoError(t, err)
					assert.Equal(t, strconv.FormatInt(int64(typ.CPUs*1e9), 10)+" "+strconv.FormatInt(mem, 10),
						inspect(cloneID, "{{.HostConfig.NanoCpus}} {{.HostConfig.Memory}}"), "%s → %s 的 CPU / 内存取目标类型", from, to)
					assert.Equal(t, typ.Runtime != "", isSysboxRuntime(inspect(cloneID, "{{.HostConfig.Runtime}}")), "%s → %s 的运行时取目标类型", from, to)
					assert.Equal(t, want, execUser(t, cloneID, swapRealDigestScript), "%s → %s 的标记文件与会话文件字节一致", from, to)
					run(t, Job{Op: "delete", OrbID: cloneID})
				}
				run(t, Job{Op: "delete", OrbID: orbID})
				run(t, Job{Op: "delete_snapshot", SnapshotID: snap})
			})
		}
	}
}

// swapRealLine 是 guest 里 resume 脚本写到串口的探测行。
var swapRealLine = regexp.MustCompile(`SWAPREAL sha=([0-9a-f]{64}) bytes=(\d+) nproc=(\d+) memkb=(\d+)`)

// swapRealProbeScript 把文件摘要与 guest 规格写到串口（console.log）：setup.run 不回传脚本输出。
const swapRealProbeScript = `line="SWAPREAL sha=$(cat "$HOME/swap-marker" "$HOME/.oryn/threads/x/s.jsonl" | sha256sum | cut -d' ' -f1) bytes=$(cat "$HOME/swap-marker" "$HOME/.oryn/threads/x/s.jsonl" | wc -c) nproc=$(nproc) memkb=$(awk '/^MemTotal:/{print $2}' /proc/meminfo)"
echo "$line" | sudo tee /dev/ttyS0 >/dev/null
`

// TestSwapRealFirecracker（V2）前提同 newFCReal：来源以 small（2 vCPU / 1 GiB）起，经 setup 脚本写入标记文件与会话文件，
// 分别在 running / Paused / 已停机三种状态下快照，删掉来源后以 alt（1 vCPU / 2 GiB）从快照 spawn。
// 核对 meta.json 的 CPUs / MemMB、guest 内 nproc 与 MemTotal、文件字节，以及可写盘大小等于快照盘大小（不随类型变）。
func TestSwapRealFirecracker(t *testing.T) {
	ctls := make(chan *link.Ctl, 8)
	r := newFCReal(t, "1g", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/orb/v1/link" {
			http.Error(w, `{"code":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		sess, err := link.Accept(w, req, func(*http.Request, string) error { return nil })
		if err != nil {
			return
		}
		defer sess.Close()
		hctx, cancel := context.WithTimeout(req.Context(), 30*time.Second)
		first, err := sess.AcceptStream(hctx)
		cancel()
		if err != nil || first.Header.T != link.StreamCtl {
			return
		}
		hello := make(chan struct{})
		var once sync.Once
		ctl := link.NewCtl(first, link.CtlHandlers{
			OnNotify: func(_ context.Context, method string, _ json.RawMessage) {
				if method == "hello" {
					once.Do(func() { close(hello) })
				}
			},
		})
		select {
		case <-hello:
		case <-ctl.Done():
			return
		}
		select {
		case ctls <- ctl:
		default:
		}
		<-ctl.Done()
	}))
	d := r.d
	d.Cfg.Types = map[string]config.FirecrackerType{"small": {CPUs: 2, Memory: "1g"}, "alt": {CPUs: 1, Memory: "2g"}}
	alt := d.Cfg.Types["alt"]

	// nextCtl 取最新一条仍连着的 link（已删除 VM 的旧连接跳过）。
	nextCtl := func(t *testing.T) *link.Ctl {
		t.Helper()
		deadline := time.After(2 * time.Minute)
		for {
			select {
			case ctl := <-ctls:
				select {
				case <-ctl.Done():
					continue
				default:
					return ctl
				}
			case <-deadline:
				t.Fatal("2 分钟内 guest orbd 没有建立 link 并发 hello")
				return nil
			}
		}
	}
	setupRun := func(t *testing.T, ctl *link.Ctl, scripts apigen.LinkCtlSetupScripts) {
		t.Helper()
		var res apigen.LinkCtlSetupRunResult
		cctx, cancel := context.WithTimeout(r.ctx, 5*time.Minute)
		defer cancel()
		require.NoError(t, ctl.Call(cctx, "setup.run", apigen.LinkCtlSetupRunParams{
			Env: map[string]string{}, GitHosts: []string{}, OmpHome: []apigen.LinkCtlOmpHomeFile{}, Scripts: scripts,
		}, &res))
		require.True(t, res.Ok, "setup.run 失败")
	}
	// probe 等串口出现探测行并解析（resume 脚本可能转入后台，按 console.log 轮询）。
	probe := func(t *testing.T, orbID string) (sha string, size, nproc, memKB int64) {
		t.Helper()
		var m []string
		require.Eventually(t, func() bool {
			b, err := os.ReadFile(d.consolePath(orbID))
			if err != nil {
				return false
			}
			all := swapRealLine.FindAllStringSubmatch(string(b), -1)
			if len(all) == 0 {
				return false
			}
			m = all[len(all)-1]
			return true
		}, 2*time.Minute, time.Second, "串口没有出现探测行")
		size, _ = strconv.ParseInt(m[2], 10, 64)
		nproc, _ = strconv.ParseInt(m[3], 10, 64)
		memKB, _ = strconv.ParseInt(m[4], 10, 64)
		return m[1], size, nproc, memKB
	}
	fileSize := func(t *testing.T, p string) int64 {
		t.Helper()
		st, err := os.Stat(p)
		require.NoError(t, err)
		return st.Size()
	}

	for _, state := range swapRealStates {
		t.Run(state, func(t *testing.T) {
			orbID, cloneID, snap := ids.Orb(), ids.Orb(), ids.Snapshot()
			t.Cleanup(func() {
				var out bytes.Buffer
				_, _ = d.Exec(context.Background(), Job{Op: "delete", OrbID: cloneID}, &out)
				_, _ = d.Exec(context.Background(), Job{Op: "delete", OrbID: orbID}, &out)
				_, _ = d.Exec(context.Background(), Job{Op: "delete_snapshot", SnapshotID: snap}, &out)
			})
			const token = "oot_fc_swap_real_token"
			r.run(t, r.spawnJob(orbID, token), token)
			write := swapRealWriteScript + swapRealProbeScript
			setupRun(t, nextCtl(t), apigen.LinkCtlSetupScripts{Setup: &write})
			wantSHA, wantBytes, srcProc, _ := probe(t, orbID)
			require.EqualValues(t, 2, srcProc, "来源 guest 的 nproc")

			switch state {
			case "paused":
				r.run(t, Job{Op: "pause", OrbID: orbID, PauseMode: "freeze"}, token)
				require.Equal(t, fcStatePaused, r.state(t, orbID))
			case "stopped":
				r.run(t, Job{Op: "pause", OrbID: orbID, PauseMode: "stop"}, token)
				require.False(t, d.host.Alive(orbID))
			}
			r.run(t, Job{Op: "snapshot", OrbID: orbID, SnapshotID: snap}, token)
			srcDisk := fileSize(t, d.paths.vmDisk(orbID))
			snapDisk := fileSize(t, d.paths.snapDisk(snap))
			assert.Equal(t, srcDisk, snapDisk, "快照盘大小等于来源可写盘")
			// limits.max_vms = 1：删掉来源（快照不随之删除）再起目标。
			r.run(t, Job{Op: "delete", OrbID: orbID}, token)

			spawn := r.spawnJob(cloneID, token)
			spawn.Spawn.Type, spawn.Spawn.SnapshotID = "alt", &snap
			res := r.run(t, spawn, token)
			require.NotNil(t, res)
			require.NotNil(t, res.SnapshotUsed)
			assert.True(t, *res.SnapshotUsed)
			vm, ok, err := d.paths.loadVM(cloneID)
			require.NoError(t, err)
			require.True(t, ok)
			assert.Equal(t, []int{alt.CPUs, alt.MemoryMB()}, []int{vm.CPUs, vm.MemMB}, "meta.json 的规格取目标类型")
			assert.Equal(t, snapDisk, fileSize(t, d.paths.vmDisk(cloneID)), "可写盘大小等于快照盘（磁盘不随类型变）")

			// 目标盘上已有 setup.done：setup 跳过，探测放在 resume 脚本里。
			probeScript := swapRealProbeScript
			setupRun(t, nextCtl(t), apigen.LinkCtlSetupScripts{Resume: &probeScript})
			gotSHA, gotBytes, nproc, memKB := probe(t, cloneID)
			assert.Equal(t, wantSHA, gotSHA, "标记文件与会话文件字节一致")
			assert.Equal(t, wantBytes, gotBytes)
			assert.EqualValues(t, alt.CPUs, nproc, "guest nproc 取目标类型")
			// MemTotal 扣掉内核保留，落在 (0.8, 1] × 类型内存之间。
			assert.Greater(t, memKB, int64(alt.MemoryMB())*1024*8/10, "guest MemTotal 取目标类型")
			assert.LessOrEqual(t, memKB, int64(alt.MemoryMB())*1024)
			r.run(t, Job{Op: "delete", OrbID: cloneID}, token)
		})
	}
}
