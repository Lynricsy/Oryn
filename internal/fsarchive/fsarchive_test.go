//go:build linux

package fsarchive

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func write(t *testing.T, p, body string, mode os.FileMode) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
	require.NoError(t, os.Chmod(p, mode))
}

// serve 跑一个请求，返回应答。
func serve(t *testing.T, req Request, body io.Reader) ([]byte, error) {
	t.Helper()
	line, err := json.Marshal(req)
	require.NoError(t, err)
	if body == nil {
		body = strings.NewReader("")
	}
	var out bytes.Buffer
	err = Serve(t.Context(), io.MultiReader(bytes.NewReader(append(line, '\n')), body), &out)
	return out.Bytes(), err
}

// export 返回扫描报告与 tar。
func export(t *testing.T, req Request) (Report, []byte, error) {
	t.Helper()
	req.Op = "export"
	if req.State == "" {
		req.State = filepath.Join(t.TempDir(), "state")
	}
	out, err := serve(t, req, nil)
	var rep Report
	line, rest, _ := bytes.Cut(out, []byte("\n"))
	if err == nil {
		require.NoError(t, json.Unmarshal(line, &rep))
	}
	return rep, rest, err
}

func restore(t *testing.T, req Request, archive []byte) ImportResult {
	t.Helper()
	req.Op = "import"
	out, err := serve(t, req, bytes.NewReader(archive))
	require.NoError(t, err)
	var res ImportResult
	require.NoError(t, json.Unmarshal(out, &res))
	return res
}

// listing 是一棵树的逐项清单：路径 → 类型、权限、大小、修改时间、内容哈希或链接目标。
func listing(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	require.NoError(t, filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		require.NoError(t, err)
		rel, _ := filepath.Rel(root, p)
		fi, err := os.Lstat(p)
		require.NoError(t, err)
		line := fi.Mode().String() + " " + fi.ModTime().Format(time.RFC3339Nano)
		switch {
		case fi.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(p)
			require.NoError(t, err)
			line += " -> " + target
		case fi.Mode().IsRegular():
			b, err := os.ReadFile(p)
			require.NoError(t, err)
			sum := sha256.Sum256(b)
			line += fmt.Sprintf(" %d %s", len(b), hex.EncodeToString(sum[:]))
		}
		out[rel] = line
		return nil
	}))
	return out
}

func names(t *testing.T, archive []byte) map[string]*tar.Header {
	t.Helper()
	out := map[string]*tar.Header{}
	tr := tar.NewReader(bytes.NewReader(archive))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		require.NoError(t, err)
		out[strings.TrimSuffix(h.Name, "/")] = h
	}
}

// 整个 $HOME 逐项一致地回来：空目录、中文与含换行的文件名、非 UTF-8 文件名、坏链接、权限、硬链接、管道、只读目录；目标上多出来的删掉，
// 不归归档管的两边都不动。
func TestHomeRoundTrip(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	write(t, src+"/workspace/repo/main.go", "package main\n", 0o644)
	write(t, src+"/workspace/repo/.env", "K=1\n", 0o600)
	write(t, src+"/workspace/旁边 的\n文件", "x", 0o755)
	write(t, src+"/workspace/bad-\xff\xfe", "raw", 0o444)
	write(t, src+"/.bashrc", "alias a=b\n", 0o644)
	write(t, src+"/big", strings.Repeat("0123456789abcdef", 1<<17), 0o640)
	require.NoError(t, os.MkdirAll(src+"/empty/nested", 0o700))
	require.NoError(t, os.Symlink("/nowhere/at all", src+"/broken"))
	require.NoError(t, os.Symlink("workspace/repo", src+"/dirlink"))
	require.NoError(t, os.Link(src+"/big", src+"/big-link"))
	require.NoError(t, unix.Mkfifo(src+"/fifo", 0o620))
	write(t, src+"/ro/file", "ro", 0o400)
	require.NoError(t, os.Chmod(src+"/ro", 0o500))
	t.Cleanup(func() { _ = os.Chmod(src+"/ro", 0o700); _ = os.Chmod(dst+"/ro", 0o700) })
	past := time.Unix(1700000000, 123456789)
	require.NoError(t, os.Chtimes(src+"/workspace/repo/main.go", past, past))
	want := listing(t, src)

	write(t, src+"/.oryn/orb-token", "src", 0o600)
	write(t, dst+"/.oryn/orb-token", "dst", 0o600)
	write(t, dst+"/workspace/repo/deleted-by-user.go", "x", 0o644)
	write(t, dst+"/big/was-a-dir", "x", 0o644)
	req := Request{Home: src, Exclude: []string{".oryn"}}
	rep, archive, err := export(t, req)
	require.NoError(t, err)
	assert.Zero(t, rep.IssueCount)
	req.Home = dst
	restore(t, req, archive)

	b, err := os.ReadFile(dst + "/.oryn/orb-token")
	require.NoError(t, err)
	assert.Equal(t, "dst", string(b))
	require.NoError(t, os.RemoveAll(dst+"/.oryn"))
	got := listing(t, dst)
	delete(want, ".")
	delete(got, ".")
	assert.Equal(t, want, got)
	a, err := os.Stat(dst + "/big")
	require.NoError(t, err)
	l, err := os.Stat(dst + "/big-link")
	require.NoError(t, err)
	assert.True(t, os.SameFile(a, l), "硬链接仍是同一个文件")
}

