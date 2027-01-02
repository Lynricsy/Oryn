// Package wsarchive 是控制面的工作区归档服务（M39，docs/plan-m39.md 第 5 节）：把 orb 的工作区（orbd
// GET /workspace/export 的 tar 流）加密落盘到 data_dir/workspace-archives/<id>.oss，再原样流回任意一台 orb
// （PUT /workspace/import，orbd 写完后读回来与归档逐项核对）。
//
// 归档行的状态机（表 workspace_archives，迁移 0096）：
//
//	exporting ─┬─ reclaim ─→ verifying ─→ ready ─→ deleted
//	           ├─ transfer ────────────→ ready ─→ deleted
//	           └─────────────────────────────────→ failed
//
// 本包只管写盘、读盘、释放与用量；回收对账（S5）、恢复（S6）与跨 provider 热换（S7）在其上编排。
package wsarchive

import (
	"archive/tar"
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/fsarchive"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 归档的用途、状态与错误码（表 workspace_archives 的 purpose / state / error_code）。
const (
	PurposeReclaim  = "reclaim"
	PurposeTransfer = "transfer"

	StateExporting = "exporting"
	StateVerifying = "verifying"
	StateReady     = "ready"
	StateFailed    = "failed"
	StateDeleted   = "deleted"

	// CodeQuotaExceeded：备份总量已到上限（导出前），或加上本次导出会超过上限（导出后，文件随即删除）。
	CodeQuotaExceeded = "quota_exceeded"
	// CodeDiskFull：存下这份备份，数据盘的可用空间就低于留空下限了（数据库也在这块盘上，写满会让控制面停摆）。
	CodeDiskFull = "disk_full"
	// CodeHostDiskFull：要展开内容的机器（目标 orb 的 provider）放不下。
	CodeHostDiskFull = "host_disk_full"
	// CodeHostInodesFull：同上，不够的是 inode（大量小文件）。
	CodeHostInodesFull = "host_inodes_full"
	// CodeExportFailed：导出流出错、被取消、内容不合格式，或写盘失败。
	CodeExportFailed = "export_failed"
	// CodeIncomplete：orb 里有不能完整保存的内容，或开始保存之后又有变化；details 记着哪些、为什么。
	CodeIncomplete = "incomplete"
	// CodeOrbdOutdated：orb 的 orbd 太旧，也没能送入新的代它保存（internal/orbs/keeper.go）。
	CodeOrbdOutdated = "orbd_outdated"
	// CodeExportInterrupted：控制面重启时仍在 exporting（不续传）。
	CodeExportInterrupted = "export_interrupted"
)

const (
	// DirName 是 data_dir 下的归档目录。
	DirName = "workspace-archives"
	// manifestName 是 tar 流最后一个条目（orbd wsarchive.go 的 wsManifestName）。
	manifestName = "manifest.json"
	// maxManifestBytes 是 manifest.json 的上限（不含逐项清单）。
	maxManifestBytes = 16 << 20
	// failureLimit 是 Usage 列出的最近失败数（openapi WorkspaceArchiveUsage.lastFailures：至多 10 条）。
	failureLimit = 10
	idPrefix     = "wsa_"
	sealedExt    = ".oss"
	tmpExt       = ".tmp"
)

var (
	// ErrNotFound 表示没有这个归档。
	ErrNotFound = errors.New("wsarchive: archive not found")
	// ErrBusy 表示该 orb 已有进行中（exporting / verifying）的归档。
	ErrBusy = errors.New("wsarchive: orb already has an archive in progress")
	// ErrOrbGone 表示来源 orb 不存在或已删除。
	ErrOrbGone = errors.New("wsarchive: orb not found or deleted")
	// ErrState 表示归档当前的状态不允许这个操作（例如导入一个还在 exporting 或已删除的归档）。
	ErrState = errors.New("wsarchive: archive is not in a usable state")
	// ErrQuotaExceeded 表示备份总量上限不允许这次导出（行已置 failed(quota_exceeded)）。
	ErrQuotaExceeded = errors.New("wsarchive: workspace archive store is over its total cap")
	// ErrDiskFull 表示数据盘放不下这次导出（行已置 failed(disk_full)）。
	ErrDiskFull = errors.New("wsarchive: not enough free space on the data disk")
	// ErrAborted 表示导出期间归档已被别处结束（Fail / Release），这次导出的文件已删除。
	ErrAborted = errors.New("wsarchive: archive was ended while exporting")
	// ErrCorrupt 表示归档文件解密失败（被截断、篡改）或明文 sha256 与记录不符；目标 orb 上的导入不可信。
	ErrCorrupt = errors.New("wsarchive: archive is corrupt")
)

// Orbs 是本包需要的 orbd 调用（*orbs.Service，见 internal/orbs/wsarchive.go）。
type Orbs interface {
	WorkspaceExport(ctx context.Context, orbID string, threads []string) (*http.Response, error)
	WorkspaceExportFailure(ctx context.Context, orbID string) (failure, err error)
	WorkspaceUnchanged(ctx context.Context, orbID string) error
	WorkspaceImport(ctx context.Context, orbID string, opts orbs.ImportOptions, body io.Reader) (apigen.WorkspaceImportResult, error)
	WorkspaceHostDisk(ctx context.Context, orbID string) (orbs.HostDisk, error)
}

// Config 配置归档服务。
type Config struct {
	// Dir 是归档目录（data_dir/workspace-archives），不存在时以 0700 创建。
	Dir string
	// Box 加密归档文件（SealStream / OpenStream，关联数据 "workspace-archive/<id>"）。
	Box *secrets.Box
	// Now 是时钟（缺省 time.Now）。
	Now func() time.Time
	// MaxTotalBytes 返回备份总量上限（0 = 不限；nil = 不限）。服务器装配为
	// opsconf.Conf.Current().Workspace.ArchiveMaxTotalBytes()，每次判定时读取，运维参数改动即时生效。
	MaxTotalBytes func() int64
	// DiskFree 返回数据盘的可用字节数（nil = 不检查）；MinFree 是数据盘与 provider 的磁盘都要留下的可用空间。
	DiskFree func() (int64, error)
	MinFree  func() int64
	// Tick 是回收对账周期（缺省 60s）；WakeTimeout 是维护唤醒等 orb 可用的上限（缺省 10m）；RetryAfter 是回收失败的 orb
	// 多久之后再试（缺省 24h）。
	Tick        time.Duration
	WakeTimeout time.Duration
	RetryAfter  time.Duration
}

// DesktopState 是归档行 desktop_state 的 JSON：导出时来源 orb 的桌面状态，恢复时原样还原（绝不回落到项目默认）。
type DesktopState struct {
	// ProfileID 是绑定的浏览器 Profile；空串 = 显式无 Profile。
	ProfileID string `json:"profileId"`
	// ProfileMode 是 orb_desktops.profile_mode（exclusive / readonly）；无 Profile 时为空。
	ProfileMode string `json:"profileMode,omitempty"`
	// EgressOverride 是 orb_desktops.proxy_override 的原值（M36 出口覆盖）；nil = 没有覆盖。
	EgressOverride *string `json:"egressOverride,omitempty"`
}

// Usage 是归档存储的用量（S8 的 getWorkspaceArchiveUsage 的数据源）。
type Usage struct {
	// Count / TotalBytes：exporting、verifying、ready 的归档数与密文字节数（总量上限按它算）。
	Count      int64
	TotalBytes int64
	// LimitBytes 是总量上限（0 = 不限）。
	LimitBytes int64
	// UnderQuota：上限允许再开始一次导出（不限，或 TotalBytes < LimitBytes），同 Service.UnderQuota。
	UnderQuota bool
	// Reclaimable 是已到回收时刻、等待回收的 orb 数（回收候选；reclaim_after = 0 时为 0）。
	Reclaimable int
	// LastFailures 是最近的失败归档与回收在写归档之前的跳过（没有 ArchiveID），新的在前（至多 10 条）。
	LastFailures []Failure
}

// Failure 是一条失败的归档。
type Failure struct {
	ArchiveID string
	OrbID     string
	Purpose   string
	Code      string
	Error     string
	// Report 是不能完整保存的内容与要保存的大小；没有这些细节时为 nil。ThreadID / ThreadTitle 是 orb 上的一个线程。
	Report                *apigen.WorkspaceArchiveReport
	ThreadID, ThreadTitle string
	// At 是这次归档开始的时刻（表里没有单独的失败时刻）；跳过时是跳过的时刻。
	At int64
}

// Service 是工作区归档服务。
type Service struct {
	cfg Config
	st  *store.Store
	o   Orbs

	mu      sync.Mutex
	writing map[string]bool // 正在 Write 的归档（同一归档只允许一个写者：临时文件名固定）

	// 回收（reclaim.go）：ro / probes 由 EnableReclaim 设置；ws 是当前回收参数（SetWorkspace）；retention 是上次按它
	// 重算到期时刻的保留期（-1 = 还没算过）。
	ro        ReclaimOrbs
	probes    Probes
	ws        atomic.Pointer[config.Workspace]
	retention atomic.Int64
	// rmu 保护进行中的回收（jobs：orb → 任务）与写行之前的跳过记录。
	rmu   sync.Mutex
	jobs  map[string]*reclaimJob
	skips []Failure
}

// New 创建归档服务并确保归档目录存在。启动时先调用 Recover，再接受导出。
func New(cfg Config, st *store.Store, o Orbs) (*Service, error) {
	if cfg.Dir == "" || cfg.Box == nil {
		return nil, errors.New("wsarchive: Dir and Box are required")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Tick <= 0 {
		cfg.Tick = defaultTick
	}
	if cfg.WakeTimeout <= 0 {
		cfg.WakeTimeout = defaultWakeTimeout
	}
	if cfg.RetryAfter <= 0 {
		cfg.RetryAfter = defaultRetryAfter
	}
	if err := os.MkdirAll(cfg.Dir, 0o700); err != nil {
		return nil, fmt.Errorf("wsarchive: %w", err)
	}
	s := &Service{cfg: cfg, st: st, o: o, writing: map[string]bool{}, jobs: map[string]*reclaimJob{}}
	s.retention.Store(-1)
	return s, nil
}

func (s *Service) nowMs() int64 { return s.cfg.Now().UnixMilli() }

func (s *Service) limit() int64 {
	if s.cfg.MaxTotalBytes == nil {
		return 0
	}
	return max(s.cfg.MaxTotalBytes(), 0)
}

// Path 返回归档文件的路径（<Dir>/<id>.oss）。
func (s *Service) Path(id string) string { return filepath.Join(s.cfg.Dir, id+sealedExt) }

func (s *Service) tmpPath(id string) string { return filepath.Join(s.cfg.Dir, id+tmpExt) }

// aad 是归档文件加密的关联数据：文件换了名字（别的归档）就解不开。
func aad(id string) string { return "workspace-archive/" + id }

// Get 读一个归档行。
func (s *Service) Get(ctx context.Context, id string) (db.WorkspaceArchive, error) {
	a, err := s.st.Q.GetWorkspaceArchive(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

var warnedManifests sync.Map

// WorkspaceOnly 解读摘要查询的格式标志。清单损坏时不展示归档，同一归档在进程内只告警一次。
func WorkspaceOnly(id string, flag int64) (only, ok bool) {
	if flag < 0 {
		if _, warned := warnedManifests.LoadOrStore(id, struct{}{}); !warned {
			slog.Warn("工作区归档清单不是有效 JSON，已忽略存档信息", "archive", id)
		}
		return false, false
	}
	return flag == 1, true
}

// Manifest 解出归档行记下的 manifest。
func Manifest(a db.WorkspaceArchive) (apigen.WorkspaceArchiveManifest, error) {
	var m apigen.WorkspaceArchiveManifest
	if len(a.Manifest) == 0 {
		return m, fmt.Errorf("%w: archive %s has no manifest", ErrState, a.ID)
	}
	if err := json.Unmarshal(a.Manifest, &m); err != nil {
		return m, fmt.Errorf("wsarchive: archive %s manifest: %w", a.ID, err)
	}
	return m, nil
}

// Desktop 解出归档行的 desktop_state（缺省 / 空对象 = 无 Profile、无出口覆盖）。
func Desktop(a db.WorkspaceArchive) (DesktopState, error) {
	var d DesktopState
	if len(a.DesktopState) == 0 {
		return d, nil
	}
	err := json.Unmarshal(a.DesktopState, &d)
	return d, err
}

// ---- 导出（写盘） ----

// Export 为 orb 建归档行并导出 threads 的工作区（Begin + Write）。purpose = transfer 时成功即 ready，reclaim 时为 verifying
// （删盘前验收由 S5 完成）。失败时行已置 failed 并返回错误。
func (s *Service) Export(ctx context.Context, orbID string, threads []string, purpose string) (db.WorkspaceArchive, error) {
	a, err := s.Begin(ctx, orbID, purpose)
	if err != nil {
		return a, err
	}
	return s.Write(ctx, a.ID, threads)
}

// Begin 以 exporting 写入归档行（同时是 orb「维护中」的标记），记下来源 orb 的规格与桌面状态（恢复时原样沿用）。
// 不联系 orb。同一 orb 已有 exporting / verifying 的归档时返回 ErrBusy。
func (s *Service) Begin(ctx context.Context, orbID, purpose string) (db.WorkspaceArchive, error) {
	if purpose != PurposeReclaim && purpose != PurposeTransfer {
		return db.WorkspaceArchive{}, fmt.Errorf("wsarchive: unknown purpose %q", purpose)
	}
	id := ids.New("wsa")
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		if _, err := q.GetActiveArchiveByOrb(ctx, orbID); err == nil {
			return ErrBusy
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		orb, err := q.GetOrb(ctx, orbID)
		if errors.Is(err, sql.ErrNoRows) || err == nil && (orb.DeletedAt != nil || orb.State == orbs.StateDeleting || orb.State == orbs.StateDeleted) {
			return fmt.Errorf("%w: %s", ErrOrbGone, orbID)
		}
		if err != nil {
			return err
		}
		desk := DesktopState{}
		d, err := q.GetOrbDesktop(ctx, db.GetOrbDesktopParams{OrbID: orbID, Screen: "main"})
		switch {
		case err == nil:
			if d.ProfileID != nil && *d.ProfileID != "" {
				desk.ProfileID, desk.ProfileMode = *d.ProfileID, d.ProfileMode
			}
			desk.EgressOverride = d.ProxyOverride
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		raw, err := json.Marshal(desk)
		if err != nil {
			return err
		}
		return q.CreateWorkspaceArchive(ctx, db.CreateWorkspaceArchiveParams{
			ID: id, OrbID: orbID, ProjectID: orb.ProjectID, ProviderID: orb.ProviderID, Type: orb.Type,
			GithubIdentity: orb.GithubIdentity, Automation: orb.Automation, Untrusted: orb.Untrusted,
			DesktopState: raw, Purpose: purpose, StartedAt: s.nowMs(),
		})
	})
	if err != nil {
		return db.WorkspaceArchive{}, err
	}
	return s.Get(ctx, id)
}

// Write 把 exporting 归档的来源 orb 的工作区（threads 的会话目录在内）导出并加密落盘：
// orbd 的 tar 流 → <id>.tmp（0600，SealStream，明文边写边算 sha256，同时解析 tar 取末尾的 manifest.json）→ Close →
// fsync → rename 到 <id>.oss → fsync 目录 → 行写大小、sha256 与 manifest 并推进（reclaim → verifying，transfer → ready）。
//
// 总量上限（Config.MaxTotalBytes）：开始前已到上限、写盘中超出剩余额度、或提交时加上本次超过上限 → failed(quota_exceeded)、
// 返回 ErrQuotaExceeded；数据盘放不下 → failed(disk_full)、返回 ErrDiskFull。有内容不能完整保存 → failed(incomplete)、返回 *orbs.IncompleteError。其余失败（含 ctx 取消）→
// failed(export_failed)。失败与中止都不留临时文件或归档文件。
// 期间行被别处结束（Fail / Release）→ 删文件、返回 ErrAborted。
func (s *Service) Write(ctx context.Context, archiveID string, threads []string) (db.WorkspaceArchive, error) {
	s.mu.Lock()
	if s.writing[archiveID] {
		s.mu.Unlock()
		return db.WorkspaceArchive{}, fmt.Errorf("%w: archive %s is already being written", ErrBusy, archiveID)
	}
	s.writing[archiveID] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.writing, archiveID)
		s.mu.Unlock()
	}()

	a, err := s.Get(ctx, archiveID)
	if err != nil {
		return a, err
	}
	if a.State != StateExporting {
		return a, fmt.Errorf("%w: archive %s is %s", ErrState, a.ID, a.State)
	}
	threads = slices.Sorted(slices.Values(threads))
	threads = slices.Compact(threads)

	budget := int64(-1) // 密文还能写多少字节；-1 = 不限
	if lim := s.limit(); lim > 0 {
		used, err := s.st.Q.SumArchiveBytes(ctx)
		if err != nil {
			return a, s.fail(ctx, a.ID, CodeExportFailed, err)
		}
		if used >= lim {
			return a, s.fail(ctx, a.ID, CodeQuotaExceeded, fmt.Errorf("%w: %d of %d bytes in use", ErrQuotaExceeded, used, lim))
		}
		budget = lim - used
	}

	man, sum, size, err := s.writeFile(ctx, a, threads, budget)
	if err != nil {
		return a, s.fail(ctx, a.ID, failureCode(err, CodeExportFailed), err)
	}
	if a.Purpose == PurposeTransfer {
		// 接着就改用新 orb：来源在保存期间变过就不能换（回收在删盘之前查，见 reclaim）
		if err := s.o.WorkspaceUnchanged(ctx, a.OrbID); err != nil {
			return a, s.fail(ctx, a.ID, failureCode(err, CodeExportFailed), err)
		}
	}
	final := s.Path(a.ID)
	next := StateVerifying
	if a.Purpose == PurposeTransfer {
		next = StateReady
	}
	var over error
	ended := false
	// 文件已完整落盘：调用方此时取消也照常提交
	bg := context.WithoutCancel(ctx)
	err = s.st.Tx(bg, func(q *db.Queries) error {
		if lim := s.limit(); lim > 0 {
			used, err := q.SumArchiveBytes(bg) // 本行仍是 exporting、size 0：used 是其它归档
			if err != nil {
				return err
			}
			if used+size > lim {
				over = fmt.Errorf("%w: %d + %d bytes exceed %d", ErrQuotaExceeded, used, size, lim)
				msg := over.Error()
				n, err := q.FailWorkspaceArchive(bg, db.FailWorkspaceArchiveParams{ErrorCode: CodeQuotaExceeded, Error: &msg, ID: a.ID})
				ended = n == 0
				return err
			}
		}
		n, err := q.SetWorkspaceArchiveExported(bg, db.SetWorkspaceArchiveExportedParams{
			State: next, SizeBytes: size, ContentSha256: &sum, Manifest: man, Now: s.nowMs(), ID: a.ID,
		})
		ended = n == 0
		return err
	})
	if err != nil || over != nil || ended {
		removeQuiet(final)
		switch {
		case err != nil:
			return a, s.fail(ctx, a.ID, CodeExportFailed, err)
		case ended:
			return a, fmt.Errorf("%w: %s", ErrAborted, a.ID)
		}
		slog.Warn("工作区归档超过总量上限，已删除", "archive", a.ID, "orb", a.OrbID, "err", over)
		return a, over
	}
	slog.Info("工作区归档已写盘", "archive", a.ID, "orb", a.OrbID, "purpose", a.Purpose, "bytes", size, "state", next)
	return s.Get(bg, a.ID)
}

// writeFile 导出并写出 <id>.oss，返回要存进行里的 manifest JSON、明文 sha256 与密文大小。出错时不留下任何文件。
func (s *Service) writeFile(ctx context.Context, a db.WorkspaceArchive, threads []string, budget int64) (_ []byte, _ string, _ int64, err error) {
	resp, err := s.o.WorkspaceExport(ctx, a.OrbID, threads)
	if err != nil {
		return nil, "", 0, fmt.Errorf("export from orb %s: %w", a.OrbID, err)
	}
	defer resp.Body.Close()
	need, _ := strconv.ParseInt(resp.Header.Get(orbs.WorkspaceBytesHeader), 10, 64)
	over := &quotaError{need: need, left: budget, err: ErrQuotaExceeded}
	left, err := s.diskLeft()
	if err != nil {
		return nil, "", 0, err
	}
	if budget < 0 || left < budget {
		over = &quotaError{need: need, left: max(left, 0), err: ErrDiskFull}
	}
	if over.left >= 0 && need > over.left {
		return nil, "", 0, over
	}

	tmpName := s.tmpPath(a.ID)
	removeQuiet(tmpName) // 同名残留（不应出现：Recover 已清理）
	tmp, err := os.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, "", 0, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tmp.Close()
			removeQuiet(tmpName)
		}
	}()
	cw := &capWriter{w: tmp, left: over.left, err: over, room: func(n int64) error {
		return s.diskRoom(need, need-n)
	}}
	sealer, err := s.cfg.Box.SealStream(cw, aad(a.ID))
	if err != nil {
		return nil, "", 0, err
	}
	h := sha256.New()
	tp := newTarTap()
	_, err = io.Copy(io.MultiWriter(h, sealer, tp), resp.Body)
	full, terr := tp.finish(err)
	if err == nil {
		err = terr
	}
	if err != nil {
		if cw.over {
			return nil, "", 0, cw.err
		}
		if ctx.Err() != nil {
			return nil, "", 0, fmt.Errorf("export from orb %s interrupted: %w", a.OrbID, ctx.Err())
		}
		// 流断了或不完整：换成 orbd 记下的原因，才说得出是哪个文件。问不到就用读到的错误
		if failure, ferr := s.o.WorkspaceExportFailure(ctx, a.OrbID); ferr != nil {
			slog.Warn("读取导出失败的原因失败", "archive", a.ID, "orb", a.OrbID, "err", ferr)
		} else if failure != nil {
			err = failure
		}
		return nil, "", 0, fmt.Errorf("export from orb %s: %w", a.OrbID, err)
	}
	man, err := checkManifest(full, threads)
	if err != nil {
		return nil, "", 0, fmt.Errorf("export from orb %s: %w", a.OrbID, err)
	}
	if err := sealer.Close(); err != nil {
		if cw.over {
			return nil, "", 0, cw.err
		}
		return nil, "", 0, err
	}
	if err := tmp.Sync(); err != nil {
		return nil, "", 0, err
	}
	if err := s.diskRoom(cw.n, 0); err != nil { // 有的文件系统到落盘才计入占用
		return nil, "", 0, err
	}
	if err := tmp.Close(); err != nil {
		return nil, "", 0, err
	}
	if err := os.Rename(tmpName, s.Path(a.ID)); err != nil {
		return nil, "", 0, err
	}
	committed = true
	if err := syncDir(s.cfg.Dir); err != nil {
		removeQuiet(s.Path(a.ID))
		return nil, "", 0, err
	}
	return man, hex.EncodeToString(h.Sum(nil)), cw.n, nil
}

