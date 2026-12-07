package composer

// habits.go：习惯学习（由 threads 的条目持久化钩子异步、批量喂入）、计分与淘汰、候选、展示与反馈结算、过期与清空。

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

const (
	// MaxHabitsPerScope 是每个 scope 保留的习惯条数（按基础分保留最高的）。
	MaxHabitsPerScope = 200
	// MaxSuggestions 是一次给 Web 的习惯候选条数（供小条与本地前缀补全）。
	MaxSuggestions = 20
	// MinHabitCount：同一句话（按归一化键）至少出现这么多次才作为习惯给出；只出现过一两次的多是一次性的任务说明，
	// 照样记录计数，只是不给出。
	MinHabitCount = 3
	// MaxShown 是一次登记展示 / 反馈的候选条数上限；单条最长 maxShownBytes 字节。
	MaxShown      = 24
	maxShownBytes = 2000
	// HabitTTL：这么久没再出现的习惯硬过期。
	HabitTTL = 90 * 24 * time.Hour
	// halfLife 是基础分里时间衰减的半衰期。
	halfLife = 21 * 24 * time.Hour
	// acceptSimilarity：展示过的候选与主人接受 / 发出的文字相似度达到它即算「接受」。
	acceptSimilarity = 0.85
	// retireIgnores：被忽略这么多次、从没被接受过的习惯不再给出。
	retireIgnores = 4
	// learnFresh：只学消息时间在这么久之内的 user 消息。fork、换 orb 等重放进新线程的旧转录带着原来的时间，不重复计数。
	learnFresh = 10 * time.Minute
	// queueSize / batchMax：学习队列容量与一批最多处理的入队次数。队列满时丢弃（学习是尽力而为，不能阻塞入库）。
	queueSize = 1024
	batchMax  = 64
)

// learnItem 是一次入队：一个线程一批入库的 user 消息。
type learnItem struct {
	threadID string
	msgs     []threads.UserMessage
}

// Learner 返回接到 threads.Service.AddObserver 的接收方：只实现 threads.MessageObserver，其余回调为空。
func (s *Service) Learner() threads.Observer { return learner{s} }

type learner struct{ s *Service }

func (learner) StateChanged(threads.StateEvent)   {}
func (learner) InputRequested(threads.InputEvent) {}
func (learner) InputResolved(string, string)      {}
func (learner) Seen(string)                       {}
func (learner) TurnEnded(threads.TurnEvent)       {}
func (learner) EntriesAppended(string)            {}

// UserMessagesAppended 实现 threads.MessageObserver：在持有线程锁时调用，只入队；队列满时丢弃。
func (l learner) UserMessagesAppended(threadID string, msgs []threads.UserMessage) {
	if !l.s.learning() {
		return // 学习开关以入队时为准：关着时不入队，随后打开也不补学
	}
	select {
	case l.s.queue <- learnItem{threadID: threadID, msgs: msgs}:
	default:
		slog.Warn("composer: 学习队列已满，丢弃一批消息", "thread", threadID, "messages", len(msgs))
	}
}

// Run 消费学习队列，并定期删除 HabitTTL 内没再出现的习惯；ctx 取消时返回。
func (s *Service) Run(ctx context.Context) {
	s.prune(ctx)
	tick := time.NewTicker(s.cfg.PruneInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			s.prune(ctx)
		case it := <-s.queue:
			batch := []learnItem{it}
		drain:
			for len(batch) < batchMax {
				select {
				case it := <-s.queue:
					batch = append(batch, it)
				default:
					break drain
				}
			}
			logErr("composer: 习惯学习失败", s.learn(ctx, batch))
		}
	}
}

// prune 删除过期的习惯。
func (s *Service) prune(ctx context.Context) {
	_, err := s.st.Q.DeleteComposerHabitsSeenBefore(ctx, s.now()-HabitTTL.Milliseconds())
	logErr("composer: 删除过期习惯失败", err)
}

// learnOp 是一批里的一条主人消息：先结算该 scope 上一次展示，再（可学时）计入习惯。
type learnOp struct {
	scope string
	sent  string // 结算用的发出文字（去掉引用前缀、空白折叠）
	learn string // 要学的原文；空 = 不学
	seen  int64
}

