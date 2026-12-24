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
//
// 发布过暂停的版本之后，不能靠撤掉这些改动或把 Active 改成真来恢复：Core 自动写入发的是整段会话，助手记忆的扫描也没有推进，
// 暂停期间的对话会整段写进去并外发，而页面答应过不补。恢复的版本启动时必须先给所有已有线程设好分界（工程记忆与助手记忆
// 都要），只记恢复之后的新内容；没设完就保持暂停。

// ErrPaused 表示记忆在这一版暂停。
var ErrPaused = &Error{Status: http.StatusConflict, Code: "memory_paused",
	Message: "Oryn 的记忆在这一版暂停，这次没有保存，也没有删除。已有的记忆都保留，之后的版本恢复"}

// errPausedDelete 是暂停期间登记的删除在页面上的原因。
var errPausedDelete = errors.New("记忆暂停中，恢复后删除")

// Suspended 报告记忆是不是主人开着、因这一版暂停而停用；读不到设置时按是。
func (s *Service) Suspended(ctx context.Context) bool {
	if s.Paused() == nil {
		return false
	}
	st, err := s.storedSettings(ctx)
	return err != nil || st.Enabled != 0 && configured(st)
}

// Paused 在记忆暂停时返回 ErrPaused。
func (s *Service) Paused() error {
	if s.cfg.Active {
		return nil
	}
	return ErrPaused
}
