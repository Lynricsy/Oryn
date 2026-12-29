package orbdrt

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/orbsock"
	"github.com/Lynricsy/Oryn/internal/sandbox"
)

const libThread = "T-01932f6e-8d1a-7c3b-9f2e-0123456789ab"

func libEntry(path string, data []byte) apigen.LinkCtlLibrarySyncFile {
	sum := sha256.Sum256(data)
	return apigen.LinkCtlLibrarySyncFile{Path: path, Size: int64(len(data)), Sha256: hex.EncodeToString(sum[:])}
}

func librarySync(t *testing.T, cp *fakeCP, files ...apigen.LinkCtlLibrarySyncFile) []string {
	t.Helper()
	var res apigen.LinkCtlLibrarySyncResult
	require.NoError(t, cp.call(t, string(apigen.MethodLibrarySync), apigen.LinkCtlLibrarySyncParams{Files: files}, &res))
	return res.Missing
}

// pushLibrary 以控制面身份开一条同步用的 library 流推送 data，返回协调宿主的应答行。
func pushLibrary(t *testing.T, cp *fakeCP, e apigen.LinkCtlLibrarySyncFile, data []byte) apigen.LinkLibraryReply {
	t.Helper()
	cp.mu.Lock()
	sess := cp.sess
	cp.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, err := sess.Open(ctx, link.StreamHeader{T: link.StreamLibrary, Path: e.Path, Size: e.Size, SHA256: e.Sha256})
	require.NoError(t, err)
	defer st.Close()
	_, err = st.Write(data)
	require.NoError(t, err)
	_ = st.SetReadDeadline(time.Now().Add(10 * time.Second))
	line, err := st.ReadLine(4096)
	require.NoError(t, err)
	var rep apigen.LinkLibraryReply
	require.NoError(t, json.Unmarshal(line, &rep))
	return rep
}

func replyCode(r apigen.LinkLibraryReply) string {
	if r.Code == nil {
		return ""
	}
	return *r.Code
}

// M13 4.3：library.sync 后沙箱 ~/library 与清单一致——清单外的文件、符号链接被删，缺失的经 library 流补齐；
// 内容被改的文件重新列为缺失；从清单移除的文件被清理；~/library/out/ 不受影响；不在清单里的推送被拒。
func TestCoordinatorLibrarySync(t *testing.T) {
	rt, cp, _, _ := startCoordinator(t)
	cp.waitNotif(t, 0, "hello", nil)
	root := filepath.Join(rt.home, "library")

	err := cp.call(t, string(apigen.MethodLibrarySync), apigen.LinkCtlLibrarySyncParams{Files: []apigen.LinkCtlLibrarySyncFile{
		libEntry("~/library/shared/../x", []byte("x")),
	}}, nil)
	assert.Equal(t, link.CodeInvalidParams, ctlCode(err), "%v", err)

	// 清单之外的残留：普通文件、指向外面的符号链接；out/ 里助手写的文件
	stray := filepath.Join(root, "shared", ids.AssistantFile(), "old.txt")
	require.NoError(t, os.MkdirAll(filepath.Dir(stray), 0o755))
	require.NoError(t, os.WriteFile(stray, []byte("old"), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "threads"), 0o755))
	link1 := filepath.Join(root, "threads", "escape")
	require.NoError(t, os.Symlink("/etc", link1))
	keep := filepath.Join(root, "out", "keep.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(keep), 0o755))
	require.NoError(t, os.WriteFile(keep, []byte("mine"), 0o644))

	a, b := []byte("shared bytes"), []byte("# conversation notes\n")
	idA, idB := ids.AssistantFile(), ids.AssistantFile()
	fa := libEntry("~/library/shared/"+idA+"/a.txt", a)
	fb := libEntry("~/library/threads/"+libThread+"/"+idB+"/b.md", b)
	assert.ElementsMatch(t, []string{fa.Path, fb.Path}, librarySync(t, cp, fa, fb))
	_, err = os.Lstat(stray)
	assert.ErrorIs(t, err, os.ErrNotExist, "清单外的文件被删")
	_, err = os.Lstat(filepath.Dir(stray))
	assert.ErrorIs(t, err, os.ErrNotExist, "空目录被删")
	_, err = os.Lstat(link1)
	assert.ErrorIs(t, err, os.ErrNotExist, "符号链接被删")
	got, err := os.ReadFile(keep)
	require.NoError(t, err)
	assert.Equal(t, "mine", string(got), "out/ 不受同步影响")

	// 不在清单里的路径、字节与摘要不符的推送被拒
	other := libEntry("~/library/shared/"+ids.AssistantFile()+"/c.txt", []byte("c"))
	assert.Equal(t, "invalid_path", replyCode(pushLibrary(t, cp, other, []byte("c"))))
	assert.Equal(t, "mismatch", replyCode(pushLibrary(t, cp, fa, []byte("shared BYTES"))))

	assert.True(t, pushLibrary(t, cp, fa, a).Ok)
	assert.True(t, pushLibrary(t, cp, fb, b).Ok)
	pa := filepath.Join(root, "shared", idA, "a.txt")
	pb := filepath.Join(root, "threads", libThread, idB, "b.md")
	got, err = os.ReadFile(pa)
	require.NoError(t, err)
	assert.Equal(t, a, got)
	fi, err := os.Stat(pa)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o444), fi.Mode().Perm(), "同步进来的文件只读")
	got, err = os.ReadFile(pb)
	require.NoError(t, err)
	assert.Equal(t, b, got)
	assert.Empty(t, librarySync(t, cp, fa, fb), "与清单一致")

	// 助手改了同步进来的文件：再次同步时列为缺失（并已删除），重新推送后还原
	require.NoError(t, os.Chmod(pb, 0o644))
	require.NoError(t, os.WriteFile(pb, []byte("tampered"), 0o644))
	assert.Equal(t, []string{fb.Path}, librarySync(t, cp, fa, fb))
	_, err = os.Lstat(pb)
	assert.ErrorIs(t, err, os.ErrNotExist)
	assert.True(t, pushLibrary(t, cp, fb, b).Ok)
	got, err = os.ReadFile(pb)
	require.NoError(t, err)
	assert.Equal(t, b, got)

	// 库里删掉了 a：再次同步时被清理
	assert.Empty(t, librarySync(t, cp, fb))
	_, err = os.Lstat(filepath.Join(root, "shared", idA))
	assert.ErrorIs(t, err, os.ErrNotExist, "已删除的库文件被清理")
	_, err = os.Stat(pb)
	assert.NoError(t, err)
}

