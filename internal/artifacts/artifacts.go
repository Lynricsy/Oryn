// Package artifacts 是 M14 的 Artifacts：agent 产出的版本化交付物（页面、画布、文档、幻灯片）。
//
// 一个 artifact 是一组带版本的文件。每次写入产生一个新版本（完整的文件清单，不是增量），文件内容按 sha256
// 寻址存在 <data_dir>/artifacts/content/ 下、同内容只存一份；行在 artifacts / artifact_versions / artifact_files。
// 并发按文件粒度做乐观检查：写入带 baseVersion，只有本次要写的文件在 baseVersion 之后被别人改过才冲突。
// 删除是软删除（「最近删除」保留 KeepDeleted），到期由 Run 清理。
package artifacts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ogcard"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 类型（kind）。
const (
	KindWeb      = "web"
	KindCanvas   = "canvas"
	KindDocument = "document"
	KindSlides   = "slides"
	KindSheet    = "sheet"
)

// 来源（origin）。
const (
	OriginAgent  = "agent"
	OriginImport = "import"
)

// 入口文件。
const (
	EntryHTML   = "index.html"
	EntryCanvas = "canvas.json"
)

// 错误码（agent 工具与 REST 共用）。
const (
	CodeNotFound          = "not_found"
	CodeDeleted           = "deleted"
	CodeConflict          = "conflict"
	CodeEditNotFound      = "edit_not_found"
	CodeTooLarge          = "too_large"
	CodeInvalid           = "invalid"
	CodeRateLimited       = "rate_limited"
	CodeForbidden         = "forbidden"
	CodeRenderUnavailable = "render_unavailable"
	CodeUnsupportedFormat = "unsupported_format"
	CodeBadOffice         = "bad_office"
	CodeLocked            = "locked"
	// CodePublicationChanged 表示发布设置已不是 PublishParams.Revision 那一份，什么都没改
	CodePublicationChanged = "publication_changed"
)

// State 是冲突时返回给调用方的当前状态。
type State struct {
	Version int
	Deleted bool
	// Changed 是在调用方的 baseVersion 之后被改过的路径。
	Changed []string
}

// OpError 是带错误码的操作错误；Message 是给 agent / 用户看的中文说明，并告诉对方下一步该做什么。
type OpError struct {
	Code, Message string
	State         *State
}

func (e *OpError) Error() string { return e.Code + ": " + e.Message }

// Status 返回错误码对应的 HTTP 状态。
func (e *OpError) Status() int {
	switch e.Code {
	case CodeNotFound, CodeNoThumbnail:
		return http.StatusNotFound
	case CodeDeleted:
		return http.StatusGone
	case CodeConflict, CodePublicationChanged:
		return http.StatusConflict
	case CodeEditNotFound:
		return http.StatusUnprocessableEntity
	case CodeTooLarge, CodeTooMany:
		return http.StatusRequestEntityTooLarge
	case CodeRateLimited:
		return http.StatusTooManyRequests
	case CodeForbidden:
		return http.StatusForbidden
	case CodeLocked:
		return http.StatusLocked
	case CodeRenderUnavailable:
		return http.StatusServiceUnavailable
	default:
		return http.StatusBadRequest
	}
}

func opErr(code, format string, args ...any) *OpError {
	return &OpError{Code: code, Message: fmt.Sprintf(format, args...)}
}

// AsOpError 取出 err 链上的 *OpError。
func AsOpError(err error) (*OpError, bool) {
	var oe *OpError
	ok := errors.As(err, &oe)
	return oe, ok
}

// Hub 是实时通知的出口（realtime.Hub 实现）。
type Hub interface {
	// ArtifactsChanged 通知全部连接：artifact 列表该重取。
	ArtifactsChanged()
	// ArtifactVersion 通知正在观看该 artifact 的连接：有了新版本。
	ArtifactVersion(id string, version int)
	// ArtifactComments 通知正在观看该 artifact 的连接：评论有变化。
	ArtifactComments(id string)
}

// Config 是服务配置。Now 为空时用 time.Now。
type Config struct {
	DataDir, PublicURL string
	Now                func() time.Time
}

// Artifact 是一个 artifact（取最新版本的大小与页数）。可选的字符串为空、时间为零值表示没有。
type Artifact struct {
	ID, ProjectID, ThreadID string
	Origin, Type, Kind      string
	Title                   string
	Version                 int
	Size                    int64
	Pages                   int
	CreatedAt, UpdatedAt    time.Time
	OpenedAt, DeletedAt     time.Time
	// Published 是发布的访问级别；未发布（或调用方没有取）时为空。只有 Get / List 填。
	Published string
}

