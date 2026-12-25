// Package share 实现线程的公开分享与文件发布（M5 步骤 2）。
//
// 公开面是一条独立、默认拒绝的出口：匿名 REST 在 /api/v1/public/ 下，匿名 WebSocket 走 hub 的独立连接表，
// 页面在 /s/<slug>、文件在 /f/<slug>/<name>。公开范围 = 分享范围内活动分支上的主会话条目（scope.go），
// 密钥扫描、`.md` 导出、条目分页、WS 补发与图片授权都只经由同一个范围函数，因此「扫过的」与「公开的」恒等。
package share

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/ogcard"
	"github.com/Lynricsy/Oryn/internal/realtime"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// MaxSharesPerThread 是每个线程未撤销分享的上限。
const MaxSharesPerThread = 20

// Threads 是分享所需的线程服务能力（*threads.Service 实现）。
type Threads interface {
	// Publish 取线程锁后推一次 index.patch（Thread.publicShares 随之变化）。
	Publish(ctx context.Context, threadID string)
	// Blob 返回 blob 元数据与文件路径。
	Blob(ctx context.Context, sha string) (db.Blob, string, error)
}

// Hub 是匿名 WebSocket 的宿主（*realtime.Hub 实现）。
type Hub interface {
	ServePublic(w http.ResponseWriter, r *http.Request, sub realtime.PublicSub, after int64, rev *int64)
	ClosePublic(shareID string)
	// ResetPublic 让该分享开着的页面从头重新拉取内容。
	ResetPublic(shareID string)
}

// Attachments 是附件服务（*attachments.Service 实现）。
type Attachments interface {
	Get(ctx context.Context, id string) (db.Attachment, error)
	Open(ctx context.Context, id string) (*os.File, db.Attachment, error)
	UploadCopy(ctx context.Context, name, threadID string, r io.Reader, record func(q *db.Queries, a db.Attachment) error) (db.Attachment, error)
}

// OrbFiles 是经 orb link 访问 orbd 本机 API 的通道（*orbs.Service 实现）。
type OrbFiles interface {
	Do(ctx context.Context, orbID string, req *http.Request) (*http.Response, error)
	EnsureUsable(ctx context.Context, orbID, feature string, wake bool, wait time.Duration) error
}

// Secrets 提供密钥库全部明文（*secrets.Vault 实现），用于 vault_secret 规则。
type Secrets interface {
	All(ctx context.Context) (map[string]string, error)
}

// Config 是分享服务参数。
type Config struct {
	// PublicURL 是控制面公开地址（分享与文件 URL 的前缀）。
	PublicURL string
	// Now 默认 time.Now。
	Now func() time.Time
	// RoleNames 返回 role id → 显示名（config.yml 的 `modelTags.<role>.name`；解析失败返回空表）。nil = 没有名字。
	RoleNames func() map[string]string
	// RoleKeySecret 是不透明 role 键的 HMAC 密钥（服务端私有，跨重启不变：快照固化的身份表里存的是键）。
	// 为空时用进程内随机密钥（仅测试）。
	RoleKeySecret []byte
	// Box 解开密钥表里的密文（公开内容按现有密钥遮挡）。
	Box *secrets.Box
	// Notify 把新发现的密钥命中告诉主人；nil = 不通知。
	Notify func(ctx context.Context, n Notice) error
}

// Service 是公开分享服务。
type Service struct {
	cfg  Config
	st   *store.Store
	th   Threads
	hub  Hub
	att  Attachments
	orbs OrbFiles
	sec  Secrets
	// branches 缓存算好的分支索引（branchcache.go）。
	branches *branchCache
	// exports 是在途的 `.md` 导出名额（pages.go）。
	exports chan struct{}
	// reads 是全部分享读取共用的在途正文字节预算（readbudget.go）。
	reads *readBudget
	// cards 是预览卡片的渲染与落盘缓存（card.go，UseCards 装配；nil = 一律回品牌图）。
	cards *ogcard.Cache
	// guard 是公开内容的密钥遮挡（guard.go）。
	guard guard
}

