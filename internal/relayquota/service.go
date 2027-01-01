// Package relayquota 读反代（models.yml 里主人自己写的供应商）的订阅额度。
//
// 来源按这个顺序认：额度约定的 GET /v1/quotas、codex-lb 自带的 GET /v1/usage、模型响应里的限额响应头；主人也能给一个单独
// 地址。都由控制面去取，只在有人看的时候取，最多五分钟一次，和模型调用互不影响。
//
// 供应商的密钥只发给它自己的地址，单独地址只带主人另填的令牌。读到的名字、套餐、单位是对方写的文字：只给主人的页面当纯
// 文本显示，不进提示词，不做成 agent 或助手能读的工具，也不写进日志。
package relayquota

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/quota"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const (
	// every 是有人看着时多久重读一次；atLeast 是同一个地址两次请求的最短间隔。
	every   = 5 * time.Minute
	atLeast = 30 * time.Second
	// saveHeaders 是响应头读数多久落库一次：它随每个模型请求变，内存里的总是最新的。
	saveHeaders = 5 * time.Minute
	maxParallel = 4
)

// ErrNotFound 是 models.yml 里没有这个供应商。
var ErrNotFound = errors.New("供应商不存在")

// InvalidError 是主人填的内容不合规；文案直接给主人看。
type InvalidError struct{ Reason string }

func (e *InvalidError) Error() string { return e.Reason }

func invalid(s string) error { return &InvalidError{Reason: s} }

// RefusedError：sub2api 的密钥没有确认是受限的，不保存。Code 与「试一下」读数里的错误码相同。
type RefusedError struct{ Code apigen.RelayQuotaErrorCode }

func (e *RefusedError) Error() string {
	return "没有确认这把密钥是受限管理密钥，没有保存"
}

// Config 是 Service 的依赖。
type Config struct {
	Store *store.Store
	Vault *secrets.Vault
	// Models 读 models.yml；文件不存在时返回空。
	Models func() ([]byte, error)
	// Now 缺省 time.Now。
	Now func() time.Time
}

// Service 并发安全。
type Service struct {
	cfg    Config
	ctx    context.Context
	stop   context.CancelFunc
	slots  chan struct{}
	saveMu sync.Mutex // 串行化「读一行、改一行」

	flights map[string]chan struct{} // 供应商 → 正在取；由 saveMu 保护，和读数一起取快照

	mu       sync.Mutex
	cached   map[string]cachedAnswer // 地址与令牌 → 最近一次的返回
	waits    map[string]time.Time    // 供应商 → 对方要求的下次最早时刻
	observed map[string]*observed
	// edits 数每个供应商的来源改过几次：取的途中改了，取回来的就作废
	edits map[string]int
}

type cachedAnswer struct {
	at  time.Time
	ans answer
	err *apigen.RelayQuotaError
}

// New 构造服务；不启动任何后台任务。
func New(cfg Config) *Service {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	s := &Service{cfg: cfg, slots: make(chan struct{}, maxParallel), flights: map[string]chan struct{}{}, cached: map[string]cachedAnswer{},
		waits: map[string]time.Time{}, observed: map[string]*observed{}, edits: map[string]int{}}
	s.ctx, s.stop = context.WithCancel(context.Background())
	return s
}

// Close 中止正在进行的读取。
func (s *Service) Close() { s.stop() }

// provider 是 models.yml 里的一个供应商；没有上游地址的只用来认出「还在」。
type provider struct {
	agentcfg.Endpoint
	secretID string // 自己的密钥；没有时为空
	stamp    string // 地址与密钥的版本，变了就重新认来源
}

// providers 读出 models.yml 的供应商。读不出来时返回错误，此时不能当作「都删了」。
func (s *Service) providers(ctx context.Context) (map[string]provider, error) {
	b, err := s.cfg.Models()
	if err != nil {
		return nil, err
	}
	list, err := agentcfg.Endpoints(b)
	if err != nil {
		return nil, err
	}
	out := make(map[string]provider, len(list))
	for _, e := range list {
		p := provider{Endpoint: e, stamp: e.BaseURL}
		if e.OwnKey {
			_, m, ok, err := s.cfg.Vault.Get(ctx, agentcfg.ModelKeySecretName(e.Key))
			if store.ReadFailed(err) {
				return nil, err
			}
			if err == nil && ok {
				p.secretID, p.stamp = m.ID, fmt.Sprintf("%s|%s|%d", e.BaseURL, m.ID, m.UpdatedAt)
			}
		}
		out[e.Key] = p
	}
	return out, nil
}

