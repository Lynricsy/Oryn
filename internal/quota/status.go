package quota

import (
	"cmp"
	"context"
	"math"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/agy/agyapi"
	"github.com/Lynricsy/Oryn/internal/apigen"
)

const (
	// antigravity 是内置供应商的键。
	antigravity = "antigravity"
	// StaleAfter 之前的读数算没读到新的。各家的读数控制面 Core 五分钟重读一次，读不到时一直给上次的。
	StaleAfter = 15 * time.Minute
	// rereadEvery 是为了回答 Status 重读直接登录的账号的最短间隔；反代自己有间隔。
	rereadEvery = time.Minute
	// askAgain 是说不准时隔多久再问。
	askAgain = 5 * time.Minute
)

// Config 是 Service 的依赖。没有接上的来源为 nil。
type Config struct {
	Logins      func(ctx context.Context, refresh bool) (apigen.ProviderLoginList, error)
	Antigravity func(ctx context.Context, refresh bool) (agyapi.Status, error)
	// Relay 取 models.yml 里的一个供应商；configured 为假表示那里没写它。
	Relay func(ctx context.Context, provider string, refresh bool) (q apigen.RelayQuota, configured bool, err error)
	// Models 取模型目录。
	Models func(ctx context.Context) ([]Model, error)
	Now    func() time.Time
}

// Service 并发安全。
type Service struct {
	cfg         Config
	logins, agy rereader
}

// New 构造服务。
func New(cfg Config) *Service {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Service{cfg: cfg}
}

// Catalog 取模型目录；取不到时返回空目录，这时什么都对不上，不猜。
func (s *Service) Catalog(ctx context.Context) Catalog {
	if s.cfg.Models == nil {
		return Catalog{}
	}
	// 目录有缓存；只有第一次、或刚改过 models.yml 时要等 omp 跑一遍
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	models, err := s.cfg.Models(ctx)
	if err != nil {
		return Catalog{}
	}
	return NewCatalog(models)
}

// rereader 让几处同时要重读时只读一次。
type rereader struct {
	mu        sync.Mutex
	since, at time.Time // 上次重读的开始与结束
	err       error     // 上次重读的结果
}

// do 离上次够久时以 refresh = true 调用 read，否则以 false 调用并沿用上次重读的结果：刚才没读到，旧数就仍不能当成新的。
// since 是手上的数对应的那次重读从何时开始，比它还旧的读数是没重读到的。
func (r *rereader) do(ctx context.Context, now func() time.Time, force bool, read func(refresh bool, since time.Time) error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	start := now()
	if !force && start.Sub(r.at) < rereadEvery {
		return cmp.Or(read(false, r.since), r.err)
	}
	err := read(true, start)
	if ctx.Err() == nil {
		r.since, r.at, r.err = start, now(), err
	}
	return err
}

// Status 回答这个供应商的这个模型现在还有没有额度、几点恢复。
//
//   - 只看管得到这个模型的窗口。一个账号有几个窗口用完时等最晚重置的；几个账号全用完才算用完，等最早恢复的那个。
//   - 手上的数说用完了、几点重置都知道而且还没到：直接照它回答，重置之前不会变回去。其余情况先重读一次再回答，
//     所以到点之后再问，得到的是新读数。
//   - 重置时间过了却没有新读数、没读到又不知道几点重置、对不上是哪份额度：都是 unknown。既不当作用完，也不当作恢复了。
//
// 「到点接着做」这样用：exhausted 且有 ResumeAt 时等到那时再问一次；available 才接着做；仍是 exhausted 就等新的
// ResumeAt；unknown 等到 CheckAt 再问。没有 CheckAt 就是等不来的：供应商没给重置时间，或者 Reason 写着要主人做什么
// （signed_out 重新登录，unreadable 去设置里换令牌或密钥）。这时停下，不要把空的时间当成「现在」。不要在 CheckAt 之前反复问，
// 也不要跳过这一问直接重试。已经定好恢复时间的照原来的时间来，见 docs/relay-quota.md。
func (s *Service) Status(ctx context.Context, provider, model string) (apigen.QuotaStatus, error) {
	accounts, err := s.read(ctx, provider, false, false)
	if err != nil {
		return apigen.QuotaStatus{}, err
	}
	out, settled := judge(accounts, model, s.cfg.Now())
	if settled || len(accounts) == 0 {
		return out, nil
	}
	if accounts, err = s.read(ctx, provider, true, false); err != nil {
		if ctx.Err() != nil {
			return apigen.QuotaStatus{}, err
		}
		if out.Reason != nil {
			return out, nil // 登录失效不会因为读不到就好了
		}
		return unknown(s.cfg.Now()), nil
	}
	out, _ = judge(accounts, model, s.cfg.Now())
	return out, nil
}

// account 是判断用的一个账号。
type account struct {
	disabled bool // 登录失效，用不了，不算数
	stale    bool // 没读到新数，手上是上次的
	lost     bool // 令牌或密钥不能用了，只知道有这个账号；主人不换就一直读不到
	// serves 报告它管不管这个模型；说不准时 known 为假
	serves  func(model string) (yes, known bool)
	windows []window
}

