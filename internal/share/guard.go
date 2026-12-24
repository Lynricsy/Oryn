package share

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/realtime"
	"github.com/Lynricsy/Oryn/internal/redact"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// 公开分享里的密钥。创建分享时的扫描只看得到当时的内容和当时的密钥；之后写出的内容、之后才加入密钥表的值，都靠这里在匿名端
// 读取的那一刻遮掉。所有公开出口都经 scope.view（条目、补发、`.md`、工具参数、图片授权）或 mask.Text（标题、附件名、卡片）
// 与 mask.Raw / Stream（实时帧），没有旁路。
//
// 遮挡用 internal/redact（与协调者读线程同一套），占位符不带密钥名。主人创建时确认过可以公开的值不遮。

const (
	// maskLabel 是公开面上的占位标签：密钥名本身也不公开。
	maskLabel = "credential"
	// guardInterval 是后台检查（新内容里的命中、旧密文转换、访问计数落库）的周期。
	guardInterval = 20 * time.Second
	// loadRetry 是读密钥失败后多久内直接沿用失败结果，不逐个请求重试。
	loadRetry = time.Second
	// maxTextBlob 是会检查内容的文本类 blob（SVG 等）上限；更大的不公开。
	maxTextBlob = 16 << 20
)

// errPaused 是暂时读不到密钥时匿名面的应答：内容先不公开，恢复后自动补上。原因只给主人看。
var errPaused = &Error{Status: http.StatusServiceUnavailable, Code: "share_paused", Message: "temporarily unavailable, retry later"}

// mask 是某个分享在公开面上的遮挡规则（*mask 实现 realtime.PublicMask）。同一密钥集合、同一分享得到同一个指针。
type mask struct {
	red *redact.Redactor
	set *secrets.KnownSet
}

var _ realtime.PublicMask = (*mask)(nil)

func (m *mask) Raw(p json.RawMessage) json.RawMessage {
	out, _ := m.red.RawJSON(p)
	return out
}

func (m *mask) Text(s string) string    { return m.red.Text(s) }
func (m *mask) Partial(s string) string { return m.red.Partial(s) }
func (m *mask) Stream() *redact.Stream  { return m.red.Stream() }

// guard 缓存已知密钥集合与各分享的遮挡规则。
type guard struct {
	known *secrets.Known

	mu       sync.Mutex
	set      *secrets.KnownSet
	err      error
	failedAt time.Time
	// pausedAt 是连续失败从何时开始（毫秒；0 = 正常）。
	pausedAt int64
	masks    map[string]*mask

	// opens 是还没落库的访问次数。
	opensMu sync.Mutex
	opens   map[string]openCount

	// checked 是后台检查的进度（只由 Run 使用）。
	checked map[string]checkState
}

type openCount struct{ n, at int64 }

type checkState struct {
	set             *secrets.KnownSet
	rev, upto       int64
	masked, exposed int64
}

// current 返回与密钥表一致的集合；读不到时返回 errPaused。
func (s *Service) current(ctx context.Context) (*secrets.KnownSet, error) {
	g := &s.guard
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.set != nil && g.set.Rev == g.known.Rev() {
		return g.set, nil
	}
	if g.err != nil && time.Since(g.failedAt) < loadRetry {
		return nil, errPaused
	}
	set, err := g.known.Load(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if g.err == nil {
			g.pausedAt = s.now()
			slog.Warn("公开分享暂停：读不到已知密钥", "err", err)
		}
		g.err, g.failedAt = err, time.Now()
		return nil, errPaused
	}
	if g.err != nil {
		slog.Info("公开分享恢复")
	}
	g.set, g.err, g.pausedAt, g.masks = set, nil, 0, map[string]*mask{}
	return set, nil
}

// paused 返回正在暂停的起始时刻与原因（只含密钥名）；正常时 ok 为假。
func (s *Service) paused() (since int64, reason string, ok bool) {
	g := &s.guard
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.err == nil {
		return 0, "", false
	}
	return g.pausedAt, g.err.Error(), true
}