// quotaError 是放不下的一次保存。
type quotaError struct {
	need, left int64
	err        error // ErrQuotaExceeded 或 ErrDiskFull
}

func (e *quotaError) Error() string {
	return fmt.Sprintf("%v: %d bytes to save, %d left", e.err, e.need, e.left)
}

func (e *quotaError) Unwrap() error { return e.err }

// checkManifest 校验 tar 末尾的 manifest.json：它证明内容完整（fsarchive.Complete），线程集合与请求相同。返回要存进行里的 JSON。
func checkManifest(full []byte, threads []string) ([]byte, error) {
	if full == nil {
		return nil, fmt.Errorf("tar stream has no %s", manifestName)
	}
	if err := fsarchive.Complete(full); err != nil {
		return nil, fmt.Errorf("%w: %w", &orbs.IncompleteError{}, err)
	}
	var m apigen.WorkspaceArchiveManifest
	if err := json.Unmarshal(full, &m); err != nil {
		return nil, fmt.Errorf("%s: %w", manifestName, err)
	}
	got := make([]string, 0, len(m.Threads))
	for _, id := range m.Threads {
		got = append(got, string(id))
	}
	slices.Sort(got)
	if !slices.Equal(got, threads) {
		return nil, fmt.Errorf("manifest threads %v, want %v", got, threads)
	}
	return full, nil
}

