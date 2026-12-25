package artifacts

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/portalhost"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 访问级别。
const (
	AccessPrivate = "private"
	AccessCode    = "code"
	AccessPublic  = "public"
)

// PublishPathPrefix 是主域回退模式下发布页的挂载前缀：发布根是 `<public_url>/p/<slug>/`。
const PublishPathPrefix = "/p/"

const (
	// codeAlphabet 是访问码的字母表（去掉易混的 0 o 1 l i）。
	codeAlphabet = "23456789abcdefghjkmnpqrstuvwxyz"
	// codeLen 是访问码的长度。
	codeLen = 4
	// MaxCodeFailures 是连续输错多少次后锁定访问码（换码才解锁）。
	MaxCodeFailures = 10
	// scanMaxFileBytes 是发布前密钥扫描的单文件上限，更大的文件不扫。
	scanMaxFileBytes = 2 << 20
)

// scanExts 是发布前做密钥扫描的文本文件扩展名。
var scanExts = map[string]bool{
	".html": true, ".htm": true, ".css": true, ".js": true, ".mjs": true, ".json": true,
	".svg": true, ".md": true, ".txt": true, ".csv": true, ".xml": true,
}

// 访问码页（步骤 8.2）用到的结果。
var (
	ErrCodeWrong  = errors.New("artifacts: 访问码不对")
	ErrCodeLocked = errors.New("artifacts: 访问码被输错太多次，已锁定")
)

// ScanError 是发布为 code / public 时密钥扫描有命中且请求没有确认（REST 映射为 409 secrets_found）。
type ScanError struct{ Scan apigen.ShareScan }

func (e *ScanError) Error() string { return "secrets_found: 这个版本里有疑似密钥" }

// PublishConfig 是发布的配置（server 注入）。
type PublishConfig struct {
	// Base 决定发布地址：配置了 portal_domain 时是 `p-<slug>.<portal_domain>`，否则是主域的 /p/<slug>/。
	Base portalhost.Base
	// GrantKey 是授权令牌的 HMAC 密钥（DeriveGrantKey(orb 令牌主密钥)）。
	GrantKey []byte
	// Scan 对一组文件做密钥扫描（share.Service.ScanContent）；nil = 不扫描。
	Scan func(ctx context.Context, files map[string][]byte) (apigen.ShareScan, error)
	// Visitors 返回某个发布页当前的访客数（步骤 8.2 的心跳计数）；nil = 0。
	Visitors func(slug string) int
}

// ConfigurePublishing 打开发布功能，并开始让跟随的发布记录随新版本推进（步骤 8.4）；须在服务对外提供之前调用，只调用一次。
func (s *Service) ConfigurePublishing(cfg PublishConfig) {
	s.pub = &cfg
	s.OnVersion(s.followVersion)
}

func (s *Service) publishing() (*PublishConfig, error) {
	if s.pub == nil || len(s.pub.GrantKey) == 0 {
		return nil, errors.New("artifacts: 发布未配置")
	}
	return s.pub, nil
}

// Publication 是一条发布记录。
type Publication struct {
	ID, ArtifactID, Slug, Access string
	// Code 是访问码（没有生成过时为空）。
	Code       string
	CodeGen    int64
	CodeLocked bool
	Version    int
	Follow     bool
	// PendingVersion 是跟随时遇到疑似密钥、等待确认的版本；0 表示没有。
	PendingVersion       int
	CreatedAt, UpdatedAt time.Time
	// URL 是发布根地址；Visitors 是当前访客数。
	URL      string
	Visitors int
}

// API 返回 REST 表示（访问码只在 access = code 时给出）。
func (p Publication) API() apigen.ArtifactPublication {
	out := apigen.ArtifactPublication{
		ID: p.ID, URL: p.URL, Access: apigen.ArtifactAccess(p.Access), CodeLocked: p.CodeLocked,
		Version: p.Version, Follow: p.Follow, Visitors: p.Visitors,
		CreatedAt: p.CreatedAt.UnixMilli(), UpdatedAt: p.UpdatedAt.UnixMilli(),
	}
	if p.Access == AccessCode && p.Code != "" {
		out.Code = &p.Code
	}
	if p.PendingVersion > 0 {
		out.PendingVersion = &p.PendingVersion
	}
	return out
}