type window struct {
	label, scope string
	spanMs       int64
	resetsAt     int64
	known, out   bool
}

// AfterCredentialChange 绕过旧账号的已知重置时间与重读间隔，同批所有模型共用这次读取。
func (s *Service) AfterCredentialChange(ctx context.Context, provider string) func(string) apigen.QuotaStatus {
	accounts, err := s.read(ctx, provider, true, true)
	now := s.cfg.Now()
	return func(model string) apigen.QuotaStatus {
		if err != nil {
			return unknown(now)
		}
		out, _ := judge(accounts, model, now)
		return out
	}
}

func (s *Service) read(ctx context.Context, provider string, refresh, force bool) ([]account, error) {
	if s.cfg.Relay != nil {
		// models.yml 里写了同名的供应商时，请求走的是那里的地址，不是登录的账号
		if q, configured, err := s.cfg.Relay(ctx, provider, refresh); err != nil || configured {
			return fromRelay(q, s.Catalog(ctx), s.cfg.Now()), err
		}
	}
	var out []account
	switch {
	case provider == antigravity && s.cfg.Antigravity != nil:
		read := func(refresh bool, _ time.Time) error {
			st, err := s.cfg.Antigravity(ctx, refresh)
			out = fromAntigravity(st)
			return err
		}
		if refresh {
			err := s.agy.do(ctx, s.cfg.Now, force, read)
			return out, err
		}
		err := read(false, time.Time{})
		return out, err
	case s.cfg.Logins != nil:
		read := func(refresh bool, since time.Time) error {
			list, err := s.cfg.Logins(ctx, refresh)
			out = fromLogins(list, provider, s.cfg.Now(), since)
			return err
		}
		if refresh {
			err := s.logins.do(ctx, s.cfg.Now, force, read)
			return out, err
		}
		err := read(false, time.Time{})
		return out, err
	}
	return nil, nil
}

func fromRelay(q apigen.RelayQuota, c Catalog, now time.Time) (out []account) {
	p := c.of(q.Provider)
	for _, a := range q.Reading.Accounts {
		binding := p.binding(q, a)
		acc := account{
			disabled: val(a.Error) == apigen.RelayQuotaLoginExpired,
			stale:    q.Reading.Error != nil || a.Error != nil,
			lost:     val(a.NoReading) && q.Reading.Error != nil && LostAccess(q.Reading.Error.Code),
			serves:   func(model string) (bool, bool) { return bound(binding, model), binding != nil },
		}
		for _, w := range a.Windows {
			acc.windows = append(acc.windows, window{label: val(w.Label), scope: val(w.Model), spanMs: val(w.WindowMs),
				resetsAt: val(w.ResetsAt), known: w.UsedFraction != nil, out: val(w.UsedFraction) >= 1})
			// 反代自己拿着旧数：没有重置时间的用完不能一直算数。响应头来的没法主动重读，等也等不来新的，不在此列
			if val(w.UsedFraction) >= 1 && w.ResetsAt == nil && q.Reading.Source != apigen.RelayQuotaHeaders && a.SeenAt != nil && Stale(*a.SeenAt, now) {
				acc.stale = true
			}
		}
		out = append(out, acc)
	}
	return out
}

func always(string) (bool, bool) { return true, true }

// fromLogins 换成判断用的账号；since 是上次重读开始的时刻，没重读过为零。
func fromLogins(list apigen.ProviderLoginList, provider string, now, since time.Time) (out []account) {
	for _, p := range list.Providers {
		if p.Provider != provider {
			continue
		}
		for _, a := range p.Accounts {
			if a.Type != "oauth" && a.Quota == nil {
				continue // 用 API key 登录的没有套餐额度
			}
			acc := account{disabled: val(a.Disabled), serves: always}
			if a.Quota != nil {
				acc.stale = Stale(a.Quota.FetchedAt, now)
				for _, l := range a.Quota.Limits {
					used, known := val(l.UsedFraction), l.UsedFraction != nil
					if !known && l.Used != nil && val(l.Limit) > 0 {
						used, known = *l.Used / *l.Limit, true
					}
					st := val(l.Status)
					// 到 100% 仍可用、没到就已拒绝的都有，以供应商自己的判断为准
					full := st == "exhausted" || known && used >= 1 && st != "ok" && st != "warning"
					acc.windows = append(acc.windows, window{label: l.Label, scope: val(l.Scope), spanMs: val(l.WindowMs),
						resetsAt: val(l.ResetsAt), known: known || full, out: full})
					// Core 读不到某个账号时照样给上次的报告。没有重置时间的用完只能靠重读知道恢复没有，没重读到就不算数
					if full && l.ResetsAt == nil && a.Quota.FetchedAt < since.UnixMilli() {
						acc.stale = true
					}
				}
			}
			out = append(out, acc)
		}
	}
	return out
}