// Reconcile 让存着的设置跟上 models.yml：改名的带过去，删掉的连同令牌一起删。models.yml 改动后调用；读不出来时什么都不做。
func (s *Service) Reconcile(ctx context.Context) {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	if ps, err := s.providers(ctx); err == nil {
		if _, err := s.reconcileLocked(ctx, ps); err != nil {
			slog.Warn("反代额度的设置没能跟上 models.yml", "err", err)
		}
	}
}

func (s *Service) reconcileLocked(ctx context.Context, ps map[string]provider) (map[string]db.RelayQuota, error) {
	list, err := s.cfg.Store.Reader().ListRelayQuotas(ctx)
	if err != nil {
		return nil, err
	}
	rows := make(map[string]db.RelayQuota, len(list))
	for _, r := range list {
		rows[r.Provider] = r
	}
	gone := map[string][]string{} // 地址 → 没了的供应商
	for key, r := range rows {
		if _, ok := ps[key]; !ok {
			gone[r.BaseUrl] = append(gone[r.BaseUrl], key)
		}
	}
	fresh := map[string][]string{} // 地址 → 没有设置的供应商
	for key, p := range ps {
		if _, ok := rows[key]; !ok && p.BaseURL != "" {
			fresh[p.BaseURL] = append(fresh[p.BaseURL], key)
		}
	}
	for base, old := range gone {
		// 少了一个、多了一个、地址一样才是改名；说不清时当作删了再加
		if to := fresh[base]; len(old) == 1 && len(to) == 1 {
			if err := s.rename(ctx, old[0], to[0]); err != nil {
				return nil, err
			}
			r := rows[old[0]]
			r.Provider = to[0]
			rows[to[0]] = r
		} else {
			for _, key := range old {
				if err := s.remove(ctx, key); err != nil {
					return nil, err
				}
			}
		}
		for _, key := range old {
			delete(rows, key)
		}
	}
	// 包括第一次取、还没有落库的供应商。改名或删除后，旧请求不能再建一条没有绑定的旧名记录。
	for key := range s.flights {
		if _, ok := ps[key]; !ok {
			delete(s.flights, key)
		}
	}
	return rows, nil
}

func (s *Service) rename(ctx context.Context, from, to string) error {
	if v, m, ok, err := s.cfg.Vault.Get(ctx, tokenName(from)); err != nil {
		return err
	} else if ok {
		if _, err := s.cfg.Vault.Put(ctx, tokenName(to), secrets.ModeProxy, v, m.Hosts); err != nil {
			return err
		}
	}
	if err := s.cfg.Store.Tx(ctx, func(q *db.Queries) error {
		return q.RenameRelayQuota(ctx, db.RenameRelayQuotaParams{NewProvider: to, Provider: from})
	}); err != nil {
		return err
	}
	s.mu.Lock()
	if o := s.observed[from]; o != nil {
		s.observed[to] = o
		delete(s.observed, from)
	}
	s.mu.Unlock()
	_, err := s.cfg.Vault.Delete(ctx, tokenName(from))
	return err
}

func (s *Service) remove(ctx context.Context, key string) error {
	if _, err := s.cfg.Vault.Delete(ctx, tokenName(key)); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.observed, key)
	s.mu.Unlock()
	return s.cfg.Store.Tx(ctx, func(q *db.Queries) error { return q.DeleteRelayQuota(ctx, key) })
}

// tokenName 是单独地址的令牌在密钥库里的名字。
func tokenName(provider string) string { return "quota/" + provider + "/token" }

// List 返回各供应商的额度。refresh 为真时先重读再返回，否则到时间的在后台重读（那几个 Checking 为真）。
func (s *Service) List(ctx context.Context, refresh bool) (apigen.RelayQuotaList, error) {
	out, _, err := s.list(ctx, nil, refresh)
	return out, err
}

// One 返回一个供应商的额度，refresh 同 List。configured 为假表示 models.yml 里没写它。
func (s *Service) One(ctx context.Context, key string, refresh bool) (q apigen.RelayQuota, configured bool, err error) {
	out, configured, err := s.list(ctx, &key, refresh)
	if err == nil && len(out.Providers) > 0 {
		q = out.Providers[0]
	}
	return q, configured, err
}

type checkMode int

const (
	cachedOnly checkMode = iota // 等待主动刷新后只读结果
	background
	requested
)

type snapshot struct {
	providers map[string]provider
	rows      map[string]db.RelayQuota
	checking  map[string]chan struct{}
}

