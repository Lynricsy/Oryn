package host

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/agy/agyapi"
)

// agy 二进制（计划默认 26）：设置页点「安装」时按 Google 的 manifest 下载到 <dir>/bin/<版本>/agy 并校验 SHA-512
// （manifest 地址、平台键、只认 storage.googleapis.com 的 https 地址、.tar.gz 里取 `antigravity` 这一项，都照 Core 的
// antigravity-cli/binary.ts）。不跑它的安装脚本、不自动更新；antigravity.agy_path 可指向自备的。

const (
	// DefaultManifestURL 是 Google 的 agy 发布 manifest 的根：<根>/<平台键>.json → {version, url, sha512}。
	DefaultManifestURL = "https://antigravity-cli-auto-updater-974169037036.us-central1.run.app/manifests"
	// MinVersion 是最低支持的 agy：`agy usage` 子命令从这一版开始。
	MinVersion = "1.5.22"
	// VerifiedMin / VerifiedMax 是验证过的版本区间（含两端）；区间外照常可用，设置页标「未验证」。
	VerifiedMin = "1.5.22"
	VerifiedMax = "1.5.22"

	manifestTimeout = 30 * time.Second
	// downloadStall 是下载多久没收到数据视为卡住（发布包几百 MB，只按静默判定，不设总期限）。
	downloadStall = 120 * time.Second
	// versionTimeout 是 `agy --version` 的期限。
	versionTimeout = 30 * time.Second
	// releaseStorageHost 是 manifest 里下载地址唯一允许的主机。
	releaseStorageHost = "storage.googleapis.com"
)

// versionText 是 manifest 与安装记录里版本号的形状（同时保证它能安全地当目录名）。
var versionText = regexp.MustCompile(`^[0-9][a-zA-Z0-9._-]*$`)

// semver 取文本里第一个 x.y.z。
var semver = regexp.MustCompile(`v?(\d+)\.(\d+)\.(\d+)`)

// ParseVersion 从 `agy --version` 一类的输出里取版本号 x.y.z；没有时为空串。
func ParseVersion(out string) string {
	m := semver.FindStringSubmatch(out)
	if m == nil {
		return ""
	}
	return m[1] + "." + m[2] + "." + m[3]
}

// CompareVersions 比较两个版本号的 x.y.z 部分（-1 / 0 / 1）；任一认不出时 ok 为假。
func CompareVersions(a, b string) (c int, ok bool) {
	ma, mb := semver.FindStringSubmatch(a), semver.FindStringSubmatch(b)
	if ma == nil || mb == nil {
		return 0, false
	}
	for i := 1; i <= 3; i++ {
		x, _ := strconv.Atoi(ma[i])
		y, _ := strconv.Atoi(mb[i])
		if x != y {
			if x < y {
				return -1, true
			}
			return 1, true
		}
	}
	return 0, true
}

// Supported 报告 v 不低于 MinVersion（认不出的版本号不算支持）。
func Supported(v string) bool {
	c, ok := CompareVersions(v, MinVersion)
	return ok && c >= 0
}

// Verified 报告 v 在验证过的区间内。
func Verified(v string) bool {
	lo, ok1 := CompareVersions(v, VerifiedMin)
	hi, ok2 := CompareVersions(v, VerifiedMax)
	return ok1 && ok2 && lo >= 0 && hi <= 0
}

// PlatformKey 返回本机在 Google manifest 里的平台键（linux_amd64、linux_arm64_musl、darwin_arm64 …）。
func PlatformKey() (string, error) { return platformKey(runtime.GOOS, runtime.GOARCH, fileExists) }