// New 创建分享服务。
func New(cfg Config, st *store.Store, th Threads, hub Hub, att Attachments, orbs OrbFiles, sec Secrets) *Service {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if len(cfg.RoleKeySecret) == 0 {
		cfg.RoleKeySecret = make([]byte, 32)
		_, _ = rand.Read(cfg.RoleKeySecret)
	}
	cfg.PublicURL = strings.TrimRight(cfg.PublicURL, "/")
	return &Service{cfg: cfg, st: st, th: th, hub: hub, att: att, orbs: orbs, sec: sec,
		branches: newBranchCache(branchCacheMaxSeqs, branchCacheMaxEntries), exports: make(chan struct{}, maxMarkdownExports),
		reads: newReadBudget(readBudgetBytes, readBudgetWait),
		guard: guard{known: secrets.NewKnown(st, cfg.Box, cfg.RoleKeySecret)}}
}

// DeriveRoleKeySecret 由控制面的持久密钥（orb-token.key）派生不透明 role 键的密钥：HMAC 加用途标签做域分离，
// 两个用途互不可推。
func DeriveRoleKeySecret(master []byte) []byte {
	m := hmac.New(sha256.New, master)
	m.Write([]byte("oryn-share-role-key"))
	return m.Sum(nil)
}

// Error 是分享服务返回给 API 的业务错误（Status 为 HTTP 状态码）。
type Error struct {
	Status  int
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func errf(status int, code, format string, a ...any) *Error {
	return &Error{Status: status, Code: code, Message: fmt.Sprintf(format, a...)}
}

// ErrNotFound 表示分享 / 线程 / 文件不存在或已撤销（匿名面一律以它回应，不区分原因）。
var ErrNotFound = &Error{Status: http.StatusNotFound, Code: "not_found", Message: "not found"}

// ErrSecretsFound 是主人选了按原文公开、但有值还没给他看过时返回的错误（errors.Is 判定；具体命中见 *ScanError）。
var ErrSecretsFound = errors.New("share: secrets found")

// ScanError 携带要给主人看的命中；看过之后带上 Token 再试。
type ScanError struct {
	Scan  apigen.ShareScan
	Token string
}

func (e *ScanError) Error() string {
	return fmt.Sprintf("share: %d secret-like findings", len(e.Scan.Findings))
}

// Is 让 errors.Is(err, ErrSecretsFound) 成立。
func (e *ScanError) Is(target error) bool { return target == ErrSecretsFound }

var slugRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

// ValidSlug 报告 s 是否为 slug 形态（32 位小写十六进制）。
func ValidSlug(s string) bool { return slugRe.MatchString(s) }

// newSlug 生成 16 字节 crypto/rand 的小写十六进制 slug。
func newSlug() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

func (s *Service) now() int64 { return s.cfg.Now().UnixMilli() }

func (s *Service) shareURL(slug string) string { return s.cfg.PublicURL + "/s/" + slug }

func (s *Service) getThread(ctx context.Context, id string) (db.Thread, error) {
	t, err := s.st.Q.GetThread(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return db.Thread{}, ErrNotFound
	}
	return t, err
}

// activeBySlug 返回未撤销的分享；slug 形态不对、不存在或已撤销一律 ErrNotFound。
func (s *Service) activeBySlug(ctx context.Context, slug string) (db.ThreadShare, error) {
	if !ValidSlug(slug) {
		return db.ThreadShare{}, ErrNotFound
	}
	sh, err := s.st.Q.GetActiveThreadShareBySlug(ctx, slug)
	if errors.Is(err, sql.ErrNoRows) {
		return db.ThreadShare{}, ErrNotFound
	}
	return sh, err
}

func (s *Service) shareAPI(ctx context.Context, sh db.ThreadShare, th *db.Thread) (apigen.ThreadShare, error) {
	p, err := s.protectionOf(ctx, sh, th)
	if err != nil {
		return apigen.ThreadShare{}, err
	}
	out := apigen.ThreadShare{
		ID: sh.ID, ThreadID: sh.ThreadID, Mode: apigen.ShareMode(sh.Mode), Slug: sh.Slug,
		URL: s.shareURL(sh.Slug), CreatedAt: sh.CreatedAt, UntilSeq: sh.UntilSeq, Protection: p,
	}
	if revealed(sh) {
		out.Findings = int(sh.Findings)
	}
	if th != nil {
		out.ThreadTitle = store.DisplayTitle(th.Title)
	}
	return out, nil
}

// CreateParams 是新建分享的选择。
type CreateParams struct {
	Mode apigen.ShareMode
	// Reveal 为真时按原文公开主人看过清单的密钥；否则公开的内容里密钥一律遮住。
	Reveal bool
	// AckToken 是上一次 *ScanError 里的令牌，标明主人看过哪些值。
	AckToken *string
}

// Create 为线程创建公开分享。密钥默认遮住，不需要确认；选了按原文公开时，先以创建时刻的范围扫描（条目、标题与将要列出的
// 附件名），有主人还没看过的值就返回 *ScanError。之后新出现的其他密钥仍然遮住。
// 快照写入 until_seq / leaf_entry_id / title（= 创建时线程的 last_seq、叶子与标题），并在同一事务里固化扫描过的
// 条目集合与每行内容摘要（thread_share_entries）以及此刻的身份（thread_share_identities）；实时三者为 NULL、不固化。
func (s *Service) Create(ctx context.Context, threadID string, p CreateParams) (apigen.ThreadShare, error) {
	mode := p.Mode
	if mode != apigen.ShareModeLive && mode != apigen.ShareModeSnapshot {
		return apigen.ThreadShare{}, errf(http.StatusBadRequest, "invalid", "mode must be live or snapshot")
	}
	th, err := s.getThread(ctx, threadID)
	if err != nil {
		return apigen.ThreadShare{}, err
	}
	n, err := s.st.Q.CountActiveThreadShares(ctx, threadID)
	if err != nil {
		return apigen.ThreadShare{}, err
	}
	if n >= MaxSharesPerThread {
		return apigen.ThreadShare{}, errf(http.StatusConflict, "invalid", "a thread can have at most %d active shares", MaxSharesPerThread)
	}
	until := th.LastSeq
	row := db.InsertThreadShareParams{ID: ids.New("shr"), ThreadID: threadID, Slug: newSlug(), Mode: string(mode), CreatedAt: s.now()}
	// 扫描的范围与快照即将固化的范围相同（实时分享同样以此刻为界扫描）；accept 记下扫过的每行摘要。
	// 范围带上分享 id：来源记录的不透明键按它计算，扫描到的内容与公开的内容一致
	sc, err := s.branchScope(ctx, db.ThreadShare{ID: row.ID, ThreadID: threadID, Mode: string(mode), CreatedAt: row.CreatedAt}, th, until, th.LeafEntryID)
	if err != nil {
		return apigen.ThreadShare{}, err
	}
	sc.record = map[int64][]byte{}
	atts, err := s.publicAttachments(ctx, sc)
	if err != nil {
		return apigen.ThreadShare{}, err
	}
	// 不按原文公开时也扫描：快照只固化扫描时读到的行，并且密钥读不出来时先不建
	var seen map[string]struct{}
	if p.Reveal {
		seen = s.openAck(createAck(threadID), p.AckToken)
	}
	r, err := s.scan(ctx, sc, atts, seen)
	if err != nil {
		return apigen.ThreadShare{}, err
	}
	var allowed map[string]struct{}
	if p.Reveal {
		if len(r.scan.Findings) > 0 {
			return apigen.ThreadShare{}, s.ask(createAck(threadID), seen, r)
		}
		row.Findings, allowed = int64(r.total), r.macs
	}
	var identity []byte
	if mode == apigen.ShareModeSnapshot {
		title := threads.PublicTitle(th)
		row.UntilSeq, row.LeafEntryID, row.Title = &until, th.LeafEntryID, &title
		// 身份在创建时固化：之后改名字、换头像、删 role 都不影响这个快照
		id, err := s.snapshotIdentity(ctx, sc)
		if err != nil {
			return apigen.ThreadShare{}, err
		}
		if identity, err = freezeIdentity(id); err != nil {
			return apigen.ThreadShare{}, err
		}
	}
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		if err := q.InsertThreadShare(ctx, row); err != nil {
			return err
		}
		if err := saveAllowed(ctx, q, row.ID, allowed); err != nil {
			return err
		}
		if mode != apigen.ShareModeSnapshot {
			return nil
		}
		if err := q.InsertThreadShareIdentity(ctx, db.InsertThreadShareIdentityParams{ShareID: row.ID, Payload: string(identity)}); err != nil {
			return err
		}
		// 只固化扫描时确实读到并放行的行（按分支顺序）；扫描之后才出现或改写的内容进不了快照
		pos := int64(0)
		for _, seq := range sc.branch {
			sum, ok := sc.record[seq]
			if !ok {
				continue
			}
			if err := q.InsertThreadShareEntry(ctx, db.InsertThreadShareEntryParams{ShareID: row.ID, Pos: pos, Seq: seq, PayloadSha256: sum}); err != nil {
				return err
			}
			pos++
		}
		return nil
	})
	if err != nil {
		return apigen.ThreadShare{}, err
	}
	if err := s.recount(ctx, row.ID, nil); err != nil {
		slog.Warn("分享：统计遮挡处数失败，等下次后台检查", "share", row.ID, "err", err)
	}
	s.th.Publish(ctx, threadID)
	sh, err := s.st.Q.GetThreadShare(ctx, row.ID)
	if err != nil {
		return apigen.ThreadShare{}, err
	}
	return s.shareAPI(ctx, sh, &th)
}

