// Package characters 是角色库：主人让 Bot 做出来的会动的角色，每次修改存成新的一版，能换回旧版，删了能在 30 天内恢复。
// 所有 Bot 共用。自带的角色写在网页里，不在这里（见 internal/identity）。
//
// 图片按角色分目录：<data_dir>/characters/<角色 id>/<sha256>，同一角色的各版共用没变的图。角色之间不共用，
// 所以永久删除就是删行再删目录，不需要查引用。
package characters

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const (
	// KeepDeleted 是「最近删除」的保留时长。
	KeepDeleted = 30 * 24 * time.Hour
	gcInterval  = time.Hour
	// orphanGrace：没有对应行的目录（写了图片、还没插行，或进程中途退出）早于该时长才删。
	orphanGrace = time.Hour
)

// ErrNotFound 表示角色、版本或图片不存在。
var ErrNotFound = errors.New("characters: not found")

// Error 是角色包不合格的原因。
type Error struct{ Message string }

func (e *Error) Error() string { return "characters: " + e.Message }

// Character 是一个角色和它现在用的那一版。
type Character struct {
	db.Character
	Pack Pack
	// Wearers 是正在用它的 Bot（db.Character.WornBy 是删除那一刻的名单）。
	Wearers []string
	// Cost 是做它、改它一共花了多少；不是在这里做的为 nil。
	Cost *Cost
}

// Cost 是出图的实际花费（制作角色的活记下的合计）。
type Cost struct {
	USD                       float64
	Images, Unpriced, Unknown int64
}

// Version 是角色的一版。
type Version struct {
	Version, CreatedAt int64
	Pack               Pack
	// Source 是这一版的来历；手工放进来的是 nil。
	Source *Source
}

// Service 是角色库。
type Service struct {
	st  *store.Store
	dir string
	now func() time.Time
	// worn 在用着某个角色的 Bot 换了样子、被脱下或穿回之后逐个调用。
	worn func(botID string)
	// mu 让写入（先图片后行）与清理互斥。
	mu sync.Mutex
}

// New 创建角色库（确保存储目录存在）。
func New(st *store.Store, dataDir string, worn func(botID string)) (*Service, error) {
	dir := filepath.Join(dataDir, "characters")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &Service{st: st, dir: dir, now: time.Now, worn: worn}, nil
}

var idRe = regexp.MustCompile(`^chr_[0-9A-Z]{26}$`)

// Source 是一版角色的来历，改一处时从这里接着做。Layers 的值在存的时候是 files 的键，读出来是 sha256。
type Source struct {
	Spec json.RawMessage `json:"spec"`
	// Layers 是每一层的原图（没有裁过、压过的）；base 是选中的草稿。
	Layers map[string]string `json:"layers"`
}

// Create 存一个新角色。pack 里的图片字段和 src.Layers 是 files 的键。
func (s *Service) Create(ctx context.Context, pack []byte, files map[string][]byte, src *Source) (Character, error) {
	id := ids.Character()
	if _, err := s.save(ctx, id, true, pack, files, src); err != nil {
		return Character{}, err
	}
	return s.Get(ctx, id)
}

// Add 给角色存新的一版，返回版本号。有 Bot 正用着它时只存不换，等主人点头再 Use；没人用时直接换到新的一版。
// 图片字段可以是 files 的键，或这个角色已有图片的 sha256。
func (s *Service) Add(ctx context.Context, id string, pack []byte, files map[string][]byte, src *Source) (int64, error) {
	return s.save(ctx, id, false, pack, files, src)
}