// 读数和检查状态必须来自同一时刻。否则后台可能在组装列表时完成，页面拿到旧的空读数却不再轮询。
func (s *Service) snapshot(ctx context.Context, only *string, check checkMode) (snapshot, bool, error) {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	ps, err := s.providers(ctx)
	if err != nil {
		return snapshot{}, false, err
	}
	if only != nil {
		if _, ok := ps[*only]; !ok {
			return snapshot{}, false, nil
		}
	}
	rows, err := s.reconcileLocked(ctx, ps)
	if err != nil {
		return snapshot{}, true, err
	}
	snap := snapshot{providers: ps, rows: rows, checking: map[string]chan struct{}{}}
	for key, p := range ps {
		if p.BaseURL == "" || only != nil && key != *only {
			delete(ps, key)
			continue
		}
		if check != cachedOnly && s.due(p, rows[key], check == requested) {
			s.start(p)
		}
		if ch := s.flights[key]; ch != nil {
			snap.checking[key] = ch
		}
	}
	return snap, true, nil
}

func (s *Service) list(ctx context.Context, only *string, refresh bool) (apigen.RelayQuotaList, bool, error) {
	out := apigen.RelayQuotaList{Providers: []apigen.RelayQuota{}}
	check := background
	if refresh {
		check = requested
	}
	snap, configured, err := s.snapshot(ctx, only, check)
	if err != nil || !configured {
		return out, configured, err
	}
	if refresh && len(snap.checking) > 0 {
		for _, ch := range snap.checking {
			select {
			case <-ch:
			case <-ctx.Done():
				return out, true, ctx.Err()
			}
		}
		// 等待期间可能已改名。重新按当前配置读快照，不按旧名拼空行，也不再发请求。
		snap, configured, err = s.snapshot(ctx, only, cachedOnly)
		if err != nil || !configured {
			return out, configured, err
		}
	}
	for _, key := range slices.Sorted(maps.Keys(snap.providers)) {
		q, err := s.view(ctx, snap.providers[key], snap.rows[key], snap.checking[key] != nil)
		if err != nil {
			return out, true, err
		}
		out.Providers = append(out.Providers, q)
	}
	return out, true, nil
}

// due 判断要不要现在去取。没认出来源的只在配置变了、主人点了刷新（asked）、或上次只是暂时没连上时再认，不反复打扰对方。
func (s *Service) due(p provider, r db.RelayQuota, asked bool) bool {
	mode := modeOf(r)
	if silent(p, mode) || revoked(r) {
		return false
	}
	if r.Probed != p.stamp {
		return true
	}
	if got := readingOf(r); !asked && mode == apigen.RelayQuotaAuto && got.Source != apigen.RelayQuotaContract && got.Source != apigen.RelayQuotaCodexLB && !passing(got.Error) {
		return false
	}
	age := every
	if asked {
		age = atLeast
	}
	now := s.cfg.Now()
	s.mu.Lock()
	wait := s.waits[p.Key]
	s.mu.Unlock()
	return now.Sub(time.UnixMilli(r.TriedAt)) >= age && !now.Before(wait)
}

// start 在后台取一次，同一个供应商同时只有一次。调用方持有 saveMu。
func (s *Service) start(p provider) {
	key := p.Key
	if s.flights[key] != nil {
		return
	}
	ch := make(chan struct{})
	s.flights[key] = ch
	go func() {
		defer func() {
			s.saveMu.Lock()
			if s.flights[key] == ch {
				delete(s.flights, key)
			}
			close(ch)
			s.saveMu.Unlock()
		}()
		select {
		case s.slots <- struct{}{}:
			defer func() { <-s.slots }()
		case <-s.ctx.Done():
			return
		}
		for {
			edited, err := s.read(s.ctx, p, ch)
			if edited {
				var ps map[string]provider
				if ps, err = s.providers(s.ctx); err == nil {
					var ok bool
					if p, ok = ps[key]; ok {
						continue
					}
				}
			}
			if err != nil && s.ctx.Err() == nil {
				slog.Warn("反代额度没能保存", "provider", p.Key, "err", err)
			}
			return
		}
	}()
}