// maskOf 返回分享 sh 当前的遮挡规则。
func (s *Service) maskOf(ctx context.Context, sh db.ThreadShare) (*mask, error) {
	set, err := s.current(ctx)
	if err != nil {
		return nil, err
	}
	g := &s.guard
	g.mu.Lock()
	m := g.masks[sh.ID]
	g.mu.Unlock()
	if m != nil && m.set == set {
		return m, nil
	}
	allowed, err := s.allowedOf(ctx, set, sh)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("分享：读取确认过的值失败", "share", sh.ID, "err", err)
			return nil, errPaused
		}
		return nil, err
	}
	var keep func(id, text string) bool
	if len(allowed) > 0 {
		keep = func(id, text string) bool {
			return id != "" && allowed[id] || allowed[hex.EncodeToString(g.known.Digest(text))]
		}
	}
	m = &mask{red: set.Redactor.With(maskLabel, keep), set: set}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.set == set {
		if old := g.masks[sh.ID]; old != nil {
			return old, nil
		}
		g.masks[sh.ID] = m
	}
	return m, nil
}

// allowedOf 读出主人创建分享时确认过的值（摘要，十六进制）。
func (s *Service) allowedOf(ctx context.Context, set *secrets.KnownSet, sh db.ThreadShare) (map[string]bool, error) {
	if sh.Findings == 0 {
		return nil, nil
	}
	cur, err := s.st.Reader().GetThreadShare(ctx, sh.ID)
	if err != nil {
		return nil, err
	}
	if cur.AllowPending != 0 {
		// 升级前确认过的分享只记了处数：按创建时会扫到的内容与值重算一次
		if err := s.settleAllowed(ctx, set, cur); err != nil {
			return nil, err
		}
	}
	macs, err := s.st.Q.ListShareAllowed(ctx, sh.ID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(macs))
	for _, m := range macs {
		out[hex.EncodeToString(m)] = true
	}
	return out, nil
}

func (s *Service) settleAllowed(ctx context.Context, set *secrets.KnownSet, sh db.ThreadShare) error {
	sc, err := s.openScope(ctx, sh)
	if err != nil {
		return err
	}
	atts, err := s.publicAttachments(ctx, sc)
	if err != nil {
		return err
	}
	al := s.newAllowlist(set, sh.CreatedAt)
	al.text(sc.title)
	for _, a := range atts {
		al.text(a.Name)
	}
	if err := sc.eachBranchEntry(ctx, s.st.Reader(), publicPageBytes, func(e transcript.Entry) error {
		if e.TS == nil || *e.TS <= sh.CreatedAt {
			al.entry(e)
		}
		return nil
	}); err != nil {
		return err
	}
	return s.st.Tx(ctx, func(q *db.Queries) error {
		if err := al.save(ctx, q, sh.ID); err != nil {
			return err
		}
		return q.SetShareAllowReady(ctx, sh.ID)
	})
}

// allowlist 收集主人确认过的值：只收创建分享时的扫描（scan.go 的规则表与密钥库）会列给他看的那些；只有这里的规则才认得的
// 写法（各种编码、对话密钥）他没有见过，仍然遮掉。
type allowlist struct {
	s     *Service
	set   *secrets.KnownSet
	until int64
	macs  map[string]struct{}
}

// newAllowlist 只认 until（毫秒）之前就在密钥表里的值。
func (s *Service) newAllowlist(set *secrets.KnownSet, until int64) *allowlist {
	return &allowlist{s: s, set: set, until: until, macs: map[string]struct{}{}}
}

func (a *allowlist) entry(e transcript.Entry) { a.collect(string(e.Payload), true) }
func (a *allowlist) text(t string)            { a.collect(t, false) }