func platformKey(goos, goarch string, exists func(string) bool) (string, error) {
	cpu := map[string]string{"amd64": "amd64", "arm64": "arm64"}[goarch]
	if cpu == "" {
		return "", fmt.Errorf("agy 没有 %s/%s 的发布包", goos, goarch)
	}
	switch goos {
	case "darwin", "windows", "android":
		return goos + "_" + cpu, nil
	case "linux":
		loader := map[string]string{"amd64": "/lib/libc.musl-x86_64.so.1", "arm64": "/lib/libc.musl-aarch64.so.1"}[cpu]
		if exists(loader) {
			return "linux_" + cpu + "_musl", nil
		}
		return "linux_" + cpu, nil
	}
	return "", fmt.Errorf("agy 没有 %s/%s 的发布包", goos, goarch)
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// installRecord 是 <dir>/bin/install.json：当前托管版本。
type installRecord struct {
	Version     string `json:"version"`
	InstalledAt int64  `json:"installedAt"`
}

// versionEntry 缓存一个自备 agy 的 `--version` 结果（按路径、大小与修改时间失效）。
type versionEntry struct {
	size    int64
	mtime   time.Time
	version string
}

// Binary 返回当前可用的 agy：配了 antigravity.agy_path 就用它（版本由 `agy --version` 得出），否则用 <dir>/bin 下
// 托管的版本；都没有时 Path 为空、err 为 nil。Install 字段由上层填。
func (h *Host) Binary() (agyapi.Binary, error) {
	b := agyapi.Binary{MinVersion: MinVersion}
	if p := h.cfg.AgyPath; p != "" {
		st, err := os.Stat(p)
		if err != nil {
			return b, fmt.Errorf("antigravity.agy_path：%w", err)
		}
		b.Path = p
		v, err := h.customVersion(p, st)
		b.Version, b.Verified = v, Verified(v)
		return b, err
	}
	rec, err := h.readRecord()
	if err != nil || rec == nil {
		return b, err
	}
	bin := filepath.Join(h.binDir(), rec.Version, "agy")
	if !fileExists(bin) {
		return b, nil
	}
	b.Path, b.Version, b.Verified, b.Managed = bin, rec.Version, Verified(rec.Version), true
	return b, nil
}

// customVersion 运行 `agy --version`（与其它 agy 进程同一沙箱）取版本号，结果按文件身份缓存。
func (h *Host) customVersion(p string, st os.FileInfo) (string, error) {
	h.verMu.Lock()
	e, ok := h.verCache[p]
	h.verMu.Unlock()
	if ok && e.size == st.Size() && e.mtime.Equal(st.ModTime()) {
		return e.version, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), versionTimeout)
	defer cancel()
	out, err := h.run(ctx, p, "--version")
	if err != nil {
		return "", fmt.Errorf("agy --version：%v：%s", err, clip(lastLine(string(out)), 400))
	}
	v := ParseVersion(string(out))
	if v == "" {
		return "", fmt.Errorf("agy --version 的输出里没有版本号：%s", clip(lastLine(string(out)), 400))
	}
	h.verMu.Lock()
	h.verCache[p] = versionEntry{size: st.Size(), mtime: st.ModTime(), version: v}
	h.verMu.Unlock()
	return v, nil
}

