// Package payments 在控制面管理 Bots 共用的支付宝 AI 付与 Link 钱包。
package payments

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/alipay"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/coord"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// Config 中的目录和端口是应用过默认值的最终配置；Home 是未经注入的全局配置。
type Config struct {
	Alipay     config.Alipay
	AlipayHome string
	Link       config.Link
	LinkDir    string
	LinkPort   int
	Store      *store.Store
	Home       *agentcfg.Home
	OnChange   func()
}

// Error 是可告知客户端的业务错误。
type Error struct {
	Status        int
	Code, Message string
}

func (e *Error) Error() string { return e.Message }

// AsError 识别包装过的业务错误。
func AsError(err error) (*Error, bool) {
	e, ok := errors.AsType[*Error](err)
	return e, ok
}

func conflict(code, msg string) error { return &Error{http.StatusConflict, code, msg} }

func notInstalled(name string) error { return conflict("not_installed", name+" 尚未安装") }

func upstream(err error) error { return &Error{http.StatusBadGateway, "upstream_failed", err.Error()} }

// Service 持有最近一次安装与登录的快照。发布到状态里的指针只读，变更时整体替换。
type Service struct {
	cfg    Config
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu                         sync.Mutex // 状态、设置落库与后台任务的启动；Close 之后不再启动任务
	alipay, link               binary
	client                     *alipay.Client
	alipayEnabled, linkEnabled bool
	account                    apigen.PaymentsLinkAccount
	login                      *apigen.PaymentsLinkLogin
	pollCancel                 context.CancelFunc
	server                     linkServer
	active, exposed, conflict  bool
	// started 之前不拉起 Link 子进程：它就绪时会异步回调 OnChange，回调依赖的服务要等调用方装配完。
	started bool

	authMu       sync.Mutex // 同一个 HOME 下的 auth 命令必须串行，等待 CLI 不占 mu
	pollInterval time.Duration
}

// New 恢复开关、查询本机 CLI 与账号；登录且已启用的 Link 由 Start 拉起。
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil {
		return nil, errors.New("payments: 缺少 Store")
	}
	ctx := context.Background()
	if err := cfg.Store.Q.EnsurePaymentSettings(ctx); err != nil {
		return nil, err
	}
	row, err := cfg.Store.Q.GetPaymentSettings(ctx)
	if err != nil {
		return nil, err
	}
	home := filepath.Join(cfg.LinkDir, "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(home, 0o700); err != nil {
		return nil, err
	}
	s := &Service{
		cfg: cfg, pollInterval: 5 * time.Second,
		alipayEnabled: row.AlipayEnabled != 0, linkEnabled: row.LinkEnabled != 0,
		alipay:  newBinary(cfg.Alipay.BotPath, cfg.AlipayHome, ".local/bin/alipay-bot"),
		link:    newBinary(cfg.Link.CLIPath, home, "../npm/bin/link-cli"),
		account: apigen.PaymentsLinkAccount{State: apigen.PaymentsLinkAccountUnknown},
	}
	s.client, err = alipay.New(s.alipay.path, cfg.AlipayHome)
	if err != nil {
		return nil, err
	}
	s.ctx, s.cancel = context.WithCancel(ctx)
	s.server.url = fmt.Sprintf("http://127.0.0.1:%d/mcp", cfg.LinkPort)
	s.server.state = apigen.PaymentsLinkServer{State: apigen.PaymentsLinkServerStopped, URL: &s.server.url}
	s.server.onChange = s.Refresh
	s.alipay.probe(s.ctx)
	s.link.probe(s.ctx)
	s.account = s.readAccount(s.ctx, s.link.installed())
	// 首次装配时还没有助手需要刷新。
	s.applyLocked()
	return s, nil
}

// Start 拉起登录且已启用的 Link serve 子进程。子进程就绪时会异步调用 OnChange，
// 所以要等 OnChange 用到的服务全部装配完再调用。
func (s *Service) Start() {
	s.mu.Lock()
	s.started = true
	changed := s.applyLocked()
	s.mu.Unlock()
	if changed && s.cfg.OnChange != nil {
		s.cfg.OnChange()
	}
}

// Close 取消安装、轮询与服务进程，等它们全部退出。
func (s *Service) Close() {
	s.cancel()
	s.mu.Lock()
	s.server.stop()
	s.mu.Unlock()
	s.wg.Wait()
}

func (s *Service) wantsLinkLocked() bool {
	return s.linkEnabled && s.link.installed() && s.account.State == apigen.PaymentsLinkSignedIn
}

