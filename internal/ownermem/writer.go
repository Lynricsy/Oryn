package ownermem

// writer.go：写入循环（R1、R2、R4、R5、R6）。每 5 分钟扫描到期的来源：构造块，只 retain 内容变了的块，
// 删除多出的块；排除项与已删除线程的 document 走遗忘保护删除。

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/memory"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

const (
	scanInterval = 5 * time.Minute
	// idleAfter 是来源空闲多久后写入（R1、R2）。
	idleAfter = 30 * time.Minute
	// scanBatch 是一次扫描最多处理的来源数（回填时分多轮完成）。
	scanBatch = 20
	// retryBase、retryMax 是写入失败的退避（R4）。
	retryBase  = 30 * time.Second
	retryMax   = 6 * time.Hour
	maxErrText = 500

	// 增量提取（每次写入一个来源）的预算。长线程不再每轮从序号 0 读出全部载荷：先只读活动分支的结构（不含载荷），
	// 进度签名相符时只读、只重建已定稿块之后的条目；超出读取或重建预算时先提交已定稿的块、记下进度，下一轮接着做。
	// headPage / payloadPage 是结构与载荷的分页条数；maxBranchEntries 是结构最多读的条目数，超出按写入失败退避。
	headPage         = 2000
	payloadPage      = 200
	maxBranchEntries = 200_000
)

// 以下预算是变量只为测试缩小。
var (
	// readBudget 是一次最多读的载荷字节（软上限：至少定稿一块才停；4 倍之内仍定稿不了一块按失败处理）。
	readBudget = 32 << 20
	// buildBudget 是一次重建最多累积的清洗后正文字符数（约 400 块），同样只在已能定稿时生效。
	buildBudget = 1 << 20
	// requestBudget 是一次异步 retain 请求里 items 的 JSON 字节上限，超出时拆成多个请求、每个成功后即提交。
	requestBudget = 1 << 20
)

// errSourceForgotten 表示写入开始前或进行中，同一来源被排除或遗忘：写入放弃，不算失败。
var errSourceForgotten = errors.New("来源已被排除或遗忘")

var errInheritanceChanged = fmt.Errorf("副本继承的遗忘界限已变: %w", errSourceForgotten)

// errMoreWork 表示这一轮因预算只写入了一部分（进度已记下）：来源仍到期，下一轮接着写，不算失败。
var errMoreWork = errors.New("超出单次预算，下一轮继续")

// sourceGate 串行化同一来源的写入与遗忘。逐块同步写入可能持续数分钟；遗忘先登记 forgets 再等锁，
// 写入在每个请求前看到 forgets 非零就放弃，所以遗忘最多等一个进行中的请求，之后删掉的就是全部已登记的块。
type sourceGate struct {
	mu      sync.Mutex
	forgets atomic.Int32
	refs    int // 持有或等待这把门的调用数，受 Service.gatesMu 保护
}

// lockSource 取得来源的门；forget 为真时先登记遗忘，让进行中的写入尽早放弃。返回的函数释放门。
func (s *Service) lockSource(threadID string, forget bool) (*sourceGate, func()) {
	s.gatesMu.Lock()
	if s.gates == nil {
		s.gates = map[string]*sourceGate{}
	}
	g := s.gates[threadID]
	if g == nil {
		g = &sourceGate{}
		s.gates[threadID] = g
	}
	g.refs++
	s.gatesMu.Unlock()
	if forget {
		g.forgets.Add(1)
	}
	g.mu.Lock()
	return g, func() {
		if forget {
			g.forgets.Add(-1)
		}
		g.mu.Unlock()
		s.gatesMu.Lock()
		if g.refs--; g.refs == 0 {
			delete(s.gates, threadID)
		}
		s.gatesMu.Unlock()
	}
}

// retryBackoff 是第 attempts 次失败后到下次重试的间隔。
func retryBackoff(attempts int64) time.Duration {
	d := retryBase
	for i := int64(1); i < attempts && d < retryMax; i++ {
		d *= 2
	}
	return min(d, retryMax)
}