// failureCode 是保存失败的错误码；没有专门的码时为 def。
func failureCode(err error, def string) string {
	var inc *orbs.IncompleteError
	switch {
	case errors.Is(err, ErrQuotaExceeded):
		return CodeQuotaExceeded
	case errors.Is(err, ErrDiskFull):
		return CodeDiskFull
	case errors.Is(err, orbs.ErrHostDiskFull):
		return CodeHostDiskFull
	case errors.Is(err, orbs.ErrHostInodesFull):
		return CodeHostInodesFull
	case errors.Is(err, orbs.ErrOrbdOutdated):
		return CodeOrbdOutdated
	case errors.As(err, &inc):
		return CodeIncomplete
	}
	return def
}

// fail 把进行中的归档置 failed(code)（不受 ctx 取消影响）并返回 cause；行已结束则原样返回 cause。
func (s *Service) fail(ctx context.Context, id, code string, cause error) error {
	if _, err := s.Fail(context.WithoutCancel(ctx), id, code, cause); err != nil {
		slog.Warn("记录工作区归档失败时出错", "archive", id, "code", code, "err", err)
	}
	slog.Warn("工作区归档失败", "archive", id, "code", code, "err", cause)
	return cause
}

// Fail 把进行中（exporting / verifying）的归档置 failed(code, cause)，删掉它的临时文件与归档文件；返回是否改了行
// （false = 已结束）。S5 的验收失败、用户活动中止用它。正在 Write 的归档被置 failed 后，写者提交时发现行已结束、自行删文件。
func (s *Service) Fail(ctx context.Context, id, code string, cause error) (bool, error) {
	msg := cause.Error()
	var details *string
	var inc *orbs.IncompleteError
	var quota *quotaError
	rep := apigen.WorkspaceArchiveReport{Version: fsarchive.Version, Issues: []apigen.WorkspaceArchiveIssue{}}
	switch {
	case errors.As(cause, &inc) && len(inc.Report.Issues) > 0:
		rep = inc.Report
	case errors.As(cause, &quota):
		rep.Bytes = quota.need
	}
	if rep.Bytes > 0 || rep.IssueCount > 0 {
		b, err := json.Marshal(rep)
		if err != nil {
			return false, err
		}
		details = new(string(b))
	}
	n, err := s.st.Q.FailWorkspaceArchive(ctx, db.FailWorkspaceArchiveParams{ErrorCode: code, Error: &msg, Details: details, ID: id})
	if err != nil {
		return false, err
	}
	if n > 0 {
		removeQuiet(s.Path(id))
		s.mu.Lock()
		writing := s.writing[id]
		s.mu.Unlock()
		if !writing {
			removeQuiet(s.tmpPath(id))
		}
	}
	return n > 0, nil
}