// read 取一次并存下。取的途中主人改了来源时不存，edited 为真：要按新的设置再取。
func (s *Service) read(ctx context.Context, p provider, ch chan struct{}) (edited bool, err error) {
	s.saveMu.Lock()
	if s.flights[p.Key] != ch {
		s.saveMu.Unlock()
		return false, nil
	}
	edit := s.edits[p.Key]
	r, err := s.row(ctx, p.Key)
	s.saveMu.Unlock()
	if err != nil || silent(p, modeOf(r)) {
		return false, err
	}
	token := ""
	if manual(modeOf(r)) {
		if token, err = s.token(ctx, p.Key, modeOf(r), r.Url); err != nil {
			return false, err
		}
	}
	known := apigen.RelayQuotaSource("")
	if got := readingOf(r); r.Probed == p.stamp && got.Source != apigen.RelayQuotaNone && got.Source != apigen.RelayQuotaHeaders && (got.Error == nil || keepOld(got.Error.Code) || quota.LostAccess(got.Error.Code)) {
		known = got.Source
	}
	got, wait := s.ask(ctx, p, modeOf(r), r.Url, token, known)
	now := s.cfg.Now()
	if got.Error != nil && manual(modeOf(r)) || got.Error != nil && got.Error.Code != apigen.RelayErrNotFound {
		slog.Info("没读到反代额度", "provider", p.Key, "code", got.Error.Code, "status", val(got.Error.Status))
	}

	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	if s.flights[p.Key] != ch {
		return false, nil
	}
	if s.edits[p.Key] != edit {
		return true, nil
	}
	cur, err := s.row(ctx, p.Key)
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	if wait > 0 {
		s.waits[p.Key] = now.Add(wait)
	} else {
		delete(s.waits, p.Key)
	}
	s.mu.Unlock()
	if cur.Probed != "" && cur.Probed != p.stamp {
		// 换了地址或密钥：响应头说的不再是同一批账号
		s.mu.Lock()
		delete(s.observed, p.Key)
		s.mu.Unlock()
	}
	if modeOf(cur) == apigen.RelayQuotaSub2API && got.Error != nil && got.Error.Code == apigen.RelayErrFullAccess {
		// 存的时候是受限的，后来被改成全权：不留着，等主人换一把
		if _, err := s.cfg.Vault.Delete(ctx, tokenName(p.Key)); err != nil {
			return false, err
		}
	}
	old := readingOf(cur)
	same := cur.Probed == p.stamp || cur.Probed == ""
	if got.Error != nil && same && quota.LostAccess(got.Error.Code) {
		got.Accounts = namesOf(old.Accounts)
	} else if got.Error != nil && len(old.Accounts) > 0 && same && keepOld(got.Error.Code) {
		// 留着上次的数和时刻，只记下这次没读到
		old.Error = got.Error
		got = old
	} else if got.Error == nil && cur.Probed == p.stamp {
		keepAccounts(got.Accounts, old.Accounts)
	}
	return false, s.save(ctx, p, got, now.UnixMilli())
}

// manual 报告地址和令牌是不是主人单独填的。
func manual(mode apigen.RelayQuotaMode) bool {
	return mode == apigen.RelayQuotaURL || mode == apigen.RelayQuotaSub2API
}

// revoked 报告 sub2api 的密钥是不是因为成了全权的已经删掉：没有可问的，留着原因给主人看。
func revoked(r db.RelayQuota) bool {
	got := readingOf(r)
	return modeOf(r) == apigen.RelayQuotaSub2API && got.Error != nil && got.Error.Code == apigen.RelayErrFullAccess
}

// silent 报告这个供应商是不是不该去问：主人关了，或地址不是主人自己写的。
func silent(p provider, mode apigen.RelayQuotaMode) bool {
	return mode == apigen.RelayQuotaOff || mode == apigen.RelayQuotaAuto && !p.Explicit
}

// passing 报告是不是暂时的错：过一会儿再问可能就有了。
func passing(e *apigen.RelayQuotaError) bool {
	if e == nil {
		return false
	}
	switch e.Code {
	case apigen.RelayErrTimeout, apigen.RelayErrUnreachable, apigen.RelayErrUnknownHost, apigen.RelayErrTLS, apigen.RelayErrIncomplete, apigen.RelayErrBusy:
		return true
	}
	return e.Code == apigen.RelayErrStatus && val(e.Status) >= 500
}

// keepAccounts 给这次没读到的账号留着上次的数和时刻；同名的分不清是哪个，不留。
func keepAccounts(list, old []apigen.RelayQuotaAccount) {
	for i := range list {
		a := &list[i]
		if val(a.Error) != apigen.RelayQuotaUnavailable || len(a.Windows) > 0 {
			continue
		}
		var last []apigen.RelayQuotaAccount
		for _, o := range old {
			if o.Key == a.Key {
				last = append(last, o)
			}
		}
		if len(last) == 1 && len(last[0].Windows) > 0 {
			a.Windows, a.SeenAt = last[0].Windows, last[0].SeenAt
		}
	}
}

// namesOf 只留厂家、账号名和键：界面要说得出是哪份额度读不到，用量一个都不留。
func namesOf(list []apigen.RelayQuotaAccount) []apigen.RelayQuotaAccount {
	out := make([]apigen.RelayQuotaAccount, len(list))
	for i, a := range list {
		out[i] = apigen.RelayQuotaAccount{Key: a.Key, Name: a.Name, Vendor: a.Vendor, NoReading: new(true), Windows: []apigen.RelayQuotaWindow{}}
	}
	return out
}

