// Package cfgkeep 给 orb 里改过的全局 omp 配置留底：orbd 重写 ~/.omp/agent 之前把与上次下发不同的文件经 ctl `config.keep`
// 交过来，这里加密写库、读回核对之后才应答，orbd 收到应答才覆盖。
//
// 原文里可能有用户手写、Oryn 不认识的密钥，所以库里只有密文；清单只有文件名，内容打码后才展示，原文只在主人明确要求时下载。
package cfgkeep

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/textdiff"
)

// 没能留底的原因（ConfigUnsaved.reason）；too_large 与 unreadable 由 orbd 给出。
const (
	reasonDiskFull = "disk_full"
	reasonFailed   = "failed"
)

// 不能展示内容的原因（ConfigCopyContent.unavailable）。
const (
	hiddenBinary   = "binary"
	hiddenTooLarge = "too_large"
)

// maxShown 是展示的单份内容上限：打码与比较都要整份读进内存，再大只能下载。
const maxShown = 512 << 10

var (
	// ErrNotFound 表示线程看不到这份留底，或它已被删除。
	ErrNotFound = errors.New("cfgkeep: copy not found")
	// ErrSecretsUnavailable 表示暂时读不到用来打码的密钥。
	ErrSecretsUnavailable = errors.New("cfgkeep: stored secrets could not be loaded")
)

// SecretSource 给出打码用的已知密钥集合，含换掉与删除了的旧值（*secrets.Known 实现，与公开分享同一来源）；任一条解不开就
// 返回错误。
type SecretSource interface {
	Load(ctx context.Context) (*secrets.KnownSet, error)
}

// Sealer 以主密钥加解密，name 作为附加数据绑定（*secrets.Box 实现）。
type Sealer interface {
	Seal(name string, plain []byte) ([]byte, error)
	Open(name string, sealed []byte) ([]byte, error)
}

// Config 是 Service 的依赖。
type Config struct {
	Box     Sealer
	Secrets SecretSource
	// Global 与 Projects 是「应用到全局 / 本项目」写入的配置根。
	Global   *agentcfg.Home
	Projects *agentcfg.ProjectHomes
	// Reach 报告改动一层配置（空 = 全局）会立即更新几个环境、下次启动时更新几个。
	Reach func(ctx context.Context, projectID string) (now, later int, err error)
	// Changed 在 orb 的留底有变化后调用（推送给客户端）。
	Changed func(ctx context.Context, orbID string)
}

// Service 保存与展示留底。
type Service struct {
	cfg Config
	st  *store.Store
	now func() time.Time

	mu sync.Mutex
	// unsaved 是各 orb 上一轮没能留底的文件（路径 → 原因）。只在内存里：写不进库正是最常见的原因；控制面重启后，orb
	// 下一次写配置时会重新报上来。
	unsaved map[string]map[string]string
}

// New 构造 Service。
func New(cfg Config, st *store.Store) *Service {
	return &Service{cfg: cfg, st: st, now: time.Now, unsaved: map[string]map[string]string{}}
}

func contentAAD(id string) string { return "config_copy/" + id + "/content" }
func usedAAD(id string) string    { return "config_copy/" + id + "/used" }

// incoming 是一份要留的底。
type incoming struct {
	idx           int
	path          string
	kind          apigen.ConfigCopyKind
	outcome       apigen.ConfigCopyOutcome
	content, used []byte
}