// learn 处理一批入队的消息（学习开关已在入队时判断，这里不再读：入队后关掉学习，已入队的照学）。只看主人亲手发的
// （不是控制面代发）、消息时间新鲜的；每条先结算该 scope 待结算的展示，再按 Learnable 与已知密钥判定是否计入。
// 最后修剪本批涉及的 scope。
func (s *Service) learn(ctx context.Context, batch []learnItem) error {
	now := s.now()
	scopes := map[string]string{} // threadID → scope（"" = 不学）
	var ops []learnOp
	for _, it := range batch {
		scope, seen := scopes[it.threadID]
		if !seen {
			sc, ok, err := s.ScopeOf(ctx, it.threadID)
			if err != nil && !errors.Is(err, ErrThreadNotFound) {
				return err
			}
			if ok {
				scope = sc
			}
			scopes[it.threadID] = scope
		}
		if scope == "" {
			continue
		}
		for _, m := range it.msgs {
			if transcript.IsAutomatedUserText(m.Text) || m.TS < now-learnFresh.Milliseconds() {
				continue
			}
			op := learnOp{scope: scope, sent: strings.Join(strings.Fields(stripReply(m.Text)), " "), seen: m.TS}
			if text, ok := Learnable(m.Text, m.Images); ok && !s.hasSecret(ctx, m.Text) {
				op.learn = text
			}
			ops = append(ops, op)
		}
	}
	if len(ops) == 0 {
		return nil
	}
	return s.st.Tx(ctx, func(q *db.Queries) error {
		touched := map[string]bool{}
		for _, op := range ops {
			if err := settlePending(ctx, q, op.scope, op.sent); err != nil {
				return err
			}
			if op.learn == "" {
				continue
			}
			if err := q.UpsertComposerHabit(ctx, db.UpsertComposerHabitParams{
				Scope: op.scope, Key: Key(op.learn), Text: op.learn, SeenAt: op.seen,
			}); err != nil {
				return err
			}
			touched[op.scope] = true
		}
		for scope := range touched {
			if err := trimScope(ctx, q, scope, now); err != nil {
				return err
			}
		}
		return nil
	})
}

// hasSecret 报告文字是否命中已知密钥集合或密钥形态（命中的不入库）。
func (s *Service) hasSecret(ctx context.Context, text string) bool {
	if s.cfg.Redact == nil {
		return false
	}
	_, n := s.cfg.Redact(ctx, text)
	return n > 0
}

// baseScore 是习惯的基础分：count × (0.35 + 0.5^(Δt / 21 天))，Δt 为距最近一次出现的时长。
func baseScore(h db.ComposerHabit, now int64) float64 {
	dt := max(0, now-h.LastSeenAt)
	return float64(h.Count) * (0.35 + math.Pow(0.5, float64(dt)/float64(halfLife.Milliseconds())))
}

// rankScore 是候选排序分：基础分 + taps × 1.5 − min(ignores, 4) × 0.6。
func rankScore(h db.ComposerHabit, now int64) float64 {
	return baseScore(h, now) + float64(h.Taps)*1.5 - float64(min(h.Ignores, retireIgnores))*0.6
}

// retired 报告习惯是否已淘汰：被忽略 ≥ retireIgnores 次且从没被接受。
func retired(h db.ComposerHabit) bool { return h.Ignores >= retireIgnores && h.Taps == 0 }

// trimScope 把 scope 的习惯修剪到 MaxHabitsPerScope 条：按基础分保留最高的（同分时保留最近出现的）。
func trimScope(ctx context.Context, q *db.Queries, scope string, now int64) error {
	all, err := q.ListComposerHabits(ctx, scope)
	if err != nil || len(all) <= MaxHabitsPerScope {
		return err
	}
	sortHabits(all, func(h db.ComposerHabit) float64 { return baseScore(h, now) })
	drop := make([]string, 0, len(all)-MaxHabitsPerScope)
	for _, h := range all[MaxHabitsPerScope:] {
		drop = append(drop, h.Key)
	}
	_, err = q.DeleteComposerHabits(ctx, db.DeleteComposerHabitsParams{Scope: scope, Keys: drop})
	return err
}