func (h *Host) readRecord() (*installRecord, error) {
	b, err := os.ReadFile(filepath.Join(h.binDir(), "install.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("antigravity: %w", err)
	}
	var r installRecord
	if json.Unmarshal(b, &r) != nil || !versionText.MatchString(r.Version) {
		return nil, errors.New("antigravity: bin/install.json 已损坏，请重新安装 agy")
	}
	return &r, nil
}

// releaseManifest 是 Google 的 manifest。
type releaseManifest struct {
	Version string `json:"version"`
	URL     string `json:"url"`
	SHA512  string `json:"sha512"`
}

var sha512Hex = regexp.MustCompile(`^[a-fA-F0-9]{128}$`)

// Install 按 manifest 下载最新的 agy、校验 SHA-512、装到 <dir>/bin/<版本>/agy 并记为当前版本，返回版本号。
// 已有同版本的文件时只更新记录。progress（可为 nil）随下载进度调用，total 为 0 表示未知。
// 已有进行中的安装 → agyapi.ErrInstallBusy。配了 antigravity.agy_path 时拒绝（自备的不归 Oryn 管）。
func (h *Host) Install(ctx context.Context, progress func(done, total int64)) (string, error) {
	if h.cfg.AgyPath != "" {
		return "", agyapi.Errorf(http.StatusConflict, "agy_path_configured", "配置了 antigravity.agy_path，agy 由管理员自备，不能在这里安装")
	}
	if !h.installMu.TryLock() {
		return "", agyapi.ErrInstallBusy
	}
	defer h.installMu.Unlock()
	plat, err := PlatformKey()
	if err != nil {
		return "", err
	}
	m, err := h.fetchManifest(ctx, plat)
	if err != nil {
		return "", err
	}
	verDir := filepath.Join(h.binDir(), m.Version)
	bin := filepath.Join(verDir, "agy")
	if err := os.MkdirAll(verDir, 0o755); err != nil {
		return "", fmt.Errorf("antigravity: %w", err)
	}
	prev, _ := h.readRecord()
	if !fileExists(bin) {
		if err := h.download(ctx, m, bin, progress); err != nil {
			return "", err
		}
	}
	rec, _ := json.Marshal(installRecord{Version: m.Version, InstalledAt: h.now().UnixMilli()})
	if err := writeFileAtomic(filepath.Join(h.binDir(), "install.json"), append(rec, '\n'), 0o644); err != nil {
		return "", err
	}
	h.pruneVersions(m.Version, prev)
	h.log.Info("agy 已安装", "version", m.Version, "path", bin)
	return m.Version, nil
}

// pruneVersions 删掉除当前与上一个版本之外的托管版本（上一个留给可能还在运行的进程）；失败不影响安装。
func (h *Host) pruneVersions(cur string, prev *installRecord) {
	ents, err := os.ReadDir(h.binDir())
	if err != nil {
		return
	}
	for _, e := range ents {
		if !e.IsDir() || e.Name() == cur || (prev != nil && e.Name() == prev.Version) {
			continue
		}
		_ = os.RemoveAll(filepath.Join(h.binDir(), e.Name()))
	}
}

func (h *Host) httpClient() *http.Client {
	if h.opts.HTTPClient != nil {
		return h.opts.HTTPClient
	}
	return &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, ForceAttemptHTTP2: true,
		TLSHandshakeTimeout: 30 * time.Second, ResponseHeaderTimeout: 60 * time.Second}}
}

