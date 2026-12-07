package host

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agy/agyapi"
)

// releaseServer 扮演 manifest 服务与 storage.googleapis.com：客户端的每个请求都被改投到它。
type releaseServer struct {
	manifest releaseManifest
	payload  []byte
	hits     atomic.Int32
}

func (rs *releaseServer) client(t *testing.T) *http.Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rs.hits.Add(1)
		switch r.Host {
		case "manifests.test":
			plat, err := PlatformKey()
			require.NoError(t, err)
			if r.URL.Path != "/m/"+plat+".json" {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(rs.manifest)
		case releaseStorageHost:
			_, _ = w.Write(rs.payload)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	target, _ := url.Parse(srv.URL)
	return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		r = r.Clone(r.Context())
		r.Host = r.URL.Host
		r.URL.Scheme, r.URL.Host = target.Scheme, target.Host
		return http.DefaultTransport.RoundTrip(r)
	})}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func tarGz(t *testing.T, files map[string][]byte) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}))
		_, err := tw.Write(body)
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	return buf.Bytes()
}

func sha512Hex512(b []byte) string {
	s := sha512.Sum512(b)
	return hex.EncodeToString(s[:])
}

func installHost(t *testing.T, rs *releaseServer) *Host {
	return testHost(t, "", Options{HTTPClient: rs.client(t), ManifestURL: "https://manifests.test/m/"})
}

// 安装成功：.tar.gz 里取出 antigravity，校验通过后装成 <dir>/bin/<版本>/agy（0755），记为当前版本；Binary 报托管的路径。
// 同版本再装只更新记录、不再下载。
func TestInstallTarGz(t *testing.T) {
	exe := []byte("#!/bin/sh\necho agy\n")
	payload := tarGz(t, map[string][]byte{"README": []byte("x"), "antigravity": exe})
	rs := &releaseServer{payload: payload, manifest: releaseManifest{Version: "1.5.22",
		URL: "https://storage.googleapis.com/antigravity/cli/1.5.22/agy_linux.tar.gz", SHA512: sha512Hex512(payload)}}
	h := installHost(t, rs)

	b, err := h.Binary()
	require.NoError(t, err)
	assert.Equal(t, agyapi.Binary{MinVersion: MinVersion}, b, "没装时 Path 为空")

	var last [2]int64
	v, err := h.Install(context.Background(), func(done, total int64) { last = [2]int64{done, total} })
	require.NoError(t, err)
	assert.Equal(t, "1.5.22", v)
	assert.Equal(t, int64(len(payload)), last[0], "进度报到全部字节")

	bin := filepath.Join(h.Dir(), "bin", "1.5.22", "agy")
	got, err := os.ReadFile(bin)
	require.NoError(t, err)
	assert.Equal(t, exe, got)
	st, err := os.Stat(bin)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o755), st.Mode().Perm())
	b, err = h.Binary()
	require.NoError(t, err)
	assert.Equal(t, agyapi.Binary{Path: bin, Version: "1.5.22", Verified: true, Managed: true, MinVersion: MinVersion}, b)
	assertNoTemp(t, filepath.Join(h.Dir(), "bin"))

	hits := rs.hits.Load()
	_, err = h.Install(context.Background(), nil)
	require.NoError(t, err)
	assert.Equal(t, hits+1, rs.hits.Load(), "同版本只取 manifest，不再下载")
}

// 不是压缩包时下载的文件本身就是 agy。
func TestInstallRawBinary(t *testing.T) {
	payload := []byte("\x7fELF fake")
	rs := &releaseServer{payload: payload, manifest: releaseManifest{Version: "1.6.0",
		URL: "https://storage.googleapis.com/antigravity/cli/agy", SHA512: sha512Hex512(payload)}}
	h := installHost(t, rs)
	_, err := h.Install(context.Background(), nil)
	require.NoError(t, err)
	b, err := h.Binary()
	require.NoError(t, err)
	assert.False(t, b.Verified, "验证区间外的版本照常可用但标未验证")
	got, err := os.ReadFile(b.Path)
	require.NoError(t, err)
	assert.Equal(t, payload, got)
}