// ---- 导入（读盘） ----

// Import 把 verifying / ready 的归档解密后经 PUT /workspace/import 流给 orb，边读边算明文 sha256：解密失败（截断、篡改）
// 或 sha256 与记录不符时请求在 orbd 读到结尾之前中止（orbd 先把整包收进暂存目录，不动目标），返回 ErrCorrupt。
// 磁盘放不下时返回 ErrDiskFull 或 orbs.ErrHostDiskFull（见 watchDisk）；其它失败原样返回；落盘中途失败的 orbd 可能留下半导入的目标，由调用方删除该 orb 或重试（重试会重新清理）。
func (s *Service) Import(ctx context.Context, archiveID, orbID string) (apigen.WorkspaceImportResult, error) {
	return s.importTo(ctx, archiveID, orbID, false)
}

// importTo 是 Import；check 为真时目标是验收沙箱，文件内容只核对、不落盘（orbs.ImportOptions.Check）。
func (s *Service) importTo(ctx context.Context, archiveID, orbID string, check bool) (apigen.WorkspaceImportResult, error) {
	var res apigen.WorkspaceImportResult
	a, err := s.Get(ctx, archiveID)
	if err != nil {
		return res, err
	}
	if (a.State != StateVerifying && a.State != StateReady) || a.ContentSha256 == nil {
		return res, fmt.Errorf("%w: archive %s is %s", ErrState, a.ID, a.State)
	}
	f, err := os.Open(s.Path(a.ID))
	if err != nil {
		return res, fmt.Errorf("wsarchive: open archive %s: %w", a.ID, err)
	}
	defer f.Close()
	plain, err := s.cfg.Box.OpenStream(f, aad(a.ID))
	if err != nil {
		return res, fmt.Errorf("%w: %s: %w", ErrCorrupt, a.ID, err)
	}
	man, err := Manifest(a)
	if err != nil {
		return res, err
	}
	opts := orbs.ImportOptions{Version: man.Version, Check: check}
	if man.Entries != nil && man.Allocated != nil {
		opts.Entries = *man.Entries
		opts.Bytes = *man.Entries * inodeBytes
		if !check {
			opts.Bytes += *man.Allocated
		}
	} else if !check {
		opts.Bytes = a.SizeBytes // 旧格式没有记
	}
	wctx, stop, err := s.watchDisk(ctx, a, orbID, &opts)
	if err != nil {
		return res, fmt.Errorf("archive %s → orb %s: %w", a.ID, orbID, err)
	}
	defer stop()
	vr := &verifyReader{r: plain, h: sha256.New(), want: *a.ContentSha256}
	res, err = s.o.WorkspaceImport(wctx, orbID, opts, vr)
	if err != nil && ctx.Err() == nil && wctx.Err() != nil {
		return res, fmt.Errorf("archive %s → orb %s: %w", a.ID, orbID, context.Cause(wctx))
	}
	if vr.err != nil {
		return res, fmt.Errorf("archive %s → orb %s: %w", a.ID, orbID, vr.err)
	}
	if err != nil {
		return res, fmt.Errorf("archive %s → orb %s: %w", a.ID, orbID, err)
	}
	if !vr.done {
		return res, fmt.Errorf("archive %s → orb %s: orbd answered before reading the whole archive", a.ID, orbID)
	}
	slog.Info("工作区归档已导入", "archive", a.ID, "orb", orbID, "files", res.Files, "bytes", res.Bytes, "setupInputsChanged", res.SetupInputsChanged)
	return res, nil
}