// applyLocked 在工具可用性变化时报告 true：支付宝可用与否；Link 只在自己的 serve 子进程就绪时交给 Bots，进程退出即撤下。
func (s *Service) applyLocked() bool {
	if s.ctx.Err() != nil {
		return false
	}
	want := s.wantsLinkLocked()
	if !want {
		s.server.stop()
	} else if s.started {
		s.server.start(s.ctx, &s.link, s.cfg.LinkPort)
	}
	conflict, valid := s.mcpConflict()
	active, exposed := s.alipayEnabled && s.alipay.installed(), want && !conflict && valid && s.server.running()
	changed := active != s.active || exposed != s.exposed
	s.active, s.exposed, s.conflict = active, exposed, conflict
	return changed
}

// Refresh 在全局 mcp.json 变更后重算同名冲突；回调可能再读取配置，不在锁内调用。
func (s *Service) Refresh() {
	s.mu.Lock()
	changed := s.applyLocked()
	s.mu.Unlock()
	if changed && s.cfg.OnChange != nil {
		s.cfg.OnChange()
	}
}

// Status 返回一份快照。只在 CLI 变化时重新探测版本，轮询状态不执行 auth。
func (s *Service) Status(ctx context.Context) apigen.PaymentsStatus {
	s.mu.Lock()
	s.alipay.probe(ctx)
	s.link.probe(ctx)
	changed := s.applyLocked()
	server := s.server.status()
	st := apigen.PaymentsStatus{
		Alipay: apigen.PaymentsAlipay{Enabled: s.alipayEnabled, Active: s.active, Binary: s.alipay.status},
		Link: apigen.PaymentsLink{Enabled: s.linkEnabled, Binary: s.link.status, Account: s.account, Login: s.login,
			Active: s.exposed, Conflict: s.conflict, Server: server, ServerName: serverName},
	}
	s.mu.Unlock()
	if changed && s.cfg.OnChange != nil {
		s.cfg.OnChange()
	}
	_, npm := exec.LookPath("npm")
	_, npx := exec.LookPath("npx")
	st.NodeAvailable = npm == nil && npx == nil
	return st
}

func boolInt(v bool) int64 {
	if v {
		return 1
	}
	return 0
}

// UpdateSettings 只修改给出的开关。落库成功前不发布新状态。
func (s *Service) UpdateSettings(ctx context.Context, alipayEnabled, linkEnabled *bool) error {
	s.mu.Lock()
	a, l := s.alipayEnabled, s.linkEnabled
	if alipayEnabled != nil {
		a = *alipayEnabled
		s.alipay.probe(ctx)
		if a && !s.alipay.installed() {
			s.mu.Unlock()
			return notInstalled("alipay-bot")
		}
	}
	if linkEnabled != nil {
		l = *linkEnabled
		s.link.probe(ctx)
		if l && !s.link.installed() {
			s.mu.Unlock()
			return notInstalled("link-cli")
		}
	}
	err := s.cfg.Store.Q.UpdatePaymentSettings(ctx, db.UpdatePaymentSettingsParams{
		AlipayEnabled: boolInt(a), LinkEnabled: boolInt(l), UpdatedAt: time.Now().UnixMilli(),
	})
	if err == nil {
		s.alipayEnabled, s.linkEnabled = a, l
	}
	s.mu.Unlock()
	if err == nil {
		s.Refresh()
	}
	return err
}

// Alipay 每次取当前可用客户端，确认卡批准后也必须重新取。路径在一次启动期间固定。
func (s *Service) Alipay() coord.Alipay {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.alipayEnabled || s.ctx.Err() != nil {
		return nil
	}
	s.alipay.probe(s.ctx)
	if !s.alipay.installed() {
		return nil
	}
	return s.client
}

// AlipayWallet 允许主人在把工具交给 Bots 之前先开通、绑定或管理钱包。
func (s *Service) AlipayWallet(ctx context.Context, action apigen.AlipayWalletRequestAction, code string) (alipay.Output, error) {
	var out alipay.Output
	if !action.Valid() || (action == apigen.AlipayWalletBind && code == "") || utf8.RuneCountInString(code) > 128 ||
		strings.ContainsFunc(code, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return out, &Error{http.StatusBadRequest, "invalid_request", "钱包操作或授权码无效"}
	}
	s.mu.Lock()
	s.alipay.probe(ctx)
	installed := s.alipay.installed()
	s.mu.Unlock()
	if !installed {
		return out, notInstalled("alipay-bot")
	}
	var err error
	switch action {
	case apigen.AlipayWalletStatus:
		out, err = s.client.WalletStatus(ctx)
	case apigen.AlipayWalletOpen:
		out, err = s.client.OpenWallet(ctx, "")
	case apigen.AlipayWalletBind:
		out, err = s.client.BindWallet(ctx, code)
	case apigen.AlipayWalletManage:
		out, err = s.client.ManageWallet(ctx)
	}
	if err != nil {
		return out, upstream(err)
	}
	return out, nil
}