// 只有声明为可以丢弃的缓存才略去；名字像缓存的照收。目标上已有的缓存留着。
func TestCacheDirsSkipped(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	write(t, src+"/repo/target/CACHEDIR.TAG", cacheTag+"\n", 0o644)
	write(t, src+"/repo/target/debug/app", "bin", 0o755)
	write(t, src+"/repo/dist/CACHEDIR.TAG", "not a signature", 0o644)
	write(t, src+"/repo/dist/app", "only copy", 0o755)
	write(t, src+"/repo/node_modules/a/index.js", "patched", 0o644)
	write(t, src+"/.cache/go-build/00/x", "obj", 0o644)
	write(t, src+"/.cache/other/x", "keep", 0o644)
	write(t, dst+"/repo/target/debug/warm", "warm", 0o644)
	_, archive, err := export(t, Request{Home: src})
	require.NoError(t, err)
	got := names(t, archive)
	assert.NotContains(t, got, "home/repo/target")
	assert.NotContains(t, got, "home/.cache/go-build")
	assert.Contains(t, got, "home/repo/dist/app")
	assert.Contains(t, got, "home/repo/node_modules/a/index.js")
	assert.Contains(t, got, "home/.cache/other/x")
	restore(t, Request{Home: dst}, archive)
	assert.FileExists(t, dst+"/repo/target/debug/warm")
}

// 读不了的文件、设备之类放不进归档的内容：一次列全，不给出归档。
func TestIssuesRefuseExport(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root 能读一切")
	}
	src := t.TempDir()
	write(t, src+"/ok", "x", 0o644)
	write(t, src+"/secret", "x", 0o000)
	write(t, src+"/dir/x", "x", 0o644)
	require.NoError(t, os.Chmod(src+"/dir", 0o000))
	t.Cleanup(func() { _ = os.Chmod(src+"/dir", 0o700) })
	rep, archive, err := export(t, Request{Home: src})
	require.NoError(t, err)
	assert.Empty(t, archive)
	assert.Equal(t, 2, rep.IssueCount)
	assert.ElementsMatch(t, []Issue{{src + "/dir", ReasonUnreadable}, {src + "/secret", ReasonUnreadable}}, rep.Issues)
	assert.Positive(t, rep.Bytes)
}

// 开始保存之后的任何变化都查得出：改内容（同样大小、改回修改时间）、新增、删除、改权限；没有变化时为空。
func TestCheckFindsChanges(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, home string){
		"none": nil,
		"rewrite": func(t *testing.T, h string) {
			fi, err := os.Stat(h + "/a")
			require.NoError(t, err)
			write(t, h+"/a", "2", 0o644)
			require.NoError(t, os.Chtimes(h+"/a", fi.ModTime(), fi.ModTime()))
		},
		"add":    func(t *testing.T, h string) { write(t, h+"/d/new", "", 0o644) },
		"delete": func(t *testing.T, h string) { require.NoError(t, os.Remove(h+"/a")) },
		"chmod":  func(t *testing.T, h string) { require.NoError(t, os.Chmod(h+"/a", 0o600)) },
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			write(t, home+"/a", "1", 0o644)
			write(t, home+"/d/b", "1", 0o644)
			req := Request{Home: home, State: filepath.Join(t.TempDir(), "state")}
			_, _, err := export(t, req)
			require.NoError(t, err)
			if change != nil {
				change(t, home)
			}
			req.Op = "check"
			out, err := serve(t, req, nil)
			require.NoError(t, err)
			var rep Report
			require.NoError(t, json.Unmarshal(out, &rep))
			if change == nil {
				assert.Zero(t, rep.IssueCount)
				return
			}
			assert.NotZero(t, rep.IssueCount)
			assert.Equal(t, ReasonChanged, rep.Issues[0].Reason)
		})
	}
}