// publishRoot 返回发布根地址。
func (c *PublishConfig) publishRoot(slug string) string {
	if c.Base.Enabled() {
		return c.Base.ArtifactURL('p', slug)
	}
	return c.Base.Origin + PublishPathPrefix + slug + "/"
}

func (c *PublishConfig) fromPubRow(r db.ArtifactPublication) Publication {
	p := Publication{
		ID: r.ID, ArtifactID: r.ArtifactID, Slug: r.Slug, Access: r.Access, Code: deref(r.Code), CodeGen: r.CodeGen,
		CodeLocked: r.CodeLocked != 0, Version: int(r.Version), Follow: r.Follow != 0,
		CreatedAt: time.UnixMilli(r.CreatedAt), UpdatedAt: time.UnixMilli(r.UpdatedAt),
		URL: c.publishRoot(r.Slug),
	}
	if r.PendingVersion != nil {
		p.PendingVersion = int(*r.PendingVersion)
	}
	if c.Visitors != nil {
		p.Visitors = c.Visitors(r.Slug)
	}
	return p
}

func validAccess(a string) bool { return a == AccessPrivate || a == AccessCode || a == AccessPublic }

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// newCode 返回一个新访问码（拒绝采样，字母表里每个字符等概率）。
func newCode() string {
	const limit = 256 - 256%len(codeAlphabet)
	out := make([]byte, 0, codeLen)
	var buf [8]byte
	for len(out) < codeLen {
		_, _ = rand.Read(buf[:])
		for _, b := range buf {
			if int(b) < limit && len(out) < codeLen {
				out = append(out, codeAlphabet[int(b)%len(codeAlphabet)])
			}
		}
	}
	return string(out)
}

// pubLock 串行化同一 artifact 的发布记录读改写（与版本写入用不同的键）。
func (s *Service) pubLock(id string) func() { return s.locks.lock("publish:" + id) }

// Publication 返回 artifact 的发布记录；未发布时为 nil。
func (s *Service) Publication(ctx context.Context, id string) (*Publication, error) {
	cfg, err := s.publishing()
	if err != nil {
		return nil, err
	}
	if _, err := getRow(ctx, s.st.Q, id); err != nil {
		return nil, err
	}
	r, err := s.st.Q.GetArtifactPublication(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p := cfg.fromPubRow(r)
	return &p, nil
}

// PublicationBySlug 按 slug 取发布记录（发布页用）；不存在 → not_found。
func (s *Service) PublicationBySlug(ctx context.Context, slug string) (Publication, error) {
	cfg, err := s.publishing()
	if err != nil {
		return Publication{}, err
	}
	r, err := s.st.Q.GetArtifactPublicationBySlug(ctx, slug)
	if errors.Is(err, sql.ErrNoRows) {
		return Publication{}, opErr(CodeNotFound, "这个页面已不在线上。")
	}
	if err != nil {
		return Publication{}, err
	}
	return cfg.fromPubRow(r), nil
}

// PublishedArtifact 是发布列表的一项。
type PublishedArtifact struct {
	Artifact    Artifact
	Publication Publication
}

// Publications 列出全部发布记录（附 artifact），最近更新的在前。
func (s *Service) Publications(ctx context.Context) ([]PublishedArtifact, error) {
	cfg, err := s.publishing()
	if err != nil {
		return nil, err
	}
	rows, err := s.st.Q.ListArtifactPublications(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]PublishedArtifact, 0, len(rows))
	for _, r := range rows {
		a := fromRow(r.Artifact)
		a.Published = r.ArtifactPublication.Access
		out = append(out, PublishedArtifact{Artifact: a, Publication: cfg.fromPubRow(r.ArtifactPublication)})
	}
	return out, nil
}

// PublicationUsage 返回全部已发布版本的大小之和。
func (s *Service) PublicationUsage(ctx context.Context) (int64, error) {
	return s.st.Q.ArtifactPublicationUsage(ctx)
}

// PublishParams 是 Publish 的参数。Version 为 nil 时新建取最新版本，更新时不变。Follow 为 nil 时：给了 Version 就固定在那一版，
// 之后的新版本不会自动发布（确认 pending_version 时不变）；没给 Version 时新建为跟随，更新时不变。
type PublishParams struct {
	Access              string
	Version             *int
	Follow              *bool
	AcknowledgeFindings bool
	// Revision 非 nil 时，只在发布设置仍是这一份（见 pubRevision）时生效，否则回 CodePublicationChanged。
	Revision *string
}