// keepOld：暂时没读到才留着上次的数；接口没了、令牌不对时上次的数不再说明什么。
func keepOld(code apigen.RelayQuotaErrorCode) bool {
	switch code {
	case apigen.RelayErrNotFound, apigen.RelayErrUnauthorized, apigen.RelayErrNoKey, apigen.RelayErrNotScoped,
		apigen.RelayErrFullAccess, apigen.RelayErrMissingPermission, apigen.RelayErrNoAccounts:
		return false
	}
	return true
}

func (s *Service) save(ctx context.Context, p provider, r apigen.RelayQuotaReading, tried int64) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return s.cfg.Store.Tx(ctx, func(q *db.Queries) error {
		return q.UpsertRelayQuotaReading(ctx, db.UpsertRelayQuotaReadingParams{Provider: p.Key, BaseUrl: p.BaseURL, Probed: p.stamp, TriedAt: tried, Reading: string(b)})
	})
}

// ask 按给出的设置取一次，不保存。known 是之前认出的来源：只问那一个接口，它说没有了才重新认。
func (s *Service) ask(ctx context.Context, p provider, mode apigen.RelayQuotaMode, raw, token string, known apigen.RelayQuotaSource) (apigen.RelayQuotaReading, time.Duration) {
	out := apigen.RelayQuotaReading{Source: apigen.RelayQuotaNone, Accounts: []apigen.RelayQuotaAccount{}, Issues: []apigen.RelayQuotaIssue{}}
	accept := func(src apigen.RelayQuotaSource, list []apigen.RelayQuotaAccount, issues []apigen.RelayQuotaIssue) apigen.RelayQuotaReading {
		now := s.cfg.Now().UnixMilli()
		for i := range list {
			if a := &list[i]; a.SeenAt == nil || *a.SeenAt > now {
				a.SeenAt = &now
			}
		}
		out.Source, out.ReadAt = src, &now
		out.Accounts, out.Issues = append(out.Accounts, list...), append(out.Issues, issues...)
		return out
	}
	if mode == apigen.RelayQuotaSub2API {
		list, ans, err := s.sub2api(ctx, raw, token)
		if err != nil {
			out.Source, out.Error = apigen.RelayQuotaFromSub2API, err
			return out, ans.wait
		}
		return accept(apigen.RelayQuotaFromSub2API, list, nil), ans.wait
	}
	if mode == apigen.RelayQuotaURL {
		ans, err := s.get(ctx, raw, bearer(token))
		if err != nil {
			out.Source, out.Error = apigen.RelayQuotaContract, err
			return out, ans.wait
		}
		list, issues, _ := contract(ans.body)
		return accept(apigen.RelayQuotaContract, list, issues), 0
	}
	contractURL, codexURL, ok := endpoints(p.BaseURL)
	if !ok {
		out.Error = fail(apigen.RelayErrNotFound)
		return out, 0
	}
	key, kerr := s.key(ctx, p)
	if kerr != nil {
		out.Error = kerr
		return out, 0
	}
	var (
		first answer
		wrong []apigen.RelayQuotaIssue // 接口在，但不是约定的格式
	)
	err := fail(apigen.RelayErrNotFound)
	if known != apigen.RelayQuotaCodexLB {
		if first, err = s.get(ctx, contractURL, bearer(key)); err == nil {
			list, issues, ok := contract(first.body)
			if ok {
				return accept(apigen.RelayQuotaContract, list, issues), 0
			}
			wrong = issues
			err = fail(apigen.RelayErrNotFound)
		}
		if known == apigen.RelayQuotaContract && err.Code != apigen.RelayErrNotFound || !answered(err) {
			out.Source, out.Error = cmp.Or(known, out.Source), err
			return out, first.wait
		}
	}
	second, err2 := s.get(ctx, codexURL, bearer(key))
	if err2 == nil {
		if list, ok := codexLB(second.body, p.Key); ok {
			return accept(apigen.RelayQuotaCodexLB, list, nil), 0
		}
		err2 = fail(apigen.RelayErrNotFound)
	}
	if known == apigen.RelayQuotaCodexLB && err2.Code != apigen.RelayErrNotFound {
		out.Source, out.Error = known, err2
		return out, second.wait
	}
	if wrong != nil {
		out.Issues = wrong
		return out, 0
	}
	// 没有这两个接口的反代，有的对不认识的路径回 401：模型能用就不是密钥不对
	out.Error = err2
	if err.Code == apigen.RelayErrNotFound || err2.Code == apigen.RelayErrUnauthorized || err2.Code == apigen.RelayErrNotJSON {
		out.Error = fail(apigen.RelayErrNotFound)
	}
	return out, max(first.wait, second.wait)
}