// Deleted 报告是否在「最近删除」里。
func (a Artifact) Deleted() bool { return !a.DeletedAt.IsZero() }

// Entry 返回入口文件路径（plain 的画布为 canvas.json，网页为 index.html；类型化的见 TypeEntry）。
func (a Artifact) Entry() string {
	if e := TypeEntry(a.Type); e != "" {
		return e
	}
	if a.Kind == KindCanvas {
		return EntryCanvas
	}
	return EntryHTML
}

// API 返回 REST 表示。
func (a Artifact) API() apigen.Artifact {
	out := apigen.Artifact{
		ID: a.ID, Origin: apigen.ArtifactOrigin(a.Origin), Kind: apigen.ArtifactKind(a.Kind), Title: a.Title,
		Version: a.Version, Size: a.Size, Pages: a.Pages,
		CreatedAt: a.CreatedAt.UnixMilli(), UpdatedAt: a.UpdatedAt.UnixMilli(),
	}
	if a.ProjectID != "" {
		out.ProjectID = &a.ProjectID
	}
	if a.ThreadID != "" {
		out.ThreadID = &a.ThreadID
	}
	if a.Type != "" {
		t := apigen.ArtifactType(a.Type)
		out.Type = &t
	}
	if !a.OpenedAt.IsZero() {
		v := a.OpenedAt.UnixMilli()
		out.OpenedAt = &v
	}
	if !a.DeletedAt.IsZero() {
		v := a.DeletedAt.UnixMilli()
		out.DeletedAt = &v
	}
	if a.Published != "" {
		out.Published = &struct {
			Access apigen.ArtifactAccess `json:"access"`
		}{Access: apigen.ArtifactAccess(a.Published)}
	}
	return out
}

// Version 是一个版本。AuthorThreadID 为空表示用户。
type Version struct {
	Version        int
	CreatedAt      time.Time
	AuthorThreadID string
	AuthorLabel    string
	Note           string
	Size           int64
	Pages          int
	Capabilities   []string
	Format         int
	FilesKey       string
	// TurnID、Title 是写入所属的 agent 回合与回合标题（M29）；空 = 无。
	TurnID, Title string
	// Check 是设计检查结果（`check_json` 原文，{status, issues, fingerprint}）；nil = 没有检查过。
	Check json.RawMessage
}

// API 返回 REST 表示。
func (v Version) API() apigen.ArtifactVersion {
	out := apigen.ArtifactVersion{
		Version: v.Version, CreatedAt: v.CreatedAt.UnixMilli(), AuthorLabel: v.AuthorLabel, Size: v.Size, Pages: v.Pages,
		Check: v.APICheck(),
	}
	if v.AuthorThreadID != "" {
		out.AuthorThreadID = &v.AuthorThreadID
	}
	if v.Note != "" {
		out.Note = &v.Note
	}
	if v.TurnID != "" {
		out.TurnID = &v.TurnID
	}
	if v.Title != "" {
		out.Title = &v.Title
	}
	return out
}

// APICheck 返回设计检查结果的 REST 表示；没有检查过或 check_json 解析不了时为 nil。
func (v Version) APICheck() *apigen.ArtifactCheck {
	if len(v.Check) == 0 {
		return nil
	}
	var c apigen.ArtifactCheck
	if json.Unmarshal(v.Check, &c) != nil || c.Status == "" {
		return nil
	}
	if c.Issues == nil {
		c.Issues = []apigen.ArtifactCheckIssue{}
	}
	return &c
}

// File 是某个版本里的一个文件。
type File struct {
	Path, Sha256, Mime string
	Size               int64
}

// API 返回 REST 表示。
func (f File) API() apigen.ArtifactFile {
	return apigen.ArtifactFile{Path: f.Path, Sha256: f.Sha256, Mime: f.Mime, Size: f.Size}
}

// Filter 是 List 的过滤条件；零值列出全部未删除的。
type Filter struct {
	// Deleted 为真时只列「最近删除」里的。
	Deleted bool
	// ThreadID 非空：该线程创建或写过版本的。
	ThreadID string
	// ProjectID 非空：该项目的。
	ProjectID string
}