// PublishPlan 是一次发布会做的事：把哪一版发布出去、之后是否跟随。
type PublishPlan struct {
	Version int
	Follow  bool
	// Head 是此刻的最新版本。
	Head int
	// StopsFollow 为真表示现在的发布在跟随，这次会关掉它。
	StopsFollow bool
	// Acknowledged 为真表示 AcknowledgeFindings 对 Version 这一版算数（见 Publish）。
	Acknowledged bool
	// Revision 是得出这份计划时的发布设置；连同计划交回 Publish，期间设置变了就不会生效。
	Revision string
}

// PlanPublish 算出 Publish(p) 此刻会做什么，不改任何东西；给主人确认之前用。
func (s *Service) PlanPublish(ctx context.Context, id string, p PublishParams) (PublishPlan, error) {
	if _, err := s.publishing(); err != nil {
		return PublishPlan{}, err
	}
	if !validAccess(p.Access) {
		return PublishPlan{}, opErr(CodeInvalid, "access 必须是 private、code 或 public。")
	}
	defer s.pubLock(id)()
	a, cur, version, follow, err := s.resolvePublish(ctx, id, p)
	if err != nil {
		return PublishPlan{}, err
	}
	return PublishPlan{
		Version: int(version), Follow: follow, Head: int(a.Head), StopsFollow: cur != nil && cur.Follow != 0 && !follow,
		Acknowledged: s.acknowledged(id, version, p), Revision: pubRevision(cur),
	}, nil
}

// resolvePublish 读出 artifact 与它的发布记录（未发布时 cur 为 nil），定下 p 要发布的版本与是否跟随。调用方持有 pubLock。
func (s *Service) resolvePublish(ctx context.Context, id string, p PublishParams) (a db.Artifact, cur *db.ArtifactPublication, version int64, follow bool, err error) {
	if a, err = getRow(ctx, s.st.Q, id); err != nil {
		return
	}
	row, err := s.st.Q.GetArtifactPublication(ctx, id)
	switch {
	case err == nil:
		cur = &row
	case !errors.Is(err, sql.ErrNoRows):
		return
	case a.DeletedAt != nil:
		return a, nil, 0, false, deletedErr(id)
	}
	version, follow, err = a.Head, true, nil
	if cur != nil {
		version, follow = cur.Version, cur.Follow != 0
	}
	if p.Version != nil {
		if *p.Version < 1 {
			return a, cur, 0, false, opErr(CodeInvalid, "version 必须从 1 开始。")
		}
		if version, err = resolveVersion(a, *p.Version); err != nil {
			return
		}
		if cur == nil || cur.PendingVersion == nil || version != *cur.PendingVersion {
			follow = false
		}
	}
	if p.Follow != nil {
		follow = *p.Follow
	}
	return a, cur, version, follow, nil
}

// acknowledged 报告 p 的确认对 version 算数：带 version 的确认豁免那个版本；不带的只豁免上次被挡下、命中已给用户看过的版本。
func (s *Service) acknowledged(id string, version int64, p PublishParams) bool {
	return p.AcknowledgeFindings && (p.Version != nil || s.rejects.is(id, version))
}

// pubRevision 标出一份发布设置：哪条记录、访问方式（改访问方式或换码时 code_gen 加一）、是否跟随、发布的版本。
func pubRevision(cur *db.ArtifactPublication) string {
	if cur == nil {
		return "none"
	}
	return fmt.Sprintf("%s.%s.%d.%d.%d", cur.ID, cur.Access, cur.CodeGen, cur.Follow, cur.Version)
}

// atRevision 报告发布设置仍是 rev 那一份。跟随推进换到更新的版本不算设置变了。
func atRevision(cur *db.ArtifactPublication, rev string) bool {
	if pubRevision(cur) == rev {
		return true
	}
	if cur == nil || cur.Follow == 0 {
		return false
	}
	head, tail := rev[:strings.LastIndexByte(rev, '.')+1], rev[strings.LastIndexByte(rev, '.')+1:]
	v, err := strconv.ParseInt(tail, 10, 64)
	then := *cur
	then.Version = v
	return err == nil && head != "" && v < cur.Version && pubRevision(&then) == rev
}