// M13 4.3：library.fetch 只服务 ~/library/out/ 下的普通文件（~/…、绝对路径、相对 out/ 的路径都可）；
// `..`、out/ 与 ~/tmp/ 之外、指向外面的符号链接一律拒绝（M19：~/tmp/ 下的生图结果可以取回）。
func TestCoordinatorLibraryFetch(t *testing.T) {
	rt, cp, _, _ := startCoordinator(t)
	cp.waitNotif(t, 0, "hello", nil)
	thread := libThread
	home := filepath.Join(rt.home, ".oryn", "coordinator", "homes", thread)
	root := filepath.Join(home, "library")
	out := filepath.Join(root, "out")
	require.NoError(t, os.MkdirAll(filepath.Join(out, "sub"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(out, "report.md"), []byte("hello"), 0o644))
	tmp := filepath.Join(home, "tmp")
	require.NoError(t, os.MkdirAll(tmp, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(tmp, "x.png"), []byte("hello"), 0o644))
	agentDir := filepath.Join(rt.home, ".omp", "agent")
	require.NoError(t, os.MkdirAll(agentDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(agentDir, "models.yml"), []byte("x"), 0o600))
	require.NoError(t, os.Symlink(filepath.Join(agentDir, "models.yml"), filepath.Join(tmp, "models.yml")))
	shared := filepath.Join(root, "shared", ids.AssistantFile(), "a.txt")
	require.NoError(t, os.MkdirAll(filepath.Dir(shared), 0o755))
	require.NoError(t, os.WriteFile(shared, []byte("secret"), 0o644))
	require.NoError(t, os.Symlink(shared, filepath.Join(out, "evil.txt")))
	outside := filepath.Join(rt.home, "outside.txt")
	require.NoError(t, os.WriteFile(outside, []byte("nope"), 0o644))

	other := filepath.Join(filepath.Dir(home), "T-other", "tmp", "x.png")
	require.NoError(t, os.MkdirAll(filepath.Dir(other), 0o700))
	require.NoError(t, os.WriteFile(other, []byte("other"), 0o600))
	require.NoError(t, os.Symlink(other, filepath.Join(out, "foreign")))
	legacy := filepath.Join(rt.home, "tmp", "x.png")
	require.NoError(t, os.MkdirAll(filepath.Dir(legacy), 0o700))
	require.NoError(t, os.WriteFile(legacy, []byte("old"), 0o600))
	missing := cp.call(t, string(apigen.MethodLibraryFetch), apigen.LinkCtlLibraryFetchParams{ID: "no-thread", Path: "~/tmp/x.png"}, nil)
	require.Equal(t, link.CodeInvalidParams, ctlCode(missing), "未指定对话时不能回到旧目录")
	for i, p := range []string{"~/library/out/report.md", "report.md", filepath.Join(out, "report.md"), "~/tmp/x.png"} {
		id := "f" + string(rune('0'+i))
		var res apigen.LinkCtlLibraryFetchResult
		require.NoError(t, cp.call(t, string(apigen.MethodLibraryFetch), apigen.LinkCtlLibraryFetchParams{ID: id, ThreadID: &thread, Path: p}, &res), p)
		assert.Equal(t, int64(5), res.Size)
		select {
		case st := <-cp.libs:
			assert.Equal(t, id, st.Header.ID)
			assert.Equal(t, int64(5), st.Header.Size)
			b, err := io.ReadAll(st)
			require.NoError(t, err)
			assert.Equal(t, "hello", string(b))
		case <-time.After(10 * time.Second):
			t.Fatal("no library stream")
		}
	}

	for _, tc := range []struct{ path, code string }{
		{"../shared/x", link.CodeInvalidParams},
		{"~/library/out/../shared/a.txt", link.CodeInvalidParams},
		{"~/library/shared/" + filepath.Base(filepath.Dir(shared)) + "/a.txt", link.CodeInvalidParams},
		{outside, link.CodeInvalidParams},
		{other, link.CodeInvalidParams},
		{legacy, link.CodeInvalidParams},
		{"foreign", link.CodeInvalidParams},
		{"evil.txt", link.CodeInvalidParams},
		{"~/library/out/missing.md", "not_found"},
		{"~/library/out/sub", "not_found"},
		{"", link.CodeInvalidParams},
		{"~/tmp/../.omp/agent/models.yml", link.CodeInvalidParams},
		{"~/tmp/models.yml", link.CodeInvalidParams},
		{"~/.omp/agent/models.yml", link.CodeInvalidParams},
	} {
		err := cp.call(t, string(apigen.MethodLibraryFetch), apigen.LinkCtlLibraryFetchParams{ID: "fx", ThreadID: &thread, Path: tc.path}, nil)
		assert.Equal(t, tc.code, ctlCode(err), "%q: %v", tc.path, err)
	}
	select {
	case st := <-cp.libs:
		t.Fatalf("unexpected library stream %+v", st.Header)
	default:
	}
}

// M13 4.6：普通 orbd 上 orbd.sock 的 library.put 转成 ctl library.put；转发期间控制面能经 library.fetch 取回该路径，
// 之前与之后都不能；相对路径与目录被拒；协调宿主之外不接受 library.sync；oryn-library 技能写进 ~/.agents/skills/。
func TestSockLibraryPut(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	cp.waitNotif(t, 0, "hello", nil)
	ctl := cp.ctlNow(t)
	file := filepath.Join(rt.home, "workspace", "report.txt")
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
	content := []byte("quarterly numbers\n")
	require.NoError(t, os.WriteFile(file, content, 0o644))

	type putCall struct {
		params apigen.LinkCtlLibraryPutParams
		data   []byte
		err    error
	}
	puts := make(chan putCall, 4)
	cp.extra = func(method string, params json.RawMessage) (any, bool, error) {
		if method != string(apigen.MethodLibraryPut) {
			return nil, false, nil
		}
		var c putCall
		_ = json.Unmarshal(params, &c.params)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var res apigen.LinkCtlLibraryFetchResult
		if c.err = ctl.Call(ctx, string(apigen.MethodLibraryFetch), apigen.LinkCtlLibraryFetchParams{ID: "put-1", Path: c.params.Path}, &res); c.err == nil {
			st := <-cp.libs
			c.data, c.err = io.ReadAll(st)
		}
		puts <- c
		if c.err != nil {
			return nil, true, c.err
		}
		return apigen.AssistantFile{ID: "afl_X", Name: *c.params.Name, Size: res.Size, Scope: apigen.Shared,
			Source: apigen.AssistantFileSourceOrb, SourceThreadID: &c.params.ThreadID}, true, nil
	}
	sock := orbsock.Path(rt.home)
	waitSock(t, sock)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	err := cp.call(t, string(apigen.MethodLibraryFetch), apigen.LinkCtlLibraryFetchParams{ID: "early", Path: file}, nil)
	assert.Equal(t, "not_found", ctlCode(err), "未在存入的路径不能取回")

	raw, err := orbsock.Call(ctx, sock, orbsock.MethodLibraryPut, apigen.LinkCtlLibraryPutParams{ThreadID: libThread, Path: file, Name: new("r.txt")}, nil)
	require.NoError(t, err)
	var f apigen.AssistantFile
	require.NoError(t, json.Unmarshal(raw, &f))
	assert.Equal(t, "afl_X", f.ID)
	assert.Equal(t, int64(len(content)), f.Size)
	c := <-puts
	require.NoError(t, c.err)
	assert.Equal(t, libThread, c.params.ThreadID)
	assert.Equal(t, file, c.params.Path)
	assert.Equal(t, content, c.data)

	err = cp.call(t, string(apigen.MethodLibraryFetch), apigen.LinkCtlLibraryFetchParams{ID: "late", Path: file}, nil)
	assert.Equal(t, "not_found", ctlCode(err), "存入结束后不能再取回")

	for _, p := range []string{"workspace/report.txt", filepath.Dir(file), filepath.Join(rt.home, "missing")} {
		_, err := orbsock.Call(ctx, sock, orbsock.MethodLibraryPut, apigen.LinkCtlLibraryPutParams{ThreadID: libThread, Path: p}, nil)
		var se *orbsock.Error
		require.ErrorAs(t, err, &se, p)
		assert.Equal(t, orbsock.CodeInvalidParams, se.Code, p)
	}

	err = cp.call(t, string(apigen.MethodLibrarySync), apigen.LinkCtlLibrarySyncParams{Files: []apigen.LinkCtlLibrarySyncFile{}}, nil)
	assert.Equal(t, link.CodeMethodNotFound, ctlCode(err))
	skill, err := os.ReadFile(rt.librarySkillPath())
	require.NoError(t, err)
	assert.Contains(t, string(skill), "oryn library put")
}

// library.sync 被取消时立刻返回、不删任何东西；缓存未命中的摘要计算受每次同步的字节预算约束：超出预算、大小一致的文件
// 推迟校验（不列为缺失、不删除），已算出的摘要留到下一次，后续同步继续校验。
func TestLibrarySyncCancelAndHashBudget(t *testing.T) {
	rt, cp, _, _ := startCoordinator(t)
	cp.waitNotif(t, 0, "hello", nil)
	root := filepath.Join(rt.home, "library")
	data := []byte("0123456789")
	var files []apigen.LinkCtlLibrarySyncFile
	for range 3 {
		id := ids.AssistantFile()
		e := libEntry("~/library/shared/"+id+"/f.txt", data)
		p := filepath.Join(root, "shared", id, "f.txt")
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, data, 0o444))
		files = append(files, e)
	}
	stray := filepath.Join(root, "shared", ids.AssistantFile(), "stray.txt")
	require.NoError(t, os.MkdirAll(filepath.Dir(stray), 0o755))
	require.NoError(t, os.WriteFile(stray, []byte("x"), 0o644))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := rt.librarySync(ctx, apigen.LinkCtlLibrarySyncParams{Files: files})
	assert.Equal(t, "canceled", ctlCode(err), "%v", err)
	assert.FileExists(t, stray, "取消的核对不删东西")

	stamps := func() int {
		rt.lib.mu.Lock()
		defer rt.lib.mu.Unlock()
		return len(rt.lib.stamps)
	}
	old := libraryHashBudget
	libraryHashBudget = int64(len(data)) // 每次同步只够现算一个文件
	t.Cleanup(func() { libraryHashBudget = old })
	assert.Empty(t, librarySync(t, cp, files...), "超出预算的文件推迟校验，不列为缺失")
	assert.NoFileExists(t, stray)
	assert.Equal(t, 1, stamps())
	assert.Empty(t, librarySync(t, cp, files...))
	assert.Equal(t, 2, stamps(), "下一次同步接着校验")
	assert.Empty(t, librarySync(t, cp, files...))
	assert.Equal(t, 3, stamps())
}

