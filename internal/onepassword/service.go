// Package onepassword 让控制面经 1Password 官方 op CLI 读取主人个人账号里的登录项，供 orb 内 agent 的 browser_login
// 工具代填登录（契约见 schema/openapi.yaml 的 OnePassword* 与 LinkCtlLogin*）。
//
// 主人在设置里填登录地址、邮箱、Secret Key 与主密码；控制面以 `op account add --signin` 登录并列出登录项成功后才加密落库，
// 之后会话过期（30 分钟不活动）或控制面重启后首次使用时，用库里的信息自动重新登录。op 以数据目录下私有的 HOME 与配置
// 目录运行；主密码只经 stdin、Secret Key 与会话令牌只经环境变量交给它，从不进 argv；op 报错里出现的凭据整串替换后才对外。
package onepassword

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const (
	// 密文的附加数据：密文挪到别的列解不开。
	aadSecretKey = "onepassword/secret_key"
	aadPassword  = "onepassword/password"
	// shorthand 是 Oryn 在私有配置里给账号起的简称。
	shorthand = "oryn"
	// listTTL 是登录项列表的缓存时长。
	listTTL = 60 * time.Second
	// signinBackoff 内不重复尝试失败过的自动登录，免得每次代填都去撞 1Password 的登录限流。
	signinBackoff = time.Minute
)

// 错误码。REST 用前四个（加 invalid_request），ctl login.list / login.get 用其余的。
const (
	CodeNotInstalled        = "op_not_installed"
	CodeSigninFailed        = "signin_failed"
	CodeUnsupportedPlatform = "unsupported_platform"
	CodeInstallFailed       = "install_failed"
	CodeInvalidRequest      = "invalid_request"

	CodeForbidden      = "forbidden"
	CodeNotConfigured  = "not_configured"
	CodeInvalidParams  = "invalid_params"
	CodeUnavailable    = "unavailable"
	CodeNotFound       = "not_found"
	CodeOriginMismatch = "origin_mismatch"
	CodeNoOTP          = "no_otp"
)

// Error 是带 HTTP 状态与错误码的业务错误；Message 不含任何凭据。
type Error struct {
	Status        int
	Code, Message string
}

func (e *Error) Error() string { return e.Message }

// AsError 识别包装过的业务错误。
func AsError(err error) (*Error, bool) {
	return errors.AsType[*Error](err)
}

func newErr(status int, code, msg string) *Error {
	return &Error{Status: status, Code: code, Message: msg}
}

var errNotConfigured = newErr(http.StatusConflict, CodeNotConfigured, "1Password is not connected; ask the owner to connect it in Settings")

// Config 是 Service 的依赖。
type Config struct {
	Store *store.Store
	Box   *secrets.Box
	// DataDir 是控制面数据目录；op、它的 HOME 与配置都在 <DataDir>/onepassword 下。
	DataDir string
	// HTTP 是下载 op 用的客户端；nil 时用 10 分钟超时的默认客户端。
	HTTP *http.Client
	// Release 是安装会装的版本与各平台安装包；nil 时为 Pinned。
	Release *Release
	// Platform 是 `GOOS/GOARCH`；空时为本机。
	Platform string
	// Now 是时钟；nil 时为 time.Now。
	Now func() time.Time
}

// Service 管理 op CLI、主人的 1Password 账号与会话。
type Service struct {
	st       *store.Store
	box      *secrets.Box
	root     string
	http     *http.Client
	release  Release
	platform string
	now      func() time.Time

	// mu 串行化全部 op 调用与下面的会话状态：私有配置目录只有一份。
	mu          sync.Mutex
	session     *session
	items       []opItem
	itemsAt     time.Time
	signinErr   error
	signinErrAt time.Time

	// stMu 保护对外状态：查状态不等正在进行的 op 调用。
	stMu  sync.Mutex
	state accountState

	verMu sync.Mutex
	ver   versionCache

	installMu sync.Mutex
}

// accountState 是最近一次登录或调用 op 的结果（只在内存里，控制面重启后为空）。
type accountState struct {
	signedIn   bool
	err        string
	loginCount *int64
	checkedAt  *int64
}