func (s *Service) save(ctx context.Context, id string, create bool, raw []byte, files map[string][]byte, src *Source) (int64, error) {
	p, err := parsePack(raw)
	if err != nil {
		return 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !create {
		if c, err := s.Get(ctx, id); err != nil {
			return 0, err
		} else if c.DeletedAt != nil {
			return 0, ErrNotFound
		}
	}
	still, write, err := s.collect(id, p, files)
	if err != nil {
		return 0, err
	}
	source, err := s.keepSource(id, src, files, write)
	if err != nil {
		return 0, err
	}
	if err := s.writeFiles(id, write); err != nil {
		return 0, err
	}
	body, err := json.Marshal(p)
	if err != nil {
		return 0, err
	}
	now, version := s.now().UnixMilli(), int64(1)
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		if create {
			if err := q.InsertCharacter(ctx, db.InsertCharacterParams{ID: id, Now: now}); err != nil {
				return err
			}
		} else {
			last, err := q.LastCharacterVersion(ctx, id)
			if err != nil {
				return err
			}
			version = last + 1
		}
		if err := q.InsertCharacterVersion(ctx, db.InsertCharacterVersionParams{CharacterID: id, Version: version, Pack: string(body), Source: source, CreatedAt: now}); err != nil {
			return err
		}
		worn, err := q.ListBotsWearing(ctx, id)
		if err != nil || len(worn) > 0 {
			return err
		}
		_, err = use(ctx, q, id, version, still, now)
		return err
	})
	return version, err
}

// keepSource 把来历里的原图加进要写的文件，返回存库的 JSON。
func (s *Service) keepSource(id string, src *Source, files, write map[string][]byte) (*string, error) {
	if src == nil {
		return nil, nil
	}
	out := Source{Spec: src.Spec, Layers: make(map[string]string, len(src.Layers))}
	for n, name := range src.Layers {
		data, ok := files[name]
		if !ok {
			if _, err := s.File(id, name); err != nil {
				return nil, invalid("layer %q was not provided", n)
			}
			out.Layers[n] = name
			continue
		}
		sum := sha256.Sum256(data)
		sha := hex.EncodeToString(sum[:])
		write[sha], out.Layers[n] = data, sha
	}
	b, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	text := string(b)
	return &text, nil
}

// PackOf 返回一版的角色包。
func (s *Service) PackOf(ctx context.Context, id string, version int64) (Pack, error) {
	v, err := s.version(ctx, id, version)
	return v.Pack, err
}

// Source 返回一版的来历；手工放进来的没有，返回 nil。
func (s *Service) Source(ctx context.Context, id string, version int64) (*Source, error) {
	v, err := s.version(ctx, id, version)
	if err != nil {
		return nil, err
	}
	return v.Source, nil
}

// Use 换回（或换到）某一版，正在用它的 Bot 一起换。
func (s *Service) Use(ctx context.Context, id string, version int64) (Character, error) {
	v, err := s.version(ctx, id, version)
	if err != nil {
		return Character{}, err
	}
	still, err := s.still(id, v.Pack)
	if err != nil {
		return Character{}, err
	}
	var bots []string
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		bots, err = use(ctx, q, id, version, still, s.now().UnixMilli())
		return err
	})
	if err != nil {
		return Character{}, err
	}
	s.notify(bots)
	return s.Get(ctx, id)
}

// use 把角色切到 version，返回用着它的 Bot。
func use(ctx context.Context, q *db.Queries, id string, version int64, still string, now int64) ([]string, error) {
	n, err := q.UseCharacterVersion(ctx, db.UseCharacterVersionParams{ID: id, Version: version, Now: now})
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, ErrNotFound
	}
	if err := q.SetWornStill(ctx, db.SetWornStillParams{CharacterID: id, Still: still, Now: now}); err != nil {
		return nil, err
	}
	return q.ListBotsWearing(ctx, id)
}

// Get 返回角色（含「最近删除」里的）。
func (s *Service) Get(ctx context.Context, id string) (Character, error) {
	row, err := s.st.Q.GetCharacter(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Character{}, ErrNotFound
	}
	if err != nil {
		return Character{}, err
	}
	return s.fill(ctx, row.Character, row.Pack)
}