// answered 报告对方是不是明确给了别的东西：这时才值得再试另一个接口。
func answered(e *apigen.RelayQuotaError) bool {
	return e.Code == apigen.RelayErrNotFound || e.Code == apigen.RelayErrUnauthorized || e.Code == apigen.RelayErrNotJSON ||
		e.Code == apigen.RelayErrRedirect || e.Code == apigen.RelayErrStatus && val(e.Status) < 500
}

// forget 丢掉这个地址所在主机存着的结果。
func (s *Service) forget(raw string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.DeleteFunc(s.cached, func(id string, _ cachedAnswer) bool {
		u, _, _ := strings.Cut(id, "\x00")
		return origin(u) == origin(raw)
	})
}

// get 取一个地址；同一个地址与令牌 30 秒内直接给上次的结果，「试一下」之后保存不会再打扰对方。
func (s *Service) get(ctx context.Context, raw string, c credential) (answer, *apigen.RelayQuotaError) {
	id := raw + "\x00" + c.header + "\x00" + c.value
	now := s.cfg.Now()
	s.mu.Lock()
	maps.DeleteFunc(s.cached, func(_ string, c cachedAnswer) bool { return now.Sub(c.at) >= atLeast })
	old, ok := s.cached[id]
	s.mu.Unlock()
	if ok {
		return old.ans, old.err
	}
	ans, err := fetch(ctx, raw, c)
	if ctx.Err() == nil {
		s.mu.Lock()
		s.cached[id] = cachedAnswer{at: now, ans: ans, err: err}
		s.mu.Unlock()
	}
	return ans, err
}

// key 取供应商自己的密钥。写成环境变量名或命令的在 orb 里才有值，控制面拿不到。
func (s *Service) key(ctx context.Context, p provider) (string, *apigen.RelayQuotaError) {
	if p.secretID == "" {
		if p.HasKey {
			return "", fail(apigen.RelayErrNoKey)
		}
		return "", nil
	}
	v, hosts, err := s.cfg.Vault.SecretByID(ctx, p.secretID)
	u, uerr := url.Parse(p.BaseURL)
	if err != nil || uerr != nil || len(hosts) > 0 && !egress.HostAllowed(hosts, u.Hostname()) {
		return "", fail(apigen.RelayErrNoKey)
	}
	return v, nil
}

// token 取主人单独填的令牌；只给填写时的那种来源、发给那个地址（协议、主机、端口都一样）。
func (s *Service) token(ctx context.Context, key string, mode apigen.RelayQuotaMode, raw string) (string, error) {
	r, err := s.row(ctx, key)
	if err != nil || mode != modeOf(r) || origin(raw) != origin(r.Url) {
		return "", err
	}
	v, m, ok, err := s.cfg.Vault.Get(ctx, tokenName(key))
	u, uerr := url.Parse(raw)
	if err != nil || !ok || uerr != nil || !egress.HostAllowed(m.Hosts, u.Hostname()) {
		return "", err
	}
	return v, nil
}

func (s *Service) row(ctx context.Context, key string) (db.RelayQuota, error) {
	r, err := s.cfg.Store.Reader().GetRelayQuota(ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return db.RelayQuota{Provider: key, Mode: string(apigen.RelayQuotaAuto), Bindings: "{}"}, nil
	}
	return r, err
}

func modeOf(r db.RelayQuota) apigen.RelayQuotaMode {
	if r.Mode == "" {
		return apigen.RelayQuotaAuto
	}
	return apigen.RelayQuotaMode(r.Mode)
}

func readingOf(r db.RelayQuota) apigen.RelayQuotaReading {
	out := apigen.RelayQuotaReading{}
	_ = json.Unmarshal([]byte(r.Reading), &out)
	if out.Source == "" {
		out.Source = apigen.RelayQuotaNone
	}
	if out.Accounts == nil {
		out.Accounts = []apigen.RelayQuotaAccount{}
	}
	if out.Issues == nil {
		out.Issues = []apigen.RelayQuotaIssue{}
	}
	return out
}

func (s *Service) view(ctx context.Context, p provider, r db.RelayQuota, checking bool) (apigen.RelayQuota, error) {
	q := apigen.RelayQuota{Provider: p.Key, Host: hostOf(p.BaseURL), Origin: origin(p.BaseURL), Mode: modeOf(r), URL: r.Url, Bindings: apigen.RelayQuotaBindings{}, Reading: readingOf(r)}
	if _ = json.Unmarshal([]byte(r.Bindings), &q.Bindings); q.Bindings == nil {
		q.Bindings = apigen.RelayQuotaBindings{}
	}
	if q.Mode == apigen.RelayQuotaAuto && q.Reading.Source != apigen.RelayQuotaContract && q.Reading.Source != apigen.RelayQuotaCodexLB {
		if q.Reading.Source == apigen.RelayQuotaHeaders && s.cfg.Now().UnixMilli()-int64(val(q.Reading.ReadAt)) >= staleHeaders.Milliseconds() {
			q.Reading = readingOf(db.RelayQuota{}) // 重启前存下的，太久没有新的
		}
		s.mu.Lock()
		if o := s.observed[p.Key]; o != nil {
			if got, ok := o.reading(p.Key, s.cfg.Now()); ok {
				q.Reading = got
			}
		}
		s.mu.Unlock()
	}
	q.Checking = checking
	_, _, ok, err := s.cfg.Vault.Get(ctx, tokenName(p.Key))
	if err != nil && store.ReadFailed(err) {
		return q, err
	}
	q.HasToken = ok
	return q, nil
}