// verifyReader 读解密后的明文并计算 sha256；到结尾时与记录比对，不符则以错误代替 EOF（请求随之中止）。
type verifyReader struct {
	r    io.Reader
	h    hash.Hash
	want string
	err  error // 解密 / 读取 / 校验错误（粘滞）
	done bool  // 读到了结尾且 sha256 相符
}

func (v *verifyReader) Read(p []byte) (int, error) {
	if v.err != nil {
		return 0, v.err
	}
	n, err := v.r.Read(p)
	v.h.Write(p[:n])
	switch {
	case err == io.EOF:
		if got := hex.EncodeToString(v.h.Sum(nil)); got != v.want {
			v.err = fmt.Errorf("%w: plaintext sha256 %s, recorded %s", ErrCorrupt, got, v.want)
			return n, v.err
		}
		v.done = true
	case errors.Is(err, secrets.ErrStreamCorrupt):
		v.err = fmt.Errorf("%w: %w", ErrCorrupt, err)
		return n, v.err
	case err != nil:
		v.err = err
	}
	return n, err
}

// ---- 释放、启动清理与用量 ----

// Release 软删归档（state = deleted）并在同一事务里清掉线程对它的引用（之后这些线程只读、不能恢复），然后删文件。
// 已删除的归档再次 Release 无操作。正在 Write 的归档被 Release 后，写者提交时发现行已结束、自行删文件。
func (s *Service) Release(ctx context.Context, archiveID string) error {
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		if _, err := q.SetWorkspaceArchiveDeleted(ctx, db.SetWorkspaceArchiveDeletedParams{Now: s.nowMs(), ID: archiveID}); err != nil {
			return err
		}
		_, err := q.ClearThreadsArchive(ctx, archiveID)
		return err
	})
	if err != nil {
		return err
	}
	s.mu.Lock()
	writing := s.writing[archiveID]
	s.mu.Unlock()
	if !writing {
		removeQuiet(s.tmpPath(archiveID))
	}
	if err := os.Remove(s.Path(archiveID)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		// 行已是 deleted：下次启动的 Recover 会把这个孤儿文件扫掉
		slog.Warn("删除工作区归档文件失败", "archive", archiveID, "err", err)
		return err
	}
	slog.Info("工作区归档已释放", "archive", archiveID)
	return nil
}

