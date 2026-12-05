// Package composer 是 M47 的输入框常用语与习惯学习（docs/plan-m47.md「A. 常用语与习惯」）。
//
// 常用语是主人手动维护的账号级短句；习惯是控制面在持久化线程条目时，从主人亲手发的短消息里增量学到的短句，按 scope
// 分组（Bot 对话 `bot:<id>`；工作线程与 Space `project:<id>`，没有项目为 `owner`）。习惯只在控制面与 Web 之间流动，
// 不进模型提示词；只用于输入框的排序、补位与本地前缀补全。
package composer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// MaxPhrases 是常用语条数上限。
const MaxPhrases = 50

var (
	// ErrNotFound：常用语不存在。
	ErrNotFound = errors.New("常用语不存在")
	// ErrDuplicate：已有归一化键相同的常用语（忽略大小写、空白与首尾标点）。
	ErrDuplicate = errors.New("已有相同的常用语")
	// ErrTooMany：常用语已到上限。
	ErrTooMany = fmt.Errorf("常用语最多 %d 条", MaxPhrases)
	// ErrNoOwner：尚未初始化所有者，设置无处可写。
	ErrNoOwner = errors.New("尚未初始化所有者")
	// ErrThreadNotFound：按线程算 scope 时线程不存在。
	ErrThreadNotFound = errors.New("线程不存在")
)

// InvalidError 是请求参数不合法（映射为 400 invalid_request）。
type InvalidError struct{ Msg string }

func (e *InvalidError) Error() string { return e.Msg }

func invalid(format string, a ...any) error { return &InvalidError{Msg: fmt.Sprintf(format, a...)} }

// Config 是服务的依赖。
type Config struct {
	Store *store.Store
	// Now 缺省 time.Now。
	Now func() time.Time
	// Redact 是已知密钥集合的脱敏（分享的密钥扫描规则 + 密钥库与 SSH 密码的值）：返回的命中数 > 0 的消息不入库。
	// nil = 不判定（只用于测试）。
	Redact func(ctx context.Context, text string) (string, int)
	// Changed 在常用语、设置或习惯整体清空后调用（广播 composer.changed）；nil = 不通知。
	Changed func()
	// PruneInterval 是 Run 里删除 90 天未出现的习惯的周期；0 = 1 小时。
	PruneInterval time.Duration
}

// Service 是常用语与习惯服务。
type Service struct {
	cfg   Config
	st    *store.Store
	queue chan learnItem
	// set 是开关的内存副本（New 时从库加载，PutSettings 成功后更新）：学习钩子入队时据此判断，开关以消息入队时为准。
	set atomic.Pointer[Settings]
	// setMu 串行化 PutSettings 的「写库 + 发布 set」：否则并发的开 / 关可能按「开写库→关写库并发布→开发布」交错，
	// 库里是关、内存里是开，学习钩子照样收集。
	setMu sync.Mutex
	// afterSettingsWrite 仅测试用：写库成功、发布之前调用。
	afterSettingsWrite func()
}

// New 构造服务并加载开关；习惯学习要等 Run 起来才会落库（之前到达的消息在队列里等待）。
func New(cfg Config) *Service {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.PruneInterval <= 0 {
		cfg.PruneInterval = time.Hour
	}
	s := &Service{cfg: cfg, st: cfg.Store, queue: make(chan learnItem, queueSize)}
	v, err := s.Settings(context.Background())
	if err != nil {
		logErr("composer: 读取输入设置失败，按缺省（都开）", err)
		v = Settings{Learning: true, Phrases: true}
	}
	s.set.Store(&v)
	return s
}

// learning 报告内存里的「从我发的消息里学习」开关。
func (s *Service) learning() bool { return s.set.Load().Learning }

func (s *Service) now() int64 { return s.cfg.Now().UnixMilli() }

func (s *Service) changed() {
	if s.cfg.Changed != nil {
		s.cfg.Changed()
	}
}

// ---------- 设置 ----------

// Settings 是主人级的输入设置。
type Settings struct {
	// Learning：从主人发的消息里学习习惯（关掉后不再写入，也不再给出习惯候选；已有的保留到清空或过期）。
	Learning bool
	// Phrases：在输入框里显示常用语。
	Phrases bool
}

// Settings 读取设置；尚未初始化所有者时为缺省值（都开）。
func (s *Service) Settings(ctx context.Context) (Settings, error) {
	return settingsOf(ctx, s.st.Q)
}

func settingsOf(ctx context.Context, q *db.Queries) (Settings, error) {
	r, err := q.GetOwnerComposerSettings(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return Settings{Learning: true, Phrases: true}, nil
	}
	if err != nil {
		return Settings{}, err
	}
	return Settings{Learning: r.ComposerLearning == 1, Phrases: r.ComposerPhrasesEnabled == 1}, nil
}

// PutSettings 整体替换设置；尚未初始化所有者 → ErrNoOwner。
func (s *Service) PutSettings(ctx context.Context, v Settings) error {
	s.setMu.Lock()
	defer s.setMu.Unlock()
	n, err := s.st.Q.SetOwnerComposerSettings(ctx, db.SetOwnerComposerSettingsParams{
		ComposerLearning: boolInt(v.Learning), ComposerPhrasesEnabled: boolInt(v.Phrases),
	})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNoOwner
	}
	if s.afterSettingsWrite != nil {
		s.afterSettingsWrite()
	}
	s.set.Store(&v)
	s.changed()
	return nil
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// ---------- 常用语 ----------