// Try 按给出的设置取一次，不保存；token 为 nil 时用存着的（地址还在同一个主机上才用）。
func (s *Service) Try(ctx context.Context, key string, in apigen.RelayQuotaTry) (apigen.RelayQuotaReading, error) {
	ps, err := s.providers(ctx)
	if err != nil {
		return apigen.RelayQuotaReading{}, err
	}
	p, ok := ps[key]
	if !ok || p.BaseURL == "" {
		return apigen.RelayQuotaReading{}, ErrNotFound
	}
	raw, token := "", ""
	switch in.Mode {
	case apigen.RelayQuotaURL, apigen.RelayQuotaSub2API:
		if raw, err = address(in.Mode, val(in.URL)); err != nil {
			return apigen.RelayQuotaReading{}, err
		}
		if in.Token != nil {
			token = strings.TrimSpace(*in.Token)
		} else if token, err = s.token(ctx, key, in.Mode, raw); err != nil {
			return apigen.RelayQuotaReading{}, err
		}
	case apigen.RelayQuotaAuto:
	default:
		return apigen.RelayQuotaReading{}, invalid("这种来源不用试")
	}
	// 主人刚改完接口再试，不能拿三十秒内的旧结果给他看
	s.forget(cmp.Or(raw, p.BaseURL))
	got, _ := s.ask(ctx, p, in.Mode, raw, token, "")
	if got.Error != nil && in.Mode == apigen.RelayQuotaAuto {
		s.mu.Lock()
		if o := s.observed[key]; o != nil {
			if h, ok := o.reading(key, s.cfg.Now()); ok {
				got = h
			}
		}
		s.mu.Unlock()
	}
	return got, nil
}

// Put 保存一个供应商的设置，并开始按新设置读取。
func (s *Service) Put(ctx context.Context, key string, in apigen.RelayQuotaUpdate) (apigen.RelayQuota, error) {
	token := strings.TrimSpace(val(in.Token))
	confirm := in.Mode == apigen.RelayQuotaSub2API && token != ""
	if !confirm {
		s.saveMu.Lock()
		defer s.saveMu.Unlock()
	}
	ps, err := s.providers(ctx)
	if err != nil {
		return apigen.RelayQuota{}, err
	}
	if ps[key].BaseURL == "" {
		return apigen.RelayQuota{}, ErrNotFound
	}
	if err := checkBindings(in.Bindings); err != nil {
		return apigen.RelayQuota{}, err
	}
	bindings, err := json.Marshal(in.Bindings)
	if err != nil {
		return apigen.RelayQuota{}, err
	}
	raw := strings.TrimSpace(val(in.URL))
	switch in.Mode {
	case apigen.RelayQuotaURL, apigen.RelayQuotaSub2API:
		if raw, err = address(in.Mode, raw); err != nil {
			return apigen.RelayQuota{}, err
		}
	case apigen.RelayQuotaAuto, apigen.RelayQuotaOff:
		raw = "" // 换回自动后，单独地址和它的令牌都不留
	default:
		return apigen.RelayQuota{}, invalid("不认识的来源")
	}
	if confirm {
		// 不持锁访问反代。确认权限期间可能改名，不能用旧配置把绑定迁回去。
		if _, err := confirmScoped(ctx, raw, token); err != nil {
			return apigen.RelayQuota{}, &RefusedError{Code: err.Code}
		}
		s.saveMu.Lock()
		defer s.saveMu.Unlock()
		ps, err = s.providers(ctx)
		if err != nil {
			return apigen.RelayQuota{}, err
		}
		if ps[key].BaseURL == "" {
			return apigen.RelayQuota{}, ErrNotFound
		}
	}
	p := ps[key]
	if _, err := s.reconcileLocked(ctx, ps); err != nil {
		return apigen.RelayQuota{}, err
	}
	old, err := s.row(ctx, key)
	if err != nil {
		return apigen.RelayQuota{}, err
	}
	switch {
	case raw != "" && token != "":
		if len(token) > 8192 {
			return apigen.RelayQuota{}, invalid("令牌太长")
		}
		u, _ := url.Parse(raw)
		if _, err := s.cfg.Vault.Put(ctx, tokenName(key), secrets.ModeProxy, token, []string{u.Hostname()}); err != nil {
			return apigen.RelayQuota{}, err
		}
	case raw == "" || in.Token != nil || in.Mode != modeOf(old) || origin(raw) != origin(old.Url):
		if _, err := s.cfg.Vault.Delete(ctx, tokenName(key)); err != nil {
			return apigen.RelayQuota{}, err
		}
	}
	reread := string(in.Mode) != string(modeOf(old)) || raw != old.Url || in.Token != nil
	if err := s.cfg.Store.Tx(ctx, func(q *db.Queries) error {
		if err := q.UpsertRelayQuotaSettings(ctx, db.UpsertRelayQuotaSettingsParams{Provider: key, BaseUrl: p.BaseURL, Mode: string(in.Mode), Url: raw, Bindings: string(bindings)}); err != nil {
			return err
		}
		if !reread {
			return nil
		}
		// 换了来源，上一份读数不再作数
		return q.UpsertRelayQuotaReading(ctx, db.UpsertRelayQuotaReadingParams{Provider: key, BaseUrl: p.BaseURL})
	}); err != nil {
		return apigen.RelayQuota{}, err
	}
	if reread {
		s.edits[key]++
	}
	r, err := s.row(ctx, key)
	if err != nil {
		return apigen.RelayQuota{}, err
	}
	if s.due(p, r, false) {
		s.start(p)
	}
	return s.view(ctx, p, r, s.flights[key] != nil)
}