// OnKeep 处理 ctl `config.keep`（orbs.RequestFunc）。
func (s *Service) OnKeep(ctx context.Context, orbID string, raw json.RawMessage) (any, error) {
	var p apigen.LinkCtlConfigKeepParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("invalid params: %w", err)
	}
	res := apigen.LinkCtlConfigKeepResult{Files: make([]apigen.LinkCtlConfigKeepOutcome, len(p.Files))}
	fail := func(i int, reason string) { res.Files[i].Error = &reason }
	var in []incoming
	for i, f := range p.Files {
		if !validPath(f.Path) {
			fail(i, reasonFailed)
			continue
		}
		if f.Error != nil || f.ContentB64 == nil {
			reason := reasonFailed
			if f.Error != nil {
				reason = *f.Error
			}
			fail(i, reason)
			continue
		}
		c := incoming{idx: i, path: f.Path, kind: f.Kind}
		var err error
		if c.content, err = base64.StdEncoding.DecodeString(*f.ContentB64); err != nil {
			fail(i, reasonFailed)
			continue
		}
		if f.UsedB64 != nil {
			if c.used, err = base64.StdEncoding.DecodeString(*f.UsedB64); err != nil {
				fail(i, reasonFailed)
				continue
			}
		}
		switch {
		case f.Kind == apigen.ConfigCopyCreated:
			c.outcome = apigen.ConfigCopyKept
		case p.Archiving != nil && *p.Archiving:
			c.outcome = apigen.ConfigCopyArchived
		case f.UsedB64 == nil:
			c.outcome = apigen.ConfigCopyRemoved
		default:
			c.outcome = apigen.ConfigCopyReplaced
		}
		in = append(in, c)
	}
	threads, moving, err := s.threadsOf(ctx, orbID)
	if err == nil && len(threads) == 0 {
		return apigen.LinkCtlConfigKeepResult{Files: []apigen.LinkCtlConfigKeepOutcome{}, NoThread: new(true)}, nil
	}
	if moving {
		// 还没搬过去，搬不成就留在原来的 orb 上：只能说新 orb 用的是哪一份
		for i := range in {
			if in[i].kind == apigen.ConfigCopyModified {
				in[i].outcome = apigen.ConfigCopyArchived
			}
		}
	}
	added := 0
	if err == nil {
		added, err = s.save(ctx, threads, in)
	}
	for _, c := range in {
		if err != nil {
			reason := reasonFailed
			if store.Full(err) {
				reason = reasonDiskFull
			}
			fail(c.idx, reason)
			continue
		}
		sum := sha256.Sum256(c.content)
		res.Files[c.idx].Sha256 = new(hex.EncodeToString(sum[:]))
	}
	if err != nil {
		slog.Warn("cfgkeep: 给 orb 里改过的配置留底失败，orb 会保留原文", "orb", orbID, "files", len(in), "err", err)
	}
	if s.noteUnsaved(orbID, p, res) || added > 0 {
		s.cfg.Changed(ctx, orbID)
	}
	return res, nil
}

// noteUnsaved 记下这一轮没能留底的文件，返回清单是否有变化。
func (s *Service) noteUnsaved(orbID string, p apigen.LinkCtlConfigKeepParams, res apigen.LinkCtlConfigKeepResult) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	before := s.unsaved[orbID]
	next := maps.Clone(before)
	if next == nil || p.First != nil && *p.First {
		next = map[string]string{}
	}
	for i, f := range p.Files {
		if e := res.Files[i].Error; e != nil {
			next[f.Path] = *e
		} else {
			delete(next, f.Path)
		}
	}
	if len(next) == 0 {
		delete(s.unsaved, orbID)
	} else {
		s.unsaved[orbID] = next
	}
	return !maps.Equal(before, next)
}