// Publish 发布 artifact 或更新它的发布记录。发布为 code / public 时，若暴露面变大（新建、换版本或从 private 改来）
// 且没有确认（不带 version 的确认只对上次被挡下的那个版本算数，见 scanRejects），先对该版本做密钥扫描，
// 有命中回 *ScanError。改访问级别时 code_gen 加一（已发出的授权失效）；
// 改成 code 而还没有访问码时生成一个。回收站里的 artifact 不能新发布，已有的发布记录仍可修改。
func (s *Service) Publish(ctx context.Context, id string, p PublishParams) (Publication, error) {
	cfg, err := s.publishing()
	if err != nil {
		return Publication{}, err
	}
	if !validAccess(p.Access) {
		return Publication{}, opErr(CodeInvalid, "access 必须是 private、code 或 public。")
	}
	defer s.pubLock(id)()
	a, row, version, follow, err := s.resolvePublish(ctx, id, p)
	if err != nil {
		return Publication{}, err
	}
	if p.Revision != nil && !atRevision(row, *p.Revision) {
		return Publication{}, opErr(CodePublicationChanged, "发布设置在这期间改过，这次没有生效。")
	}
	exists, cur := row != nil, db.ArtifactPublication{}
	if exists {
		cur = *row
	}

	exposed := p.Access != AccessPrivate && (!exists || cur.Version != version || cur.Access == AccessPrivate)
	if exposed && !s.acknowledged(id, version, p) && cfg.Scan != nil {
		files, err := s.scanFiles(ctx, id, int(version))
		if err != nil {
			return Publication{}, err
		}
		res, err := cfg.Scan(ctx, files)
		if err != nil {
			return Publication{}, err
		}
		if len(res.Findings) > 0 {
			s.rejects.set(id, version)
			return Publication{}, &ScanError{Scan: res}
		}
	}

	now := s.now().UnixMilli()
	if !exists {
		ins := db.InsertArtifactPublicationParams{
			ID: ids.ArtifactPublication(), ArtifactID: id, Slug: newToken(), Access: p.Access,
			Version: version, Follow: boolInt(follow), CreatedAt: now, UpdatedAt: now,
		}
		if p.Access == AccessCode {
			c := newCode()
			ins.Code = &c
		}
		if err := s.st.Q.InsertArtifactPublication(ctx, ins); err != nil {
			return Publication{}, err
		}
	} else {
		upd := db.UpdateArtifactPublicationParams{
			ArtifactID: id, Access: p.Access, Code: cur.Code, CodeGen: cur.CodeGen, CodeFailures: cur.CodeFailures,
			CodeLocked: cur.CodeLocked, Version: version, Follow: boolInt(follow), PendingVersion: cur.PendingVersion, UpdatedAt: now,
		}
		if cur.Access != p.Access {
			upd.CodeGen++
		}
		if p.Access == AccessCode && cur.Code == nil {
			c := newCode()
			upd.Code, upd.CodeFailures, upd.CodeLocked = &c, 0, 0
		}
		// 发布到了等待确认的版本（或更新的版本），等待随之结束
		if cur.PendingVersion != nil && version >= *cur.PendingVersion {
			upd.PendingVersion = nil
		}
		if err := s.st.Q.UpdateArtifactPublication(ctx, upd); err != nil {
			return Publication{}, err
		}
	}
	s.rejects.forget(id)
	if !exists || cur.Access != p.Access {
		s.changed()
	}
	r, err := s.st.Q.GetArtifactPublication(ctx, id)
	if err != nil {
		return Publication{}, err
	}
	// 跟随且没指定版本（如重新打开跟随），或主人确认过的跟随发布（卡面写明已有的更新版本也会公开）落后于最新版本：交给跟随推进追平（扫描与等待确认照常），
	// worker 落库要拿 pubLock，在这次调用返回之后才进行
	if r.Follow != 0 && (p.Version == nil || p.Revision != nil) && r.Version < a.Head {
		s.followVersion(id, 0)
	}
	return cfg.fromPubRow(r), nil
}

// scanFiles 读出某个版本里要做密钥扫描的文本文件（按扩展名，单文件不超过 2 MiB）。
func (s *Service) scanFiles(ctx context.Context, id string, version int) (map[string][]byte, error) {
	fs, err := s.Files(ctx, id, version)
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	for _, f := range fs {
		if f.Size > scanMaxFileBytes || !scanExts[strings.ToLower(path.Ext(f.Path))] {
			continue
		}
		b, _, err := s.ReadFile(ctx, id, version, f.Path)
		if err != nil {
			return nil, err
		}
		out[f.Path] = b
	}
	return out, nil
}