// sortHabits 按 score 从高到低排序；同分时最近出现的在前，再按键。
func sortHabits(hs []db.ComposerHabit, score func(db.ComposerHabit) float64) {
	slices.SortStableFunc(hs, func(a, b db.ComposerHabit) int {
		sa, sb := score(a), score(b)
		switch {
		case sa > sb:
			return -1
		case sa < sb:
			return 1
		case a.LastSeenAt != b.LastSeenAt:
			return int(b.LastSeenAt - a.LastSeenAt)
		}
		return strings.Compare(a.Key, b.Key)
	})
}

// ---------- 候选、展示与反馈 ----------

// Habit 是一条习惯候选。
type Habit struct {
	Text  string
	Score float64
}

// Suggestions 是给输入框的候选：常用语（开关开时，按位置）与线程所在 scope 的习惯候选。
type Suggestions struct {
	// Scope 为空表示这个线程不学习惯（或没给线程）：没有习惯候选。
	Scope   string
	Phrases []string
	Habits  []Habit
}

// Suggestions 返回 threadID（空 = 首页新建输入框，只给常用语）的候选。习惯候选：学习开着、线程有 scope 时，
// 去掉出现不到 MinHabitCount 次的、已淘汰的与跟常用语同键的，按 rankScore 排序取前 MaxSuggestions 条。
// 线程不存在 → ErrThreadNotFound。
func (s *Service) Suggestions(ctx context.Context, threadID string) (Suggestions, error) {
	var out Suggestions
	set, err := s.Settings(ctx)
	if err != nil {
		return out, err
	}
	if threadID != "" {
		sc, ok, err := s.ScopeOf(ctx, threadID)
		if err != nil {
			return out, err
		}
		if ok {
			out.Scope = sc
		}
	}
	out.Phrases = []string{}
	out.Habits = []Habit{}
	phraseKeys := map[string]bool{}
	if set.Phrases {
		ps, err := s.Phrases(ctx)
		if err != nil {
			return out, err
		}
		for _, p := range ps {
			out.Phrases = append(out.Phrases, p.Text)
			phraseKeys[p.Key] = true
		}
	}
	if out.Scope == "" || !set.Learning {
		return out, nil
	}
	all, err := s.st.Q.ListComposerHabits(ctx, out.Scope)
	if err != nil {
		return out, err
	}
	now := s.now()
	all = slices.DeleteFunc(all, func(h db.ComposerHabit) bool {
		return h.Count < MinHabitCount || retired(h) || phraseKeys[h.Key]
	})
	sortHabits(all, func(h db.ComposerHabit) float64 { return rankScore(h, now) })
	for _, h := range all[:min(len(all), MaxSuggestions)] {
		out.Habits = append(out.Habits, Habit{Text: h.Text, Score: math.Round(rankScore(h, now)*1000) / 1000})
	}
	return out, nil
}

// cleanShown 校验并去重展示的候选（按归一化键，保留首次出现的原文）。
func cleanShown(shown []string) ([]string, error) {
	if len(shown) > MaxShown {
		return nil, invalid("shown 最多 %d 条", MaxShown)
	}
	out := make([]string, 0, len(shown))
	seen := map[string]bool{}
	for _, t := range shown {
		if len(t) > maxShownBytes {
			return nil, invalid("shown 的每条最长 %d 字节", maxShownBytes)
		}
		k := Key(t)
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, t)
	}
	return out, nil
}

// Shown 登记 Web 在 threadID 的输入框里展示了哪些候选（替换该 scope 上一次的待结算展示），并给其中的习惯记一次展示。
// 主人随后接受某个候选时 Web 调 Feedback；直接打字发送时由学习结算。学习关着、线程不学或 shown 为空时什么也不做。
func (s *Service) Shown(ctx context.Context, threadID string, shown []string) error {
	shown, err := cleanShown(shown)
	if err != nil {
		return err
	}
	scope, ok, err := s.learningScope(ctx, threadID)
	if err != nil || !ok || len(shown) == 0 {
		return err
	}
	raw, _ := json.Marshal(shown)
	return s.st.Tx(ctx, func(q *db.Queries) error {
		if err := q.UpsertComposerPending(ctx, db.UpsertComposerPendingParams{Scope: scope, Shown: string(raw), CreatedAt: s.now()}); err != nil {
			return err
		}
		_, err := q.AddComposerHabitStats(ctx, db.AddComposerHabitStatsParams{Shown: 1, Scope: scope, Keys: keysOf(shown)})
		return err
	})
}