// threadsOf 返回看得到这台 orb 留底的线程。更换环境时，新 orb 在线程改绑之前就要写配置，这时取更换记录里的线程，moving 为真。
func (s *Service) threadsOf(ctx context.Context, orbID string) (threads []string, moving bool, err error) {
	q := s.st.Reader()
	list, err := q.ListThreadIDsByOrb(ctx, &orbID)
	if err != nil || len(list) > 0 {
		return list, false, err
	}
	op, err := q.GetActiveSwapOpByOrb(ctx, orbID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	threads, err = q.ListSwapOpThreads(ctx, op.ID)
	return threads, true, err
}

// save 在一个事务里写入全部留底，再逐份读回解密核对；返回新增了几份。同一个线程已有内容相同的留底时不再存一份，也不再提示：
// 控制面在「已存、未覆盖」时重启、环境恢复之后，同样的内容会再报一次。
func (s *Service) save(ctx context.Context, threads []string, in []incoming) (int, error) {
	if len(in) == 0 {
		return 0, nil
	}
	saved := map[string]incoming{} // 留底 id → 应有的内容
	added := 0
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		clear(saved)
		added = 0
		for _, c := range in {
			id, err := s.existing(ctx, q, threads, c)
			if err != nil {
				return err
			}
			fresh := id == ""
			if fresh {
				id = ids.New("cfc")
				added++
			}
			var usedEnc []byte
			if c.used != nil {
				if usedEnc, err = s.cfg.Box.Seal(usedAAD(id), c.used); err != nil {
					return err
				}
			}
			if fresh {
				enc, err := s.cfg.Box.Seal(contentAAD(id), c.content)
				if err != nil {
					return err
				}
				err = q.InsertConfigCopy(ctx, db.InsertConfigCopyParams{
					ID: id, Path: c.path, Kind: string(c.kind), Outcome: string(c.outcome), Size: int64(len(c.content)),
					ContentEnc: enc, UsedEnc: usedEnc, CreatedAt: s.now().UnixMilli(),
				})
				if err != nil {
					return err
				}
			} else if err := q.SetConfigCopyOutcome(ctx, db.SetConfigCopyOutcomeParams{ID: id, Outcome: string(c.outcome), UsedEnc: usedEnc}); err != nil {
				return err
			}
			for _, t := range threads {
				if err := q.AddConfigCopyThread(ctx, db.AddConfigCopyThreadParams{CopyID: id, ThreadID: t}); err != nil {
					return err
				}
			}
			saved[id] = c
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	for id, c := range saved {
		row, err := s.st.Reader().GetConfigCopy(ctx, id)
		if err != nil {
			return added, fmt.Errorf("read back %s: %w", id, err)
		}
		got, err := s.cfg.Box.Open(contentAAD(id), row.ContentEnc)
		if err != nil {
			return added, fmt.Errorf("read back %s: %w", id, err)
		}
		if !bytes.Equal(got, c.content) {
			return added, fmt.Errorf("read back %s: content differs", id)
		}
	}
	return added, nil
}

func (s *Service) existing(ctx context.Context, q *db.Queries, threads []string, c incoming) (string, error) {
	rows, err := q.ListSameSizeConfigCopies(ctx, db.ListSameSizeConfigCopiesParams{Path: c.path, Size: int64(len(c.content)), ThreadIds: threads})
	if err != nil {
		return "", err
	}
	for _, r := range rows {
		if got, err := s.cfg.Box.Open(contentAAD(r.ID), r.ContentEnc); err == nil && bytes.Equal(got, c.content) {
			return r.ID, nil
		}
	}
	return "", nil
}

// List 返回线程看得到的留底，与它现在的 orb 上没能留底的文件。
func (s *Service) List(ctx context.Context, thread db.Thread) (apigen.ConfigCopyList, error) {
	out := apigen.ConfigCopyList{Copies: []apigen.ConfigCopy{}, Unsaved: []apigen.ConfigUnsaved{}}
	rows, err := s.st.Reader().ListThreadConfigCopies(ctx, thread.ID)
	if err != nil {
		return out, err
	}
	applied, err := s.applied(ctx, thread.ID)
	if err != nil {
		return out, err
	}
	for _, r := range rows {
		out.Copies = append(out.Copies, apigen.ConfigCopy{
			ID: r.ID, Path: r.Path, Kind: apigen.ConfigCopyKind(r.Kind), Outcome: apigen.ConfigCopyOutcome(r.Outcome),
			Size: r.Size, CreatedAt: r.CreatedAt, Seen: r.SeenAt != nil, Applied: applied[r.ID],
		})
	}
	if thread.OrbID == nil {
		return out, nil
	}
	s.mu.Lock()
	left := maps.Clone(s.unsaved[*thread.OrbID])
	s.mu.Unlock()
	for _, p := range slices.Sorted(maps.Keys(left)) {
		out.Unsaved = append(out.Unsaved, apigen.ConfigUnsaved{Path: p, Reason: left[p], InUse: !agentcfg.Enforced(p)})
	}
	return out, nil
}

// MarkSeen 标记线程此刻看得到的留底都已提示过。
func (s *Service) MarkSeen(ctx context.Context, threadID string) error {
	return s.st.Q.MarkThreadConfigCopiesSeen(ctx, db.MarkThreadConfigCopiesSeenParams{ThreadID: threadID, Now: s.now().UnixMilli()})
}

// Delete 删除一份留底。
func (s *Service) Delete(ctx context.Context, threadID, id string) error {
	n, err := s.st.Q.DeleteThreadConfigCopy(ctx, db.DeleteThreadConfigCopyParams{ID: id, ThreadID: threadID})
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

func (s *Service) open(ctx context.Context, threadID, id string) (row db.ConfigCopy, content, used []byte, err error) {
	row, err = s.st.Reader().GetThreadConfigCopy(ctx, db.GetThreadConfigCopyParams{ThreadID: threadID, ID: id})
	if errors.Is(err, sql.ErrNoRows) {
		return row, nil, nil, ErrNotFound
	}
	if err != nil {
		return row, nil, nil, err
	}
	if content, err = s.cfg.Box.Open(contentAAD(id), row.ContentEnc); err != nil {
		return row, nil, nil, fmt.Errorf("%w: %w", ErrCopyUnreadable, err)
	}
	if row.UsedEnc != nil {
		if used, err = s.cfg.Box.Open(usedAAD(id), row.UsedEnc); err != nil {
			return row, nil, nil, fmt.Errorf("%w: %w", ErrCopyUnreadable, err)
		}
	}
	return row, content, used, nil
}

// Content 返回一份留底与当时所用版本的打码内容。
func (s *Service) Content(ctx context.Context, threadID, id string) (apigen.ConfigCopyContent, error) {
	row, content, used, err := s.open(ctx, threadID, id)
	if err != nil {
		return apigen.ConfigCopyContent{}, err
	}
	out := apigen.ConfigCopyContent{Copy: apigen.ConfigCopy{
		ID: row.ID, Path: row.Path, Kind: apigen.ConfigCopyKind(row.Kind), Outcome: apigen.ConfigCopyOutcome(row.Outcome),
		Size: row.Size, CreatedAt: row.CreatedAt, Seen: row.SeenAt != nil,
	}}
	if why := hidden(content, used); why != "" {
		out.Unavailable = &why
		return out, nil
	}
	m, err := s.masker(ctx)
	if err != nil {
		return apigen.ConfigCopyContent{}, err
	}
	text, n := m.mask(string(content))
	out.Text, out.Masked = &text, n
	if used != nil {
		now, n := m.mask(string(used))
		out.Patch, out.Masked = new(textdiff.Unified(now, text)), out.Masked+n
	}
	return out, nil
}

// File 返回下载用的文件名与内容；original 为假时打码，打不了码的内容不给。
func (s *Service) File(ctx context.Context, threadID, id string, original bool) (name string, data []byte, err error) {
	row, content, _, err := s.open(ctx, threadID, id)
	if err != nil || original {
		return path.Base(row.Path), content, err
	}
	if why := hidden(content); why != "" {
		return "", nil, &HiddenError{Reason: why}
	}
	m, err := s.masker(ctx)
	if err != nil {
		return "", nil, err
	}
	text, _ := m.mask(string(content))
	return path.Base(row.Path), []byte(text), nil
}

// ErrCopyUnreadable 表示留底解不开：主密钥丢了或换过。
var ErrCopyUnreadable = errors.New("cfgkeep: copy cannot be decrypted")

// HiddenError 表示内容打不了码，只能下载原文。
type HiddenError struct{ Reason string }

func (e *HiddenError) Error() string { return "cfgkeep: content cannot be masked: " + e.Reason }

func hidden(parts ...[]byte) string {
	for _, b := range parts {
		if len(b) > maxShown {
			return hiddenTooLarge
		}
		if !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
			return hiddenBinary
		}
	}
	return ""
}

func (s *Service) masker(ctx context.Context) (*masker, error) {
	set, err := s.cfg.Secrets.Load(ctx)
	if err != nil {
		if store.ReadFailed(err) {
			return nil, fmt.Errorf("%w: %w", ErrSecretsUnavailable, err)
		}
		return nil, fmt.Errorf("%w: %w", secrets.ErrUnreadable, err)
	}
	return &masker{set: set}, nil
}

// validPath 只接受相对路径：它只用来显示与下载命名，不会据此写盘。
func validPath(p string) bool {
	return p != "" && len(p) <= 1024 && utf8.ValidString(p) && !strings.HasPrefix(p, "/") && path.Clean(p) == p && p != ".." && !strings.HasPrefix(p, "../")
}
