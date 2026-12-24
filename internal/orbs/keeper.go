package orbs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 旧 orbd 的 orb 怎样完整保存。orb 里的 orbd 来自建它时的镜像，之后一直不变；旧版只会报它收了什么，报不出漏了什么。整个换成
// 新版又会和镜像里的旧 omp 错配。所以只在保存期间，把控制面自带的同版本 orbd 送进去临时代劳（orbd 一侧见
// internal/orbdrt/keeper.go）：它以同一台 orb 的身份连上来，顶替旧 orbd 的 link，声明 FeatureWorkspaceArchive 与
// FeatureArchiveKeeper。停机之后一切如旧。

const (
	// keeperPath 在归档范围之外（orbd 自己的缓存目录）。
	keeperPath = "~/.cache/oryn/orbd-keeper"
	// keeperTimeout 是启动之后等它连上来的上限。
	keeperTimeout = time.Minute
)

// OrbdDist 给出某平台的 orbd（internal/runnerdist）；没有该平台时返回错误。
type OrbdDist func(platform string) (io.ReadCloser, error)

// ReadyForArchive 让搁置中的 orb（保存的来源）能完整保存：它的 orbd 支持就直接返回，不支持就送一个支持的进去。还没连上时
// 返回 ErrOrbNotReady；没有办法完整保存时返回包着 ErrOrbdOutdated 的错误。
func (s *Service) ReadyForArchive(ctx context.Context, orbID string) error {
	err := s.requireFeature(orbID, FeatureWorkspaceArchive)
	if !errors.Is(err, ErrOrbdOutdated) {
		return err
	}
	l := s.currentLink(orbID)
	if l == nil {
		return fmt.Errorf("%w: orb %s has no link", ErrOrbNotReady, orbID)
	}
	if err := s.installKeeper(ctx, l); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%w (orbd %s): %w", ErrOrbdOutdated, l.hello.OrbdVersion, err)
	}
	slog.Info("orb 的 orbd 太旧，由控制面送入的 orbd 保存工作区", "orb", orbID, "orbd", l.hello.OrbdVersion)
	return nil
}

func (s *Service) installKeeper(ctx context.Context, l *orbLink) error {
	if !slices.Contains(l.hello.Features, FeatureBox) {
		return errors.New("it cannot run a newer orbd for the save")
	}
	if s.cfg.OrbdDist == nil {
		return errors.New("this control plane does not carry an orbd")
	}
	platform := l.hello.Os + "-" + strings.Replace(l.hello.Arch, "amd64", "x64", 1)
	bin, err := s.cfg.OrbdDist(platform)
	if err != nil {
		return fmt.Errorf("this control plane does not carry an orbd for %s: %w", platform, err)
	}
	defer bin.Close()
	if err := s.keeperExec(ctx, l.orbID, `mkdir -p "$HOME/.cache/oryn"`); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, "/fs/file?"+url.Values{"path": {keeperPath}}.Encode(), bin)
	if err != nil {
		return err
	}
	resp, err := s.Do(ctx, l.orbID, req)
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return orbdStatusError(resp)
	}
	_ = resp.Body.Close()
	if err := s.keeperExec(ctx, l.orbID, `f="$HOME/.cache/oryn/orbd-keeper"; chmod 755 "$f" && exec "$f" keeper`); err != nil {
		return err
	}
	deadline := time.NewTimer(keeperTimeout)
	defer deadline.Stop()
	t := time.NewTicker(holdPoll)
	defer t.Stop()
	for {
		if s.requireFeature(l.orbID, FeatureWorkspaceArchive) == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return errors.New("the newer orbd did not connect")
		case <-t.C:
		}
	}
}

// keeperExec 在 orb 里跑一条命令（POST /box/exec，NDJSON 应答：输出块与末尾的退出码）。
func (s *Service) keeperExec(ctx context.Context, orbID, command string) error {
	body, err := json.Marshal(apigen.OrbBoxExecRequest{Command: command, TimeoutSec: 60})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/box/exec", strings.NewReader(string(body)))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.Do(ctx, orbID, req)
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return orbdStatusError(resp)
	}
	defer resp.Body.Close()
	dec := json.NewDecoder(io.LimitReader(resp.Body, 1<<20))
	var out strings.Builder
	for {
		var ev struct {
			D    string
			Exit *int
		}
		if err := dec.Decode(&ev); err != nil {
			return fmt.Errorf("run a command in the orb: %w", err)
		}
		out.WriteString(ev.D)
		if ev.Exit != nil {
			if *ev.Exit != 0 {
				return fmt.Errorf("run a command in the orb: exit %d: %s", *ev.Exit, strings.TrimSpace(out.String()))
			}
			return nil
		}
	}
}

// dismissKeeper 在不再保存、orb 要接着使用时让临时 orbd 退出：它叫醒原来的 orbd，后者重新连上后照常走 resume。
func (s *Service) dismissKeeper(ctx context.Context, l *orbLink) {
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	params := apigen.LinkCtlSetupRunParams{GitHosts: []string{}, OmpHome: []apigen.LinkCtlOmpHomeFile{}, Env: map[string]string{}}
	if err := l.ctl.Call(cctx, string(apigen.MethodResumeRun), params, nil); err != nil && l.ctl.Err() == nil {
		slog.Warn("让保存用的 orbd 退出失败", "orb", l.orbID, "err", err)
	}
}