func (h *Host) fetchManifest(ctx context.Context, plat string) (releaseManifest, error) {
	base := strings.TrimRight(h.opts.ManifestURL, "/")
	if base == "" {
		base = DefaultManifestURL
	}
	ctx, cancel := context.WithTimeout(ctx, manifestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/"+plat+".json", nil)
	if err != nil {
		return releaseManifest{}, err
	}
	resp, err := h.httpClient().Do(req)
	if err != nil {
		return releaseManifest{}, fmt.Errorf("取 agy 的发布 manifest：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return releaseManifest{}, fmt.Errorf("取 agy 的发布 manifest：HTTP %s", resp.Status)
	}
	var m releaseManifest
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&m); err != nil {
		return releaseManifest{}, fmt.Errorf("agy 的发布 manifest 不是合法 JSON：%w", err)
	}
	if !versionText.MatchString(m.Version) || !sha512Hex.MatchString(m.SHA512) {
		return releaseManifest{}, errors.New("agy 的发布 manifest 格式不对")
	}
	u, err := url.Parse(m.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() != releaseStorageHost {
		return releaseManifest{}, fmt.Errorf("agy 的发布 manifest 指向的不是 Google 的 HTTPS 发布存储：%q", m.URL)
	}
	return m, nil
}

// errStalled 是下载卡住的原因。
var errStalled = errors.New("下载卡住")

// download 把发布包下载到 <dir>/bin 下的临时文件，SHA-512 一致后取出可执行文件（.tar.gz 里的 `antigravity`，
// 否则就是下载的文件本身），以 0755 改名成 bin。任何失败都不留临时文件。
func (h *Host) download(ctx context.Context, m releaseManifest, bin string, progress func(done, total int64)) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stall := time.AfterFunc(downloadStall, func() { cancel(errStalled) })
	defer stall.Stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.URL, nil)
	if err != nil {
		return err
	}
	resp, err := h.httpClient().Do(req)
	if err != nil {
		return downloadErr(ctx, err, 0, 0)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("下载 agy：HTTP %s", resp.Status)
	}
	dir := filepath.Dir(bin)
	tmp, err := os.CreateTemp(dir, ".download-*.tmp")
	if err != nil {
		return fmt.Errorf("antigravity: %w", err)
	}
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
	}()
	sum := sha512.New()
	total := max(resp.ContentLength, 0)
	var done int64
	buf := make([]byte, 256<<10)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			stall.Reset(downloadStall)
			if _, err := tmp.Write(buf[:n]); err != nil {
				return fmt.Errorf("antigravity: %w", err)
			}
			_, _ = sum.Write(buf[:n])
			done += int64(n)
			if progress != nil {
				progress(done, total)
			}
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			return downloadErr(ctx, rerr, done, total)
		}
	}
	if got := hex.EncodeToString(sum.Sum(nil)); !strings.EqualFold(got, m.SHA512) {
		return fmt.Errorf("下载的 agy 没通过 SHA-512 校验（期望 %s，实际 %s）", strings.ToLower(m.SHA512), got)
	}
	src := tmp.Name()
	if strings.HasSuffix(path.Base(urlPath(m.URL)), ".tar.gz") {
		x, err := extractExecutable(tmp, dir)
		if err != nil {
			return err
		}
		defer os.Remove(x)
		src = x
	}
	if err := os.Chmod(src, 0o755); err != nil {
		return fmt.Errorf("antigravity: %w", err)
	}
	if err := os.Rename(src, bin); err != nil {
		return fmt.Errorf("antigravity: %w", err)
	}
	return nil
}

func urlPath(s string) string {
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	return u.Path
}

// downloadErr 把卡住导致的取消说清楚。
func downloadErr(ctx context.Context, err error, done, total int64) error {
	if errors.Is(context.Cause(ctx), errStalled) {
		if total > 0 {
			return fmt.Errorf("下载 agy 卡住：%s 没有数据（已收 %d / %d 字节）", downloadStall, done, total)
		}
		return fmt.Errorf("下载 agy 卡住：%s 没有数据（已收 %d 字节）", downloadStall, done)
	}
	return fmt.Errorf("下载 agy：%w", err)
}

// extractExecutable 从 tar.gz 里取出名为 `antigravity` 的普通文件，写到 dir 下的临时文件并返回其路径。
func extractExecutable(f *os.File, dir string) (string, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	gz, err := gzip.NewReader(f)
	if err != nil {
		return "", fmt.Errorf("agy 发布包不是合法的 gzip：%w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return "", errors.New("agy 发布包里没有 antigravity 可执行文件")
		}
		if err != nil {
			return "", fmt.Errorf("agy 发布包不是合法的 tar：%w", err)
		}
		if hdr.Typeflag != tar.TypeReg || path.Clean(strings.TrimPrefix(hdr.Name, "./")) != "antigravity" {
			continue
		}
		out, err := os.CreateTemp(dir, ".antigravity-*.tmp")
		if err != nil {
			return "", fmt.Errorf("antigravity: %w", err)
		}
		if _, err := io.Copy(out, tr); err != nil {
			_ = out.Close()
			_ = os.Remove(out.Name())
			return "", fmt.Errorf("解开 agy 发布包：%w", err)
		}
		if err := out.Close(); err != nil {
			_ = os.Remove(out.Name())
			return "", fmt.Errorf("antigravity: %w", err)
		}
		return out.Name(), nil
	}
}