// List 按创建顺序列出角色；deleted 为真时只列「最近删除」里的。
func (s *Service) List(ctx context.Context, deleted bool) ([]Character, error) {
	rows, err := s.st.Q.ListCharacters(ctx, deleted)
	if err != nil {
		return nil, err
	}
	out := make([]Character, 0, len(rows))
	for _, r := range rows {
		c, err := s.fill(ctx, r.Character, r.Pack)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

func (s *Service) fill(ctx context.Context, row db.Character, pack string) (Character, error) {
	c := Character{Character: row}
	if err := json.Unmarshal([]byte(pack), &c.Pack); err != nil {
		return Character{}, err
	}
	var err error
	if c.Wearers, err = s.st.Q.ListBotsWearing(ctx, row.ID); err != nil {
		return c, err
	}
	cost, err := s.st.Q.CharacterCost(ctx, row.ID)
	if cost.Images+cost.Unknown > 0 {
		c.Cost = &Cost{cost.CostUsd, cost.Images, cost.Unpriced, cost.Unknown}
	}
	return c, err
}

// Versions 从新到旧列出角色的每一版。
func (s *Service) Versions(ctx context.Context, id string) ([]Version, error) {
	rows, err := s.st.Q.ListCharacterVersions(ctx, id)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, ErrNotFound
	}
	out := make([]Version, len(rows))
	for i, r := range rows {
		out[i] = Version{Version: r.Version, CreatedAt: r.CreatedAt}
		if err := json.Unmarshal([]byte(r.Pack), &out[i].Pack); err != nil {
			return nil, err
		}
		if r.Source == nil {
			continue
		}
		if err := json.Unmarshal([]byte(*r.Source), &out[i].Source); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Service) version(ctx context.Context, id string, version int64) (Version, error) {
	all, err := s.Versions(ctx, id)
	if err != nil {
		return Version{}, err
	}
	for _, v := range all {
		if v.Version == version {
			return v, nil
		}
	}
	return Version{}, ErrNotFound
}

// Delete 移到「最近删除」；用着它的 Bot 换成默认头像。已在其中时不变。
func (s *Service) Delete(ctx context.Context, id string) (Character, error) {
	now := s.now().UnixMilli()
	var bots []string
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		var err error
		if bots, err = q.ListBotsWearing(ctx, id); err != nil {
			return err
		}
		worn, err := json.Marshal(bots)
		if err != nil {
			return err
		}
		n, err := q.TrashCharacter(ctx, db.TrashCharacterParams{ID: id, WornBy: string(worn), Now: now})
		if err != nil || n == 0 {
			return err
		}
		return q.TakeOffCharacter(ctx, db.TakeOffCharacterParams{CharacterID: id, Now: now})
	})
	if err != nil {
		return Character{}, err
	}
	s.notify(bots)
	return s.Get(ctx, id)
}

// Restore 从「最近删除」恢复；删除时用着它、之后没有另选头像的 Bot 会重新用上。
func (s *Service) Restore(ctx context.Context, id string) (Character, error) {
	c, err := s.Get(ctx, id)
	if err != nil {
		return Character{}, err
	}
	still, err := s.still(id, c.Pack)
	if err != nil {
		return Character{}, err
	}
	var had, bots []string
	if err := json.Unmarshal([]byte(c.WornBy), &had); err != nil {
		return Character{}, err
	}
	now := s.now().UnixMilli()
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		n, err := q.UntrashCharacter(ctx, db.UntrashCharacterParams{ID: id, Now: now})
		if err != nil || n == 0 {
			return err
		}
		for _, b := range had {
			n, err := q.PutCharacterBackOn(ctx, db.PutCharacterBackOnParams{ID: b, CharacterID: id, Still: still, Now: now})
			if err != nil {
				return err
			}
			if n > 0 {
				bots = append(bots, b)
			}
		}
		return nil
	})
	if err != nil {
		return Character{}, err
	}
	s.notify(bots)
	return s.Get(ctx, id)
}

func (s *Service) notify(bots []string) {
	if s.worn == nil {
		return
	}
	for _, b := range bots {
		s.worn(b)
	}
}

// Still 返回能换上的角色的静态头像（data URL）；不存在或已删除 → ErrNotFound。
func (s *Service) Still(ctx context.Context, id string) (string, error) {
	c, err := s.Get(ctx, id)
	if err != nil {
		return "", err
	}
	if c.DeletedAt != nil {
		return "", ErrNotFound
	}
	return s.still(id, c.Pack)
}

func (s *Service) still(id string, p Pack) (string, error) {
	data, err := s.File(id, p.Avatar.Head)
	if err != nil {
		return "", err
	}
	return dataURL(data), nil
}

func dataURL(data []byte) string {
	return "data:" + http.DetectContentType(data) + ";base64," + base64.StdEncoding.EncodeToString(data)
}

var shaRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// File 读出角色的一张图片。
func (s *Service) File(id, sha string) ([]byte, error) {
	if !idRe.MatchString(id) || !shaRe.MatchString(sha) {
		return nil, ErrNotFound
	}
	data, err := os.ReadFile(filepath.Join(s.dir, id, sha))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	return data, err
}

