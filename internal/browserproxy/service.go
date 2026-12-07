// Package browserproxy 是 orb 桌面浏览器的出口代理（M36）：代理的增删改、凭据加密保存、拨上游代理与测试连通，
// 按 orb 的隧道额度，以及代理模式：有效出口的计算与下发（apply.go）、承接 orbd 的 browser_proxy 流（stream.go）。
// 凭据只在控制面：用主密钥加密入库，响应、日志、错误与发给 orb 的应答里都只出现去掉凭据的地址或代理名。
//
// 只依赖 store、secrets、orbs，由 server 装配；desktop 经回调通知它，不直接 import 它。
package browserproxy

import (
	"context"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/nettunnel"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// maxProxies 是代理条数上限（测试可改）。
var maxProxies int64 = 50

// Config 是服务的依赖与参数。
type Config struct {
	// Box 加解密代理凭据（附加数据 browser-proxy/<id>）。
	Box *secrets.Box
	// Settings 是 orynd.yaml 的 browser_proxy 段（已校验）。
	Settings config.BrowserProxy
	// Dial 拨 TCP 连接（上游代理）；nil 用 net.Dialer。测试钩子：一律不读环境变量里的代理配置。
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
	// RootCAs 校验 https 代理与 ip_echo_url 的证书；nil 用系统根证书。测试钩子。
	RootCAs *x509.CertPool
	// Timezone 按公网 IP 查所在地的 IANA 时区（geoip.DB.Timezone），查不到为空串；nil = 不查（desktop.proxy 不带 timezone）。
	Timezone func(netip.Addr) string
}

// Orbs 是本包用到的 orb 服务（*orbs.Service；测试替身）。
type Orbs interface {
	Get(ctx context.Context, orbID string) (db.Orb, error)
	// LiveFeatures 返回 orb 当前已 hello 的 link 的特性；没有时 ok 为假。
	LiveFeatures(orbID string) (features []string, ok bool)
	EnsureUsable(ctx context.Context, orbID, feature string, wake bool, wait time.Duration) error
	SendDesktopProxy(ctx context.Context, orbID string, p apigen.LinkCtlDesktopProxyParams) error
	// LinkRemoteIP 返回 orb 当前 link 的来源 IP；没有 link 或不是 IP 时 ok 为假。
	LinkRemoteIP(orbID string) (netip.Addr, bool)
	RefreshDesktop(ctx context.Context, orbID string)
}

// Service 是出口代理服务。
type Service struct {
	cfg  Config
	st   *store.Store
	orbs Orbs
	echo *url.URL
	now  func() time.Time

	// budget 是全部 orb 共用的隧道额度（max_tunnels）；sets 是每台 orb 的隧道（max_tunnels_per_orb、tunnel_idle）。
	budget *nettunnel.Budget
	mu     sync.Mutex
	sets   map[string]*nettunnel.Set
}

// New 构造服务。o 为 nil 时只有代理的增删改与测试连通可用（测试）。
func New(cfg Config, st *store.Store, o Orbs) (*Service, error) {
	if cfg.Box == nil {
		return nil, errors.New("browserproxy: 缺少主密钥")
	}
	echo, err := url.Parse(cfg.Settings.IPEchoURL)
	if err != nil || echo.Scheme != "https" || echo.Hostname() == "" {
		return nil, fmt.Errorf("browserproxy: ip_echo_url %q 不是 https 地址", cfg.Settings.IPEchoURL)
	}
	if cfg.Dial == nil {
		cfg.Dial = (&net.Dialer{}).DialContext
	}
	return &Service{
		cfg: cfg, st: st, orbs: o, echo: echo, now: time.Now,
		budget: nettunnel.NewBudget(int64(cfg.Settings.MaxTunnels)),
		sets:   map[string]*nettunnel.Set{},
	}, nil
}

// Error 是带 HTTP 状态与错误码的服务错误；proxy_in_use 带 Conflict（响应体为 ProxyInUseConflict）。
type Error struct {
	Code     string
	Status   int
	Message  string
	Conflict *apigen.ProxyInUseConflict
}

func (e *Error) Error() string { return "browserproxy: " + e.Code + ": " + e.Message }

// ErrorBody 返回要替代 {code, message} 的响应体；没有时为 nil。
func (e *Error) ErrorBody() any {
	if e.Conflict == nil {
		return nil
	}
	return e.Conflict
}

func errf(status int, code, msg string) *Error {
	return &Error{Code: code, Status: status, Message: msg}
}

var errNotFound = errf(http.StatusNotFound, "proxy_not_found", "代理不存在")

func badRequest(msg string) *Error { return errf(http.StatusBadRequest, "invalid_request", msg) }

func isUnique(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

func (s *Service) nowMs() int64 { return s.now().UnixMilli() }

// creds 是加密保存的代理凭据。
type creds struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func credsAAD(id string) string { return "browser-proxy/" + id }

// seal 加密凭据；user 为空（没有凭据）时返回 nil。
func (s *Service) seal(id, user, pass string) ([]byte, error) {
	if user == "" {
		return nil, nil
	}
	plain, err := json.Marshal(creds{Username: user, Password: pass})
	if err != nil {
		return nil, err
	}
	return s.cfg.Box.Seal(credsAAD(id), plain)
}

// open 解密代理的凭据；没有凭据时 ok 为假。
func (s *Service) open(p db.BrowserProxy) (c creds, ok bool, err error) {
	if len(p.AuthEnc) == 0 {
		return c, false, nil
	}
	plain, err := s.cfg.Box.Open(credsAAD(p.ID), p.AuthEnc)
	if err != nil {
		return c, false, fmt.Errorf("browserproxy: 解密代理 %s 的凭据: %w", p.ID, err)
	}
	if err := json.Unmarshal(plain, &c); err != nil {
		return c, false, fmt.Errorf("browserproxy: 代理 %s 的凭据格式无效", p.ID)
	}
	return c, true, nil
}

// hostPort 返回代理的 host:port（IPv6 带方括号）。
func hostPort(p db.BrowserProxy) string {
	return net.JoinHostPort(p.Host, strconv.FormatInt(p.Port, 10))
}

// view 把代理行转换成 API 形态：只有去掉凭据的地址与 hasCredentials。
func view(p db.BrowserProxy) apigen.BrowserProxy {
	v := apigen.BrowserProxy{
		ID: p.ID, Name: p.Name, URL: p.Scheme + "://" + hostPort(p), Scheme: apigen.BrowserProxyScheme(p.Scheme),
		HasCredentials: len(p.AuthEnc) > 0, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
	}
	if p.LastTestAt != nil {
		v.LastTest = &apigen.BrowserProxyLastTest{At: *p.LastTestAt, ExitIP: p.LastTestIp, Error: p.LastTestError}
	}
	return v
}

// get 读取代理；不存在 → errNotFound。
func get(ctx context.Context, q *db.Queries, id string) (db.BrowserProxy, error) {
	p, err := q.GetBrowserProxy(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return p, errNotFound
	}
	return p, err
}

// List 按名字列出全部代理。
func (s *Service) List(ctx context.Context) ([]apigen.BrowserProxy, error) {
	rows, err := s.st.Q.ListBrowserProxies(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]apigen.BrowserProxy, 0, len(rows))
	for _, p := range rows {
		out = append(out, view(p))
	}
	return out, nil
}

// Create 新增代理：名字与地址按规则校验，凭据加密保存；超过 maxProxies → proxy_limit，重名 → proxy_name_taken。
func (s *Service) Create(ctx context.Context, req apigen.BrowserProxyCreate) (apigen.BrowserProxy, error) {
	name, err := cleanName(req.Name)
	if err != nil {
		return apigen.BrowserProxy{}, err
	}
	u, err := parseProxyURL(req.URL)
	if err != nil {
		return apigen.BrowserProxy{}, err
	}
	id := ids.BrowserProxy()
	enc, err := s.seal(id, u.user, u.pass)
	if err != nil {
		return apigen.BrowserProxy{}, err
	}
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		n, err := q.CountBrowserProxies(ctx)
		if err != nil {
			return err
		}
		if n >= maxProxies {
			return errf(http.StatusConflict, "proxy_limit", fmt.Sprintf("代理最多 %d 个", maxProxies))
		}
		err = q.CreateBrowserProxy(ctx, db.CreateBrowserProxyParams{
			ID: id, Name: name, Scheme: u.scheme, Host: u.host, Port: int64(u.port), AuthEnc: enc, Now: s.nowMs(),
		})
		if isUnique(err) {
			return errf(http.StatusConflict, "proxy_name_taken", "已有同名代理")
		}
		return err
	})
	if err != nil {
		return apigen.BrowserProxy{}, err
	}
	p, err := get(ctx, s.st.Q, id)
	if err != nil {
		return apigen.BrowserProxy{}, err
	}
	slog.Info("新增浏览器出口代理", "proxy", id, "name", name, "scheme", u.scheme, "host", u.host, "port", u.port, "credentials", enc != nil)
	return view(p), nil
}