// 打包途中被改的文件让整份归档作废。
func TestChangeDuringExportAborts(t *testing.T) {
	home := t.TempDir()
	write(t, home+"/a", strings.Repeat("a", 1<<20), 0o644)
	write(t, home+"/z", "1", 0o644)
	s := newScan(Request{Home: home})
	require.NoError(t, s.run(t.Context()))
	write(t, home+"/z", "2", 0o644)
	err := s.write(t.Context(), io.Discard)
	var ie *IssueError
	require.ErrorAs(t, err, &ie)
	assert.Equal(t, Issue{Path: home + "/z", Reason: ReasonChanged}, ie.Issue)
}

// orbd 在保存期间照常运行：它写到一半的临时文件扫到后就改名了，不算内容有变化；名字相近的、别处的都照收。
func TestOrbdTempSkipped(t *testing.T) {
	home := t.TempDir()
	tmps := []string{home + "/.oryn/.orbd-1455343172", home + "/.oryn/desktop/.orbd-7"}
	for _, p := range tmps {
		write(t, p, "half", 0o600)
	}
	kept := []string{".oryn/.orbd-notes", ".oryn/.orbd-1.txt", ".oryn/x.orbd-1", ".orbd-1", "repo/.orbd-1", "repo/.oryn/.orbd-1", ".oryn/.orbd-2/f"}
	for _, p := range kept {
		write(t, home+"/"+p, "mine", 0o644)
	}
	s := newScan(Request{Home: home})
	require.NoError(t, s.run(t.Context()))
	for _, p := range tmps {
		require.NoError(t, os.Remove(p))
	}
	var out bytes.Buffer
	require.NoError(t, s.write(t.Context(), &out))
	got := names(t, out.Bytes())
	for _, p := range kept {
		assert.Contains(t, got, "home/"+p)
	}
}

func npmPackage(t *testing.T, home string, files map[string]string) (integrity string) {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for name, body := range files {
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: "package/" + name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}))
		_, err := io.WriteString(tw, body)
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	require.NoError(t, zw.Close())
	sum := sha512.Sum512(buf.Bytes())
	x := hex.EncodeToString(sum[:])
	write(t, filepath.Join(home, npmCache, x[:2], x[2:4], x[4:]), buf.String(), 0o644)
	return "sha512-" + base64.StdEncoding.EncodeToString(sum[:])
}

// npm 装的依赖：与 tarball 相同的文件不进归档、恢复后逐项一致；手改过的文件进归档，改动仍在；缓存里没有 tarball 的包整个收。
func TestNodeModulesFromTarballs(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	a := npmPackage(t, src, map[string]string{"index.js": "a", "lib/x.js": "x"})
	b := npmPackage(t, src, map[string]string{"index.js": "b"})
	nm := src + "/app/node_modules"
	write(t, nm+"/a/index.js", "a", 0o644)
	write(t, nm+"/a/lib/x.js", "x", 0o755)
	write(t, nm+"/a/node_modules/b/index.js", "b", 0o644)
	write(t, nm+"/b/index.js", "b, patched by hand", 0o644)
	write(t, nm+"/uncached/index.js", "c", 0o644)
	lock := fmt.Sprintf(`{"packages":{"node_modules/a":{"integrity":%q},"node_modules/a/node_modules/b":{"integrity":%q},"node_modules/b":{"integrity":%q},"node_modules/uncached":{"integrity":"sha512-AAAA"}}}`, a, b, b)
	write(t, nm+"/.package-lock.json", lock, 0o644)
	want := listing(t, src)

	_, archive, err := export(t, Request{Home: src})
	require.NoError(t, err)
	got := names(t, archive)
	for name, stored := range map[string]bool{
		"a/index.js": false, "a/lib/x.js": false, "a/node_modules/b/index.js": false, "b/index.js": true, "uncached/index.js": true,
	} {
		assert.Equal(t, stored, got["home/app/node_modules/"+name].Size > 0, name)
	}
	restore(t, Request{Home: dst}, archive)
	assert.Equal(t, want["app/node_modules"], listing(t, dst)["app/node_modules"])
	delete(want, ".")
	res := listing(t, dst)
	delete(res, ".")
	assert.Equal(t, want, res)
}

