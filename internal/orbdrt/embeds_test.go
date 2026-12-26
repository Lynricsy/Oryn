package orbdrt

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/embedref"
)

func messageLine(t *testing.T, id, role, text string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"type": "message", "id": id,
		"message": map[string]any{"role": role, "content": []map[string]any{{"type": "text", "text": text}}},
	})
	require.NoError(t, err)
	return string(b)
}

func shaHex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// M51：tailer 复制助手消息时为其中的本地媒体做快照并随 entries.append 上报 embeds（line 为该行的下标）；
// user 消息里同样的写法不上报，非媒体与不存在的目标也不上报。快照存进 agent 目录的 blobs/<sha>，blob.fetch 从那里发。
func TestTailerReportsAssistantEmbeds(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	media := t.TempDir()
	png, mp4 := []byte("\x89PNG fake image"), []byte("fake mp4 bytes")
	require.NoError(t, os.WriteFile(filepath.Join(media, "my shot.png"), png, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(media, "clip.mp4"), mp4, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(media, "notes.txt"), []byte("x"), 0o644))

	dir := filepath.Join(rt.home, ".oryn", "threads", thread1)
	require.NoError(t, os.MkdirAll(dir, 0o755))
	lines := []string{
		`{"type":"session","id":"s"}`,
		messageLine(t, "u1", "user", fmt.Sprintf("![u](<%s/my shot.png>)", media)),
		messageLine(t, "a1", "assistant", fmt.Sprintf("看：![a](<%s/my shot.png>)\n\n![v](file://%s/clip.mp4)\n![t](%s/notes.txt) ![m](%s/missing.png) `![c](%s/clip.mp4)`",
			media, media, media, media, media)),
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "S.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644))
	require.NoError(t, rt.reg.add(thread1, dir))
	rt.thread(thread1, dir)
	require.Eventually(t, func() bool { return len(cp.mainLines(thread1)) == 3 }, 10*time.Second, 10*time.Millisecond)

	cp.mu.Lock()
	got := append([]apigen.LinkCtlEntryEmbed(nil), cp.files[thread1]["S.jsonl"].embeds...)
	cp.mu.Unlock()
	want := []apigen.LinkCtlEntryEmbed{
		{Line: 2, Target: media + "/my shot.png", Sha256: shaHex(png), Size: int64(len(png)), Mime: "image/png", Name: new("my shot.png")},
		{Line: 2, Target: "file://" + media + "/clip.mp4", Sha256: shaHex(mp4), Size: int64(len(mp4)), Mime: "video/mp4", Name: new("clip.mp4")},
	}
	assert.Equal(t, want, got)
	for _, e := range want {
		b, err := os.ReadFile(filepath.Join(rt.ompAgentDir(), "blobs", e.Sha256))
		require.NoError(t, err)
		assert.Equal(t, e.Sha256, shaHex(b), "blobs/<sha> 的内容与 sha 一致")
	}
}

// 停止录屏的结果同样上报快照：agent 不必在正文里贴视频，控制面也有一份。
func TestTailerReportsRecording(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	mp4 := []byte("fake recording")
	video := filepath.Join(t.TempDir(), "20261225-101500.mp4")
	require.NoError(t, os.WriteFile(video, mp4, 0o644))

	dir := filepath.Join(rt.home, ".oryn", "threads", thread1)
	require.NoError(t, os.MkdirAll(dir, 0o755))
	lines := []string{
		`{"type":"session","id":"s"}`,
		fmt.Sprintf(`{"type":"message","id":"r1","message":{"role":"toolResult","toolCallId":"c1","toolName":"desktop_record","content":[],"details":{"path":%q},"isError":false}}`, video),
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "S.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644))
	require.NoError(t, rt.reg.add(thread1, dir))
	rt.thread(thread1, dir)
	require.Eventually(t, func() bool { return len(cp.mainLines(thread1)) == 2 }, 10*time.Second, 10*time.Millisecond)

	cp.mu.Lock()
	got := append([]apigen.LinkCtlEntryEmbed(nil), cp.files[thread1]["S.jsonl"].embeds...)
	cp.mu.Unlock()
	assert.Equal(t, []apigen.LinkCtlEntryEmbed{{Line: 1, Target: video, Sha256: shaHex(mp4), Size: int64(len(mp4)), Mime: "video/mp4", Name: new("20261225-101500.mp4")}}, got)
}

// snapTailer 造一个不连控制面的 tailer：线程 agent 的工作目录为 cwd（空串 = 本进程还没启动过 agent）。
func snapTailer(t *testing.T, cwd string) *tailer {
	t.Helper()
	r := &Runtime{home: t.TempDir(), log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	th := &thread{r: r, id: thread1}
	if cwd != "" {
		th.sup = &supervisor{spec: startSpec{cwd: cwd}}
	}
	return newTailer(th)
}

func snapTargets(tl *tailer, targets ...string) map[string]apigen.LinkCtlEntryEmbed {
	out := map[string]apigen.LinkCtlEntryEmbed{}
	for _, e := range tl.snapshots(context.Background(), []lineTargets{{line: 0, targets: targets}}) {
		out[e.Target] = e
	}
	return out
}

func TestSnapshotRejectsUnsuitableTargets(t *testing.T) {
	wd := t.TempDir()
	tl := snapTailer(t, wd)
	write := func(name string, b []byte) string {
		p := filepath.Join(wd, name)
		require.NoError(t, os.WriteFile(p, b, 0o644))
		return p
	}
	ok := write("ok.png", []byte("ok"))
	big := write("big.mp4", nil)
	require.NoError(t, os.Truncate(big, embedref.MaxBytes+1)) // 稀疏文件：超限在打开前就判出
	edge := write("edge.webm", nil)
	require.NoError(t, os.Truncate(edge, embedref.MaxBytes))
	require.NoError(t, mkfifo(t, filepath.Join(wd, "pipe.png"), 0o644))
	require.NoError(t, os.Mkdir(filepath.Join(wd, "dir.png"), 0o755))
	require.NoError(t, os.Symlink(ok, filepath.Join(wd, "link.gif")))

	got := snapTargets(tl, "ok.png", "big.mp4", "edge.webm", "pipe.png", "dir.png", "missing.png", "link.gif", "~/ok.png", "https://e.com/a.png")
	assert.Contains(t, got, "ok.png", "相对路径以工作目录为基准")
	assert.Contains(t, got, "edge.webm", "恰好 100 MiB 可以")
	assert.Contains(t, got, "link.gif", "跟随符号链接")
	assert.Equal(t, "image/gif", got["link.gif"].Mime, "mime 按目标的扩展名")
	for _, bad := range []string{"big.mp4", "pipe.png", "dir.png", "missing.png", "~/ok.png", "https://e.com/a.png"} {
		assert.NotContains(t, got, bad)
	}
	assert.Equal(t, int64(embedref.MaxBytes), got["edge.webm"].Size)
}

// 链接里的路径按 URL 解码一次；文件名本来就含 `%20`、`#` 时按字面找到。
func TestSnapshotDecodesTargetOnce(t *testing.T) {
	wd := t.TempDir()
	for _, name := range []string{"兰音 - MV.mp4", "raw%20name.png", "第1集#2.mp4", "both a.png", "both%20a.png", "100%.png", "图"} {
		require.NoError(t, os.WriteFile(filepath.Join(wd, name), []byte(name), 0o600))
	}
	tl := snapTailer(t, wd)
	got := snapTargets(tl, "兰音%20-%20MV.mp4", "raw%20name.png", "raw%2520name.png", "第1集#2.mp4", "both%20a.png", "100%.png", "图#1.png")
	assert.NotContains(t, got, "图#1.png", "回退的路径不是图片时不存")
	for target, name := range map[string]string{
		"兰音%20-%20MV.mp4": "兰音 - MV.mp4", "raw%20name.png": "raw%20name.png", "raw%2520name.png": "raw%20name.png",
		"第1集#2.mp4": "第1集#2.mp4", "both%20a.png": "both a.png", "100%.png": "100%.png",
	} {
		assert.Equal(t, shaHex([]byte(name)), got[target].Sha256, target)
		assert.Equal(t, &name, got[target].Name, "报上实际读到的文件名")
	}
}

func TestSnapshotLimitsPerLineAndCaches(t *testing.T) {
	wd := t.TempDir()
	tl := snapTailer(t, wd)
	var targets []string
	for i := range embedref.MaxPerLine + 4 {
		name := fmt.Sprintf("f%02d.png", i)
		require.NoError(t, os.WriteFile(filepath.Join(wd, name), []byte(name), 0o644))
		targets = append(targets, name)
	}
	assert.Len(t, snapTargets(tl, targets...), embedref.MaxPerLine)

	// 同一文件版本命中缓存；内容改写后（大小变了）重新快照出新 sha
	p := filepath.Join(wd, "f00.png")
	first := snapTargets(tl, "f00.png")["f00.png"]
	require.NoError(t, os.WriteFile(p, []byte("rewritten content"), 0o644))
	second := snapTargets(tl, "f00.png")["f00.png"]
	assert.Equal(t, shaHex([]byte("f00.png")), first.Sha256)
	assert.Equal(t, shaHex([]byte("rewritten content")), second.Sha256)
	_, err := os.Stat(filepath.Join(tl.t.r.ompAgentDir(), "blobs", first.Sha256))
	assert.NoError(t, err, "旧版本的快照仍在")
}

func TestSnapshotWithoutWorkdirSkipsRelative(t *testing.T) {
	tl := snapTailer(t, "")
	abs := filepath.Join(t.TempDir(), "a.png")
	require.NoError(t, os.WriteFile(abs, []byte("a"), 0o644))
	got := snapTargets(tl, abs, "a.png")
	assert.Contains(t, got, abs, "orb 不限制位置")
	assert.NotContains(t, got, "a.png")
}

// runner 只认线程工作目录之内的文件（展开符号链接后判定）；工作目录未知或不再被服务时一个都不认。
func TestSnapshotRunnerConfinedToWorkdir(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	wd := filepath.Join(root, "repo")
	require.NoError(t, os.MkdirAll(wd, 0o755))
	outside := filepath.Join(t.TempDir(), "out.png")
	require.NoError(t, os.WriteFile(outside, []byte("o"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(wd, "in.png"), []byte("i"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(root, "sibling.png"), []byte("s"), 0o644))
	require.NoError(t, os.Symlink(outside, filepath.Join(wd, "escape.png")))

	tl := snapTailer(t, wd)
	tl.t.r.runner = &runnerState{dirs: []string{root}, wt: &worktreeStore{}}
	got := snapTargets(tl, "in.png", outside, "escape.png", "../sibling.png")
	assert.Contains(t, got, "in.png")
	assert.Len(t, got, 1, "工作目录之外（含经符号链接逃出、同一声明目录下的兄弟目录）不上报")

	tl.t.r.runner = &runnerState{dirs: []string{filepath.Join(root, "other")}, wt: &worktreeStore{}}
	assert.Empty(t, snapTargets(tl, "in.png"), "工作目录已不在服务范围")

	tl = snapTailer(t, "")
	tl.t.r.runner = &runnerState{dirs: []string{root}, wt: &worktreeStore{}}
	assert.Empty(t, snapTargets(tl, filepath.Join(wd, "in.png")), "工作目录未知")
}

// runner 的范围检查与打开之间把路径上的目录换成指向范围外的符号链接：不上报（打开经 openConfined，按目录句柄逐段解析）。
func TestSnapshotRunnerSwapRace(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	wd := filepath.Join(root, "repo")
	dir := filepath.Join(wd, "d")
	out, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "in.png"), []byte("inside"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(out, "in.png"), []byte("OUTSIDE"), 0o644))

	tl := snapTailer(t, wd)
	tl.t.r.runner = &runnerState{dirs: []string{root}, wt: &worktreeStore{}}
	t.Cleanup(func() { confineOpenHook = nil })
	var restore func()
	confineOpenHook = func() {
		require.NoError(t, os.Rename(dir, dir+".orig"))
		require.NoError(t, os.Symlink(out, dir))
		restore = func() {
			require.NoError(t, os.Remove(dir))
			require.NoError(t, os.Rename(dir+".orig", dir))
		}
	}
	got := snapTargets(tl, "d/in.png")
	confineOpenHook = nil
	require.NotNil(t, restore, "runner 的快照须经 openConfined 打开")
	restore()
	assert.Empty(t, got, "换成范围外链接时不上报")

	assert.Contains(t, snapTargets(tl, "d/in.png"), "d/in.png", "不换时照常上报")
}

func TestSnapshotCancelled(t *testing.T) {
	wd := t.TempDir()
	tl := snapTailer(t, wd)
	require.NoError(t, os.WriteFile(filepath.Join(wd, "a.png"), []byte("a"), 0o644))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	assert.Empty(t, tl.snapshots(ctx, []lineTargets{{targets: []string{"a.png"}}}))
}