// 校验和不符、manifest 指向别处、压缩包里没有可执行文件：都不装、不留临时文件、不写记录。
func TestInstallRejects(t *testing.T) {
	payload := tarGz(t, map[string][]byte{"antigravity": []byte("agy")})
	for name, tc := range map[string]struct {
		m       releaseManifest
		payload []byte
		want    string
	}{
		"sha512":  {releaseManifest{Version: "1.5.22", URL: "https://storage.googleapis.com/a.tar.gz", SHA512: sha512Hex512([]byte("other"))}, payload, "SHA-512"},
		"host":    {releaseManifest{Version: "1.5.22", URL: "https://evil.example.com/a.tar.gz", SHA512: sha512Hex512(payload)}, payload, "不是 Google"},
		"http":    {releaseManifest{Version: "1.5.22", URL: "http://storage.googleapis.com/a.tar.gz", SHA512: sha512Hex512(payload)}, payload, "不是 Google"},
		"version": {releaseManifest{Version: "../1", URL: "https://storage.googleapis.com/a.tar.gz", SHA512: sha512Hex512(payload)}, payload, "格式不对"},
		"no-exe": {releaseManifest{Version: "1.5.22", URL: "https://storage.googleapis.com/a.tar.gz",
			SHA512: sha512Hex512(tarGz(t, map[string][]byte{"bin/agy": []byte("x")}))}, tarGz(t, map[string][]byte{"bin/agy": []byte("x")}), "没有 antigravity"},
	} {
		t.Run(name, func(t *testing.T) {
			h := installHost(t, &releaseServer{manifest: tc.m, payload: tc.payload})
			_, err := h.Install(context.Background(), nil)
			require.ErrorContains(t, err, tc.want)
			b, err := h.Binary()
			require.NoError(t, err)
			assert.Empty(t, b.Path)
			assertNoTemp(t, filepath.Join(h.Dir(), "bin"))
		})
	}
}

// 同一时刻只允许一次安装；配了 agy_path 时不能安装。
func TestInstallGuards(t *testing.T) {
	h := installHost(t, &releaseServer{})
	h.installMu.Lock()
	_, err := h.Install(context.Background(), nil)
	h.installMu.Unlock()
	assert.ErrorIs(t, err, agyapi.ErrInstallBusy)

	bin, _ := newFakeAgy(t, "")
	h2 := testHost(t, bin, Options{})
	_, err = h2.Install(context.Background(), nil)
	e, ok := agyapi.AsError(err)
	require.True(t, ok)
	assert.Equal(t, "agy_path_configured", e.Code)
}

// 自备的 agy：版本由 `agy --version` 得出并按文件身份缓存。
func TestBinaryCustomPath(t *testing.T) {
	bin, dir := newFakeAgy(t, "")
	h := testHost(t, bin, Options{})
	b, err := h.Binary()
	require.NoError(t, err)
	assert.Equal(t, agyapi.Binary{Path: bin, Version: "1.5.22", Verified: true, MinVersion: MinVersion}, b)
	_, err = h.Binary()
	require.NoError(t, err)
	assert.Equal(t, []string{"--version"}, lines(t, filepath.Join(dir, "calls")), "版本号缓存，不重复运行")

	h2 := testHost(t, filepath.Join(dir, "missing"), Options{})
	_, err = h2.Binary()
	assert.ErrorContains(t, err, "antigravity.agy_path")
}

func TestVersions(t *testing.T) {
	assert.Equal(t, "1.5.22", ParseVersion("Antigravity CLI v1.5.22 (abc)\n"))
	assert.Equal(t, "", ParseVersion("unknown"))
	for _, tc := range []struct {
		a, b string
		want int
	}{{"1.5.22", "1.5.22", 0}, {"1.5.9", "1.5.22", -1}, {"1.10.0", "1.9.9", 1}, {"2.0.0-rc1", "1.99.99", 1}} {
		c, ok := CompareVersions(tc.a, tc.b)
		assert.True(t, ok)
		assert.Equal(t, tc.want, c, "%s vs %s", tc.a, tc.b)
	}
	_, ok := CompareVersions("dev", "1.5.22")
	assert.False(t, ok)
	assert.True(t, Supported("1.5.22"))
	assert.True(t, Supported("1.6.0"))
	assert.False(t, Supported("1.5.21"))
	assert.False(t, Supported("dev"))
	assert.True(t, Verified(VerifiedMin))
	assert.False(t, Verified("1.5.21"))

	none := func(string) bool { return false }
	musl := func(p string) bool { return p == "/lib/libc.musl-x86_64.so.1" }
	for _, tc := range []struct{ goos, goarch, want string }{
		{"linux", "amd64", "linux_amd64"}, {"linux", "arm64", "linux_arm64"}, {"darwin", "arm64", "darwin_arm64"},
	} {
		got, err := platformKey(tc.goos, tc.goarch, none)
		require.NoError(t, err)
		assert.Equal(t, tc.want, got)
	}
	got, err := platformKey("linux", "amd64", musl)
	require.NoError(t, err)
	assert.Equal(t, "linux_amd64_musl", got, "Alpine 的 musl 用户态")
	_, err = platformKey("linux", "386", none)
	assert.Error(t, err)
}

// assertNoTemp 断言目录下没有残留的临时文件。
func assertNoTemp(t *testing.T, dir string) {
	t.Helper()
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && filepath.Ext(p) == ".tmp" {
			t.Errorf("残留临时文件 %s", p)
		}
		return nil
	})
}