// Recover 在控制面启动时、任何导出开始之前调用：exporting 的行一律置 failed(export_interrupted)（不续传），
// 删除归档目录里全部临时文件，以及不再属于 verifying / ready 归档的 .oss 文件（中断的导出、删除失败的残留）。
func (s *Service) Recover(ctx context.Context) error {
	rows, err := s.st.Q.ListArchivesByState(ctx, StateExporting)
	if err != nil {
		return err
	}
	for _, a := range rows {
		if _, err := s.Fail(ctx, a.ID, CodeExportInterrupted, errors.New("control plane restarted during the export")); err != nil {
			return err
		}
		slog.Warn("工作区归档导出被重启中断", "archive", a.ID, "orb", a.OrbID)
	}
	ents, err := os.ReadDir(s.cfg.Dir)
	if err != nil {
		return err
	}
	for _, e := range ents {
		name := e.Name()
		if !e.Type().IsRegular() || !strings.HasPrefix(name, idPrefix) {
			continue
		}
		switch {
		case strings.HasSuffix(name, tmpExt):
			removeQuiet(filepath.Join(s.cfg.Dir, name))
		case strings.HasSuffix(name, sealedExt):
			a, err := s.st.Q.GetWorkspaceArchive(ctx, strings.TrimSuffix(name, sealedExt))
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if err != nil || (a.State != StateVerifying && a.State != StateReady) {
				slog.Warn("删除孤儿工作区归档文件", "file", name)
				removeQuiet(filepath.Join(s.cfg.Dir, name))
			}
		}
	}
	return nil
}