// New 返回服务，并建好 <DataDir>/onepassword（0700）。
func New(cfg Config) (*Service, error) {
	s := &Service{
		st: cfg.Store, box: cfg.Box, root: filepath.Join(cfg.DataDir, "onepassword"),
		http: cfg.HTTP, platform: cfg.Platform, now: cfg.Now, release: Pinned,
	}
	if cfg.Release != nil {
		s.release = *cfg.Release
	}
	if s.http == nil {
		s.http = &http.Client{Timeout: 10 * time.Minute}
	}
	if s.platform == "" {
		s.platform = runtime.GOOS + "/" + runtime.GOARCH
	}
	if s.now == nil {
		s.now = time.Now
	}
	if err := os.MkdirAll(s.root, 0o700); err != nil {
		return nil, err
	}
	return s, nil
}

// Status 返回 op 与账号的状态，不含任何凭据。
func (s *Service) Status(ctx context.Context) (apigen.OnePasswordStatus, error) {
	var st apigen.OnePasswordStatus
	if path, managed := s.resolve(); path != "" {
		st.Cli.Path, st.Cli.Managed = &path, managed
		if v := s.version(ctx, path); v != "" {
			st.Cli.Version = &v
		}
	}
	if _, ok := s.release.Assets[s.platform]; ok {
		st.Cli.Installable = true
		st.Cli.PinnedVersion = &s.release.Version
	}
	row, err := s.st.Q.GetOnePasswordAccount(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	s.stMu.Lock()
	cur := s.state
	s.stMu.Unlock()
	acct := &apigen.OnePasswordAccount{
		Address: row.Address, Email: row.Email, SignedIn: cur.signedIn,
		LoginCount: cur.loginCount, CheckedAt: cur.checkedAt,
	}
	if cur.err != "" {
		acct.Error = &cur.err
	}
	st.Account = acct
	return st, nil
}

// account 是解密前的账号；凭据只在登录时解密。
type account struct {
	row db.OnepasswordAccount
}

func (s *Service) loadAccount(ctx context.Context) (account, error) {
	row, err := s.st.Q.GetOnePasswordAccount(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return account{}, errNotConfigured
	}
	if err != nil {
		return account{}, err
	}
	return account{row: row}, nil
}

// credentials 是登录要用的明文。
type credentials struct {
	address, email, secretKey, password string
}

func (s *Service) open(a account) (credentials, error) {
	sk, err := s.box.Open(aadSecretKey, a.row.SecretKeyEnc)
	if err != nil {
		return credentials{}, errors.New("cannot decrypt the saved secret key")
	}
	pw, err := s.box.Open(aadPassword, a.row.PasswordEnc)
	if err != nil {
		return credentials{}, errors.New("cannot decrypt the saved password")
	}
	return credentials{address: a.row.Address, email: a.row.Email, secretKey: string(sk), password: string(pw)}, nil
}

// validateInput 规整并校验主人填的账号：登录地址去掉协议与末尾斜杠；不允许控制字符（主密码经 stdin 按行读取）。
func validateInput(in apigen.OnePasswordAccountInput) (credentials, error) {
	addr := strings.TrimSpace(in.Address)
	addr = strings.TrimPrefix(strings.TrimPrefix(addr, "https://"), "http://")
	addr = strings.TrimRight(addr, "/")
	c := credentials{address: addr, email: strings.TrimSpace(in.Email), secretKey: strings.TrimSpace(in.SecretKey), password: in.Password}
	bad := func(msg string) error { return newErr(http.StatusBadRequest, CodeInvalidRequest, msg) }
	switch {
	case c.address == "" || len(c.address) > 255 || strings.ContainsAny(c.address, "/ "):
		return c, bad("address must be a sign-in address such as my.1password.com")
	case c.email == "" || len(c.email) > 255:
		return c, bad("email is required")
	case c.secretKey == "" || len(c.secretKey) > 128:
		return c, bad("secretKey is required")
	case c.password == "" || len(c.password) > 1024:
		return c, bad("password is required")
	}
	for _, v := range []string{c.address, c.email, c.secretKey, c.password} {
		if strings.ContainsFunc(v, unicode.IsControl) {
			return c, bad("fields must not contain control characters")
		}
	}
	return c, nil
}

// Connect 以给定账号登录一次并列出登录项，成功才加密落库（替换已有账号）。
func (s *Service) Connect(ctx context.Context, in apigen.OnePasswordAccountInput) (apigen.OnePasswordStatus, error) {
	c, err := validateInput(in)
	if err != nil {
		return apigen.OnePasswordStatus{}, err
	}
	bin, _ := s.resolve()
	if bin == "" {
		return apigen.OnePasswordStatus{}, newErr(http.StatusConflict, CodeNotInstalled, "the op CLI is not installed on the control plane")
	}
	if err := s.connect(ctx, bin, c); err != nil {
		return apigen.OnePasswordStatus{}, err
	}
	return s.Status(ctx)
}

func (s *Service) connect(ctx context.Context, bin string, c credentials) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropSession()
	signinFailed := func(err error) error {
		// 旧账号的登记已在 addAccount 里清掉：之后用到时按库里的账号懒登录
		s.session = nil
		return newErr(http.StatusUnprocessableEntity, CodeSigninFailed, err.Error())
	}
	sess, err := s.addAccount(ctx, bin, c)
	if err != nil {
		return signinFailed(err)
	}
	s.session = sess
	items, err := s.listItems(ctx, bin)
	if err != nil {
		s.resetConfig(ctx, bin)
		return signinFailed(err)
	}
	skEnc, err := s.box.Seal(aadSecretKey, []byte(c.secretKey))
	if err != nil {
		return err
	}
	pwEnc, err := s.box.Seal(aadPassword, []byte(c.password))
	if err != nil {
		return err
	}
	if err := s.st.Q.UpsertOnePasswordAccount(ctx, db.UpsertOnePasswordAccountParams{
		Address: c.address, Email: c.email, SecretKeyEnc: skEnc, PasswordEnc: pwEnc, Now: s.now().UnixMilli(),
	}); err != nil {
		s.resetConfig(ctx, bin)
		s.session = nil
		return err
	}
	s.items, s.itemsAt = items, s.now()
	s.setOK(len(items))
	return nil
}

