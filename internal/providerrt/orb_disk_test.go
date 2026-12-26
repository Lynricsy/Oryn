package providerrt

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
)

// fakeOrbDocker 是只认 `ps` 与 `container inspect` 的假 docker：ps 输出 ids 文件，inspect 输出 inspect.json；
// 存在 nosuch 文件时 inspect 额外报 "No such container" 并以 1 退出（模拟列出后被删除的容器）。
type fakeOrbDocker struct {
	dir string
	bin string
}

func newFakeOrbDocker(t *testing.T) *fakeOrbDocker {
	t.Helper()
	dir := t.TempDir()
	f := &fakeOrbDocker{dir: dir, bin: filepath.Join(dir, "docker")}
	script := "#!/bin/sh\n" +
		"case \"$1\" in\n" +
		"ps) cat " + filepath.Join(dir, "ids") + " ;;\n" +
		"container) cat " + filepath.Join(dir, "inspect.json") + "\n" +
		"  if [ -e " + filepath.Join(dir, "nosuch") + " ]; then echo 'Error: No such container: gone' >&2; exit 1; fi ;;\n" +
		"*) exit 2 ;;\n" +
		"esac\n"
	require.NoError(t, os.WriteFile(f.bin, []byte(script), 0o755))
	return f
}

type fakeOrbContainer struct {
	id, name, status, finishedAt, runtime, upper string
}

func (f *fakeOrbDocker) set(t *testing.T, cs ...fakeOrbContainer) {
	t.Helper()
	var ids strings.Builder
	out := make([]map[string]any, 0, len(cs))
	for _, c := range cs {
		ids.WriteString(c.id + "\n")
		out = append(out, map[string]any{
			"Id":         c.id,
			"Name":       "/" + c.name,
			"State":      map[string]any{"Status": c.status, "StartedAt": "2026-11-28T08:00:00Z", "FinishedAt": c.finishedAt},
			"HostConfig": map[string]any{"Runtime": c.runtime},
			"GraphDriver": map[string]any{"Name": "overlay2", "Data": map[string]string{
				"LowerDir": "/nonexistent/lower", "MergedDir": "/nonexistent/merged", "UpperDir": c.upper, "WorkDir": "/nonexistent/work",
			}},
		})
	}
	raw, err := json.Marshal(out)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, "ids"), []byte(ids.String()), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, "inspect.json"), raw, 0o600))
}

func writeRandomFile(t *testing.T, path string, n int) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	require.NoError(t, os.WriteFile(path, buf, 0o600))
}