// 系统文件：与镜像基线相同的不收，其余都收。镜像没变时原样放回；目标镜像在同一位置换了内容时留着新镜像的，副本另存。
func TestSystemFiles(t *testing.T) {
	image := func(root, conf string) {
		write(t, root+"/usr/bin/tool", "tool", 0o755)
		write(t, root+"/etc/app.conf", conf, 0o644)
		write(t, root+"/home/user/.bashrc", "image", 0o644)
		old := time.Unix(1700000000+int64(len(conf)), 0)
		for _, p := range []string{"/usr/bin/tool", "/etc/app.conf"} {
			require.NoError(t, os.Chtimes(root+p, old, old))
		}
		require.NoError(t, os.Chtimes(root+"/usr/bin/tool", time.Unix(1700000000, 0), time.Unix(1700000000, 0)))
		require.NoError(t, WriteBaseline(root, root+"/usr/share/baseline.gz"))
	}
	reqFor := func(root string) Request {
		return Request{Home: root + "/home/user", System: true, Root: root, Baseline: root + "/usr/share/baseline.gz",
			Conflicts: root + "/home/user/.oryn/restored-system", Exclude: []string{".oryn"}}
	}
	src := t.TempDir()
	image(src, "v1")
	write(t, src+"/etc/app.conf", "edited by user", 0o600)
	write(t, src+"/srv/data/db", "rows", 0o640)
	write(t, src+"/opt/wt/file", "worktree", 0o644)
	write(t, src+"/run/pid", "1", 0o644)
	rep, archive, err := export(t, reqFor(src))
	require.NoError(t, err)
	require.Zero(t, rep.IssueCount, "%v", rep.Issues)
	got := names(t, archive)
	assert.NotContains(t, got, "system/usr/bin/tool")
	assert.NotContains(t, got, "system/run/pid")
	assert.NotContains(t, got, "system/home/user/.bashrc")
	assert.Contains(t, got, "system/srv")
	assert.Contains(t, got, "system/srv/data/db")

	same := t.TempDir()
	image(same, "v1")
	res := restore(t, reqFor(same), archive)
	assert.Zero(t, res.Conflicts)
	for _, p := range []string{"/etc/app.conf", "/srv/data/db", "/opt/wt/file"} {
		assert.Equal(t, listing(t, src+p), listing(t, same+p), p)
	}

	newer := t.TempDir()
	image(newer, "v2 with more")
	res = restore(t, reqFor(newer), archive)
	assert.EqualValues(t, 1, res.Conflicts)
	b, err := os.ReadFile(newer + "/etc/app.conf")
	require.NoError(t, err)
	assert.Equal(t, "v2 with more", string(b))
	assert.Equal(t, listing(t, src+"/etc/app.conf"), listing(t, newer+"/home/user/.oryn/restored-system/etc/app.conf"))
	assert.FileExists(t, newer+"/srv/data/db")
}

// 旧镜像没有基线：镜像落盘之后建的、改过的系统文件都收，没动过的不收。
func TestSystemFilesWithoutBaseline(t *testing.T) {
	src := t.TempDir()
	write(t, src+"/usr/lib/big", "image", 0o644)
	write(t, src+"/etc/app.conf", "image", 0o644)
	write(t, src+"/home/user/x", "x", 0o644)
	time.Sleep(20 * time.Millisecond) // ctime 的粒度是内核时钟节拍
	for _, bin := range []string{"orbd", "omp", "oryn"} {
		write(t, src+"/usr/local/bin/"+bin, bin, 0o755)
	}
	time.Sleep(20 * time.Millisecond)
	old := time.Unix(1600000000, 0)
	write(t, src+"/etc/app.conf", "user", 0o644)
	write(t, src+"/srv/db", "rows", 0o644)
	require.NoError(t, os.Chtimes(src+"/etc/app.conf", old, old)) // 改回旧的修改时间也瞒不过
	req := Request{Home: src + "/home/user", System: true, Root: src, Baseline: src + "/none.gz"}
	rep, archive, err := export(t, req)
	require.NoError(t, err)
	require.Zero(t, rep.IssueCount, "%v", rep.Issues)
	got := names(t, archive)
	assert.Contains(t, got, "system/etc/app.conf")
	assert.Contains(t, got, "system/srv/db")
	assert.NotContains(t, got, "system/usr/lib/big")
}

