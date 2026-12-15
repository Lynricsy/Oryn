package onepassword

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// Asset 是一个平台的安装包。
type Asset struct {
	URL    string
	SHA256 string
}

// Release 是 Oryn 固定安装的 op 版本：Version 与 `op --version` 同一格式（不带 v），Assets 按 `GOOS/GOARCH`。
type Release struct {
	Version string
	Assets  map[string]Asset
}

// Pinned 是安装与更新会装的版本。sha256 是 1Password 官方 zip 的摘要。
var Pinned = Release{
	Version: "2.43.0",
	Assets: map[string]Asset{
		"linux/amd64": {
			URL:    "https://cache.agilebits.com/dist/1P/op2/pkg/v2.43.0/op_linux_amd64_v2.43.0.zip",
			SHA256: "bf8618bc435d44f024459f31c7e6c55f7497dcc4f05caf0168c59edd1facc751",
		},
		"linux/arm64": {
			URL:    "https://cache.agilebits.com/dist/1P/op2/pkg/v2.43.0/op_linux_arm64_v2.43.0.zip",
			SHA256: "1c346b87679da8e9457a0a2895501c5a3b9289f00f3bfdfdfdffd485eddf9857",
		},
	},
}

const (
	// zipMax 是安装包的大小上限（官方 zip 约 20 MiB）。
	zipMax = 128 << 20
	// binMax 是解压出的 op 的大小上限（约 48 MiB）。
	binMax = 256 << 20
)

// Install 下载固定版本的 op，核对 sha256 后原子替换 <DataDir>/onepassword/bin/op，完成才返回。
func (s *Service) Install(ctx context.Context) (apigen.OnePasswordStatus, error) {
	asset, ok := s.release.Assets[s.platform]
	if !ok {
		return apigen.OnePasswordStatus{}, newErr(http.StatusConflict, CodeUnsupportedPlatform,
			"no op package for the control plane platform "+s.platform)
	}
	s.installMu.Lock()
	err := s.install(ctx, asset)
	s.installMu.Unlock()
	if err != nil {
		return apigen.OnePasswordStatus{}, newErr(http.StatusBadGateway, CodeInstallFailed, err.Error())
	}
	return s.Status(ctx)
}

func (s *Service) install(ctx context.Context, a Asset) error {
	binDir := filepath.Dir(s.managedBin())
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		return err
	}
	zf, err := os.CreateTemp(s.root, ".op-*.zip")
	if err != nil {
		return err
	}
	defer func() {
		_ = zf.Close()
		_ = os.Remove(zf.Name())
	}()
	n, err := s.download(ctx, a, zf)
	if err != nil {
		return err
	}
	zr, err := zip.NewReader(zf, n)
	if err != nil {
		return fmt.Errorf("read the op package: %w", err)
	}
	var entry *zip.File
	for _, f := range zr.File {
		if f.Name == "op" && f.Mode().IsRegular() {
			entry = f
			break
		}
	}
	if entry == nil {
		return errors.New("the op package has no op binary")
	}
	if entry.UncompressedSize64 > binMax {
		return errors.New("the op binary in the package is too large")
	}
	tmp, err := os.CreateTemp(binDir, ".op-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := extract(entry, tmp); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o755); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	v, err := s.probeVersion(ctx, tmp.Name())
	if err != nil {
		return fmt.Errorf("the installed op does not run: %w", err)
	}
	if v != s.release.Version {
		return fmt.Errorf("the installed op reports version %q, expected %q", v, s.release.Version)
	}
	return os.Rename(tmp.Name(), s.managedBin())
}

// download 把安装包写进 f 并核对 sha256，返回字节数。
func (s *Service) download(ctx context.Context, a Asset, f *os.File) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.URL, nil)
	if err != nil {
		return 0, err
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return 0, fmt.Errorf("download op: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("download op: HTTP %d", resp.StatusCode)
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, zipMax+1))
	if err != nil {
		return 0, fmt.Errorf("download op: %w", err)
	}
	if n > zipMax {
		return 0, errors.New("download op: the package is too large")
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != a.SHA256 {
		return 0, fmt.Errorf("the op package failed the sha256 check (got %s)", got)
	}
	return n, nil
}

func extract(f *zip.File, dst *os.File) error {
	rc, err := f.Open()
	if err != nil {
		return fmt.Errorf("read the op package: %w", err)
	}
	defer func() { _ = rc.Close() }()
	n, err := io.Copy(dst, io.LimitReader(rc, binMax+1))
	if err != nil {
		return fmt.Errorf("read the op package: %w", err)
	}
	if n > binMax {
		return errors.New("the op binary in the package is too large")
	}
	return dst.Sync()
}