// Service 是 artifact 服务。
type Service struct {
	cfg   Config
	st    *store.Store
	hub   Hub
	c     *contents
	now   func() time.Time
	locks keyLocks
	lim   *limiter
	// contentMu：写入方只在「把临时文件放进内容路径 → 钉住」这一小段持读锁（commitPinned），之后靠钉住保到引用行
	// 提交；内容清理逐个候选持写锁重查引用（含钉住），防止删掉「刚被复用、引用行还没提交」的旧孤儿内容。
	// 读请求体、读 orb 文件、Office 转换这类慢 I/O 一律不持这把锁：清理一旦等写锁，后到的读锁都排在它后面。
	contentMu sync.RWMutex
	// pins 是暂时钉住、清理必须跳过的内容（sha256 → 钉住次数），见 pinContent。
	pinMu sync.Mutex
	pins  map[string]int
	// 只给测试用的交错钩子；生产为 nil。
	afterStage   func()
	afterCommit  func() // Write 的事务已提交、返回值还没读回
	gcBeforeLock func(sha string)
	// pub 是发布配置（ConfigurePublishing）；nil = 发布未配置。
	pub *PublishConfig
	// follow 是跟随发布的后台推进（publish.go）。
	follow follows
	// rejects 是各 artifact 最近一次被密钥扫描挡下的版本（publish.go scanRejects，自带互斥锁），
	// 用来把不带 version 的发布确认绑到用户看过命中的那个版本。
	rejects scanRejects
	// live 是实时画布（live.go）。
	live liveSet
	// thumbs 是缩略图队列与渲染器（thumbs.go）。
	thumbs thumbs
	// cards 是发布页预览卡片的落盘缓存（card.go，UseRenderer 装配；nil = 一律回品牌图）。
	cards *ogcard.Cache
	// versionHooks 是新版本监听者（OnVersion）。
	versionMu    sync.Mutex
	versionHooks []func(id string, n int)
	// act 是在场信息（activity.go）。
	act activitySet
	// rt 是页面运行时调度器的限速、并发与取消状态（dispatch.go）。
	rt runtimeGates
	// data 是数据的监听者与 agent 写数据的限速（data.go）。
	data dataSet
	// consent 是页面能力的用户同意（consent.go）。
	consent consentSet
	// files 是页面 files 能力的 orb 出口与读取并发（cap_files.go）。
	files filesSet
	// samples 是页面 sample 能力的执行端与提问限额（cap_sample.go）。
	samples sampleSet
	// notes 是设计画布便签的自动投递（notes.go）。
	notes notesSet
	// office 是 Office 引擎与 WOPI 配置（office_session.go）。
	office officeSet
	// designExports 缓存 export_design_project 的导出 zip（AR2-13），避免分页拉取每页重复重建与算 sha256。
	designExports designExportCache
}

// holdContent 取内容存储的读锁并返回释放函数。只用来罩住「放进内容路径 → 钉住」这类不做外部 I/O 的短操作。
func (s *Service) holdContent() func() {
	s.contentMu.RLock()
	return s.contentMu.RUnlock
}

// putPinned 不持内容锁把 r 写进临时文件（慢客户端、慢上游只占临时盘与自己的 goroutine），再经 commitPinned 放进内容
// 路径并钉住。返回的撤销函数须在引用行提交（或放弃写入）之后调用。超过 limit 返回 errFileTooLarge。
func (s *Service) putPinned(r io.Reader, limit int64, keep bool) (stored, func(), error) {
	sp, err := s.c.spool(r, limit, keep)
	if err != nil {
		return stored{}, nil, err
	}
	return s.commitPinned(sp)
}

// commitPinned 在内容读锁内把 spool 的临时文件放进内容路径并钉住，随即放开读锁。
func (s *Service) commitPinned(sp spooled) (stored, func(), error) {
	release := s.holdContent()
	defer release()
	f, err := s.c.commit(sp)
	if err != nil {
		return stored{}, nil, err
	}
	return f, s.pinContent(f.sha), nil
}

// pinContent 钉住内容 sha：在返回的撤销函数调用前，内容清理把它当作有引用。调用方必须在持内容读锁（holdContent）
// 期间钉住：清理在写锁内查引用，读锁保证「落内容 → 钉住」之间不会被清理插进来。钉住之后就可以放开读锁去做慢操作
// （例如 Office 转换、等引用行事务），不必让清理等写锁、进而让排在它后面的所有写入一起等。
func (s *Service) pinContent(sha string) func() {
	s.pinMu.Lock()
	if s.pins == nil {
		s.pins = map[string]int{}
	}
	s.pins[sha]++
	s.pinMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.pinMu.Lock()
			defer s.pinMu.Unlock()
			if s.pins[sha]--; s.pins[sha] <= 0 {
				delete(s.pins, sha)
			}
		})
	}
}