// cleanPhrase 校验常用语：去首尾空白后 1..MaxTextRunes 个字符、不含换行以外的控制字符、归一化键非空。返回原文与键。
func cleanPhrase(text string) (string, string, error) {
	t := strings.TrimSpace(text)
	if t == "" {
		return "", "", invalid("常用语不能为空")
	}
	if n := utf8.RuneCountInString(t); n > MaxTextRunes {
		return "", "", invalid("常用语最长 %d 个字符（现为 %d）", MaxTextRunes, n)
	}
	if strings.ContainsFunc(t, func(r rune) bool { return unicode.IsControl(r) && r != '\n' }) {
		return "", "", invalid("常用语不能含控制字符")
	}
	k := Key(t)
	if k == "" {
		return "", "", invalid("常用语不能只有标点")
	}
	return t, k, nil
}

// Phrases 列出常用语（按位置）。
func (s *Service) Phrases(ctx context.Context) ([]db.ComposerPhrase, error) {
	return s.st.Q.ListComposerPhrases(ctx)
}

// CreatePhrase 在末尾追加一条常用语。已满 → ErrTooMany；与已有的重复 → ErrDuplicate。
func (s *Service) CreatePhrase(ctx context.Context, text string) (db.ComposerPhrase, error) {
	t, k, err := cleanPhrase(text)
	if err != nil {
		return db.ComposerPhrase{}, err
	}
	var out db.ComposerPhrase
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		n, err := q.CountComposerPhrases(ctx)
		if err != nil {
			return err
		}
		if n >= MaxPhrases {
			return ErrTooMany
		}
		if err := checkPhraseKey(ctx, q, k, ""); err != nil {
			return err
		}
		out, err = q.InsertComposerPhrase(ctx, db.InsertComposerPhraseParams{ID: ids.New("phr"), Text: t, Key: k, Now: s.now()})
		return uniqueAsDuplicate(err)
	})
	if err != nil {
		return db.ComposerPhrase{}, err
	}
	s.changed()
	return out, nil
}

// UpdatePhrase 改写一条常用语的文字（位置不变）。
func (s *Service) UpdatePhrase(ctx context.Context, id, text string) (db.ComposerPhrase, error) {
	t, k, err := cleanPhrase(text)
	if err != nil {
		return db.ComposerPhrase{}, err
	}
	var out db.ComposerPhrase
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		if err := checkPhraseKey(ctx, q, k, id); err != nil {
			return err
		}
		n, err := q.UpdateComposerPhraseText(ctx, db.UpdateComposerPhraseTextParams{Text: t, Key: k, UpdatedAt: s.now(), ID: id})
		if err = uniqueAsDuplicate(err); err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		out, err = q.GetComposerPhrase(ctx, id)
		return err
	})
	if err != nil {
		return db.ComposerPhrase{}, err
	}
	s.changed()
	return out, nil
}

// checkPhraseKey 在键已被 self 以外的常用语占用时返回 ErrDuplicate。
func checkPhraseKey(ctx context.Context, q *db.Queries, key, self string) error {
	p, err := q.GetComposerPhraseByKey(ctx, key)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return err
	case p.ID != self:
		return ErrDuplicate
	}
	return nil
}

func uniqueAsDuplicate(err error) error {
	if err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed") {
		return ErrDuplicate
	}
	return err
}

// DeletePhrase 删除一条常用语（其余的位置不动，排序只看相对先后）。
func (s *Service) DeletePhrase(ctx context.Context, id string) error {
	n, err := s.st.Q.DeleteComposerPhrase(ctx, id)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	s.changed()
	return nil
}

// ReorderPhrases 按 ids 的顺序整体重排：ids 必须恰好是全部常用语的 id（不缺、不多、不重复），否则 InvalidError。
func (s *Service) ReorderPhrases(ctx context.Context, order []string) ([]db.ComposerPhrase, error) {
	var out []db.ComposerPhrase
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		all, err := q.ListComposerPhrases(ctx)
		if err != nil {
			return err
		}
		if len(order) != len(all) {
			return invalid("ids 须给出全部 %d 条常用语的 id（现为 %d 个）", len(all), len(order))
		}
		known := make(map[string]bool, len(all))
		for _, p := range all {
			known[p.ID] = true
		}
		seen := make(map[string]bool, len(order))
		for _, id := range order {
			if !known[id] {
				return invalid("ids 里的 %s 不是一条常用语", id)
			}
			if seen[id] {
				return invalid("ids 里的 %s 重复", id)
			}
			seen[id] = true
		}
		now := s.now()
		for i, id := range order {
			if _, err := q.SetComposerPhrasePosition(ctx, db.SetComposerPhrasePositionParams{Position: int64(i), UpdatedAt: now, ID: id}); err != nil {
				return err
			}
		}
		out, err = q.ListComposerPhrases(ctx)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.changed()
	return out, nil
}

// logErr 记一条后台失败（学习与修剪不向调用方报错）。
func logErr(msg string, err error, args ...any) {
	if err != nil && !errors.Is(err, context.Canceled) {
		slog.Warn(msg, append(args, "err", err)...)
	}
}

func isNoRows(err error) bool { return errors.Is(err, sql.ErrNoRows) }