// Run 是写入循环：每 5 分钟扫描一次，ctx 取消时返回。
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(scanInterval)
	defer t.Stop()
	for {
		if _, err := s.Scan(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("助手记忆写入扫描失败", "err", err)
		}
		if s.Enabled(ctx) {
			if err := s.daily(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("助手记忆主题整理失败", "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Scan 执行一轮：先遗忘已删除或已排除来源的 document，再写入到期的来源。返回本轮写入成功的来源数。
// 未开启助手记忆时只补本地遗忘界限，不访问记忆服务。
func (s *Service) Scan(ctx context.Context) (int, error) {
	backfillErr := s.BackfillForgottenIDs(ctx)
	if !s.Enabled(ctx) {
		return 0, backfillErr
	}
	st, err := s.loadSettings(ctx)
	if err != nil {
		return 0, err
	}
	if st.BackfillSince == nil {
		return 0, nil // PutSettings 开启时一定定下起点；没有说明设置刚被改动，下一轮再来
	}
	b, err := s.bank(ctx)
	if err != nil {
		return 0, err
	}
	if err := s.forgetStale(ctx, b); err != nil {
		return 0, err
	}
	now := s.cfg.Now()
	nowMs, idleBefore := now.UnixMilli(), now.Add(-idleAfter).UnixMilli()
	due, err := s.cfg.Q.ListDueOwnerMemoryThreads(ctx, db.ListDueOwnerMemoryThreadsParams{
		Since: st.BackfillSince, Now: &nowMs, IdleBefore: &idleBefore, Lim: scanBatch,
	})
	if err != nil {
		return 0, err
	}
	done := 0
	for _, row := range due {
		if ctx.Err() != nil {
			return done, ctx.Err()
		}
		err := s.retainThread(ctx, b, row.ID)
		if err == nil {
			done++
			continue
		}
		if errors.Is(err, errSourceForgotten) || errors.Is(err, errMoreWork) {
			continue
		}
		if ctx.Err() != nil {
			return done, ctx.Err()
		}
		if ferr := s.markFailed(ctx, row.ID, row.Kind, err); ferr != nil {
			return done, ferr
		}
		slog.Warn("助手记忆写入来源失败", "thread", row.ID, "err", err)
	}
	return done, backfillErr
}

// markFailed 记录失败并按次数退避。
func (s *Service) markFailed(ctx context.Context, threadID, kind string, cause error) error {
	attempts := int64(1)
	if src, err := s.cfg.Q.GetOwnerMemorySource(ctx, threadID); err == nil {
		attempts = src.Attempts + 1
	} else if !errors.Is(err, errNoRows) {
		return err
	}
	now := s.cfg.Now()
	next := now.Add(retryBackoff(attempts)).UnixMilli()
	msg := truncate(cause.Error(), maxErrText)
	return s.cfg.Q.MarkOwnerMemorySourceFailed(context.WithoutCancel(ctx), db.MarkOwnerMemorySourceFailedParams{
		ThreadID: threadID, Kind: SourceKindOf(kind), NextAttemptAt: &next, LastError: &msg, Now: now.UnixMilli(),
	})
}

// retainThread 写入一个来源：构造块、只 retain 哈希变了的块、删除多出的块，最后记下已写入时的线程版本。
// 持有来源的门；等门期间来源可能已被排除或遗忘，拿到门后重新确认仍需写入。
func (s *Service) retainThread(ctx context.Context, b *memory.Bank, threadID string) (result error) {
	g, release := s.lockSource(threadID, false)
	defer release()
	t, err := s.cfg.Q.GetThread(ctx, threadID)
	if err != nil {
		return err
	}
	kind := SourceKindOf(t.Kind)
	if kind == "" {
		return fmt.Errorf("线程种类 %q 不写入助手记忆", t.Kind)
	}
	// 先建来源记录（空进度，仍到期）再做最后一次资格检查：排除对话或项目、删除线程的遗忘都从来源记录枚举。
	// 检查之前插入的排除会被检查看到；检查之后插入的，枚举时已能找到这条记录，遗忘随之等门、让写入放弃。
	if err := s.cfg.Q.EnsureOwnerMemorySource(ctx, db.EnsureOwnerMemorySourceParams{
		ThreadID: threadID, Kind: kind, Now: s.cfg.Now().UnixMilli(),
	}); err != nil {
		return err
	}
	if due, err := s.stillDue(ctx, t); err != nil {
		return err
	} else if !due {
		return errSourceForgotten
	}
	if s.afterDueCheck != nil {
		s.afterDueCheck(threadID)
	}
	meta, err := s.threadMeta(ctx, t)
	if err != nil {
		return err
	}
	old, err := s.cfg.Q.ListOwnerMemoryChunks(ctx, threadID)
	if err != nil {
		return err
	}
	src, err := s.cfg.Q.GetOwnerMemorySource(ctx, threadID)
	if err != nil {
		return err
	}
	redact := s.redact(ctx)
	head := headContext(meta, redact)
	p, err := s.progressWithIDs(ctx, &src)
	if err != nil {
		return err
	}
	// 祖先可以在本次写入途中更新副本。已发出的请求不能撤回，丢弃旧进度并清掉已登记的块。
	defer func() {
		if errors.Is(result, errInheritanceChanged) {
			if _, err := s.deleteChunksLocked(ctx, b, threadID); err != nil {
				result = err
			}
		}
	}()
	// 能进写入循环说明所有排除均已解除。确认恢复只解除本线程的水位。
	p.applyRestore()
	branch, err := s.branchHeads(ctx, t, p)
	if err != nil {
		return err
	}
	if p.CleanFrom == 0 {
		// 旧块的清洗口径不能变。先固定分界，再登记待写块；否则失败重试会把新块也当成旧块。
		p.CleanFrom = 1
		for _, o := range old {
			p.CleanFrom = max(p.CleanFrom, o.SeqTo+1)
		}
		if err := s.commitProgress(ctx, &src, p, nil); err != nil {
			return err
		}
	}
	start, from := p.resumeAt(t.TranscriptRev, head, branch, old)
	chunks, next, err := s.buildTail(ctx, t, meta, branch, start, from, p.CleanFrom, redact)
	if err != nil {
		return err
	}
	if start > 0 && next == nil && len(chunks) == 0 {
		// 尾部没有任何行（不应发生：尾部至少含上次的最后一块）：退回整条重建（遗忘水位之前的不算）
		start = 0
		if chunks, next, err = s.buildTail(ctx, t, meta, branch, 0, p.Forgot, p.CleanFrom, redact); err != nil {
			return err
		}
	}
	byIdx := make(map[int64]db.OwnerMemoryChunk, len(old))
	for _, c := range old {
		byIdx[c.Idx] = c
	}
	var changed []Chunk
	for _, c := range chunks {
		if o, ok := byIdx[int64(c.Idx)]; !ok || o.Hash != c.Hash || o.DocumentID != c.DocumentID {
			changed = append(changed, c)
		}
	}
	// 先登记再写入：把变了的块登记为待写（哈希留空，下一轮必定重写），每个请求成功后再记下它的哈希。
	// 同步写入逐块进行，后面的块失败时前面的已经落库；超时、取消等结果不明的失败也可能已落库。
	// 登记在先，遗忘才删得到它们（删除不存在的 document 按成功处理）。
	for _, c := range changed {
		if err := s.putChunk(ctx, threadID, c, "", 0); err != nil {
			return err
		}
	}
	before := func() error {
		if g.forgets.Load() > 0 {
			return errSourceForgotten
		}
		return checkInheritance(ctx, s.cfg.Q, &src)
	}
	if err := s.retain(ctx, b, before, changed, func(done []Chunk) error {
		nowMs := s.cfg.Now().UnixMilli()
		for _, c := range done {
			if err := s.putChunk(ctx, threadID, c, c.Hash, nowMs); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if next != nil {
		// 只写了已定稿的块：记下进度，来源仍到期（不记已写入的线程版本），下一轮从 next 接着做
		if err := s.commitProgress(ctx, &src, p.advance(t.TranscriptRev, head, branch, next), nil); err != nil {
			return err
		}
		return errMoreWork
	}
	total := start + len(chunks)
	var extra []string
	for _, o := range old {
		if o.Idx >= int64(total) { // document id 由线程 id 与块序号决定，序号在范围内时同一块被替换
			extra = append(extra, o.DocumentID)
		}
	}
	if len(extra) > 0 {
		// 失败的删除进入 M16 的重试队列，这里不算写入失败。删掉的是转录里已不存在的内容，同样是遗忘：清洗主题版本（M49）
		_, _, err := b.DeleteDocuments(ctx, extra)
		s.purgeVersions(ctx)
		if err != nil {
			return err
		}
	}
	nowMs := s.cfg.Now().UnixMilli()
	for _, o := range old {
		if o.Idx >= int64(total) {
			if err := s.cfg.Q.DeleteOwnerMemoryChunk(ctx, db.DeleteOwnerMemoryChunkParams{ThreadID: threadID, Idx: o.Idx}); err != nil {
				return err
			}
		}
	}
	// 末尾会随追加的消息、状态与 PR 变化，下一轮从还没定稿的第一块重建
	var open *Chunk
	if len(chunks) > 0 {
		open = &chunks[firstOpen(chunks)]
	}
	// 记下读转录之前的线程版本：读的过程中有新消息时，下一轮仍会到期
	return s.commitProgress(ctx, &src, p.advance(t.TranscriptRev, head, branch, open), &db.MarkOwnerMemorySourceRetainedParams{
		ThreadID: threadID, Kind: kind, LastMessageAt: t.LastMessageAt, TranscriptRev: t.TranscriptRev,
		Chunks: int64(total), Now: &nowMs,
	})
}

// progress 是来源的增量提取进度（owner_memory_sources.progress）：块 0..Frozen-1 已定稿并写入，
// 重建从第 Frozen 块的第一行（seq = From）开始；Sig 是记下时转录版本、块头与活动分支上 From 之前条目序列的签名。
// Forgot 是按来源遗忘的水位：seq < Forgot 的条目已被遗忘，任何重建都不再写入它们（ForgetSource 记下，之后的进度沿用）。
type progress struct {
	Frozen    int    `json:"frozen"`
	From      int64  `json:"from"`
	Sig       string `json:"sig"`
	Forgot    int64  `json:"forgot,omitempty"`
	CleanFrom int64  `json:"clean_from"` // 从这个 seq 起去掉普通消息末尾的附件与改稿块
	// 重发时 seq 可能重排；副本只沿用条目 id，不沿用 seq。继承来的遗忘不能由副本解除。
	ForgotIDs map[string]bool `json:"forgot_ids,omitzero"` // nil 才需要补；空对象表示已查过、没有条目
	Inherited map[string]bool `json:"inherited,omitempty"`
	Restore   bool            `json:"restore,omitempty"`
}

func (p *progress) applyRestore() {
	if p.Restore {
		p.Forgot, p.ForgotIDs, p.Restore = 0, nil, false
		p.Frozen, p.From, p.Sig = 0, 0, ""
	}
}

// progressSig 计算进度签名：转录被重写（版本变）、分支切换（From 之前的活动条目变）、标题或项目变（块头变）都会让它变。
func progressSig(rev int64, head string, frozen int, from int64, branch []transcript.Entry) string {
	h := sha256.New()
	var b [8]byte
	put := func(v int64) {
		binary.LittleEndian.PutUint64(b[:], uint64(v))
		h.Write(b[:])
	}
	put(rev)
	put(int64(frozen))
	put(from)
	h.Write([]byte(head))
	for _, e := range branch {
		if e.Seq >= from {
			break
		}
		put(e.Seq)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// resumeAt 按已存进度决定从第几块、哪个 seq 起重建；进度缺失、签名不符或定稿的块没有全部写入时从头（第 0 块、
// 遗忘水位起）。
func (p progress) resumeAt(rev int64, head string, branch []transcript.Entry, old []db.OwnerMemoryChunk) (int, int64) {
	if p.Frozen <= 0 || progressSig(rev, head, p.Frozen, p.From, branch) != p.Sig {
		return 0, p.Forgot
	}
	done := 0
	for _, c := range old {
		if c.Idx < int64(p.Frozen) && c.Hash != "" {
			done++
		}
	}
	if done != p.Frozen {
		return 0, p.Forgot
	}
	return p.Frozen, p.From
}

func readProgress(raw *string) (progress, error) {
	var p progress
	if raw != nil && *raw != "" {
		if err := json.Unmarshal([]byte(*raw), &p); err != nil {
			return progress{}, fmt.Errorf("读取记忆进度: %w", err)
		}
	}
	return p, nil
}

// advance 只更新定稿位置，整条重建也沿用遗忘水位与清洗分界。
func (p progress) advance(rev int64, head string, branch []transcript.Entry, next *Chunk) progress {
	p.Frozen, p.From, p.Sig = 0, 0, ""
	if next != nil && next.Idx > 0 {
		p.Frozen, p.From, p.Sig = next.Idx, next.SeqFrom, progressSig(rev, head, next.Idx, next.SeqFrom, branch)
	}
	return p
}

// 持门期间只有工作线程可能被祖先更新进度。比较整份进度，不依赖时间戳的精度。
func checkInheritance(ctx context.Context, q *db.Queries, src *db.OwnerMemorySource) error {
	if src.Kind != SourceThread {
		return nil
	}
	current, err := q.GetOwnerMemorySource(ctx, src.ThreadID)
	if err != nil {
		return err
	}
	if !sameProgress(current.Progress, src.Progress) {
		return errInheritanceChanged
	}
	return nil
}

func sameProgress(a, b *string) bool {
	return a == b || a != nil && b != nil && *a == *b
}

// 核对继承界限与提交进度、线程版本必须在同一事务里。远端请求始终在事务之外。
func (s *Service) commitProgress(ctx context.Context, src *db.OwnerMemorySource, p progress, final *db.MarkOwnerMemorySourceRetainedParams) error {
	return s.cfg.Tx(ctx, func(q *db.Queries) error {
		if err := checkInheritance(ctx, q, src); err != nil {
			return err
		}
		src.UpdatedAt = s.cfg.Now().UnixMilli()
		if err := saveProgressTx(ctx, q, src, p); err != nil {
			return err
		}
		if final != nil {
			return q.MarkOwnerMemorySourceRetained(ctx, *final)
		}
		return nil
	})
}

// 升级仅补标识，沿用原时间，避免把旧来源排到列表前面。
func saveProgressTx(ctx context.Context, q *db.Queries, src *db.OwnerMemorySource, p progress) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	src.Progress = new(string(b))
	return q.SetOwnerMemorySourceProgress(ctx, db.SetOwnerMemorySourceProgressParams{
		ThreadID: src.ThreadID, Progress: src.Progress, Now: src.UpdatedAt,
	})
}

// buildTail 读活动分支上 seq ≥ from 的消息与 custom_message（主人运行的技能）条目载荷（逐页读、逐条清洗，原始载荷
// 不累积）并从第 start 块起装块。
// 读完时 next 为 nil，chunks 是从第 start 块到最后一块。超出读取或重建预算且已能定稿时提前停下：chunks 只含已定稿的块，
// next 是下一轮从它重建的那一块；读到 4 倍读取预算仍定稿不了一块时报错（按写入失败退避）。
func (s *Service) buildTail(ctx context.Context, t db.Thread, meta ThreadMeta, branch []transcript.Entry, start int, from, cleanFrom int64,
	redact func(string) string) (chunks []Chunk, next *Chunk, err error) {
	var seqs []int64
	for _, e := range branch {
		if e.Seq >= from && (e.Type == "message" || e.Type == "custom_message") {
			seqs = append(seqs, e.Seq)
		}
	}
	c := rowCleaner{redact: redact, keepAuto: SourceKindOf(meta.Kind) == SourceThread, speech: meta.Speech, cleanFrom: cleanFrom}
	read := 0
	for i := 0; i < len(seqs); i += payloadPage {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		rows, err := s.cfg.Q.ListOwnerMemoryEntryPayloads(ctx, db.ListOwnerMemoryEntryPayloadsParams{
			ThreadID: t.ID, Seqs: seqs[i:min(i+payloadPage, len(seqs))],
		})
		if err != nil {
			return nil, nil, err
		}
		for _, e := range rows {
			if e.Type == "message" { // custom_message 里几乎都是不写入的技能正文，再大也不该让这一段定稿不了
				read += len(e.Payload)
			}
			c.add(transcript.Entry{Seq: e.Seq, File: e.File, EntryID: e.EntryID, ParentID: e.ParentID, Type: e.Type, TS: e.Ts, Payload: e.Payload})
		}
		if i+payloadPage >= len(seqs) || (read < readBudget && c.runes < buildBudget) {
			continue
		}
		built := buildChunks(meta, c.rows, redact, start)
		if n := firstOpen(built); n > 0 {
			return built[:n], &built[n], nil
		}
		if read >= 4*readBudget {
			return nil, nil, fmt.Errorf("读了 %d 字节载荷仍不够定稿一块", read)
		}
	}
	return buildChunks(meta, c.rows, redact, start), nil, nil
}

func (s *Service) sourceAllowed(ctx context.Context, t db.Thread) (bool, error) {
	excl, err := s.cfg.Q.ListOwnerMemoryExclusions(ctx)
	if err != nil {
		return false, err
	}
	for _, e := range excl {
		if (e.Kind == string(apigen.OwnerMemoryExclusionThread) && strings.TrimPrefix(e.TargetID, memory.ForgottenMark) == t.ID) ||
			(e.Kind == string(apigen.OwnerMemoryExclusionProject) && t.ProjectID != nil && e.TargetID == *t.ProjectID) {
			return false, nil
		}
	}
	return true, nil
}

// stillDue 在持有来源的门之后重新确认排除项与线程版本。
func (s *Service) stillDue(ctx context.Context, t db.Thread) (bool, error) {
	if allowed, err := s.sourceAllowed(ctx, t); err != nil || !allowed {
		return false, err
	}
	src, err := s.cfg.Q.GetOwnerMemorySource(ctx, t.ID)
	if errors.Is(err, errNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	same := src.LastMessageAt != nil && t.LastMessageAt != nil && *src.LastMessageAt == *t.LastMessageAt &&
		src.TranscriptRev == t.TranscriptRev
	return !same, nil
}

// putChunk 登记一个块；hash 为空表示已提交写入、尚未确认成功。
func (s *Service) putChunk(ctx context.Context, threadID string, c Chunk, hash string, retainedAt int64) error {
	return s.cfg.Q.UpsertOwnerMemoryChunk(ctx, db.UpsertOwnerMemoryChunkParams{
		ThreadID: threadID, Idx: int64(c.Idx), DocumentID: c.DocumentID, Hash: hash,
		SeqFrom: c.SeqFrom, SeqTo: c.SeqTo, RetainedAt: retainedAt,
	})
}

// retainItem 是发往 Hindsight 的 item：同一 document 再次写入时整体替换。
type retainItem struct {
	RetainItem
	UpdateMode string `json:"update_mode"`
}

// retain 写入块，每个请求成功后用它写入的块调用 done；每个请求之前看到有遗忘在等门就放弃（errSourceForgotten）。
// 每块一个 item 的（工作线程）合成一次异步请求；一块多个 item 的（助手对话：一个单元一个 item，各自带 seq 出处）
// 逐块同步写入——Hindsight 只在同步路径把同一 document_id 的多个 item 合成一个 document，异步批次里 document_id
// 重复直接 400（memory_engine.py retain_batch_async）。
func (s *Service) retain(ctx context.Context, b *memory.Bank, before func() error, chunks []Chunk, done func([]Chunk) error) error {
	var batch []retainItem
	var batched []Chunk
	for _, c := range chunks {
		items := make([]retainItem, 0, len(c.Items))
		for _, it := range c.Items {
			items = append(items, retainItem{RetainItem: it, UpdateMode: "replace"})
		}
		if len(items) > 1 {
			if err := before(); err != nil {
				return err
			}
			if err := postRetain(ctx, b, items, false); err != nil {
				return err
			}
			if err := done([]Chunk{c}); err != nil {
				return err
			}
			continue
		}
		batch = append(batch, items...)
		batched = append(batched, c)
	}
	// 异步批次按 requestBudget 拆成多个请求，每个请求成功后就提交它写入的块（分批提交，长线程首次写入不再合成一个巨大请求）
	for len(batched) > 0 {
		n, size := 0, 0
		for n < len(batched) {
			b, err := json.Marshal(batch[n])
			if err != nil {
				return err
			}
			if n > 0 && size+len(b) > requestBudget {
				break
			}
			size += len(b)
			n++
		}
		if err := before(); err != nil {
			return err
		}
		if err := postRetain(ctx, b, batch[:n], true); err != nil {
			return err
		}
		if err := done(batched[:n]); err != nil {
			return err
		}
		batch, batched = batch[n:], batched[n:]
	}
	return nil
}

// postRetain 发一次 retain 请求。同步请求要等 Hindsight 抽取完事实，受 memory 客户端 5 分钟的响应头时限约束。
func postRetain(ctx context.Context, b *memory.Bank, items []retainItem, async bool) error {
	if err := b.Call(ctx, http.MethodPost, "/memories", map[string]any{"items": items, "async": async}, nil); err != nil {
		return upstream("写入记忆", err)
	}
	return nil
}

// threadMeta 取块头与标签用的线程信息（项目名、PR）。
func (s *Service) threadMeta(ctx context.Context, t db.Thread) (ThreadMeta, error) {
	meta := ThreadMeta{
		ID: t.ID, Kind: t.Kind, Title: store.DisplayTitle(t.Title), State: t.State,
		Archived: t.ArchivedAt != nil, Shipped: t.ShippedAt != nil,
	}
	if t.ProjectID != nil {
		meta.ProjectID = *t.ProjectID
		p, err := s.cfg.Q.GetProject(ctx, *t.ProjectID)
		if err == nil {
			meta.ProjectName = p.Name
		} else if !errors.Is(err, errNoRows) {
			return meta, err
		}
	}
	pulls, err := s.cfg.Q.ListThreadPulls(ctx, t.ID)
	if err != nil {
		return meta, err
	}
	for _, p := range pulls {
		meta.Pulls = append(meta.Pulls, p.Number)
	}
	meta.Speech, err = bots.Speech(ctx, s.cfg.Q, t)
	return meta, err
}

// branchHeads 只读主会话条目的结构。先求活动分支，再过滤，避免删掉父链中的旧条目使新消息断链。
func (s *Service) branchHeads(ctx context.Context, t db.Thread, p progress) ([]transcript.Entry, error) {
	var all []transcript.Entry
	after := int64(0)
	for {
		rows, err := s.cfg.Q.ListOwnerMemoryEntryHeads(ctx, db.ListOwnerMemoryEntryHeadsParams{ThreadID: t.ID, AfterSeq: after, Lim: headPage})
		if err != nil {
			return nil, err
		}
		for _, e := range rows {
			all = append(all, transcript.Entry{Seq: e.Seq, File: e.File, EntryID: e.EntryID, ParentID: e.ParentID, Type: e.Type})
			after = e.Seq
		}
		if len(all) > maxBranchEntries {
			return nil, fmt.Errorf("转录超过 %d 条，不写入助手记忆", maxBranchEntries)
		}
		if len(rows) < headPage {
			break
		}
	}
	branch := transcript.ActiveBranch(all, t.LeafEntryID)
	if p.Forgot == 0 && len(p.Inherited) == 0 {
		return branch, nil
	}
	kept := branch[:0]
	for _, e := range branch {
		if e.Seq >= p.Forgot && !p.ForgotIDs[e.EntryID] && !p.Inherited[e.EntryID] {
			kept = append(kept, e)
		}
	}
	return kept, nil
}

// forgetStale 遗忘线程已删除或已被排除的来源（R6）。
func (s *Service) forgetStale(ctx context.Context, b *memory.Bank) error {
	orphans, err := s.cfg.Q.ListOrphanOwnerMemorySources(ctx, scanBatch)
	if err != nil {
		return err
	}
	excluded, err := s.cfg.Q.ListExcludedOwnerMemorySources(ctx, scanBatch)
	if err != nil {
		return err
	}
	for _, id := range append(orphans, excluded...) {
		if _, err := s.forgetSource(ctx, b, id); err != nil {
			return err
		}
	}
	return nil
}

// forgetSource 在来源的门内遗忘：先登记遗忘让进行中的写入在下一个请求前放弃，等它退出后再删。
func (s *Service) forgetSource(ctx context.Context, b *memory.Bank, threadID string) (apigen.MemoryForgetResult, error) {
	_, release := s.lockSource(threadID, true)
	defer release()
	out, err := s.deleteChunksLocked(ctx, b, threadID)
	if err != nil {
		return out, err
	}
	// 清理与父线程传播互斥，不能删掉刚继承的界限。
	return out, s.cfg.Tx(ctx, func(q *db.Queries) error {
		if _, err := q.GetThread(ctx, threadID); errors.Is(err, errNoRows) {
			return q.DeleteOwnerMemorySource(ctx, threadID)
		} else if err != nil {
			return err
		}
		src, err := q.GetOwnerMemorySource(ctx, threadID)
		if errors.Is(err, errNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		p, err := progressWithIDsTx(ctx, q, &src)
		if err != nil {
			return err
		}
		if p.Forgot == 0 && len(p.Inherited) == 0 {
			return q.DeleteOwnerMemorySource(ctx, threadID)
		}
		// 排除只清写入状态，不能撤销此前的按来源遗忘。
		raw, err := json.Marshal(p.advance(0, "", nil, nil))
		if err != nil {
			return err
		}
		return q.ResetOwnerMemorySource(ctx, db.ResetOwnerMemorySourceParams{
			ThreadID: threadID, Progress: new(string(raw)), Now: s.cfg.Now().UnixMilli(),
		})
	})
}

// deleteChunksLocked 删除来源的全部 document 与块登记，不删除进度。调用方持有来源的门。
func (s *Service) deleteChunksLocked(ctx context.Context, b *memory.Bank, threadID string) (apigen.MemoryForgetResult, error) {
	var out apigen.MemoryForgetResult
	chunks, err := s.cfg.Q.ListOwnerMemoryChunks(ctx, threadID)
	if err != nil {
		return out, err
	}
	ids := make([]string, 0, len(chunks))
	for _, c := range chunks {
		ids = append(ids, c.DocumentID)
	}
	if len(ids) > 0 {
		out.Deleted, out.Pending, err = b.DeleteDocuments(ctx, ids)
		s.purgeVersions(ctx) // M49 遗忘底线：旧版本可能含刚删掉的内容
		if err != nil {
			return out, err
		}
	}
	return out, s.cfg.Q.DeleteOwnerMemoryChunks(ctx, threadID)
}

// truncate 按字符截断。
func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