func (s *Service) pinned(sha string) bool {
	s.pinMu.Lock()
	defer s.pinMu.Unlock()
	return s.pins[sha] > 0
}

// New 创建服务（确保 <data_dir>/artifacts 存在）。hub 可为 nil（不发实时通知）。
func New(cfg Config, st *store.Store, hub Hub) (*Service, error) {
	c, err := newContents(filepath.Join(cfg.DataDir, "artifacts"))
	if err != nil {
		return nil, err
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &Service{cfg: cfg, st: st, hub: hub, c: c, now: now, lim: newLimiter()}, nil
}

// PublicURL 返回控制面的公开地址（不带结尾斜杠）。
func (s *Service) PublicURL() string { return strings.TrimRight(s.cfg.PublicURL, "/") }

func (s *Service) changed() {
	if s.hub != nil {
		s.hub.ArtifactsChanged()
	}
}

// OnVersion 登记一个新版本监听者：每个新版本（创建、写入、恢复）在事务提交之后调用 fn(id, n)。
// fn 在写入方的调用栈里同步执行（写入方可能还持有该 artifact 的锁），不能阻塞，也不能回头写这个 artifact。
func (s *Service) OnVersion(fn func(id string, n int)) {
	s.versionMu.Lock()
	s.versionHooks = append(s.versionHooks, fn)
	s.versionMu.Unlock()
}

func (s *Service) versioned(id string, n int) {
	s.liveVersioned(id, n)
	s.versionMu.Lock()
	hooks := s.versionHooks
	s.versionMu.Unlock()
	for _, fn := range hooks {
		fn(id, n)
	}
	if s.hub != nil {
		s.hub.ArtifactVersion(id, n)
		s.hub.ArtifactsChanged()
	}
}

var idRe = regexp.MustCompile(`^art_[0-9A-Z]{26}$`)

// ValidID 报告 id 是否为 artifact id 形态。
func ValidID(id string) bool { return idRe.MatchString(id) }

func notFound(id string) *OpError {
	return opErr(CodeNotFound, "找不到 artifact %s。用 list_artifacts 查看你能访问的 artifact。", id)
}

func deletedErr(id string) *OpError {
	return &OpError{Code: CodeDeleted, Message: fmt.Sprintf("artifact %s 已被删除（在「最近删除」里）。需要的话请用户先恢复它，或者新建一个。", id), State: &State{Deleted: true}}
}

func fromRow(r db.Artifact) Artifact {
	a := Artifact{
		ID: r.ID, Origin: r.Origin, Kind: r.Kind, Title: r.Title, Version: int(r.Head), Size: r.Size, Pages: int(r.Pages),
		CreatedAt: time.UnixMilli(r.CreatedAt), UpdatedAt: time.UnixMilli(r.UpdatedAt),
	}
	a.ProjectID = deref(r.ProjectID)
	a.ThreadID = deref(r.ThreadID)
	a.Type = deref(r.Type)
	if r.OpenedAt != nil {
		a.OpenedAt = time.UnixMilli(*r.OpenedAt)
	}
	if r.DeletedAt != nil {
		a.DeletedAt = time.UnixMilli(*r.DeletedAt)
	}
	return a
}

func versionFromRow(r db.ArtifactVersion) Version {
	v := Version{
		Version: int(r.N), CreatedAt: time.UnixMilli(r.CreatedAt), AuthorThreadID: deref(r.AuthorThreadID),
		AuthorLabel: r.AuthorLabel, Note: deref(r.Note), Size: r.Size, Pages: int(r.Pages), FilesKey: r.FilesKey,
		TurnID: deref(r.TurnID), Title: deref(r.Title),
	}
	_ = json.Unmarshal([]byte(r.Capabilities), &v.Capabilities)
	if r.Format != nil {
		v.Format = int(*r.Format)
	}
	if r.CheckJson != nil && *r.CheckJson != "" {
		v.Check = json.RawMessage(*r.CheckJson)
	}
	return v
}

func deref[T any](p *T) T {
	var z T
	if p == nil {
		return z
	}
	return *p
}

func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// getRow 读 artifact 行；不存在 → not_found。
func getRow(ctx context.Context, q *db.Queries, id string) (db.Artifact, error) {
	if !ValidID(id) {
		return db.Artifact{}, notFound(id)
	}
	r, err := q.GetArtifact(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return db.Artifact{}, notFound(id)
	}
	return r, err
}

// Get 返回 artifact（含回收站里的）。
func (s *Service) Get(ctx context.Context, id string) (Artifact, error) {
	r, err := getRow(ctx, s.st.Q, id)
	if err != nil {
		return Artifact{}, err
	}
	a := fromRow(r)
	pr, err := s.st.Q.GetArtifactPublication(ctx, id)
	switch {
	case err == nil:
		a.Published = pr.Access
	case !errors.Is(err, sql.ErrNoRows):
		return Artifact{}, err
	}
	return a, nil
}

// List 按最近更新列出 artifact。
func (s *Service) List(ctx context.Context, f Filter) ([]Artifact, error) {
	p := db.ListArtifactsParams{ThreadID: f.ThreadID, ProjectID: f.ProjectID}
	if f.Deleted {
		p.Deleted = 1
	}
	rows, err := s.st.Q.ListArtifacts(ctx, p)
	if err != nil {
		return nil, err
	}
	acc, err := s.st.Q.ListArtifactPublishedAccess(ctx)
	if err != nil {
		return nil, err
	}
	published := make(map[string]string, len(acc))
	for _, x := range acc {
		published[x.ArtifactID] = x.Access
	}
	out := make([]Artifact, 0, len(rows))
	for _, r := range rows {
		a := fromRow(r)
		a.Published = published[r.ID]
		out = append(out, a)
	}
	return out, nil
}

// resolveVersion 把 0 换成 head，并检查版本存在。
func resolveVersion(a db.Artifact, version int) (int64, error) {
	if version == 0 {
		return a.Head, nil
	}
	if version < 1 || int64(version) > a.Head {
		return 0, opErr(CodeNotFound, "artifact %s 没有版本 %d（最新是版本 %d）。", a.ID, version, a.Head)
	}
	return int64(version), nil
}

// Version 返回一个版本（version 0 = 最新）。
func (s *Service) Version(ctx context.Context, id string, version int) (Version, error) {
	a, err := getRow(ctx, s.st.Q, id)
	if err != nil {
		return Version{}, err
	}
	n, err := resolveVersion(a, version)
	if err != nil {
		return Version{}, err
	}
	r, err := s.st.Q.GetArtifactVersion(ctx, db.GetArtifactVersionParams{ArtifactID: id, N: n})
	if err != nil {
		return Version{}, err
	}
	return versionFromRow(r), nil
}

// Files 返回某个版本的文件清单（按路径排序）；version 0 = 最新。
func (s *Service) Files(ctx context.Context, id string, version int) ([]File, error) {
	a, err := getRow(ctx, s.st.Q, id)
	if err != nil {
		return nil, err
	}
	n, err := resolveVersion(a, version)
	if err != nil {
		return nil, err
	}
	rows, err := s.st.Q.ListArtifactFiles(ctx, db.ListArtifactFilesParams{ArtifactID: id, N: n})
	if err != nil {
		return nil, err
	}
	out := make([]File, 0, len(rows))
	for _, r := range rows {
		out = append(out, File{Path: r.Path, Sha256: r.Sha256, Size: r.Size, Mime: MimeOf(r.Path)})
	}
	return out, nil
}

// Open 打开某个版本里的一个文件；调用方负责关闭。
func (s *Service) Open(ctx context.Context, id string, version int, path string) (io.ReadSeekCloser, File, error) {
	a, err := getRow(ctx, s.st.Q, id)
	if err != nil {
		return nil, File{}, err
	}
	n, err := resolveVersion(a, version)
	if err != nil {
		return nil, File{}, err
	}
	r, err := s.st.Q.GetArtifactFile(ctx, db.GetArtifactFileParams{ArtifactID: id, N: n, Path: path})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, File{}, opErr(CodeNotFound, "artifact %s 版本 %d 里没有文件 %s。", id, n, path)
	}
	if err != nil {
		return nil, File{}, err
	}
	f, err := s.c.open(r.Sha256)
	if err != nil {
		return nil, File{}, fmt.Errorf("artifacts: 打开内容文件 %s: %w", r.Sha256, err)
	}
	return f, File{Path: r.Path, Sha256: r.Sha256, Size: r.Size, Mime: MimeOf(r.Path)}, nil
}