// 没有基线也推不出镜像时刻、Docker 里有卷：分不清或搬不走，不给出归档。
func TestSystemIssues(t *testing.T) {
	root := t.TempDir()
	write(t, root+"/home/user/x", "x", 0o644)
	req := Request{Home: root + "/home/user", System: true, Root: root, Baseline: root + "/baseline.gz"}
	rep, archive, err := export(t, req)
	require.NoError(t, err)
	assert.Empty(t, archive)
	assert.Equal(t, []Issue{{root + "/baseline.gz", ReasonNoBaseline}}, rep.Issues)

	require.NoError(t, WriteBaseline(root, req.Baseline))
	write(t, root+"/var/lib/docker/volumes/metadata.db", "", 0o644)
	rep, _, err = export(t, req)
	require.NoError(t, err)
	assert.Empty(t, rep.Issues, "dockerd 起过、但里面什么都没有")
	write(t, root+"/var/lib/docker/volumes/pg/_data/base", "rows", 0o644)
	rep, _, err = export(t, req)
	require.NoError(t, err)
	assert.Equal(t, []Issue{{root + "/var/lib/docker", ReasonDockerData}}, rep.Issues)
	assert.GreaterOrEqual(t, rep.Bytes, int64(4))
}

// 验收：除文件内容外与真实恢复逐项相同（名字、类型、权限、大小、时间、链接），几乎不占盘；npm 包与依赖同样核对。
func TestImportCheck(t *testing.T) {
	src, full, check := t.TempDir(), t.TempDir(), t.TempDir()
	pkg := npmPackage(t, src, map[string]string{"index.js": "a", "big.js": strings.Repeat("npm!", 1<<18)})
	write(t, src+"/app/node_modules/a/index.js", "a", 0o644)
	write(t, src+"/app/node_modules/a/big.js", strings.Repeat("npm!", 1<<18), 0o755)
	write(t, src+"/app/node_modules/.package-lock.json", fmt.Sprintf(`{"packages":{"node_modules/a":{"integrity":%q}}}`, pkg), 0o644)
	write(t, src+"/data/中文 \n名.db", strings.Repeat("0123456789abcdef", 1<<20), 0o600)
	write(t, src+"/data/small", "x", 0o755)
	write(t, src+"/repo/.git/worktrees/wt/gitdir", src+"/wt/.git\n", 0o644)
	write(t, src+"/wt/.git", "gitdir: "+src+"/repo/.git/worktrees/wt\n", 0o644)
	require.NoError(t, os.Link(src+"/data/small", src+"/hard"))
	require.NoError(t, os.Symlink("/nowhere", src+"/broken"))
	require.NoError(t, os.Mkdir(src+"/empty", 0o700))
	_, archive, err := export(t, Request{Home: src})
	require.NoError(t, err)

	a := restore(t, Request{Home: full}, archive)
	b := restore(t, Request{Home: check, Check: true}, archive)
	assert.Equal(t, a, b)
	strip := regexp.MustCompile(` [0-9a-f]{64}$`)
	want, got := listing(t, full), listing(t, check)
	for _, m := range []map[string]string{want, got} {
		for k, v := range m {
			m[k] = strip.ReplaceAllString(v, "")
		}
		for _, k := range []string{".", "wt/.git", "repo/.git/worktrees/wt/gitdir"} {
			delete(m, k) // 目标的家目录不同：指针已改写
		}
	}
	assert.Equal(t, want, got)
	ptr, err := os.ReadFile(check + "/wt/.git")
	require.NoError(t, err)
	assert.Equal(t, "gitdir: "+check+"/repo/.git/worktrees/wt\n", string(ptr))
	var blocks int64
	require.NoError(t, filepath.WalkDir(check, func(p string, _ os.DirEntry, err error) error {
		require.NoError(t, err)
		var st unix.Stat_t
		require.NoError(t, unix.Lstat(p, &st))
		if st.Mode&unix.S_IFMT == unix.S_IFREG {
			blocks += st.Blocks * 512
		}
		return nil
	}))
	assert.Less(t, blocks, int64(256<<10), "17 MB 的内容没有落盘")
}