// scanRejects 记每个 artifact 最近一次被密钥扫描挡下的版本；零值可用。不带 version 的确认（acknowledgeFindings）
// 只豁免这个版本：用户看命中到确认之间 head 前进或跟随推进了，要发布的就是没给用户看过的版本，重新扫描。
// 只在进程内：重启后表空，不带 version 的确认重新扫描，有命中再回一次 409（失败关闭）。
type scanRejects struct {
	mu sync.Mutex
	m  map[string]int64
}

func (r *scanRejects) set(id string, version int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.m == nil {
		r.m = map[string]int64{}
	}
	r.m[id] = version
}

func (r *scanRejects) is(id string, version int64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.m[id]
	return ok && v == version
}

// forget 在发布成功、取消发布或 artifact 删除后清掉条目，表不只增不减。
func (r *scanRejects) forget(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.m, id)
}

// RotateCode 换一个访问码：旧码与已发出的授权随即失效（code_gen 加一），并解除锁定。
func (s *Service) RotateCode(ctx context.Context, id string) (Publication, error) {
	cfg, err := s.publishing()
	if err != nil {
		return Publication{}, err
	}
	defer s.pubLock(id)()
	if _, err := getRow(ctx, s.st.Q, id); err != nil {
		return Publication{}, err
	}
	cur, err := s.st.Q.GetArtifactPublication(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Publication{}, opErr(CodeNotFound, "artifact %s 还没有发布。", id)
	}
	if err != nil {
		return Publication{}, err
	}
	c := newCode()
	upd := db.UpdateArtifactPublicationParams{
		ArtifactID: id, Access: cur.Access, Code: &c, CodeGen: cur.CodeGen + 1, CodeFailures: 0, CodeLocked: 0,
		Version: cur.Version, Follow: cur.Follow, PendingVersion: cur.PendingVersion, UpdatedAt: s.now().UnixMilli(),
	}
	if err := s.st.Q.UpdateArtifactPublication(ctx, upd); err != nil {
		return Publication{}, err
	}
	r, err := s.st.Q.GetArtifactPublication(ctx, id)
	if err != nil {
		return Publication{}, err
	}
	return cfg.fromPubRow(r), nil
}

// Unpublish 取消发布（删掉发布记录，链接随即失效）；没有发布时什么都不做。
func (s *Service) Unpublish(ctx context.Context, id string) error {
	defer s.pubLock(id)()
	if _, err := getRow(ctx, s.st.Q, id); err != nil {
		return err
	}
	n, err := s.st.Q.DeleteArtifactPublication(ctx, id)
	if err != nil {
		return err
	}
	s.rejects.forget(id)
	if n > 0 {
		s.changed()
	}
	return nil
}

// DeleteAndUnpublish 把 artifact 移到「最近删除」，并在同一事务里取消发布。编辑占用的处理同 Delete（locked 时发布不变）。
func (s *Service) DeleteAndUnpublish(ctx context.Context, id string) (Artifact, error) {
	unlock := s.locks.lock(officeKey(id))
	defer unlock()
	defer s.pubLock(id)()
	r, err := getRow(ctx, s.st.Q, id)
	if err != nil {
		return Artifact{}, err
	}
	if r.DeletedAt == nil {
		if err := s.officeVacate(ctx, id); err != nil {
			return Artifact{}, err
		}
	}
	changed := false
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		if r.DeletedAt == nil {
			now := s.now().UnixMilli()
			if _, err := q.SetArtifactDeleted(ctx, db.SetArtifactDeletedParams{ID: id, DeletedAt: &now}); err != nil {
				return err
			}
			changed = true
		}
		n, err := q.DeleteArtifactPublication(ctx, id)
		if n > 0 {
			changed = true
		}
		return err
	})
	if err != nil {
		return Artifact{}, err
	}
	s.rejects.forget(id)
	if changed {
		s.changed()
	}
	return s.Get(ctx, id)
}

// grantURL 返回带授权段的发布地址 `<发布根>~<授权>/`。
func (c *PublishConfig) grantURL(slug, grant string) string {
	return c.publishRoot(slug) + "~" + grant + "/"
}

// Grant 给所有者签发一个打开发布页的授权（有效 GrantTTL），返回带授权段的地址。
func (s *Service) Grant(ctx context.Context, slug string) (string, error) {
	cfg, err := s.publishing()
	if err != nil {
		return "", err
	}
	p, err := s.PublicationBySlug(ctx, slug)
	if err != nil {
		return "", err
	}
	return cfg.grantURL(slug, MakeGrant(cfg.GrantKey, slug, p.CodeGen, s.now().Add(GrantTTL))), nil
}