// ReadFile 读出某个版本里一个文件的全部字节。
func (s *Service) ReadFile(ctx context.Context, id string, version int, path string) ([]byte, File, error) {
	rc, f, err := s.Open(ctx, id, version, path)
	if err != nil {
		return nil, f, err
	}
	defer rc.Close()
	b, err := io.ReadAll(rc)
	return b, f, err
}

// Versions 返回版本列表（新的在前）。
func (s *Service) Versions(ctx context.Context, id string) ([]Version, error) {
	if _, err := getRow(ctx, s.st.Q, id); err != nil {
		return nil, err
	}
	rows, err := s.st.Q.ListArtifactVersions(ctx, id)
	if err != nil {
		return nil, err
	}
	out := make([]Version, 0, len(rows))
	for _, r := range rows {
		out = append(out, versionFromRow(r))
	}
	return out, nil
}

// AuthorThreads 返回写过版本的线程 id（最近写入的在前）。
func (s *Service) AuthorThreads(ctx context.Context, id string) ([]string, error) {
	rows, err := s.st.Q.ListArtifactAuthorThreads(ctx, id)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		if r.AuthorThreadID != nil {
			out = append(out, *r.AuthorThreadID)
		}
	}
	return out, nil
}

// CleanTitle 校验并整理标题：控制字符换成空格、去掉首尾空白，非空且不超过 MaxTitleRunes。
func CleanTitle(t string) (string, error) {
	t = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, t)
	t = strings.TrimSpace(t)
	if t == "" {
		return "", opErr(CodeInvalid, "标题不能为空。")
	}
	if n := utf8.RuneCountInString(t); n > MaxTitleRunes {
		return "", opErr(CodeInvalid, "标题有 %d 个字符，上限是 %d。请缩短标题。", n, MaxTitleRunes)
	}
	return t, nil
}