// inodeBytes 估一个文件或目录的元数据（inode 与目录项）占多少。
const inodeBytes = 1024

// diskWatchEvery 是导入期间复查磁盘的间隔；变量仅为测试可调小。
var diskWatchEvery = 100 * time.Millisecond

// diskLeft 是数据盘在留空下限之上还能用的字节数；不检查时为最大值。
func (s *Service) diskLeft() (int64, error) {
	if s.cfg.DiskFree == nil {
		return math.MaxInt64, nil
	}
	free, err := s.cfg.DiskFree()
	return free - s.minFree(), err
}

func (s *Service) minFree() int64 {
	if s.cfg.MinFree == nil {
		return 0
	}
	return s.cfg.MinFree()
}

// diskRoom 确认数据盘没有低于留空下限，再写 need 字节也不会；size 是整份备份的大小，写进错误里给主人看。
func (s *Service) diskRoom(size, need int64) error {
	left, err := s.diskLeft()
	if err != nil {
		return err
	}
	if left <= 0 || need > left {
		return &quotaError{need: size, left: max(left, 0), err: ErrDiskFull}
	}
	return nil
}

// hostSampleWait 是等 provider 下一次心跳的上限（心跳每 15 秒一次）；变量仅为测试可调小。
var hostSampleWait = 40 * time.Second