func fromAntigravity(st agyapi.Status) []account {
	if !st.Enabled {
		return nil
	}
	acc := account{disabled: st.Account.State != agyapi.AccountOK, serves: always}
	if st.Quota != nil {
		acc.stale = st.Quota.Error != ""
		for _, g := range st.Quota.Groups {
			for _, b := range g.Buckets {
				if !b.Disabled {
					acc.windows = append(acc.windows, window{label: b.Name, scope: agyScope(st.Quota, g), spanMs: spanOf(b.Window),
						resetsAt: b.ResetTime, known: true, out: b.RemainingFraction <= 0})
				}
			}
		}
	}
	return []account{acc}
}

// LostAccess 报告是不是令牌或密钥不能用了：不会自己好，要主人去换。以前读到的数不再说明什么。
func LostAccess(code apigen.RelayQuotaErrorCode) bool {
	switch code {
	case apigen.RelayErrUnauthorized, apigen.RelayErrFullAccess, apigen.RelayErrMissingPermission:
		return true
	}
	return false
}

// Stale 报告这个时刻的读数是不是已经读不到新的了。
func Stale(fetchedAt int64, now time.Time) bool {
	return now.UnixMilli()-fetchedAt > StaleAfter.Milliseconds()
}

var spanText = regexp.MustCompile(`^(\d+)\s*([hd])`)

// spanOf 把「5h」「7d」换成毫秒，认不出时返回 0。
func spanOf(s string) int64 {
	m := spanText.FindStringSubmatch(s)
	if m == nil {
		return 0
	}
	n, _ := strconv.ParseInt(m[1], 10, 32)
	if m[2] == "d" {
		n *= 24
	}
	return n * time.Hour.Milliseconds()
}

func unknown(now time.Time) apigen.QuotaStatus {
	return apigen.QuotaStatus{State: apigen.QuotaUnknown, CheckAt: new(now.Add(askAgain).UnixMilli())}
}

// judge 是规则本身，见 Status。settled 表示用完了，而且每个账号几点重置都知道：不用重读。
func judge(accounts []account, model string, now time.Time) (out apigen.QuotaStatus, settled bool) {
	var spent []window
	unsure, available, lost, dead := false, false, false, 0
	for _, a := range accounts {
		yes, known := a.serves(model)
		if known && !yes {
			continue
		}
		if a.disabled {
			if known {
				dead++
			}
			continue
		}
		if a.lost && known {
			lost = true
			continue
		}
		state, w := apigen.QuotaUnknown, window{}
		if known {
			state, w = a.judge(model, now)
		}
		switch state {
		case apigen.QuotaAvailable:
			available = true
		case apigen.QuotaExhausted:
			spent = append(spent, w)
		default:
			unsure = true
		}
	}
	defer func() {
		if dead > 0 {
			out.SignedOut = &dead
		}
	}()
	switch {
	case available:
		return apigen.QuotaStatus{State: apigen.QuotaAvailable}, false
	case !unsure && len(spent) == 0 && lost:
		return apigen.QuotaStatus{State: apigen.QuotaUnknown, Reason: new(apigen.QuotaUnreadable)}, false
	case !unsure && len(spent) == 0 && dead > 0:
		return apigen.QuotaStatus{State: apigen.QuotaUnknown, Reason: new(apigen.QuotaSignedOut)}, false
	case unsure || len(spent) == 0:
		return unknown(now), false
	}
	w := slices.MinFunc(spent, byReset)
	out = apigen.QuotaStatus{State: apigen.QuotaExhausted, Window: &apigen.QuotaStatusWindow{Label: w.label}}
	if w.spanMs > 0 {
		out.Window.WindowMs = &w.spanMs
	}
	if w.scope != "" {
		out.Window.Scope = &w.scope
	}
	settled = !slices.ContainsFunc(spent, func(w window) bool { return w.resetsAt == 0 })
	if w.resetsAt != 0 {
		out.ResumeAt, out.CheckAt = &w.resetsAt, &w.resetsAt
	}
	return out, settled
}

// judge 看一个账号；用完时一并返回最晚重置的那个用完的窗口。
func (a account) judge(model string, now time.Time) (apigen.QuotaState, window) {
	var spent []window
	seen, unsure := false, a.stale
	for _, w := range a.windows {
		if !Covers(w.scope, model) {
			continue
		}
		seen = true
		switch {
		case w.resetsAt != 0 && w.resetsAt <= now.UnixMilli(), !w.known:
			unsure = true // 重置过了，数还是旧的
		case w.out:
			spent = append(spent, w)
		}
	}
	// 没读到新数时，还没到重置时间的仍是用完；不知道几点重置的说不准
	certain := func(w window) bool { return !a.stale || w.resetsAt != 0 }
	switch {
	case slices.ContainsFunc(spent, certain):
		return apigen.QuotaExhausted, slices.MaxFunc(spent, byReset)
	case unsure || !seen:
		return apigen.QuotaUnknown, window{}
	}
	return apigen.QuotaAvailable, window{}
}

// byReset 按重置时间排；没有重置时间的不知道等到几点，排最后。
func byReset(a, b window) int {
	at := func(w window) int64 {
		if w.resetsAt == 0 {
			return math.MaxInt64
		}
		return w.resetsAt
	}
	return cmp.Compare(at(a), at(b))
}