// Rename 改标题（不产生版本；回收站里的不能改）。Office 编辑占用期间回 locked（D16）：闸门与改名在同一写事务里，
// 不会在检查之后、改名之前被新开的占用插进来。
func (s *Service) Rename(ctx context.Context, id, title string) (Artifact, error) {
	title, err := CleanTitle(title)
	if err != nil {
		return Artifact{}, err
	}
	r, err := getRow(ctx, s.st.Q, id)
	if err != nil {
		return Artifact{}, err
	}
	if r.DeletedAt != nil {
		return Artifact{}, deletedErr(id)
	}
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		if err := officeGate(ctx, q, id); err != nil {
			return err
		}
		_, err := q.RenameArtifact(ctx, db.RenameArtifactParams{ID: id, Title: title})
		return err
	})
	if err != nil {
		return Artifact{}, err
	}
	s.changed()
	return s.Get(ctx, id)
}

// DesignState 是画布的设计状态（M29，`GET artifacts/{id}/design`）。
type DesignState struct {
	// Design 报告最新版本的 canvas.json 是否带顶层 design 键（设计画布）。
	Design bool
	// Direction 是选定的设计方向（artifact_designs.direction 原文）；nil = 未选。
	Direction json.RawMessage
	// AutoNotes 是便签自动投递开关（缺省开，决策 D7）。
	AutoNotes bool
	// Check 是最新版本的设计检查结果；nil = 没有。
	Check *apigen.ArtifactCheck
	// Live 是实时预览（dev 服务在跑时非 nil，live_design.go）。
	Live *DesignLive
}

// API 返回 REST 表示。
func (d DesignState) API() apigen.ArtifactDesign {
	out := apigen.ArtifactDesign{Design: d.Design, AutoNotes: d.AutoNotes, Check: d.Check}
	if len(d.Direction) > 0 {
		var m map[string]any
		if json.Unmarshal(d.Direction, &m) == nil {
			out.Direction = m
		}
	}
	if d.Live != nil {
		out.Live = &struct {
			Port     int             `json:"port"`
			ThreadID apigen.ThreadID `json:"threadId"`
		}{Port: d.Live.Port, ThreadID: d.Live.ThreadID}
	}
	return out
}

// canvasRow 读画布 artifact 的行；不是画布 → invalid。
func canvasRow(ctx context.Context, q *db.Queries, id string) (db.Artifact, error) {
	r, err := getRow(ctx, q, id)
	if err != nil {
		return db.Artifact{}, err
	}
	if r.Kind != KindCanvas {
		return db.Artifact{}, opErr(CodeInvalid, "artifact %s 不是画布，没有设计状态。", id)
	}
	return r, nil
}