// collect 检查包里用到的每张图片，把字段换成 sha256，返回静态头像和要新写的文件。
func (s *Service) collect(id string, p *Pack, files map[string][]byte) (still string, write map[string][]byte, err error) {
	write = map[string][]byte{}
	seen := map[string]bool{}
	portraits := map[string]image.Image{}
	total, pixels := 0, 0
	err = p.images(func(name string) (string, error) {
		data, fresh := files[name]
		if !fresh {
			if data, err = s.File(id, name); err != nil {
				return "", invalid("image %q was not provided", name)
			}
		}
		sum := sha256.Sum256(data)
		sha := hex.EncodeToString(sum[:])
		portrait := name == p.Avatar.Head || name == p.Avatar.Small
		if seen[sha] && (!portrait || portraits[sha] != nil) {
			return sha, nil
		}
		im, err := checkImage(name, data)
		if err != nil {
			return "", err
		}
		if portrait {
			portraits[sha] = im
		}
		if seen[sha] {
			return sha, nil
		}
		seen[sha] = true
		total += len(data)
		pixels += im.Bounds().Dx() * im.Bounds().Dy()
		if pixels > maxPixels {
			return "", invalid("the images add up to more than %d pixels", maxPixels)
		}
		if fresh {
			write[sha] = data
		}
		return sha, nil
	})
	if err != nil {
		return "", nil, err
	}
	if total > MaxPackBytes {
		return "", nil, invalid("the images add up to %d bytes; at most %d", total, MaxPackBytes)
	}
	if err := checkPortrait("avatar.head", portraits[p.Avatar.Head]); err != nil {
		return "", nil, err
	}
	if p.Avatar.Small != "" {
		if err := checkPortrait("avatar.small", portraits[p.Avatar.Small]); err != nil {
			return "", nil, err
		}
	}
	head := write[p.Avatar.Head]
	if head == nil {
		if head, err = s.File(id, p.Avatar.Head); err != nil {
			return "", nil, err
		}
	}
	if len(head) > maxStillBytes {
		return "", nil, invalid("avatar.head exceeds %d bytes", maxStillBytes)
	}
	return dataURL(head), write, nil
}

func (s *Service) writeFiles(id string, files map[string][]byte) error {
	dir := filepath.Join(s.dir, id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for sha, data := range files {
		if err := WriteFile(filepath.Join(dir, sha), data); err != nil {
			return err
		}
	}
	return nil
}

// WriteFile 先写同目录的临时文件再改名（0600）：中途退出不会留下半张同名的图。
// 临时文件每次各用各的：文件名是内容哈希，两张一样的图可能同时写同一个 path。
func WriteFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

// Run 定时永久删除过期的角色，直到 ctx 取消。
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(gcInterval)
	defer t.Stop()
	for {
		s.GC(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// GC 永久删除在「最近删除」里过期的角色，并清掉没有对应角色的目录。
func (s *Service) GC(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	before := s.now().Add(-KeepDeleted).UnixMilli()
	expired, err := s.st.Q.ListExpiredCharacters(ctx, before)
	if err != nil {
		slog.Warn("characters: 列出过期角色失败", "err", err)
		return
	}
	for _, id := range expired {
		// 条件在语句里重查：列出之后被恢复的不删
		if _, err := s.st.Q.PurgeCharacter(ctx, db.PurgeCharacterParams{ID: id, Before: before}); err != nil {
			slog.Warn("characters: 永久删除角色失败", "id", id, "err", err)
		}
	}
	dirs, err := os.ReadDir(s.dir)
	if err != nil {
		slog.Warn("characters: 读取角色目录失败", "err", err)
		return
	}
	for _, d := range dirs {
		fi, err := d.Info()
		if err != nil || !idRe.MatchString(d.Name()) || fi.ModTime().After(s.now().Add(-orphanGrace)) {
			continue
		}
		if _, err := s.st.Q.GetCharacter(ctx, d.Name()); !errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(s.dir, d.Name())); err != nil {
			slog.Warn("characters: 删除角色图片失败", "id", d.Name(), "err", err)
		}
	}
}
