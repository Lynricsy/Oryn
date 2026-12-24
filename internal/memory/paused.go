package memory

import (
	"context"
	"errors"
	"net/http"
)

// 0.4.0 暂停整个记忆功能：记忆服务的后台任务在关闭、忘掉、删除之后仍可能外发，补齐之前一个请求都不放行。
// 主人保存的开关与设置不动，恢复后按原样生效。loadSettings 把「启用」读成假，所有读开关的地方随之停下；下面几处另外直接拦住：
//   - 中转（relay）：模型、嵌入、重排一律推迟，不算失败、不耗重试次数；
//   - orynd 访问 Hindsight 的客户端：一个请求都不发，忘掉与删除因此走「连不上」的路，登记进 memory_tombstones，恢复后再删；
//   - 网关：agent 环境里还带着记忆的旧会话立即得到 503；新会话不带记忆；
//   - 助手记忆的判断模型：它由 orynd 直连，不经中转。
//
// 没有任何设置、环境变量或接口能打开，见 Config.Active。

// ErrPaused 表示记忆在这一版暂停。
var ErrPaused = &Error{Status: http.StatusConflict, Code: "memory_paused",
	Message: "记忆在这一版暂停，这次没有保存，也没有删除。已有的记忆都保留，之后的版本恢复"}

// errPausedDelete 是暂停期间登记的删除在页面上的原因。
var errPausedDelete = errors.New("记忆暂停中，恢复后删除")

// Suspended 报告是不是本来启用着、因这一版暂停而停用：升级前就在跑的 agent 还带着记忆工具，要重启。
func (s *Service) Suspended(ctx context.Context) bool {
	if s.Paused() == nil {
		return false
	}
	st, err := s.storedSettings(ctx)
	return err != nil || st.Enabled != 0 && configured(st) // 读不到时按启用过算：静止的 agent 多重启一次没有坏处
}

// Paused 在记忆暂停时返回 ErrPaused。
func (s *Service) Paused() error {
	if s.cfg.Active {
		return nil
	}
	return ErrPaused
}