// 协调对话共用一个 HOME：一个对话的 omp 只碰得到自己的与共享的，别的对话的文件、转录与提示词都读不到。文件库同步删掉
// 清单外的文件之后，再来的文件照样读得到。
func TestCoordinatorConfinesConversation(t *testing.T) {
	if abi, err := sandbox.Probe(); err != nil || abi < sandbox.MinABI {
		t.Skip("需要 Landlock")
	}
	rt, cp, _, _ := startCoordinator(t)
	const mine, other = "T-mine", "T-other"
	put := func(rel string) string {
		p := filepath.Join(rt.home, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o700))
		require.NoError(t, os.WriteFile(p, []byte("x"), 0o600))
		return p
	}
	var own, others []string
	for id, list := range map[string]*[]string{mine: &own, other: &others} {
		*list = append(*list, put(".oryn/threads/"+id+"/session.jsonl"), put(".oryn/coordinator/prompts/"+id+".md"))
	}
	others = append(others, put("library/threads/"+other+"/afl_00000000000000000000000001/a.txt"), put(".oryn/orb-token"))
	own = append(own, put("library/shared/afl_00000000000000000000000002/b.txt"), put(".omp/agent/config.yml"))
	var privateDirs, foreignDirs []string
	for _, sub := range []string{"library/out", "tmp"} {
		local := put(".oryn/coordinator/homes/" + mine + "/" + sub + "/same")
		foreign := put(".oryn/coordinator/homes/" + other + "/" + sub + "/same")
		shortcut := filepath.Join(filepath.Dir(local), "shortcut")
		require.NoError(t, os.Symlink(foreign, shortcut))
		privateDirs = append(privateDirs, filepath.Dir(local))
		foreignDirs = append(foreignDirs, filepath.Dir(foreign))
		own = append(own, local)
		others = append(others, foreign, shortcut, put(sub+"/legacy"))
	}
	cwdFile := put(".oryn/coordinator/cwd/seen.txt")
	own = append(own, cwdFile)
	stale := put("library/threads/" + mine + "/afl_00000000000000000000000003/old.txt")

	ready, synced, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	later := filepath.Join(rt.home, "library/threads", mine, "afl_00000000000000000000000004/new.txt")
	go func() {
		defer close(done)
		runtime.LockOSThread() // 不解锁：线程随 goroutine 结束
		err := rt.confineCoordinator(mine, filepath.Join(rt.home, ".oryn/threads", mine))
		close(ready)
		if !assert.NoError(t, err) {
			return
		}
		<-synced
		_, err = os.Stat(filepath.Join(rt.home, "library/out/legacy"))
		assert.NoError(t, err, "旧文件保留在原位")
		for i, dir := range privateDirs {
			assert.NoError(t, os.WriteFile(filepath.Join(dir, "new"), []byte("new"), 0o600))
			_, err := os.ReadDir(dir)
			assert.NoError(t, err)
			_, err = os.ReadDir(foreignDirs[i])
			assert.ErrorIs(t, err, os.ErrPermission)
		}
		for _, p := range append(own, later) {
			_, err := os.ReadFile(p)
			assert.NoError(t, err)
		}
		for _, p := range others {
			_, err := os.ReadFile(p)
			assert.ErrorIs(t, err, os.ErrPermission, p)
			assert.ErrorIs(t, os.WriteFile(p, nil, 0o600), os.ErrPermission, p)
		}
		for _, d := range []string{"library/threads", ".oryn/threads", ".oryn/coordinator/prompts"} {
			_, err := os.ReadDir(filepath.Join(rt.home, d))
			assert.ErrorIs(t, err, os.ErrPermission, "列不出有哪些对话")
		}
		assert.ErrorIs(t, os.WriteFile(later, nil, 0o600), os.ErrPermission, "文件库只读")
		assert.ErrorIs(t, os.WriteFile(cwdFile, nil, 0o600), os.ErrPermission, "共用的工作目录只读")
		assert.ErrorIs(t, os.Mkdir(filepath.Join(filepath.Dir(cwdFile), ".omp"), 0o700), os.ErrPermission, "放不进项目配置")
	}()
	<-ready
	librarySync(t, cp, libEntry("~/library/shared/afl_00000000000000000000000002/b.txt", []byte("x")), libEntry("~/library/threads/"+other+"/afl_00000000000000000000000001/a.txt", []byte("x")))
	assert.NoFileExists(t, stale)
	put("library/threads/" + mine + "/afl_00000000000000000000000004/new.txt")
	close(synced)
	<-done
}
