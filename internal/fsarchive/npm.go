//go:build linux

package fsarchive

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// npm 装的 node_modules 里绝大多数文件原样来自包的 tarball，而 tarball 就在 ~/.npm/_cacache 里、已经随 $HOME 进了归档。
// 这些文件只记「来自哪个 tarball 的哪一项」，导入时从归档里的 tarball 解出并核对 sha256；内容与 tarball 不同的（手改过的、
// 安装脚本生成的）和缓存里找不到 tarball 的照常收全部内容。判断只看内容，不看时间。

// maxNpmFile 是按 tarball 比对的单个文件上限：整个读进内存比对，再大的直接收内容。
const maxNpmFile = 32 << 20

const npmCache = ".npm/_cacache/content-v2/sha512"

type npmTrees struct {
	s      *scan
	names  map[string]bool   // 归档里的 npm 缓存条目
	roots  map[string]bool   // 有 npm 锁文件的 node_modules（绝对路径）
	pkgs   map[string]string // 包目录（绝对路径）→ tarball 的条目名
	bodies map[string]map[string][sha256.Size]byte
}

func newNpmTrees(s *scan) *npmTrees {
	n := &npmTrees{s: s, names: map[string]bool{}, roots: map[string]bool{}, pkgs: map[string]string{}, bodies: map[string]map[string][sha256.Size]byte{}}
	for _, e := range s.entries {
		if e.st.kind() == unix.S_IFREG && strings.HasPrefix(e.name, homeDir+"/"+npmCache+"/") {
			n.names[e.name] = true
		}
	}
	return n
}

// enter 在写 e 之前调用：e 是 npm 装出来的 node_modules 时读它的锁文件（node_modules/.package-lock.json）。
func (n *npmTrees) enter(e entry) {
	if len(n.names) == 0 || path.Base(e.name) != "node_modules" || e.st.kind() != unix.S_IFDIR {
		return
	}
	b, err := os.ReadFile(filepath.Join(e.path, ".package-lock.json"))
	if err != nil {
		return
	}
	var lock struct {
		Packages map[string]struct {
			Integrity string `json:"integrity"`
		} `json:"packages"`
	}
	if json.Unmarshal(b, &lock) != nil {
		return
	}
	clear(n.bodies) // 上一棵树用完了
	n.roots[e.path] = true
	for rel, p := range lock.Packages {
		for sum := range strings.FieldsSeq(p.Integrity) {
			raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(sum, "sha512-"))
			if err != nil || len(raw) != 64 {
				continue
			}
			x := hex.EncodeToString(raw)
			name := homeDir + "/" + npmCache + "/" + x[:2] + "/" + x[2:4] + "/" + x[4:]
			if n.names[name] {
				n.pkgs[filepath.Join(filepath.Dir(e.path), rel)] = name
			}
		}
	}
}

// find 返回文件 p 所属的包的 tarball 条目名与它在包里的路径；不属于任何包时为空。
func (n *npmTrees) find(p string) (tarball, member string) {
	if len(n.pkgs) == 0 {
		return "", ""
	}
	for dir := filepath.Dir(p); len(dir) > len(n.s.req.Home) && !n.roots[dir]; dir = filepath.Dir(dir) {
		if t, ok := n.pkgs[dir]; ok {
			return t, p[len(dir)+1:]
		}
	}
	return "", ""
}

// has 报告 tarball 里的 member 内容是不是 sum。
func (n *npmTrees) has(tarball, member string, sum [sha256.Size]byte) bool {
	m, ok := n.bodies[tarball]
	if !ok {
		m = map[string][sha256.Size]byte{}
		_, rel := splitName(tarball)
		_ = eachMember(filepath.Join(n.s.req.Home, rel), func(name string, body []byte) error {
			m[name] = sha256.Sum256(body)
			return nil
		})
		n.bodies[tarball] = m
	}
	got, ok := m[member]
	return ok && got == sum
}

// eachMember 逐个给出 npm 包 tarball 里的普通文件（去掉第一段目录名，同 npm 解包）。
func eachMember(tarball string, fn func(name string, body []byte) error) error {
	f, err := os.Open(tarball)
	if err != nil {
		return err
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	tr := tar.NewReader(zr)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		_, name, ok := strings.Cut(path.Clean(hdr.Name), "/")
		if !ok || hdr.Typeflag != tar.TypeReg || hdr.Size > maxNpmFile {
			continue
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			return err
		}
		if err := fn(name, body); err != nil {
			return err
		}
	}
}