// Feedback 结算一次「主人接受了某个候选」：shown 里与 accepted 相似度 ≥ 0.85 的第一条 taps + 1，其余 ignores + 1；
// 同时丢弃该 scope 的待结算展示（这次展示已结算，随后发出这条消息时不再重复结算）。学习关着或线程不学时什么也不做。
func (s *Service) Feedback(ctx context.Context, threadID, accepted string, shown []string) error {
	shown, err := cleanShown(shown)
	if err != nil {
		return err
	}
	if strings.TrimSpace(accepted) == "" || len(accepted) > maxShownBytes {
		return invalid("accepted 须为 1..%d 字节的非空文字", maxShownBytes)
	}
	scope, ok, err := s.learningScope(ctx, threadID)
	if err != nil || !ok {
		return err
	}
	return s.st.Tx(ctx, func(q *db.Queries) error {
		if _, err := q.TakeComposerPending(ctx, scope); err != nil && !isNoRows(err) {
			return err
		}
		return settle(ctx, q, scope, accepted, shown)
	})
}

// learningScope 返回线程的 scope；学习关着或线程不学时 ok 为假。
func (s *Service) learningScope(ctx context.Context, threadID string) (string, bool, error) {
	set, err := s.Settings(ctx)
	if err != nil || !set.Learning {
		return "", false, err
	}
	return s.ScopeOf(ctx, threadID)
}

// settlePending 取出 scope 的待结算展示，按主人发出的文字结算；没有待结算的展示时什么也不做。
func settlePending(ctx context.Context, q *db.Queries, scope, sent string) error {
	p, err := q.TakeComposerPending(ctx, scope)
	if isNoRows(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var shown []string
	if json.Unmarshal([]byte(p.Shown), &shown) != nil {
		return nil
	}
	return settle(ctx, q, scope, sent, shown)
}

// settle 给 shown 里与 accepted 相似度 ≥ 0.85 的第一条记一次接受，其余记一次忽略（只影响该 scope 里存在的习惯）。
func settle(ctx context.Context, q *db.Queries, scope, accepted string, shown []string) error {
	ka := Key(accepted)
	tap := ""
	var ignored []string
	seen := map[string]bool{}
	for _, t := range shown {
		k := Key(t)
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		if tap == "" && keySimilarity(ka, k) >= acceptSimilarity {
			tap = k
			continue
		}
		ignored = append(ignored, k)
	}
	if tap != "" {
		if _, err := q.AddComposerHabitStats(ctx, db.AddComposerHabitStatsParams{Taps: 1, Scope: scope, Keys: []string{tap}}); err != nil {
			return err
		}
	}
	if len(ignored) > 0 {
		if _, err := q.AddComposerHabitStats(ctx, db.AddComposerHabitStatsParams{Ignores: 1, Scope: scope, Keys: ignored}); err != nil {
			return err
		}
	}
	return nil
}

func keysOf(texts []string) []string {
	out := make([]string, 0, len(texts))
	for _, t := range texts {
		if k := Key(t); k != "" {
			out = append(out, k)
		}
	}
	return out
}

// ---------- 清空 ----------

// ClearHabits 清空全部学习记录（习惯与待结算展示）。
func (s *Service) ClearHabits(ctx context.Context) error {
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		if _, err := q.ClearComposerHabits(ctx); err != nil {
			return err
		}
		_, err := q.ClearComposerPending(ctx)
		return err
	})
	if err != nil {
		return err
	}
	s.changed()
	return nil
}

// ForgetProject 删除项目 projectID 的习惯（项目删除后调用；失败只记日志）。
func (s *Service) ForgetProject(ctx context.Context, projectID string) {
	_, err := s.st.Q.DeleteComposerHabitsByScopePrefix(ctx, ProjectScope(projectID))
	logErr("composer: 删除项目的习惯失败", err, "project", projectID)
}
