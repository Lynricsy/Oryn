// Package runnerdist 内嵌各平台的 orbd（gzip），由控制面分发给桌面 App 的本机 Agent：所连服务器给的 orbd 永远与它同版本。
// 文件是 dist/orbd-<platform>.gz（`<platform>` 如 linux-x64、darwin-arm64、windows-x64），内容是可执行文件本体的 gzip；
// 构建时由 `make runner-dist` 或发布工作流放进来，仓库里只有 dist/.gitkeep（没有任何平台时列表为空）。
package runnerdist

import (
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"sync"
)

//go:embed all:dist
var dist embed.FS

// Platform 是一个可下载的平台：解压后可执行文件的 SHA-256（小写十六进制）与字节数。
type Platform struct {
	Platform string
	SHA256   string
	Size     int64
}

// Source 是 orbd 的来源。
type Source interface {
	// Platforms 返回可下载的平台（按 Platform 排序）；读取或解压失败的文件不列出。
	Platforms() []Platform
	// Open 返回某平台解压后的字节流；没有该平台 → fs.ErrNotExist。
	Open(platform string) (io.ReadCloser, Platform, error)
}

var platformRe = regexp.MustCompile(`^[a-z0-9]+-[a-z0-9]+$`)

const (
	filePrefix = "orbd-"
	fileSuffix = ".gz"
)

// Embedded 返回内嵌在 orynd 里的 orbd。
func Embedded() Source { return embedded }

var embedded = FromFS(mustSub(dist, "dist"))

func mustSub(fsys fs.FS, dir string) fs.FS {
	sub, err := fs.Sub(fsys, dir)
	if err != nil {
		panic(err)
	}
	return sub
}

// FromFS 返回以 fsys 根目录下 orbd-<platform>.gz 为来源的 Source（测试用；Embedded 也经由它）。
func FromFS(fsys fs.FS) Source {
	s := &fsSource{fsys: fsys, info: map[string]*platformInfo{}}
	entries, _ := fs.ReadDir(fsys, ".")
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, filePrefix) || !strings.HasSuffix(name, fileSuffix) {
			continue
		}
		p := strings.TrimSuffix(strings.TrimPrefix(name, filePrefix), fileSuffix)
		if !platformRe.MatchString(p) {
			continue
		}
		s.names = append(s.names, p)
		s.info[p] = &platformInfo{}
	}
	slices.Sort(s.names)
	return s
}

type fsSource struct {
	fsys  fs.FS
	names []string
	info  map[string]*platformInfo
}

// platformInfo 缓存一个平台的摘要与长度：首次访问时整体解压一遍计算（sync.Once）。
type platformInfo struct {
	once sync.Once
	p    Platform
	err  error
}

func (s *fsSource) stat(platform string) (Platform, error) {
	pi := s.info[platform]
	if pi == nil {
		return Platform{}, fs.ErrNotExist
	}
	pi.once.Do(func() {
		rc, err := s.open(platform)
		if err != nil {
			pi.err = err
			return
		}
		defer rc.Close()
		h := sha256.New()
		n, err := io.Copy(h, rc)
		if err != nil {
			pi.err = fmt.Errorf("runnerdist: 解压 %s: %w", platform, err)
			return
		}
		pi.p = Platform{Platform: platform, SHA256: hex.EncodeToString(h.Sum(nil)), Size: n}
	})
	return pi.p, pi.err
}

func (s *fsSource) Platforms() []Platform {
	out := make([]Platform, 0, len(s.names))
	for _, name := range s.names {
		if p, err := s.stat(name); err == nil {
			out = append(out, p)
		}
	}
	return out
}

func (s *fsSource) Open(platform string) (io.ReadCloser, Platform, error) {
	p, err := s.stat(platform)
	if err != nil {
		return nil, Platform{}, err
	}
	rc, err := s.open(platform)
	if err != nil {
		return nil, Platform{}, err
	}
	return rc, p, nil
}

// open 返回某平台解压后的字节流（关闭时连同底层文件一起关闭）。
func (s *fsSource) open(platform string) (io.ReadCloser, error) {
	f, err := s.fsys.Open(filePrefix + platform + fileSuffix)
	if err != nil {
		return nil, err
	}
	zr, err := gzip.NewReader(f)
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("runnerdist: 解压 %s: %w", platform, err)
	}
	return gzipFile{zr, f}, nil
}

type gzipFile struct {
	*gzip.Reader
	f fs.File
}

func (g gzipFile) Close() error {
	err := g.Reader.Close()
	if ferr := g.f.Close(); err == nil {
		err = ferr
	}
	return err
}