// Revoke 撤销分享：已连接的匿名 WS 收到 share.revoked 后断开，此后页面、接口、身份、图片一律 404；
// 快照固化的身份与撤销同一事务删除。
func (s *Service) Revoke(ctx context.Context, id string) error {
	sh, err := s.st.Q.GetThreadShare(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	var n int64
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		var err error
		if n, err = q.RevokeThreadShare(ctx, db.RevokeThreadShareParams{Now: s.now(), ID: id}); err != nil || n == 0 {
			return err
		}
		if err := q.DeleteThreadShareEntries(ctx, id); err != nil {
			return err
		}
		return q.DeleteThreadShareIdentity(ctx, id)
	})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	s.hub.ClosePublic(id)
	s.cards.Drop(sh.Slug)
	s.th.Publish(ctx, sh.ThreadID)
	return nil
}

// List 返回未撤销的分享（新的在前）；threadID 为空时返回全部。
func (s *Service) List(ctx context.Context, threadID string) ([]apigen.ThreadShare, error) {
	var rows []db.ThreadShare
	var err error
	if threadID != "" {
		if _, err := s.getThread(ctx, threadID); err != nil {
			return nil, err
		}
		rows, err = s.st.Q.ListActiveThreadSharesByThread(ctx, threadID)
	} else {
		rows, err = s.st.Q.ListActiveThreadShares(ctx)
	}
	if err != nil {
		return nil, err
	}
	out := make([]apigen.ThreadShare, 0, len(rows))
	seen := make(map[string]*db.Thread, len(rows))
	for _, r := range rows {
		th, ok := seen[r.ThreadID]
		if !ok {
			if t, err := s.st.Q.GetThread(ctx, r.ThreadID); err == nil {
				th = &t
			}
			seen[r.ThreadID] = th
		}
		a, err := s.shareAPI(ctx, r, th)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

// Overview 对应 `GET shares`：全部未撤销的线程分享与已发布文件。
func (s *Service) Overview(ctx context.Context) (apigen.ShareOverview, error) {
	shares, err := s.List(ctx, "")
	if err != nil {
		return apigen.ShareOverview{}, err
	}
	rows, err := s.st.Q.ListActivePublishedFiles(ctx)
	if err != nil {
		return apigen.ShareOverview{}, err
	}
	files := make([]apigen.PublishedFile, 0, len(rows))
	for _, r := range rows {
		files = append(files, s.fileAPI(r.PublishedFile, r.Attachment))
	}
	return apigen.ShareOverview{Shares: shares, Files: files}, nil
}
