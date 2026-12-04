package orbs

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

const (
	// FeatureSwapProbe 是 M37 orbd 的 hello 特性：认识 ctl swap.probe（热换目标 orb 改绑前的会话续传探测）。
	FeatureSwapProbe = "swap-probe"

	// DefaultSwapProbeTimeout 是 SwapProbe 的 timeout 不为正时整次探测的时限（同 orynd.yaml swap.probe_timeout 的缺省）。
	DefaultSwapProbeTimeout = 5 * time.Minute
	// swapProbeSlack 是 ctl 请求在 orbd 侧时限之外多等的时间：orbd 到时后仍要杀进程、删副本并把结果送回来。
	swapProbeSlack = 30 * time.Second
)

// SwapProbe 经 ctl 向 orb 的 orbd 发 swap.probe，验证 threads 的会话能在这台 orb 上续上（见 LinkCtlSwapProbeParams）。
// timeout 是整次探测的时限，原样下发给 orbd（向上取整到秒；不为正时取 DefaultSwapProbeTimeout），请求本身另多等 swapProbeSlack。
// 无 link 时返回 ErrOrbNotReady；hello 不含 swap-probe 时返回 ErrOrbdOutdated。结果与 threads 一一对应、顺序相同。
// 这里只封装调用，单个线程不通过（ok=false）不是错误，由调用方按结果处理。
func (s *Service) SwapProbe(ctx context.Context, orbID string, threads []apigen.LinkCtlSwapProbeThread, timeout time.Duration) (apigen.LinkCtlSwapProbeResult, error) {
	l := s.currentLink(orbID)
	if l == nil || !l.helloSeen() {
		return apigen.LinkCtlSwapProbeResult{}, fmt.Errorf("%w: orb %s has no link", ErrOrbNotReady, orbID)
	}
	if !slices.Contains(l.hello.Features, FeatureSwapProbe) {
		return apigen.LinkCtlSwapProbeResult{}, ErrOrbdOutdated
	}
	if timeout <= 0 {
		timeout = DefaultSwapProbeTimeout
	}
	secs := int((timeout + time.Second - 1) / time.Second)
	if threads == nil {
		threads = []apigen.LinkCtlSwapProbeThread{}
	}
	cctx, cancel := context.WithTimeout(ctx, time.Duration(secs)*time.Second+swapProbeSlack)
	defer cancel()
	var res apigen.LinkCtlSwapProbeResult
	if err := l.ctl.Call(cctx, string(apigen.MethodSwapProbe), apigen.LinkCtlSwapProbeParams{Threads: threads, TimeoutSeconds: &secs}, &res); err != nil {
		return apigen.LinkCtlSwapProbeResult{}, err
	}
	if len(res.Threads) != len(threads) {
		return apigen.LinkCtlSwapProbeResult{}, fmt.Errorf("swap.probe on orb %s returned %d results for %d threads", orbID, len(res.Threads), len(threads))
	}
	for i, r := range res.Threads {
		if r.ThreadID != threads[i].ThreadID {
			return apigen.LinkCtlSwapProbeResult{}, fmt.Errorf("swap.probe on orb %s returned thread %s at %d, want %s", orbID, r.ThreadID, i, threads[i].ThreadID)
		}
	}
	return res, nil
}