// Docker 驱动自己遍历可写层计物理字节：稀疏文件不虚报、硬链接只计一次、sysbox 数据目录计入（shiftfs 除外）；
// 停机容器在状态不变时复用上次结果，运行中容器每次重扫；列出后被删除的容器不让整次采样失败。
func TestDockerOrbDiskUsageWalksWritableLayers(t *testing.T) {
	fake := newFakeOrbDocker(t)
	root := t.TempDir()
	sysboxRoot := filepath.Join(root, "sysbox")
	upperA := filepath.Join(root, "a", "diff")
	upperB := filepath.Join(root, "b", "diff")
	const idA, idB = "aaaa1111", "bbbb2222"

	writeRandomFile(t, filepath.Join(upperA, "home", "user", "data.bin"), 256<<10)
	require.NoError(t, os.Link(filepath.Join(upperA, "home", "user", "data.bin"), filepath.Join(upperA, "data.link")))
	sparse, err := os.Create(filepath.Join(upperA, "sparse.img"))
	require.NoError(t, err)
	require.NoError(t, sparse.Truncate(1<<30))
	require.NoError(t, sparse.Close())

	writeRandomFile(t, filepath.Join(upperB, "root", "x.bin"), 128<<10)
	writeRandomFile(t, filepath.Join(sysboxRoot, "docker", idB, "overlay2", "inner.bin"), 512<<10)
	writeRandomFile(t, filepath.Join(sysboxRoot, "shiftfs", idB, "rootfs.bin"), 4<<20)

	a := fakeOrbContainer{id: idA, name: "orb-a", status: "running", finishedAt: "0001-01-01T00:00:00Z", runtime: "runc", upper: upperA}
	b := fakeOrbContainer{id: idB, name: "orb-b", status: "exited", finishedAt: "2026-11-28T09:00:00Z", runtime: "sysbox-runc", upper: upperB}
	fake.set(t, a, b)
	clock := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	d := &Docker{Bin: fake.bin, sysboxRoot: sysboxRoot, Now: func() time.Time { return clock }}

	total, byOrb, ok := d.OrbDiskUsage(context.Background())
	require.True(t, ok)
	assert.GreaterOrEqual(t, byOrb["orb-a"], int64(256<<10))
	assert.Less(t, byOrb["orb-a"], int64(512<<10), "硬链接只计一次、稀疏文件按已分配块计")
	assert.GreaterOrEqual(t, byOrb["orb-b"], int64(640<<10), "sysbox 容器应计入可写层与 sysbox 数据目录")
	assert.Less(t, byOrb["orb-b"], int64(4<<20), "shiftfs 下不是数据，不应计入")
	assert.Equal(t, byOrb["orb-a"]+byOrb["orb-b"], total)
	prevA, prevB := byOrb["orb-a"], byOrb["orb-b"]

	// 停机容器状态未变：复用上次结果；运行中容器：重扫
	writeRandomFile(t, filepath.Join(upperA, "more.bin"), 256<<10)
	writeRandomFile(t, filepath.Join(upperB, "root", "y.bin"), 256<<10)
	_, byOrb, ok = d.OrbDiskUsage(context.Background())
	require.True(t, ok)
	assert.GreaterOrEqual(t, byOrb["orb-a"], prevA+256<<10)
	assert.Equal(t, prevB, byOrb["orb-b"])

	// 停机容器再次启停（FinishedAt 变化）：重扫；同时 orb-a 在列出后被删除
	b.finishedAt = "2026-11-28T10:00:00Z"
	fake.set(t, b)
	require.NoError(t, os.WriteFile(filepath.Join(fake.dir, "ids"), []byte(idA+"\n"+idB+"\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(fake.dir, "nosuch"), nil, 0o600))
	total, byOrb, ok = d.OrbDiskUsage(context.Background())
	require.True(t, ok)
	assert.GreaterOrEqual(t, byOrb["orb-b"], prevB+256<<10)
	assert.NotContains(t, byOrb, "orb-a")
	assert.Equal(t, byOrb["orb-b"], total)
	assert.NotContains(t, d.orbDiskCache, idA, "已删除容器的缓存应清理")
}

// fakeClockCtx 的截止时间按假时钟判定：时钟越过 deadline 后 Err 返回 DeadlineExceeded（Done 为 nil，
// 只有逐项检查 Err 的遍历会感知，docker CLI 不受影响）。
type fakeClockCtx struct {
	context.Context
	now      func() time.Time
	deadline time.Time
}

func (c fakeClockCtx) Err() error {
	if c.now().After(c.deadline) {
		return context.DeadlineExceeded
	}
	return nil
}

// 一轮采样的时限不够测完所有过期的运行中容器时：已测的入缓存，被打断的按耗时退避，其余沿用上次测量并照常上报；
// 下一轮从最久没测的容器开始，不会反复重扫同一批而让后面的容器永远测不到。
func TestDockerOrbDiskUsageRotatesWhenSampleBudgetRunsOut(t *testing.T) {
	fake := newFakeOrbDocker(t)
	root := t.TempDir()
	var cs []fakeOrbContainer
	for _, n := range []string{"a", "b", "c"} {
		upper := filepath.Join(root, n)
		writeRandomFile(t, filepath.Join(upper, "f0"), 64<<10)
		cs = append(cs, fakeOrbContainer{id: "id-" + n, name: "orb-" + n, status: "running", runtime: "runc", upper: upper})
	}
	fake.set(t, cs...)
	clock := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	tick := func() time.Time { clock = clock.Add(time.Second); return clock }
	d := &Docker{Bin: fake.bin, sysboxRoot: t.TempDir(), Now: tick}

	_, first, ok := d.OrbDiskUsage(context.Background())
	require.True(t, ok)
	for _, n := range []string{"a", "b", "c"} {
		writeRandomFile(t, filepath.Join(root, n, "f1"), 256<<10)
	}

	// 全部过期；本轮时限只够测完一个（假时钟每读一次走 1s）
	clock = clock.Add(time.Hour)
	_, second, ok := d.OrbDiskUsage(fakeClockCtx{Context: context.Background(), now: func() time.Time { return clock }, deadline: clock.Add(2 * time.Second)})
	require.True(t, ok, "已有旧测量的容器应沿用旧值，本轮照常给出总量")
	assert.Greater(t, second["orb-a"], first["orb-a"], "最久未测的先测")
	assert.Equal(t, first["orb-b"], second["orb-b"])
	assert.Equal(t, first["orb-c"], second["orb-c"])

	// 下一轮不限时：被打断的 b 仍在退避、沿用旧值；c 接着测到；a 刚测过、复用
	_, third, ok := d.OrbDiskUsage(context.Background())
	require.True(t, ok)
	assert.Equal(t, second["orb-a"], third["orb-a"])
	assert.Equal(t, first["orb-b"], third["orb-b"], "被打断的容器应退避，不立刻重扫")
	assert.Greater(t, third["orb-c"], first["orb-c"])
}

// containerd 镜像存储（Docker 29 新装的机器）：inspect 里没有可写层目录，向 containerd 要；同一个容器只问一次。
func TestDockerOrbDiskUsageContainerdStore(t *testing.T) {
	fake := newFakeOrbDocker(t)
	upper := filepath.Join(fake.dir, "76", "fs")
	writeRandomFile(t, filepath.Join(upper, "data.bin"), 256<<10)
	script, err := os.ReadFile(fake.bin)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(fake.bin, []byte(strings.Replace(string(script), "ps)", "info) echo '/run/containerd/containerd.sock moby' ;;\nps)", 1)), 0o755))
	calls := filepath.Join(fake.dir, "calls")
	ctr := filepath.Join(fake.dir, "ctr")
	require.NoError(t, os.WriteFile(ctr, []byte("#!/bin/sh\necho \"$*\" >> "+calls+"\necho 'mount -t overlay overlay /mnt -o index=off,workdir="+fake.dir+"/76/work,upperdir="+upper+",lowerdir=/a/fs:/b/fs'\n"), 0o755))
	d := &Docker{Bin: fake.bin, ctrBin: ctr, sysboxRoot: t.TempDir()}
	for _, status := range []string{"running", "exited"} {
		fake.set(t, fakeOrbContainer{id: "cccc", name: "orb-c", status: status, runtime: "runc"})
		total, byOrb, ok := d.OrbDiskUsage(context.Background())
		require.True(t, ok)
		assert.GreaterOrEqual(t, byOrb["orb-c"], int64(256<<10))
		assert.Equal(t, byOrb["orb-c"], total)
	}
	got, err := os.ReadFile(calls)
	require.NoError(t, err)
	assert.Equal(t, "--address /run/containerd/containerd.sock --namespace moby snapshots mounts /mnt cccc\n", string(got))
}

// 拿不到可写层目录时整次失败，而不是少算后照常上报。
func TestDockerOrbDiskUsageFailsWithoutUpperDir(t *testing.T) {
	fake := newFakeOrbDocker(t)
	fake.set(t, fakeOrbContainer{id: "cccc", name: "orb-c", status: "running", runtime: "runc", upper: ""})
	d := &Docker{Bin: fake.bin, sysboxRoot: t.TempDir()}
	total, byOrb, ok := d.OrbDiskUsage(context.Background())
	assert.False(t, ok)
	assert.Zero(t, total)
	assert.Nil(t, byOrb)
}

// countdownCtx 的 Err 在前 n 次调用返回 nil，之后返回 context.Canceled，用来在遍历进行到一半时取消。
type countdownCtx struct {
	context.Context
	n int
}

func (c *countdownCtx) Err() error {
	if c.n <= 0 {
		return context.Canceled
	}
	c.n--
	return nil
}

// 超宽目录：按批读取，扫描中途取消后立即返回，且没有把整个目录读进内存；不取消时完整统计。
func TestPhysicalTreeBytesWideDirBatchedAndCancellable(t *testing.T) {
	dir := t.TempDir()
	wide := filepath.Join(dir, "wide")
	require.NoError(t, os.Mkdir(wide, 0o700))
	const batch, files = 16, 2000
	for i := range files {
		f, err := os.Create(filepath.Join(wide, strconv.Itoa(i)))
		require.NoError(t, err)
		require.NoError(t, f.Close())
	}

	w := treeWalker{ctx: &countdownCtx{Context: context.Background(), n: 5}, batch: batch, maxDepth: treeWalkMaxDepth}
	require.ErrorIs(t, w.walk(dir), context.Canceled)
	assert.LessOrEqual(t, w.names, 2*batch, "取消前只应读出常数个批次，而不是整个目录")

	w = treeWalker{ctx: context.Background(), batch: batch, maxDepth: treeWalkMaxDepth}
	require.NoError(t, w.walk(dir))
	assert.Equal(t, files+1, w.names)

	_, _, err := physicalTreeBytes(context.Background(), filepath.Join(dir, "missing"))
	require.ErrorIs(t, err, fs.ErrNotExist)
}

// 超过深度上限的子树不再下探（不为每层多占 fd），结果标为 truncated。
func TestPhysicalTreeBytesDepthCap(t *testing.T) {
	dir := t.TempDir()
	deep := dir
	for i := range 10 {
		deep = filepath.Join(deep, "d"+strconv.Itoa(i))
	}
	writeRandomFile(t, filepath.Join(deep, "bottom.bin"), 1<<20)

	w := treeWalker{ctx: context.Background(), batch: treeWalkBatch, maxDepth: 5}
	require.NoError(t, w.walk(dir))
	assert.True(t, w.truncated)
	assert.Less(t, w.total, int64(1<<20), "超出深度的文件不应计入")

	n, truncated, err := physicalTreeBytes(context.Background(), dir)
	require.NoError(t, err)
	assert.False(t, truncated)
	assert.GreaterOrEqual(t, n, int64(1<<20))
}

// 多链接文件按链接数分摊：同一文件的全部链接都在树内时总量等于一份物理占用。
func TestPhysicalTreeBytesHardLinksCountedOnce(t *testing.T) {
	dir := t.TempDir()
	data := filepath.Join(dir, "a", "data.bin")
	writeRandomFile(t, data, 1<<20)
	single, _, err := physicalTreeBytes(context.Background(), dir)
	require.NoError(t, err)
	for i := range 3 {
		require.NoError(t, os.Link(data, filepath.Join(dir, "link"+strconv.Itoa(i))))
	}
	linked, _, err := physicalTreeBytes(context.Background(), dir)
	require.NoError(t, err)
	assert.InDelta(t, single, linked, 8, "4 条链接分摊后应等于一份")
}

func TestFirecrackerOrbDiskUsageSparse(t *testing.T) {
	dir := t.TempDir()
	d := NewFirecracker(config.Firecracker{StateDir: dir}, "http://127.0.0.1:8080")

	// 创建一个稀疏文件（逻辑 1 GiB，但仅写入 1 MiB 物理块），确认统计结果远小于逻辑大小
	require.NoError(t, os.MkdirAll(d.paths.vmDir("orb-fc-1"), 0o700))
	f, err := os.Create(d.paths.vmDisk("orb-fc-1"))
	require.NoError(t, err)
	require.NoError(t, f.Truncate(1<<30))
	buf := make([]byte, 1<<20)
	for i := range buf {
		buf[i] = 0x5a
	}
	_, err = f.WriteAt(buf, 0)
	require.NoError(t, err)
	require.NoError(t, f.Close())

	total, byOrb, ok := d.OrbDiskUsage(context.Background())
	require.True(t, ok)
	assert.Contains(t, byOrb, "orb-fc-1")
	assert.GreaterOrEqual(t, byOrb["orb-fc-1"], int64(1<<20))
	assert.Less(t, byOrb["orb-fc-1"], int64(64<<20), "稀疏盘不应按 1GiB 逻辑大小虚报")
	assert.Equal(t, byOrb["orb-fc-1"], total)
}

func TestProcessOrbDiskUsage(t *testing.T) {
	dir := t.TempDir()
	p := NewProcess(dir, "orbd", config.Docker{})

	h1 := p.HomeDir("orb-p1")
	require.NoError(t, os.MkdirAll(h1, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(h1, "data.bin"), make([]byte, 64*1024), 0o600))

	total, byOrb, ok := p.OrbDiskUsage(context.Background())
	require.True(t, ok)
	assert.GreaterOrEqual(t, byOrb["orb-p1"], int64(64*1024))
	assert.Equal(t, byOrb["orb-p1"], total)
}

func TestProcessOrbDiskUsageRespectsContextCancel(t *testing.T) {
	dir := t.TempDir()
	p := NewProcess(dir, "orbd", config.Docker{})
	h1 := p.HomeDir("orb-p1")
	require.NoError(t, os.MkdirAll(h1, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(h1, "data.bin"), make([]byte, 4096), 0o600))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	total, byOrb, ok := p.OrbDiskUsage(ctx)
	assert.False(t, ok, "ctx 已取消时不应返回截断结果")
	assert.Zero(t, total)
	assert.Nil(t, byOrb)
}

type blockingOrbDiskDriver struct {
	entered   chan struct{}
	unblock   chan struct{}
	inFlight  atomic.Int32
	maxFlight atomic.Int32
	enterOnce sync.Once
}

func (d *blockingOrbDiskDriver) Info() Info {
	return Info{Driver: apigen.Process}
}

func (d *blockingOrbDiskDriver) Exec(context.Context, Job, io.Writer) (*apigen.JobResult, error) {
	return nil, nil
}

func (d *blockingOrbDiskDriver) OrbDiskUsage(ctx context.Context) (int64, map[string]int64, bool) {
	cur := d.inFlight.Add(1)
	defer d.inFlight.Add(-1)
	for {
		prev := d.maxFlight.Load()
		if cur <= prev || d.maxFlight.CompareAndSwap(prev, cur) {
			break
		}
	}
	d.enterOnce.Do(func() { close(d.entered) })
	select {
	case <-d.unblock:
		return 123456, map[string]int64{"orb-slow-1": 123456}, true
	case <-ctx.Done():
		return 0, nil, false
	}
}

// TestRunnerHelloNotBlockedBySlowOrbDiskSizer 证明慢速/阻塞的 OrbDiskSizer 不会延迟首次 hello、
// worker 认领启动或心跳续租，且采样单并发并在完成后随下一次心跳上报快照。
func TestRunnerHelloNotBlockedBySlowOrbDiskSizer(t *testing.T) {
	var (
		mu        sync.Mutex
		hellos    []apigen.ProviderHelloRequest
		claimedCh = make(chan struct{}, 1)
		helloCh   = make(chan struct{}, 16)
		stopSrv   = make(chan struct{})
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/provider/v1/hello":
			var req apigen.ProviderHelloRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			hellos = append(hellos, req)
			mu.Unlock()
			select {
			case helloCh <- struct{}{}:
			default:
			}
			_ = json.NewEncoder(w).Encode(apigen.ProviderHelloResponse{})
		case "/provider/v1/jobs/claim":
			select {
			case claimedCh <- struct{}{}:
			default:
			}
			select {
			case <-r.Context().Done():
			case <-stopSrv:
			}
		case "/provider/v1/bye":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer func() {
		close(stopSrv)
		srv.Close()
	}()

	drv := &blockingOrbDiskDriver{
		entered: make(chan struct{}),
		unblock: make(chan struct{}),
	}
	runner := &Runner{
		URL:               srv.URL,
		Token:             "opv_test",
		Driver:            drv,
		Concurrency:       1,
		HeartbeatInterval: 40 * time.Millisecond,
		OrbDiskInterval:   20 * time.Millisecond,
		ShutdownGrace:     time.Second,
		HTTP:              srv.Client(),
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- runner.Run(ctx) }()

	// 1. 即使 OrbDiskUsage 一直阻塞，首次 hello 与 worker 认领也必须立刻完成
	select {
	case <-helloCh:
	case <-time.After(2 * time.Second):
		t.Fatal("首次 hello 被阻塞的 OrbDiskSizer 卡住")
	}
	select {
	case <-claimedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("worker 认领被阻塞的 OrbDiskSizer 卡住")
	}
	// 后台采样器已启动并正阻塞在 OrbDiskUsage 内
	select {
	case <-drv.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("后台 orb 磁盘采样器未启动")
	}

	// 2. 采样阻塞期间，续租心跳照常发出（不被 helloMu 或磁盘采样阻塞）
	select {
	case <-helloCh:
	case <-time.After(2 * time.Second):
		t.Fatal("心跳续租在磁盘采样阻塞期间未能发出")
	}
	mu.Lock()
	require.GreaterOrEqual(t, len(hellos), 2)
	require.NotNil(t, hellos[0].HostMetrics)
	assert.Nil(t, hellos[0].HostMetrics.OrbDiskBytes, "首次 hello 不应同步等待磁盘采样")
	mu.Unlock()

	// 3. 放行采样后，后续心跳携带缓存快照，且并发度始终 <= 1
	close(drv.unblock)
	eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		last := hellos[len(hellos)-1]
		return last.HostMetrics != nil &&
			last.HostMetrics.OrbDiskBytes != nil &&
			*last.HostMetrics.OrbDiskBytes == 123456 &&
			last.HostMetrics.OrbDiskByOrb["orb-slow-1"] == 123456
	}, "采样完成后心跳应上报缓存的 orb 磁盘快照")
	assert.Equal(t, int32(1), drv.maxFlight.Load(), "后台磁盘采样必须是单并发")

	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("Runner 未在 ctx 取消后及时退出")
	}
}