// 截断或改过的归档导入必定报错，验收同样：文件内容、npm 包、权限、链接目标。
func TestDamagedArchive(t *testing.T) {
	src := t.TempDir()
	write(t, src+"/a", strings.Repeat("a", 5000), 0o644)
	pkg := npmPackage(t, src, map[string]string{"index.js": "from the package"})
	write(t, src+"/node_modules/p/index.js", "from the package", 0o644)
	write(t, src+"/node_modules/.package-lock.json", fmt.Sprintf(`{"packages":{"node_modules/p":{"integrity":%q}}}`, pkg), 0o644)
	require.NoError(t, os.Symlink("target", src+"/link"))
	_, archive, err := export(t, Request{Home: src})
	require.NoError(t, err)
	flipped := bytes.Clone(archive)
	flipped[bytes.Index(flipped, []byte("aaaaaaaa"))+100] = 'b'
	// edit 重写归档里的一个条目，manifest 不变
	edit := func(name string, change func(h *tar.Header)) []byte {
		var out bytes.Buffer
		tr, tw := tar.NewReader(bytes.NewReader(archive)), tar.NewWriter(&out)
		found := false
		for {
			h, err := tr.Next()
			if err == io.EOF {
				break
			}
			require.NoError(t, err)
			if h.Name == name {
				found = true
				change(h)
			}
			require.NoError(t, tw.WriteHeader(h))
			_, err = io.Copy(tw, tr)
			require.NoError(t, err)
		}
		require.NoError(t, tw.Close())
		require.True(t, found, name)
		return out.Bytes()
	}
	// 去掉 / 只留一部分条目，tar 本身仍然完整
	cut := func(keep func(name string) bool) []byte {
		var out bytes.Buffer
		tr, tw := tar.NewReader(bytes.NewReader(archive)), tar.NewWriter(&out)
		for {
			h, err := tr.Next()
			if err == io.EOF {
				break
			}
			require.NoError(t, err)
			if !keep(h.Name) {
				continue
			}
			require.NoError(t, tw.WriteHeader(h))
			_, err = io.Copy(tw, tr)
			require.NoError(t, err)
		}
		require.NoError(t, tw.Close())
		return out.Bytes()
	}
	for name, body := range map[string][]byte{
		"empty":       nil,
		"no manifest": cut(func(n string) bool { return n != manifestName }),
		"entry lost":  cut(func(n string) bool { return n != "home/link" }),
		"truncated":   archive[:len(archive)/2],
		"flipped":     flipped,
		"mode":        edit("home/a", func(h *tar.Header) { h.Mode = 0o600 }),
		"symlink":     edit("home/link", func(h *tar.Header) { h.Linkname = "elsewhere" }),
		"member":      edit("home/node_modules/p/index.js", func(h *tar.Header) { h.PAXRecords[paxMember] = "other.js" }),
	} {
		for _, check := range []bool{false, true} {
			_, err := serve(t, Request{Op: "import", Home: t.TempDir(), Check: check}, bytes.NewReader(body))
			assert.Error(t, err, "%s check=%v", name, check)
		}
	}
}

// 稀疏文件恢复后内容相同，也仍然稀疏：来源放得下的，恢复时不会因为空洞被写实而放不下。
func TestSparseStaysSparse(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	f, err := os.Create(src + "/disk.img")
	require.NoError(t, err)
	for _, off := range []int64{0, 5<<20 + 123, 40<<20 - 1} { // 开头、不对齐的中间、结尾
		_, err = f.WriteAt([]byte("data"), off)
		require.NoError(t, err)
	}
	require.NoError(t, f.Truncate(64<<20)) // 末尾是空洞
	require.NoError(t, f.Close())
	write(t, src+"/zeros-then-x", strings.Repeat("\x00", 5000)+"x", 0o644)
	write(t, src+"/empty", "", 0o644)
	want := listing(t, src)
	_, archive, err := export(t, Request{Home: src})
	require.NoError(t, err)
	restore(t, Request{Home: dst}, archive)
	got := listing(t, dst)
	delete(want, ".")
	delete(got, ".")
	assert.Equal(t, want, got)
	var st unix.Stat_t
	require.NoError(t, unix.Stat(dst+"/disk.img", &st))
	assert.Less(t, st.Blocks*512, int64(1<<20))
}

