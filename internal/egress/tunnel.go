package egress

import (
	"errors"
	"net/http"
	"time"

	"github.com/Lynricsy/Oryn/internal/nettunnel"
)

// CONNECT 隧道的额度与期限（额度、空闲回收的机制见 internal/nettunnel）：每个代理一个集合，进程内所有代理共用一份全局额度。
const (
	tunnelsPerProxy  = 32
	tunnelsGlobalMax = 512
	tunnelIdle       = 10 * time.Minute
)

// errTunnelLimit 是隧道额度已满：代理回 503 并带 Retry-After，不拨号。
var errTunnelLimit = errors.New("oryn egress: 隧道数已达上限，请稍后再试")

// tunnelsGlobal 是进程内所有代理共用的隧道计数；上限只有测试改。
var tunnelsGlobal = nettunnel.NewBudget(tunnelsGlobalMax)

// newTunnelSet 返回一个代理的隧道集合：额度 tunnelsPerProxy、空闲期限 tunnelIdle，计入 tunnelsGlobal。
func newTunnelSet() *nettunnel.Set {
	return &nettunnel.Set{Max: tunnelsPerProxy, Idle: tunnelIdle, Budget: tunnelsGlobal}
}

// denyTunnelLimit 回应隧道额度已满。
func denyTunnelLimit(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "5")
	http.Error(w, errTunnelLimit.Error(), http.StatusServiceUnavailable)
}