// Design 返回画布的设计状态（回收站里的也能取）。没有 artifact_designs 行时取缺省值，不建行。
func (s *Service) Design(ctx context.Context, id string) (DesignState, error) {
	r, err := canvasRow(ctx, s.st.Q, id)
	if err != nil {
		return DesignState{}, err
	}
	out := DesignState{AutoNotes: true}
	row, err := s.st.Q.GetArtifactDesign(ctx, id)
	switch {
	case err == nil:
		out.AutoNotes = row.AutoNotes != 0
		if d := deref(row.Direction); d != "" {
			out.Direction = json.RawMessage(d)
		}
	case !errors.Is(err, sql.ErrNoRows):
		return DesignState{}, err
	}
	v, err := s.st.Q.GetArtifactVersion(ctx, db.GetArtifactVersionParams{ArtifactID: id, N: r.Head})
	if err != nil {
		return DesignState{}, err
	}
	out.Check = versionFromRow(v).APICheck()
	// 只看 canvas.json 的顶层键，不经 canvas.Parse：读不到或解析失败按非设计画布处理
	if b, _, err := s.ReadFile(ctx, id, int(r.Head), EntryCanvas); err == nil {
		var top map[string]json.RawMessage
		if json.Unmarshal(b, &top) == nil {
			d, ok := top["design"]
			out.Design = ok && string(d) != "null"
		}
	}
	// 只有设计画布才有 dev 服务；回收站里的不开实时预览
	if out.Design && r.DeletedAt == nil {
		if out.Live, err = s.designLive(ctx, r); err != nil {
			return DesignState{}, err
		}
	}
	return out, nil
}

// SetDesignAutoNotes 打开或关闭画布便签的自动投递（建行或更新；回收站里的不能改）。打开时若有关着期间留下的待投递便签，
// 按 dirty_at 补上剩余的去抖时长安排投递。
func (s *Service) SetDesignAutoNotes(ctx context.Context, id string, on bool) (DesignState, error) {
	r, err := canvasRow(ctx, s.st.Q, id)
	if err != nil {
		return DesignState{}, err
	}
	if r.DeletedAt != nil {
		return DesignState{}, deletedErr(id)
	}
	var v int64
	if on {
		v = 1
	}
	if err := s.st.Q.SetArtifactDesignAutoNotes(ctx, db.SetArtifactDesignAutoNotesParams{ArtifactID: id, AutoNotes: v}); err != nil {
		return DesignState{}, err
	}
	if on {
		row, err := s.st.Q.GetArtifactDesign(ctx, id)
		if err != nil {
			return DesignState{}, err
		}
		if row.DirtyAt != nil {
			s.armNotesSince(id, *row.DirtyAt)
		}
	}
	return s.Design(ctx, id)
}

// Delete 把 artifact 移到「最近删除」（已在其中时不变）。编辑器仍打开时回 locked；只剩关闭宽限期 / 空闲回收期的
// 占用时先释放（工作副本落成版本）再删除（见 officeVacate）。
func (s *Service) Delete(ctx context.Context, id string) (Artifact, error) {
	unlock := s.locks.lock(officeKey(id))
	defer unlock()
	r, err := getRow(ctx, s.st.Q, id)
	if err != nil {
		return Artifact{}, err
	}
	if r.DeletedAt == nil {
		if err := s.officeVacate(ctx, id); err != nil {
			return Artifact{}, err
		}
		now := s.now().UnixMilli()
		if _, err := s.st.Q.SetArtifactDeleted(ctx, db.SetArtifactDeletedParams{ID: id, DeletedAt: &now}); err != nil {
			return Artifact{}, err
		}
		s.changed()
	}
	return s.Get(ctx, id)
}

// Undelete 从「最近删除」恢复。
func (s *Service) Undelete(ctx context.Context, id string) (Artifact, error) {
	r, err := getRow(ctx, s.st.Q, id)
	if err != nil {
		return Artifact{}, err
	}
	if r.DeletedAt != nil {
		if _, err := s.st.Q.SetArtifactDeleted(ctx, db.SetArtifactDeletedParams{ID: id, DeletedAt: nil}); err != nil {
			return Artifact{}, err
		}
		s.changed()
	}
	return s.Get(ctx, id)
}

// Erase 永久删除回收站里的 artifact（不在回收站里的回 invalid）。内容文件留给清理回收。
func (s *Service) Erase(ctx context.Context, id string) error {
	r, err := getRow(ctx, s.st.Q, id)
	if err != nil {
		return err
	}
	if r.DeletedAt == nil {
		return opErr(CodeInvalid, "只能永久删除「最近删除」里的 artifact。")
	}
	// 资格（仍在回收站里）与删除在同一条语句里判定：与 Undelete 交错时恢复胜出
	n, err := s.st.Q.EraseArtifact(ctx, id)
	if err != nil {
		return err
	}
	if n == 0 {
		return opErr(CodeInvalid, "只能永久删除「最近删除」里的 artifact。")
	}
	s.rejects.forget(id)
	s.changed()
	return nil
}