type toggleOrbDiskDriver struct {
	fail atomic.Bool
}

func (d *toggleOrbDiskDriver) Info() Info {
	return Info{Driver: apigen.Process}
}

func (d *toggleOrbDiskDriver) Exec(context.Context, Job, io.Writer) (*apigen.JobResult, error) {
	return nil, nil
}

func (d *toggleOrbDiskDriver) OrbDiskUsage(context.Context) (int64, map[string]int64, bool) {
	if d.fail.Load() {
		return 0, nil, false
	}
	return 65536, map[string]int64{"orb-exp-1": 65536}, true
}

// TestRunnerOrbDiskSnapshotExpiresOnSustainedFailure 证明磁盘采样成功后若持续失败，
// 超过有限过期窗口后 hello 会省略 orbDiskBytes，不再无限上报陈旧数值。
func TestRunnerOrbDiskSnapshotExpiresOnSustainedFailure(t *testing.T) {
	var (
		mu      sync.Mutex
		lastReq apigen.ProviderHelloRequest
		stopSrv = make(chan struct{})
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/provider/v1/hello":
			var req apigen.ProviderHelloRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			lastReq = req
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(apigen.ProviderHelloResponse{})
		case "/provider/v1/jobs/claim":
			select {
			case <-r.Context().Done():
			case <-stopSrv:
			}
		case "/provider/v1/bye":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer func() {
		close(stopSrv)
		srv.Close()
	}()

	drv := &toggleOrbDiskDriver{}
	runner := &Runner{
		URL:               srv.URL,
		Token:             "opv_test",
		Driver:            drv,
		Concurrency:       1,
		HeartbeatInterval: 20 * time.Millisecond,
		OrbDiskInterval:   25 * time.Millisecond,
		ShutdownGrace:     time.Second,
		HTTP:              srv.Client(),
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- runner.Run(ctx) }()

	// 1. 先看到成功采样后的盘量上报
	eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return lastReq.HostMetrics != nil &&
			lastReq.HostMetrics.OrbDiskBytes != nil &&
			*lastReq.HostMetrics.OrbDiskBytes == 65536
	}, "首次成功采样后心跳应上报 orbDiskBytes")

	// 2. 切为持续失败：超过 3 * OrbDiskInterval（75ms）后，后续心跳必须省略 orbDiskBytes
	drv.fail.Store(true)
	eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return lastReq.HostMetrics != nil &&
			lastReq.HostMetrics.OrbDiskBytes == nil &&
			len(lastReq.HostMetrics.OrbDiskByOrb) == 0
	}, "持续采样失败过期后心跳应省略陈旧的 orbDiskBytes")

	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("Runner 未在 ctx 取消后及时退出")
	}
}