// 恢复写完会把落盘的内容读回来核对：盘上的字节、权限或链接与归档不同就失败，不算恢复成功。
func TestImportFindsBadWrites(t *testing.T) {
	src := t.TempDir()
	write(t, src+"/a", strings.Repeat("a", 9000), 0o644)
	require.NoError(t, os.Symlink("x", src+"/l"))
	_, archive, err := export(t, Request{Home: src})
	require.NoError(t, err)
	for name, damage := range map[string]func(dir string) error{
		"none": func(string) error { return nil },
		"content": func(dir string) error {
			fi, err := os.Stat(dir + "/a")
			return errors.Join(err, os.WriteFile(dir+"/a", bytes.Repeat([]byte("b"), 9000), 0o644), os.Chtimes(dir+"/a", fi.ModTime(), fi.ModTime()))
		},
		"mode":    func(dir string) error { return os.Chmod(dir+"/a", 0o600) },
		"link":    func(dir string) error { return errors.Join(os.Remove(dir+"/l"), os.Symlink("y", dir+"/l")) },
		"missing": func(dir string) error { return os.Remove(dir + "/a") },
	} {
		dst := t.TempDir()
		m := &importer{req: Request{Home: dst}, index: map[string]string{}, pending: map[string][]int{}, members: map[int]string{},
			sums: map[string]map[string]string{}, buf: make([]byte, 1<<20)}
		_, err := m.extract(t.Context(), bytes.NewReader(archive))
		require.NoError(t, err)
		require.NoError(t, m.dirMeta())
		require.NoError(t, damage(dst))
		if err := m.verify(t.Context()); name == "none" {
			assert.NoError(t, err)
		} else {
			assert.Error(t, err, name)
		}
	}
}

// 目标的可用空间低于要留的：还没写就拒绝；写的途中发现也停，不留半个文件。
func TestImportKeepsRoom(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	write(t, src+"/big", strings.Repeat("0123456789abcdef", 1<<18), 0o644)
	_, archive, err := export(t, Request{Home: src})
	require.NoError(t, err)

	require.NoError(t, CheckRoom(dst, Need{Bytes: 1, Entries: 1}, 1))
	var f *Failure
	require.ErrorAs(t, CheckRoom(dst, Need{Bytes: 1 << 61}, 0), &f)
	assert.Equal(t, FullSpace, f.Full)
	var st unix.Statfs_t
	require.NoError(t, unix.Statfs(dst, &st))
	if st.Files > 0 { // btrfs 不限 inode 数
		require.ErrorAs(t, CheckRoom(dst, Need{Entries: 1 << 61}, 0), &f)
		assert.Equal(t, FullInodes, f.Full)
	}

	_, err = serve(t, Request{Op: "import", Home: dst, Reserve: 1 << 61}, bytes.NewReader(archive))
	require.ErrorAs(t, err, &f)
	assert.Equal(t, FullSpace, AsFailure(err).Full)
	assert.Equal(t, []string{"."}, slices.Collect(maps.Keys(listing(t, dst))))
}

// 暂停期间别的进程不再写，恢复后接着写。
func TestFreeze(t *testing.T) {
	// 只在自己的 pid 命名空间里试：freeze 会停掉看得见的一切
	if os.Getenv("FSARCHIVE_FREEZE") == "" {
		cmd := exec.Command("sudo", "-n", "unshare", "--pid", "--fork", "--mount-proc", "env", "FSARCHIVE_FREEZE=1", os.Args[0], "-test.run=^TestFreeze$", "-test.v")
		out, err := cmd.CombinedOutput()
		if err != nil && !strings.Contains(string(out), "=== RUN") {
			t.Skipf("没有 sudo / unshare: %s", out)
		}
		require.NoError(t, err, "%s", out)
		return
	}
	f := filepath.Join(t.TempDir(), "log")
	cmd := exec.Command("sh", "-c", "while :; do echo x >> "+f+"; done")
	require.NoError(t, cmd.Start())
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	size := func() int64 {
		fi, err := os.Stat(f)
		if err != nil {
			return 0
		}
		return fi.Size()
	}
	require.Eventually(t, func() bool { return size() > 0 }, 5*time.Second, time.Millisecond)
	freeze(os.Getpid())
	n := size()
	time.Sleep(50 * time.Millisecond)
	assert.Equal(t, n, size())
	thaw(os.Getpid())
	assert.Eventually(t, func() bool { return size() > n }, 5*time.Second, time.Millisecond)
}