// GrantValid 报告授权对这条发布记录当前是否有效（签名、slug、访问码代数与有效期）。
func (s *Service) GrantValid(p Publication, grant string) bool {
	cfg, err := s.publishing()
	if err != nil {
		return false
	}
	return VerifyGrant(cfg.GrantKey, grant, p.Slug, p.CodeGen, s.now())
}

// UnlockCode 用访问码换授权（访问码页用）。码对：清零失败计数并返回授权；码错：失败计数加一，
// 到 MaxCodeFailures 次锁定，回 ErrCodeWrong 或 ErrCodeLocked；已锁定时直接回 ErrCodeLocked。
func (s *Service) UnlockCode(ctx context.Context, slug, code string) (string, error) {
	cfg, err := s.publishing()
	if err != nil {
		return "", err
	}
	p, err := s.PublicationBySlug(ctx, slug)
	if err != nil {
		return "", err
	}
	// 与换码、改访问级别串行，并让并发的猜测逐个计数
	defer s.pubLock(p.ArtifactID)()
	if p, err = s.PublicationBySlug(ctx, slug); err != nil {
		return "", err
	}
	if p.Access != AccessCode {
		return "", opErr(CodeInvalid, "这个页面不需要访问码。")
	}
	if p.CodeLocked {
		return "", ErrCodeLocked
	}
	code = strings.ToLower(strings.TrimSpace(code))
	if p.Code != "" && hmac.Equal([]byte(code), []byte(p.Code)) {
		if err := s.st.Q.ResetArtifactPublicationCodeFailures(ctx, slug); err != nil {
			return "", err
		}
		return MakeGrant(cfg.GrantKey, slug, p.CodeGen, s.now().Add(GrantTTL)), nil
	}
	r, err := s.st.Q.FailArtifactPublicationCode(ctx, db.FailArtifactPublicationCodeParams{Max: MaxCodeFailures, Slug: slug})
	if err != nil {
		return "", err
	}
	if r.CodeLocked != 0 {
		return "", ErrCodeLocked
	}
	return "", ErrCodeWrong
}

// followTimeout 是一轮跟随推进（含密钥扫描）的上限。
const followTimeout = 2 * time.Minute

// followRetry 是跟随推进失败后多久再试。
const followRetry = time.Minute

// follows 是跟随发布的后台推进状态；零值可用。同一 artifact 至多一个 worker，处理期间到来的新版本
// 只记一个「再来一轮」，worker 每轮都取当时的最新版本，所以中间的版本自然被跳过。
type follows struct {
	mu    sync.Mutex
	busy  map[string]bool
	again map[string]bool
	wg    sync.WaitGroup
	// afterScan 只给测试用：扫描完、落库之前调用。
	afterScan func()
}

// followVersion 是新版本监听者：在写入方的调用栈里只登记，扫描与落库交给后台 worker。
func (s *Service) followVersion(id string, _ int) {
	f := &s.follow
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.busy[id] {
		if f.again == nil {
			f.again = map[string]bool{}
		}
		f.again[id] = true
		return
	}
	if f.busy == nil {
		f.busy = map[string]bool{}
	}
	f.busy[id] = true
	f.wg.Add(1)
	go s.followLoop(id)
}

func (s *Service) followLoop(id string) {
	f := &s.follow
	defer f.wg.Done()
	for {
		ctx, cancel := context.WithTimeout(context.Background(), followTimeout)
		if err := s.advanceFollow(ctx, id); err != nil {
			// 例如密钥暂时读不出来、没法检查：公开的仍是旧版本，过一会儿再试
			slog.Warn("artifacts: 跟随发布推进失败，稍后重试", "artifact", id, "err", err)
			time.AfterFunc(followRetry, func() { s.followVersion(id, 0) })
		}
		cancel()
		f.mu.Lock()
		if f.again[id] {
			delete(f.again, id)
			f.mu.Unlock()
			continue
		}
		delete(f.busy, id)
		f.mu.Unlock()
		return
	}
}

