// Package providerlogin 使用控制面专属的 Core 凭据库、授权流程与模型网关。
package providerlogin

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
)

// Service 管理主人的提供商账号。长期缓存只含可路由的提供商名称。
type Service struct {
	host   *host
	login  *logins
	apply  func()
	syncMu sync.Mutex
	active atomic.Pointer[[]string]
}

// New 使用与 orb、协调宿主及中央模型目录相互独立的 Core 主目录。
func New(dir, ompPath string, apply func()) *Service {
	s := &Service{host: newHost(dir, ompPath), apply: apply}
	s.login = newLogins(s.host, s.syncAccounts)
	return s
}

// Restore 在首次渲染模型配置前恢复登录状态。未使用过登录的实例无需启动子进程。
func (s *Service) Restore() {
	if s.host.exists() {
		s.syncAccounts()
	}
}

func (s *Service) syncAccounts() {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	rt, err := s.host.get(ctx)
	if err == nil {
		_, err = s.accounts(ctx, rt)
	}
	if err != nil {
		// 凭据写入后若读失败，停止使用旧授权，下一次读取状态时重建。
		s.syncMu.Lock()
		s.publish(nil)
		s.syncMu.Unlock()
		slog.Warn("无法同步提供商登录状态，请检查控制面 Core")
	}
}

func (s *Service) publish(keys []string) {
	if slices.Equal(s.Active(), keys) {
		return
	}
	s.active.Store(&keys)
	if s.apply != nil {
		s.apply()
	}
}

// Active 返回已登录的提供商名称，只读。
func (s *Service) Active() []string {
	if keys := s.active.Load(); keys != nil {
		return *keys
	}
	return nil
}

// Builtins 只给客户端提供占位值，令牌只在控制面使用。
func (s *Service) Builtins() []agentcfg.BuiltinProvider {
	var builtins []agentcfg.BuiltinProvider
	for _, key := range s.Active() {
		builtins = append(builtins, agentcfg.BuiltinProvider{Key: key, Node: map[string]any{"transport": "pi-native", "apiKey": "oryn-managed-" + key}})
	}
	return builtins
}

// Close 先取消正在进行的授权，再关闭本地网关和凭据服务。
func (s *Service) Close() { s.login.close(); s.host.close() }

// Begin 启动一次限时登录。
func (s *Service) Begin(ctx context.Context, provider string) (Login, error) {
	return s.login.begin(ctx, provider)
}

// Poll 查询登录进度。
func (s *Service) Poll(id string) (Login, error) { return s.login.poll(id) }

// Submit 提交本次授权的回调。
func (s *Service) Submit(ctx context.Context, id, code string) (Login, error) {
	return s.login.submit(ctx, id, code)
}

// Cancel 终止一次登录。
func (s *Service) Cancel(id string) error { return s.login.cancel(id) }

// Logout 仅移除指定账号的本地凭据。
func (s *Service) Logout(ctx context.Context, provider string, id int) error {
	return s.login.logout(ctx, provider, id)
}

// SetKey 将 Stencil API 密钥交给 Core 保存。
func (s *Service) SetKey(ctx context.Context, key string) error { return s.login.setKey(ctx, key) }

// ErrorCode 仅对外暴露稳定分类，禁止转发 Core 的诊断文本。
func ErrorCode(err error) string {
	switch {
	case errors.Is(err, errInvalid):
		return "invalid_request"
	case errors.Is(err, errMissing):
		return "not_found"
	case errors.Is(err, errBusy):
		return "login_busy"
	default:
		return "provider_unavailable"
	}
}