// Update 只改 patch 里出现的字段（至少一个）：url 带 userinfo → 替换凭据；不带 → 保留原凭据，除非 clearCredentials。
// 地址或凭据变了时清空上次测试结果。成功后对有效出口用到它的 orb（ListOrbDesktopsUsingProxy）重新下发并关掉旧隧道：
// 新地址或凭据只对之后的隧道生效，改名会让 orbd 断开按旧名建立的连接。
func (s *Service) Update(ctx context.Context, id string, patch apigen.BrowserProxyPatch) (apigen.BrowserProxy, error) {
	if patch.Name == nil && patch.URL == nil && patch.ClearCredentials == nil {
		return apigen.BrowserProxy{}, badRequest("至少要修改一个字段")
	}
	var name string
	if patch.Name != nil {
		n, err := cleanName(*patch.Name)
		if err != nil {
			return apigen.BrowserProxy{}, err
		}
		name = n
	}
	var u *proxyURL
	if patch.URL != nil {
		pu, err := parseProxyURL(*patch.URL)
		if err != nil {
			return apigen.BrowserProxy{}, err
		}
		u = &pu
	}
	clearCreds := patch.ClearCredentials != nil && *patch.ClearCredentials
	if clearCreds && u != nil && u.user != "" {
		return apigen.BrowserProxy{}, badRequest("url 带了凭据时不能同时清除凭据")
	}
	var changed bool
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		cur, err := get(ctx, q, id)
		if err != nil {
			return err
		}
		arg := db.UpdateBrowserProxyParams{
			Name: cur.Name, Scheme: cur.Scheme, Host: cur.Host, Port: cur.Port, AuthEnc: cur.AuthEnc, Now: s.nowMs(), ID: id,
		}
		if name != "" {
			arg.Name = name
		}
		if u != nil {
			arg.Scheme, arg.Host, arg.Port = u.scheme, u.host, int64(u.port)
			if u.user != "" {
				if arg.AuthEnc, err = s.seal(id, u.user, u.pass); err != nil {
					return err
				}
			}
		}
		if clearCreds {
			arg.AuthEnc = nil
		}
		// 凭据每次加密都换 nonce：只要给了新凭据或清除了旧凭据就算变化
		changed = arg.Scheme != cur.Scheme || arg.Host != cur.Host || arg.Port != cur.Port ||
			(u != nil && u.user != "") || (clearCreds && len(cur.AuthEnc) > 0)
		if changed {
			arg.ResetTest = 1
		}
		rows, err := q.UpdateBrowserProxy(ctx, arg)
		if isUnique(err) {
			return errf(http.StatusConflict, "proxy_name_taken", "已有同名代理")
		}
		if err != nil {
			return err
		}
		if rows == 0 {
			return errNotFound
		}
		return nil
	})
	if err != nil {
		return apigen.BrowserProxy{}, err
	}
	p, err := get(ctx, s.st.Q, id)
	if err != nil {
		return apigen.BrowserProxy{}, err
	}
	slog.Info("修改浏览器出口代理", "proxy", id, "name", p.Name, "scheme", p.Scheme, "host", p.Host, "port", p.Port,
		"credentials", len(p.AuthEnc) > 0, "addressChanged", changed)
	s.applyProxyUsers(ctx, id)
	return view(p), nil
}