// MarkOpened 记一次用户打开。
func (s *Service) MarkOpened(ctx context.Context, id string) error {
	if _, err := getRow(ctx, s.st.Q, id); err != nil {
		return err
	}
	now := s.now().UnixMilli()
	_, err := s.st.Q.SetArtifactOpened(ctx, db.SetArtifactOpenedParams{ID: id, OpenedAt: &now})
	return err
}

// Run 启动时清理一次，之后每 PurgeEvery 清理一次（直到 ctx 结束）。
func (s *Service) Run(ctx context.Context) {
	s.Purge(ctx)
	tick := time.NewTicker(PurgeEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			s.Purge(ctx)
		}
	}
}

// Purge 执行一轮清理：删掉在回收站里超过 KeepDeleted 的 artifact，再删掉没有任何行引用的内容文件与残留的临时文件。
func (s *Service) Purge(ctx context.Context) {
	now := s.now()
	cutoff := now.Add(-KeepDeleted).UnixMilli()
	stale, err := s.st.Q.ListArtifactsDeletedBefore(ctx, &cutoff)
	if err != nil {
		slog.Warn("artifacts: 列出过期的已删除 artifact 失败", "err", err)
		return
	}
	purged := 0
	for _, a := range stale {
		if s.purgeOne(ctx, a.ID, cutoff) {
			purged++
		}
	}
	if purged > 0 {
		s.changed()
	}
	s.c.gc(ctx, &s.contentMu, func(ctx context.Context, sha string) (bool, error) {
		if s.pinned(sha) {
			return true, nil
		}
		n, err := s.st.Q.CountArtifactFilesBySHA(ctx, sha)
		if err != nil || n > 0 {
			return n > 0, err
		}
		// 编辑器自动保存的工作副本还没落成版本，也算引用
		n, err = s.st.Q.CountArtifactOfficeDraftsBySHA(ctx, &sha)
		return n > 0, err
	}, now.Add(-orphanGrace), s.gcBeforeLock)
}

// purgeOne 删掉一个过期的回收站条目；删除语句里重查 deleted_at < cutoff，列出之后被恢复（或重新删除）的不删。
func (s *Service) purgeOne(ctx context.Context, id string, cutoff int64) bool {
	n, err := s.st.Q.PurgeArtifact(ctx, db.PurgeArtifactParams{ID: id, Ts: &cutoff})
	if err != nil {
		slog.Warn("artifacts: 清理已删除 artifact 失败", "id", id, "err", err)
		return false
	}
	if n > 0 {
		s.rejects.forget(id)
	}
	return n > 0
}

// keyLocks 是按 key 的互斥锁（同一 artifact 的写入串行；单进程内足够，orynd 只有一个）。
type keyLocks struct {
	mu sync.Mutex
	m  map[string]*keyLock
}

type keyLock struct {
	mu sync.Mutex
	n  int
}

func (k *keyLocks) lock(key string) func() {
	k.mu.Lock()
	if k.m == nil {
		k.m = map[string]*keyLock{}
	}
	l := k.m[key]
	if l == nil {
		l = &keyLock{}
		k.m[key] = l
	}
	l.n++
	k.mu.Unlock()
	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		k.mu.Lock()
		l.n--
		if l.n == 0 {
			delete(k.m, key)
		}
		k.mu.Unlock()
	}
}

// limiter 是按调用线程的每分钟写入计数（内存滑动窗口，控制面重启后清零）。只记成功的写入。
type limiter struct {
	mu   sync.Mutex
	hits map[string][]time.Time
}

func newLimiter() *limiter { return &limiter{hits: map[string][]time.Time{}} }

func (l *limiter) prune(key string, now time.Time) []time.Time {
	hs := l.hits[key]
	keep := hs[:0]
	for _, h := range hs {
		if now.Sub(h) < time.Minute {
			keep = append(keep, h)
		}
	}
	if len(keep) == 0 {
		delete(l.hits, key)
		return nil
	}
	l.hits[key] = keep
	return keep
}

// allow 报告 key 在最近一分钟内的写入是否还没到 n 次。
func (l *limiter) allow(key string, now time.Time, n int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.prune(key, now)) < n
}

// record 记一次成功的写入。
func (l *limiter) record(key string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.hits[key] = append(l.prune(key, now), now)
}