// freshHostDisk 取目标 provider 的磁盘。采样早于归档写完时，归档可能也落在那块盘上而没有算进去：扣掉归档仍放得下 need 就不用等，
// 否则等下一次心跳给出准数。
func (s *Service) freshHostDisk(ctx context.Context, a db.WorkspaceArchive, orbID string, need int64) (orbs.HostDisk, error) {
	for deadline := time.Now().Add(hostSampleWait); ; {
		h, err := s.o.WorkspaceHostDisk(ctx, orbID)
		if err != nil || h.Free < 0 || a.Purpose != PurposeTransfer || a.ReadyAt == nil || h.SampledAt >= *a.ReadyAt ||
			h.Free-a.SizeBytes-need >= s.minFree() || time.Now().After(deadline) {
			return h, err
		}
		select {
		case <-ctx.Done():
			return h, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// watchDisk 守住导入期间两边磁盘的留空下限：放不下就不开始，途中低于下限即取消返回的 ctx（原因见 context.Cause）。需要多少按
// 逻辑大小算（文件系统压缩后只会更少），剩多少看文件系统的实际可用空间。两边是否共用一块盘不必判断，也判断不准（虚拟机的盘可能是
// 数据盘上的镜像文件）：各看各的，共用时两边都会看到对方与别的程序的占用。
//
//   - 目标的磁盘：先按 provider 上报的可用空间预检，再由 orbd 边写边查自己的文件系统（opts.Reserve）；虚拟机里看不到宿主机，途中
//     只有 provider 的心跳可看。验收不写文件内容，opts.Bytes 只算元数据，但同样守这条线。
//   - 数据盘：归档只为这次回收 / 更换而存在时一直看着，低于下限就放弃、删掉归档。从已有的备份恢复不往数据盘写，只在目标是虚拟机时
//     才看，免得它的盘就在数据盘上。
func (s *Service) watchDisk(ctx context.Context, a db.WorkspaceArchive, orbID string, opts *orbs.ImportOptions) (context.Context, func(), error) {
	data := a.State == StateVerifying || a.Purpose == PurposeTransfer
	// host 看目标 provider 的磁盘再写 need 字节放不放得下
	host := func(h orbs.HostDisk, need int64) error {
		if h.Free < 0 {
			return nil
		}
		if h.Free-need < s.minFree() {
			return fmt.Errorf("%w: %d bytes to write, %d free", orbs.ErrHostDiskFull, need, h.Free)
		}
		return nil
	}
	h, err := s.freshHostDisk(ctx, a, orbID, opts.Bytes)
	if err != nil {
		return nil, nil, err
	}
	if h.VM {
		data = true
	} else {
		opts.Reserve = s.minFree()
	}
	if err := host(h, opts.Bytes); err != nil {
		return nil, nil, err
	}
	if data {
		if err := s.diskRoom(a.SizeBytes, 0); err != nil {
			return nil, nil, err
		}
	}
	wctx, cancel := context.WithCancelCause(ctx)
	go func() {
		t := time.NewTicker(diskWatchEvery)
		defer t.Stop()
		for i := 1; ; i++ {
			select {
			case <-wctx.Done():
				return
			case <-t.C:
			}
			var err error
			if data {
				err = s.diskRoom(a.SizeBytes, 0)
			}
			if err == nil && i%50 == 0 { // 心跳十几秒才更新一次
				var h orbs.HostDisk
				if h, err = s.o.WorkspaceHostDisk(ctx, orbID); err == nil {
					err = host(h, 0)
				}
			}
			if err != nil && ctx.Err() == nil {
				cancel(err)
			}
		}
	}()
	return wctx, func() { cancel(nil) }, nil
}

// UnderQuota 报告总量上限是否允许再开始一次导出（不限，或已用 < 上限）。S5 回收的预检用它（超限不唤醒）。
func (s *Service) UnderQuota(ctx context.Context) (bool, error) {
	lim := s.limit()
	if lim == 0 {
		return true, nil
	}
	used, err := s.st.Q.SumArchiveBytes(ctx)
	return used < lim, err
}

// Usage 返回归档存储的用量、总量上限、等待回收的 orb 数与最近的失败（失败的归档与回收在写归档之前的跳过合并，新的在前）。
func (s *Service) Usage(ctx context.Context) (Usage, error) {
	u, err := s.st.Q.WorkspaceArchiveUsage(ctx)
	if err != nil {
		return Usage{}, err
	}
	fails, err := s.st.Q.ListRecentArchiveFailures(ctx, failureLimit)
	if err != nil {
		return Usage{}, err
	}
	reclaimable, err := s.Reclaimable(ctx)
	if err != nil {
		return Usage{}, err
	}
	lim := s.limit()
	out := Usage{
		Count: u.Count, TotalBytes: u.TotalBytes, LimitBytes: lim, Reclaimable: reclaimable,
		UnderQuota: lim == 0 || u.TotalBytes < lim, LastFailures: s.recentSkips(),
	}
	for _, a := range fails {
		out.LastFailures = append(out.LastFailures, failureOf(a))
	}
	slices.SortStableFunc(out.LastFailures, func(a, b Failure) int { return cmp.Compare(b.At, a.At) })
	if len(out.LastFailures) > failureLimit {
		out.LastFailures = out.LastFailures[:failureLimit]
	}
	for i := range out.LastFailures {
		f := &out.LastFailures[i]
		if t, err := s.st.Q.GetOrbRepresentativeThread(ctx, f.OrbID); err == nil {
			f.ThreadID, f.ThreadTitle = t.ID, t.Title
		}
	}
	return out, nil
}

func failureOf(a db.WorkspaceArchive) Failure {
	f := Failure{ArchiveID: a.ID, OrbID: a.OrbID, Purpose: a.Purpose, At: a.StartedAt}
	if a.ErrorCode != nil {
		f.Code = *a.ErrorCode
	}
	if a.Error != nil {
		f.Error = *a.Error
	}
	if a.Details != nil {
		var rep apigen.WorkspaceArchiveReport
		if json.Unmarshal([]byte(*a.Details), &rep) == nil {
			f.Report = &rep
		}
	}
	return f
}

// ---- 小工具 ----

// roomEvery 是写归档时每写这么多字节复查一次数据盘。
const roomEvery = 4 << 20

// capWriter 计数写入的密文字节；left ≥ 0 时超过即报错（总量上限或数据盘的剩余额度）。别的程序也会占用数据盘，写的途中按 room
// 复查（参数是已写字节数）。
type capWriter struct {
	w    io.Writer
	n    int64
	left int64
	err  error // 超出时返回的原因
	over bool
	room func(written int64) error
	next int64 // 写到多少字节时再复查
}

func (c *capWriter) Write(p []byte) (int, error) {
	if c.left >= 0 && c.n+int64(len(p)) > c.left {
		c.over = true
		return 0, c.err
	}
	if c.n >= c.next {
		c.next = c.n + roomEvery
		if err := c.room(c.n); err != nil {
			c.over, c.err = true, err
			return 0, err
		}
	}
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// tarTap 是并行解析 tar 流的写入端：校验流是完整的 tar、manifest.json 是最后一个条目，并取出它的内容。
type tarTap struct {
	pw   *io.PipeWriter
	done chan struct{}
	man  []byte
	err  error
}

func newTarTap() *tarTap {
	pr, pw := io.Pipe()
	t := &tarTap{pw: pw, done: make(chan struct{})}
	go func() {
		defer close(t.done)
		t.err = t.read(pr)
		if t.err != nil {
			_ = pr.CloseWithError(t.err)
			return
		}
		_, _ = io.Copy(io.Discard, pr) // tar 结尾之后的填充
	}()
	return t
}

func (t *tarTap) read(r io.Reader) error {
	tr := tar.NewReader(r)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("tar stream: %w", err)
		}
		if t.man != nil {
			return fmt.Errorf("tar stream: entry %q after %s", hdr.Name, manifestName)
		}
		if hdr.Name != manifestName {
			continue
		}
		if hdr.Typeflag != tar.TypeReg || hdr.Size > maxManifestBytes {
			return fmt.Errorf("tar stream: bad %s entry", manifestName)
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			return fmt.Errorf("tar stream: %w", err)
		}
		t.man = b
	}
}

func (t *tarTap) Write(p []byte) (int, error) { return t.pw.Write(p) }

// finish 结束写入端并等解析完成；copyErr 是上游拷贝的错误（非 nil 时中止解析）。返回 manifest.json 的内容。
func (t *tarTap) finish(copyErr error) ([]byte, error) {
	if copyErr != nil {
		_ = t.pw.CloseWithError(copyErr)
	} else {
		_ = t.pw.Close()
	}
	<-t.done
	if copyErr != nil {
		return nil, copyErr
	}
	return t.man, t.err
}

func removeQuiet(p string) {
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("删除工作区归档文件失败", "path", p, "err", err)
	}
}

// syncDir 让目录项（改名）落盘。
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