// Disconnect 忘掉 op 里的账号登记，删除保存的账号，清掉内存里的会话与缓存。
func (s *Service) Disconnect(ctx context.Context) (apigen.OnePasswordStatus, error) {
	if err := s.disconnect(ctx); err != nil {
		return apigen.OnePasswordStatus{}, err
	}
	return s.Status(ctx)
}

func (s *Service) disconnect(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	bin, _ := s.resolve()
	s.resetConfig(ctx, bin)
	_ = os.RemoveAll(s.homeDir())
	if err := s.st.Q.DeleteOnePasswordAccount(ctx); err != nil {
		return err
	}
	s.dropSession()
	s.stMu.Lock()
	s.state = accountState{}
	s.stMu.Unlock()
	return nil
}

// dropSession 清掉会话、列表缓存与登录退避。调用方持有 s.mu。
func (s *Service) dropSession() {
	s.session = nil
	s.items, s.itemsAt = nil, time.Time{}
	s.signinErr, s.signinErrAt = nil, time.Time{}
}

func (s *Service) setOK(count int) {
	n, at := int64(count), s.now().UnixMilli()
	s.stMu.Lock()
	s.state = accountState{signedIn: true, loginCount: &n, checkedAt: &at}
	s.stMu.Unlock()
}

func (s *Service) setFailed(msg string) {
	at := s.now().UnixMilli()
	s.stMu.Lock()
	s.state.signedIn, s.state.err, s.state.checkedAt = false, msg, &at
	s.stMu.Unlock()
}

func (s *Service) markSignedIn() {
	at := s.now().UnixMilli()
	s.stMu.Lock()
	s.state.signedIn, s.state.err, s.state.checkedAt = true, "", &at
	s.stMu.Unlock()
}