// RecoverFollow 在启动时把落后于最新版本的跟随发布记录交给跟随推进：补上次推进没落库就退出或推进失败的那些。
// 发布未配置时什么都不做。
func (s *Service) RecoverFollow(ctx context.Context) {
	if _, err := s.publishing(); err != nil {
		return
	}
	rows, err := s.st.Q.ListArtifactPublications(ctx)
	if err != nil {
		slog.Warn("artifacts: 列出发布记录失败", "err", err)
		return
	}
	for _, r := range rows {
		if p := r.ArtifactPublication; p.Follow != 0 && p.Version < r.Artifact.Head {
			s.followVersion(p.ArtifactID, 0)
		}
	}
}

// waitFollow 等到当前没有跟随推进在进行（测试用）。
func (s *Service) waitFollow() { s.follow.wg.Wait() }

// advanceFollow 把跟随的发布记录推到最新版本。private 直接推进；code / public 先扫描最新版本：
// 有命中则不推进、把 pending_version 记为它（等用户确认），无命中则推进并清掉 pending_version。
// 扫描在锁外进行，落库前在 pubLock 下重读记录：期间被取消发布、关了跟随、手动换到不更旧的版本时都不动它，
// version 永不倒退；访问级别从 private 被改成 code / public（这轮没扫描）时重来一轮。
func (s *Service) advanceFollow(ctx context.Context, id string) error {
	cfg, err := s.publishing()
	if err != nil {
		return nil
	}
	for {
		row, err := s.st.Q.GetArtifactPublication(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		a, err := s.st.Q.GetArtifact(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		head := a.Head
		if row.Follow == 0 || row.Version >= head {
			return nil
		}
		scanned := row.Access != AccessPrivate
		flagged := false
		if scanned {
			if row.PendingVersion != nil && *row.PendingVersion == head {
				flagged = true // 这个版本已经扫过并在等确认
			} else if cfg.Scan != nil {
				files, err := s.scanFiles(ctx, id, int(head))
				if err != nil {
					return err
				}
				res, err := cfg.Scan(ctx, files)
				if err != nil {
					return err
				}
				flagged = len(res.Findings) > 0
			}
		}
		if s.follow.afterScan != nil {
			s.follow.afterScan()
		}
		retry, err := s.applyFollow(ctx, id, head, scanned, flagged)
		if err != nil || !retry {
			return err
		}
	}
}

// applyFollow 在 pubLock 下重读发布记录并落下这一轮的结果；retry 为真表示需要重新扫描再来。
func (s *Service) applyFollow(ctx context.Context, id string, head int64, scanned, flagged bool) (retry bool, err error) {
	defer s.pubLock(id)()
	cur, err := s.st.Q.GetArtifactPublication(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if cur.Follow == 0 || cur.Version >= head {
		return false, nil
	}
	private := cur.Access == AccessPrivate
	if !private && !scanned {
		return true, nil
	}
	upd := db.UpdateArtifactPublicationParams{
		ArtifactID: id, Access: cur.Access, Code: cur.Code, CodeGen: cur.CodeGen, CodeFailures: cur.CodeFailures,
		CodeLocked: cur.CodeLocked, Version: cur.Version, Follow: cur.Follow, PendingVersion: cur.PendingVersion,
		UpdatedAt: s.now().UnixMilli(),
	}
	if !private && flagged {
		if cur.PendingVersion != nil && *cur.PendingVersion == head {
			return false, nil
		}
		upd.PendingVersion = &head
	} else {
		upd.Version, upd.PendingVersion = head, nil
	}
	if err := s.st.Q.UpdateArtifactPublication(ctx, upd); err != nil {
		return false, err
	}
	s.changed()
	return false, nil
}

// autoPublish 在 owner.auto_publish_artifacts 打开时把新建的 artifact 以 private、跟随最新版本发布。
// 失败只记日志，不影响创建。
func (s *Service) autoPublish(ctx context.Context, id string) {
	if s.pub == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	on, err := s.st.Q.GetArtifactAutoPublish(ctx)
	if errors.Is(err, sql.ErrNoRows) || err == nil && on != 1 {
		return // 还没有所有者（尚未完成首次设置）或没打开
	}
	if err != nil {
		slog.Warn("artifacts: 读取自动发布设置失败", "artifact", id, "err", err)
		return
	}
	follow := true
	if _, err := s.Publish(ctx, id, PublishParams{Access: AccessPrivate, Follow: &follow}); err != nil {
		slog.Warn("artifacts: 自动发布失败", "artifact", id, "err", err)
	}
}