// Delete 删除代理：还有 Profile 绑定它，或有未删除的 orb 用它做临时覆盖 → proxy_in_use（列出引用方），不做级联。
func (s *Service) Delete(ctx context.Context, id string) error {
	var name string
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		p, err := get(ctx, q, id)
		if err != nil {
			return err
		}
		name = p.Name
		profiles, err := q.CountProfilesByProxy(ctx, id)
		if err != nil {
			return err
		}
		overrides, err := q.CountOrbOverridesByProxy(ctx, id)
		if err != nil {
			return err
		}
		if profiles+overrides > 0 {
			return inUse(ctx, q, p)
		}
		rows, err := q.DeleteBrowserProxy(ctx, id)
		if err != nil {
			return err
		}
		if rows == 0 {
			return errNotFound
		}
		return nil
	})
	if err != nil {
		return err
	}
	slog.Info("删除浏览器出口代理", "proxy", id, "name", name)
	return nil
}

// inUse 列出代理的引用方，组成 proxy_in_use 错误。
func inUse(ctx context.Context, q *db.Queries, p db.BrowserProxy) error {
	profiles, err := q.ListProfilesByProxy(ctx, p.ID)
	if err != nil {
		return err
	}
	orbIDs, err := q.ListOrbOverridesByProxy(ctx, p.ID)
	if err != nil {
		return err
	}
	c := &apigen.ProxyInUseConflict{
		Code: apigen.ProxyInUseConflictCodeProxyInUse, ProxyID: p.ID,
		Message:  fmt.Sprintf("代理「%s」仍被 %d 个 Profile 与 %d 台 orb 使用", p.Name, len(profiles), len(orbIDs)),
		Profiles: make([]apigen.ProxyInUseProfile, 0, len(profiles)),
		Orbs:     make([]apigen.ProxyInUseOrb, 0, len(orbIDs)),
	}
	for _, r := range profiles {
		c.Profiles = append(c.Profiles, apigen.ProxyInUseProfile{ID: r.ID, Name: r.Name})
	}
	for _, id := range orbIDs {
		o := apigen.ProxyInUseOrb{ID: id}
		t, err := q.GetOrbRepresentativeThread(ctx, id)
		switch {
		case err == nil:
			o.ThreadID, o.ThreadTitle = &t.ID, &t.Title
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		c.Orbs = append(c.Orbs, o)
	}
	return &Error{Code: string(c.Code), Status: http.StatusConflict, Message: c.Message, Conflict: c}
}