// address 校验主人填的地址；sub2api 的收成根地址。
func address(mode apigen.RelayQuotaMode, raw string) (string, error) {
	if mode == apigen.RelayQuotaSub2API {
		return sub2apiBase(raw)
	}
	return checkURL(raw)
}

func checkBindings(b apigen.RelayQuotaBindings) error {
	if len(b) > 4*maxAccounts {
		return invalid("选的太多")
	}
	for key, list := range b {
		if len(key) > 1024 || len(list) > 1000 {
			return invalid("选的太多")
		}
		for _, v := range list {
			if v != "*" && !strings.HasPrefix(v, "brand:") && !strings.HasPrefix(v, "model:") || len(v) > 512 {
				return invalid("不认识的选项")
			}
		}
	}
	return nil
}

// Observe 记下一次模型响应里的限额响应头。每个模型请求都会调用：没有这些头时马上返回，落库在后台，出错只记日志。
func (s *Service) Observe(provider string, h http.Header) {
	now := s.cfg.Now()
	got, ok := fromHeaders(h, now)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	o := s.observed[provider]
	if o == nil {
		o = &observed{}
		s.observed[provider] = o
	}
	o.add(got)
	if o.pending || s.ctx.Err() != nil {
		return
	}
	o.pending = true
	wait := max(0, saveHeaders-now.Sub(time.UnixMilli(o.savedAt)))
	time.AfterFunc(wait, func() {
		if err := s.saveObserved(provider); err != nil && s.ctx.Err() == nil {
			slog.Warn("反代额度没能保存", "provider", provider, "err", err)
		}
	})
}

func (s *Service) saveObserved(key string) error {
	now := s.cfg.Now()
	s.mu.Lock()
	o := s.observed[key]
	if o == nil {
		s.mu.Unlock()
		return nil
	}
	o.pending, o.savedAt = false, now.UnixMilli()
	got, ok := o.reading(key, now)
	s.mu.Unlock()
	if !ok || s.ctx.Err() != nil {
		return nil
	}
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	ps, err := s.providers(s.ctx)
	if err != nil {
		return err
	}
	p, ok := ps[key]
	if !ok {
		return nil // 供应商已经删了
	}
	r, err := s.row(s.ctx, key)
	if err != nil {
		return err
	}
	if src := readingOf(r).Source; modeOf(r) != apigen.RelayQuotaAuto || src == apigen.RelayQuotaContract || src == apigen.RelayQuotaCodexLB {
		return nil
	}
	p.stamp = r.Probed // 只更新读数，认没认过接口不变
	return s.save(s.ctx, p, got, r.TriedAt)
}

func val[T any](p *T) T {
	if p == nil {
		var zero T
		return zero
	}
	return *p
}

func str(p *string) string { return val(p) }

func sortWindows(ws []apigen.RelayQuotaWindow) {
	slices.SortFunc(ws, func(a, b apigen.RelayQuotaWindow) int {
		if d := strings.Compare(str(a.Model), str(b.Model)); d != 0 {
			return d
		}
		return int(min(1, max(-1, val(a.WindowMs)-val(b.WindowMs))))
	})
}