func (a *allowlist) collect(p string, isJSON bool) {
	if p == "" {
		return
	}
	var shown []string
	countMatches([]byte(p), nil, func(k matchKey, _ string, _ int) { shown = append(shown, k.value) })
	red := a.set.Redactor.With("", func(id, text string) bool {
		if id != "" {
			plain := text
			if strings.Contains(text, `\`) {
				_ = json.Unmarshal([]byte(`"`+text+`"`), &plain)
			}
			v, ok := a.set.Values[id]
			if ok && v.Since <= a.until && hex.EncodeToString(a.s.guard.known.Digest(plain)) == id {
				a.macs[id] = struct{}{}
			}
			return false
		}
		for _, sh := range shown {
			if strings.Contains(sh, text) || strings.Contains(text, sh) {
				a.macs[hex.EncodeToString(a.s.guard.known.Digest(text))] = struct{}{}
				break
			}
		}
		return false
	})
	if isJSON {
		red.RawJSON(json.RawMessage(p))
	} else {
		red.Text(p)
	}
}

func (a *allowlist) save(ctx context.Context, q *db.Queries, shareID string) error {
	for m := range a.macs {
		b, _ := hex.DecodeString(m)
		if err := q.InsertShareAllowed(ctx, db.InsertShareAllowedParams{ShareID: shareID, Mac: b}); err != nil {
			return err
		}
	}
	return nil
}

// openScope 是不遮挡的分享范围（检查与重算用）；公开读取一律用 scopeOf。
func (s *Service) openScope(ctx context.Context, sh db.ThreadShare) (*scope, error) {
	th, err := s.getThread(ctx, sh.ThreadID)
	if err != nil {
		return nil, err
	}
	if sh.Mode == string(apigen.ShareModeSnapshot) {
		return s.frozenScope(ctx, sh, th)
	}
	return s.branchScope(ctx, sh, th, th.LastSeq, th.LeafEntryID)
}

// textBlobHidden 报告文本类 blob（SVG 等）里有没有密钥：没法只遮一处，命中就整个不公开。栅格图片、音视频不检查内容。
func (m *mask) textBlobHidden(mime string, size int64, read func() ([]byte, error)) (bool, error) {
	mt, _, _ := strings.Cut(strings.ToLower(mime), ";")
	if !strings.HasPrefix(mt, "text/") && !strings.Contains(mt, "svg") && !strings.Contains(mt, "xml") && !strings.Contains(mt, "json") {
		return false, nil
	}
	if size > maxTextBlob {
		return true, nil
	}
	b, err := read()
	if err != nil {
		return false, err
	}
	return m.red.Text(string(b)) != string(b), nil
}

// ---- 主人看到的状态 ----

// hits 数出一段公开内容里会被遮住的处数。exposed 是其中曾以明文公开过的：它公开的时刻（at）早于遮挡开始，或早于控制面
// 知道这个值。同一处可能被几条规则命中，按值去重后仍以出现次数计。
func (m *mask) hits(sh db.ThreadShare, at int64, p string, isJSON bool) (out map[string]hit) {
	red := m.red.With(maskLabel, func(id, text string) bool {
		if m.red.Kept(id, text) {
			return true
		}
		if out == nil {
			out = map[string]hit{}
		}
		h := out[id]
		h.n++
		var since int64
		if v, ok := m.set.Values[id]; ok {
			since = v.Since
		}
		h.exposed = at < sh.ProtectedFrom || at < since
		out[id] = h
		return false
	})
	if isJSON {
		red.RawJSON(json.RawMessage(p))
	} else {
		red.Text(p)
	}
	return out
}

type hit struct {
	n       int64
	exposed bool
}

// publicSince 是内容从何时起能被匿名读到（毫秒）。
func publicSince(sh db.ThreadShare, ts *int64) int64 {
	if ts != nil && sh.Mode == string(apigen.ShareModeLive) {
		return max(*ts, sh.CreatedAt)
	}
	return sh.CreatedAt
}

// inspect 逐条检查 (after, 末尾] 的公开内容，把命中交给 visit；after 为 0 时也检查标题与附件名。返回检查到的 seq。
func (s *Service) inspect(ctx context.Context, sh db.ThreadShare, m *mask, after int64, visit func(e transcript.Entry, hits map[string]hit)) (int64, error) {
	sc, err := s.openScope(ctx, sh)
	if err != nil {
		return 0, err
	}
	if after == 0 {
		if h := m.hits(sh, sh.CreatedAt, sc.title, false); len(h) > 0 {
			visit(transcript.Entry{EntryID: titleFindingID}, h)
		}
		atts, err := s.publicAttachments(ctx, sc)
		if err != nil {
			return 0, err
		}
		for _, a := range atts {
			if h := m.hits(sh, max(sh.CreatedAt, a.CreatedAt), a.Name, false); len(h) > 0 {
				visit(transcript.Entry{EntryID: attachmentFindingPrefix + a.ID}, h)
			}
		}
	}
	err = sc.walkBranch(ctx, s.st.Reader(), after, publicPageBytes, sc.accept, func(e transcript.Entry) error {
		if h := m.hits(sh, publicSince(sh, e.TS), string(e.Payload), true); len(h) > 0 {
			visit(e, h)
		}
		return ctx.Err()
	})
	return sc.until, err
}

// Protection 对应 `GET shares/{id}/protection`：现在遮住了哪些、以前有没有以明文公开过、有没有访问记录、哪些没法检查。
func (s *Service) Protection(ctx context.Context, id string) (apigen.ShareProtectionReport, error) {
	sh, err := s.st.Reader().GetThreadShare(ctx, id)
	if errors.Is(err, sql.ErrNoRows) || err == nil && sh.RevokedAt != nil {
		return apigen.ShareProtectionReport{}, ErrNotFound
	}
	if err != nil {
		return apigen.ShareProtectionReport{}, err
	}
	m, err := s.maskOf(ctx, sh)
	if err != nil {
		return apigen.ShareProtectionReport{}, err
	}
	out := apigen.ShareProtectionReport{Items: []apigen.ShareProtectionItem{}}
	if _, err := s.inspect(ctx, sh, m, 0, func(e transcript.Entry, hits map[string]hit) {
		for id, h := range hits {
			out.Masked += int(h.n)
			if h.exposed {
				out.Exposed += int(h.n)
			}
			if len(out.Items) >= MaxFindings {
				out.Truncated = true
				continue
			}
			it := apigen.ShareProtectionItem{Seq: e.Seq, EntryID: e.EntryID, Count: int(h.n), Exposed: h.exposed, Kind: apigen.ShareProtectionItemKindFormat}
			if v, ok := m.set.Values[id]; ok {
				it.Kind = apigen.ShareProtectionItemKindRetired
				if v.Name != "" {
					it.Kind, it.SecretName = apigen.ShareProtectionItemKindSecret, &v.Name
				}
			}
			if msg, ok := transcript.ParseMessage(e); ok {
				if msg.Role != "" {
					it.Role = &msg.Role
				}
				if msg.ToolName != "" {
					it.Tool = &msg.ToolName
				}
			}
			out.Items = append(out.Items, it)
		}
	}); err != nil {
		return apigen.ShareProtectionReport{}, err
	}
	return out, nil
}

// protectionOf 是分享列表里的摘要；数字来自后台检查，最多落后一个检查周期。
func (s *Service) protectionOf(ctx context.Context, sh db.ThreadShare, th *db.Thread) (apigen.ShareProtection, error) {
	since, err := s.st.Reader().GetShareProtectionSince(ctx)
	if err != nil {
		return apigen.ShareProtection{}, err
	}
	n, at := s.pendingOpens(sh.ID)
	out := apigen.ShareProtection{
		Masked: int(sh.Masked), Exposed: int(sh.Exposed), RecordedFrom: sh.ProtectedFrom, Opens: int(sh.Opens + n),
		LastOpenAt: sh.LastOpenAt,
		// 记录旧密钥之前就有的内容：那之前换掉、删除的值认不出来
		OldContent: th != nil && th.CreatedAt < since,
	}
	if at > 0 {
		out.LastOpenAt = &at
	}
	if set, err := s.current(ctx); err == nil {
		out.LostKeys = set.Lost
	}
	if at, reason, ok := s.paused(); ok {
		out.Paused = &apigen.SharePaused{Since: at, Reason: reason}
	}
	return out, nil
}

// ---- 访问计数 ----

// opened 记一次匿名打开（第一页内容、实时连接或 `.md`）。只记次数与时间，不记访客的任何信息；后台落库。
func (s *Service) opened(shareID string) {
	g := &s.guard
	g.opensMu.Lock()
	defer g.opensMu.Unlock()
	if g.opens == nil {
		g.opens = map[string]openCount{}
	}
	g.opens[shareID] = openCount{g.opens[shareID].n + 1, s.now()}
}

func (s *Service) pendingOpens(shareID string) (n, at int64) {
	s.guard.opensMu.Lock()
	defer s.guard.opensMu.Unlock()
	c := s.guard.opens[shareID]
	return c.n, c.at
}

func (s *Service) flushOpens(ctx context.Context) error {
	g := &s.guard
	g.opensMu.Lock()
	pending := maps.Clone(g.opens)
	g.opensMu.Unlock()
	for id, c := range pending {
		if err := s.st.Q.AddShareOpens(ctx, db.AddShareOpensParams{N: c.n, At: c.at, ID: id}); err != nil {
			return err
		}
		g.opensMu.Lock()
		if left := g.opens[id]; left.n > c.n {
			g.opens[id] = openCount{left.n - c.n, left.at}
		} else {
			delete(g.opens, id)
		}
		g.opensMu.Unlock()
	}
	return nil
}

// ---- 后台检查 ----

// 通知的两级：每级对每个分享只发一次。
const (
	noticeMasked  = 1
	noticeExposed = 2
)

// Run 定期把旧密文换成指纹、检查各分享的新内容并落库访问计数，直到 ctx 结束。
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(guardInterval)
	defer t.Stop()
	for {
		if err := s.Sweep(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("分享：后台检查失败，下次重试", "err", err)
		}
		select {
		case <-ctx.Done():
			flush, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			_ = s.flushOpens(flush)
			cancel()
			return
		case <-t.C:
		}
	}
}

// Sweep 执行一轮后台检查（测试直接调用）。
func (s *Service) Sweep(ctx context.Context) error {
	err := errors.Join(s.guard.known.Drain(ctx), s.flushOpens(ctx))
	rows, e := s.st.Reader().ListSharesToCheck(ctx)
	if e != nil {
		return errors.Join(err, e)
	}
	if s.guard.checked == nil {
		s.guard.checked = map[string]checkState{}
	}
	live := make(map[string]bool, len(rows))
	var masked, exposed []db.ThreadShare
	for _, r := range rows {
		sh := r.ThreadShare
		live[sh.ID] = true
		level, e := s.check(ctx, sh, r.LastSeq, r.TranscriptRev)
		if e != nil {
			err = errors.Join(err, e)
			continue
		}
		if level == 0 {
			continue
		}
		if int64(level) <= sh.Notified {
			continue
		}
		if level == noticeExposed {
			exposed = append(exposed, sh)
		} else {
			masked = append(masked, sh)
		}
	}
	maps.DeleteFunc(s.guard.checked, func(id string, _ checkState) bool { return !live[id] })
	return errors.Join(err, s.notify(ctx, exposed, true), s.notify(ctx, masked, false))
}

// check 检查一个分享还没看过的内容（密钥集合变了或转录被重写时从头检查），返回应通知到的级别。
func (s *Service) check(ctx context.Context, sh db.ThreadShare, lastSeq, rev int64) (int, error) {
	m, err := s.maskOf(ctx, sh)
	if err != nil {
		return 0, err
	}
	st := s.guard.checked[sh.ID]
	prev := st.set
	if st.set != m.set || st.rev != rev {
		st = checkState{set: m.set, rev: rev}
	} else if lastSeq <= st.upto || sh.Mode == string(apigen.ShareModeSnapshot) {
		return 0, nil
	}
	before := st
	upto, err := s.inspect(ctx, sh, m, st.upto, func(_ transcript.Entry, hits map[string]hit) {
		for _, h := range hits {
			st.masked += h.n
			if h.exposed {
				st.exposed += h.n
			}
		}
	})
	if err != nil {
		return 0, err
	}
	st.upto = max(upto, 1)
	if st.masked != sh.Masked || st.exposed > sh.Exposed || before.upto == 0 {
		if err := s.st.Q.SetShareChecked(ctx, db.SetShareCheckedParams{CheckedSeq: st.upto, Masked: st.masked, Exposed: st.exposed, ID: sh.ID}); err != nil {
			return 0, err
		}
		s.th.Publish(ctx, sh.ThreadID)
	}
	s.guard.checked[sh.ID] = st
	// 新加入的密钥在旧内容里也有：让开着的页面重新拉取遮挡后的版本
	if prev != nil && prev != m.set && st.masked > sh.Masked {
		s.hub.ResetPublic(sh.ID)
	}
	switch {
	case st.exposed > 0:
		return noticeExposed, nil
	case st.masked > 0:
		return noticeMasked, nil
	}
	return 0, nil
}

func (s *Service) notify(ctx context.Context, shares []db.ThreadShare, exposed bool) error {
	if len(shares) == 0 || s.cfg.Notify == nil {
		return nil
	}
	if err := s.cfg.Notify(ctx, Notice{Shares: shares, Exposed: exposed}); err != nil {
		return err
	}
	level := int64(noticeMasked)
	if exposed {
		level = noticeExposed
	}
	for _, sh := range shares {
		if _, err := s.st.Q.SetShareNotified(ctx, db.SetShareNotifiedParams{Level: level, ID: sh.ID}); err != nil {
			return err
		}
	}
	return nil
}

// Notice 是一轮检查里新发现的、需要告诉主人的分享。
type Notice struct {
	Shares []db.ThreadShare
	// Exposed 为真表示其中有密钥曾以明文公开过（应更换），否则只是新内容里的密钥已被遮住。
	Exposed bool
}
