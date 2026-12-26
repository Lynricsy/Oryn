package share

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"

	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// rangeBatch 是范围内按 seq 分批读库的批量。
const rangeBatch = 500

// scope 是一个分享的公开范围。
//   - 实时分享：线程当前 last_seq 之前、当前活动分支上的主会话条目（只读 seq / file / id / parent / type 小列）；
//     分支按（线程、转录版本、last_seq、叶子）缓存（branchcache.go），撤销与转录重写因版本键变化即时生效。
//   - 快照分享：创建时固化的条目集合（thread_share_entries，按分支顺序）与当时的标题；
//     每行只有在当前原始 payload 的 SHA-256 仍等于创建时的摘要时才公开——被改写或删除的行从此消失，
//     快照里永远不会出现创建之后（未经扫描）的内容（F5）。
//
// branch / sorted / digest 来自共享的缓存索引，只读。
type scope struct {
	share  db.ThreadShare
	keys   roleKeys // 本分享的不透明 role 键
	thread db.Thread
	title  string  // snapshot：share.title；live：thread.title
	until  int64   // snapshot：share.until_seq；live：thread.last_seq
	leaf   *string // snapshot：share.leaf_entry_id；live：thread.leaf_entry_id（nil = 未知，"" = 空分支）
	branch []int64
	sorted []int64 // branch 按 seq 升序
	// digest 仅快照：seq → 创建时原始 payload 的 SHA-256。
	digest map[int64][]byte
	// record 非 nil 时 accept 记下放行的每一行原始 payload 的 SHA-256（创建快照时固化扫描过的内容）。
	record map[int64][]byte
	// reads 是分享服务全局的在途正文字节预算（readbudget.go）；nil 表示不限。
	reads *readBudget
	// mask 是公开面的密钥遮挡（guard.go）；nil 只用于创建前扫描、后台检查与私有导出。
	mask *mask
}

// scopeOf 读取线程行后计算分享的公开范围，内容与标题按当前的已知密钥遮挡；线程已不存在 → ErrNotFound，暂时读不到
// 密钥 → errPaused。
func (s *Service) scopeOf(ctx context.Context, sh db.ThreadShare) (*scope, error) {
	m, err := s.maskOf(ctx, sh)
	if err != nil {
		return nil, err
	}
	sc, err := s.openScope(ctx, sh)
	if err != nil {
		return nil, err
	}
	sc.mask, sc.title = m, m.Text(sc.title)
	return sc, nil
}

// cachedIndex 从缓存取索引；同键在算的调用方因自己的 ctx 结束而失败时，本调用方（ctx 仍有效）重来一次。
func (s *Service) cachedIndex(ctx context.Context, key string, build func(context.Context) (*branchIndex, error)) (*branchIndex, error) {
	for {
		idx, err := s.branches.get(key, func() (*branchIndex, error) { return build(ctx) })
		if err != nil && ctx.Err() == nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
			continue
		}
		return idx, err
	}
}

// branchScope 计算 until 之前、以 leaf 为叶子的活动分支（实时分享，以及创建快照时的扫描范围）。
func (s *Service) branchScope(ctx context.Context, sh db.ThreadShare, th db.Thread, until int64, leaf *string) (*scope, error) {
	sc := &scope{share: sh, keys: s.roleKeys(sh.ID), thread: th, title: threads.PublicTitle(th), until: until, leaf: leaf, reads: s.reads}
	leafKey := "\x00nil"
	if leaf != nil {
		leafKey = *leaf
	}
	key := fmt.Sprintf("L\x00%s\x00%d\x00%d\x00%s", th.ID, th.TranscriptRev, until, leafKey)
	idx, err := s.cachedIndex(ctx, key, func(ctx context.Context) (*branchIndex, error) {
		links, err := s.st.MainBranchLinks(ctx, th.ID, until)
		if err != nil {
			return nil, err
		}
		return newBranchIndex(transcript.BranchSeqs(links, leaf, nil), nil), nil
	})
	if err != nil {
		return nil, err
	}
	sc.use(idx)
	return sc, nil
}

// frozenScope 读出快照创建时固化的条目集合（只在创建时写入，按分享 id 缓存）。
func (s *Service) frozenScope(ctx context.Context, sh db.ThreadShare, th db.Thread) (*scope, error) {
	sc := &scope{share: sh, keys: s.roleKeys(sh.ID), thread: th, reads: s.reads}
	if sh.UntilSeq != nil {
		sc.until = *sh.UntilSeq
	}
	sc.leaf = sh.LeafEntryID
	if sh.Title != nil {
		sc.title = *sh.Title
	}
	idx, err := s.cachedIndex(ctx, "S\x00"+sh.ID, func(ctx context.Context) (*branchIndex, error) {
		rows, err := s.st.Reader().ListThreadShareEntries(ctx, sh.ID)
		if err != nil {
			return nil, err
		}
		seqs := make([]int64, len(rows))
		digest := make(map[int64][]byte, len(rows))
		for i, r := range rows {
			seqs[i] = r.Seq
			digest[r.Seq] = r.PayloadSha256
		}
		return newBranchIndex(seqs, digest), nil
	})
	if err != nil {
		return nil, err
	}
	sc.use(idx)
	return sc, nil
}

func newBranchIndex(seqs []int64, digest map[int64][]byte) *branchIndex {
	sorted := seqs
	if !slices.IsSorted(seqs) {
		sorted = slices.Clone(seqs)
		slices.Sort(sorted)
	}
	return &branchIndex{branch: seqs, sorted: sorted, digest: digest}
}

func (sc *scope) use(idx *branchIndex) {
	sc.branch, sc.sorted, sc.digest = idx.branch, idx.sorted, idx.digest
}

// on 报告 seq 是否在范围的分支上。
func (sc *scope) on(seq int64) bool {
	_, ok := slices.BinarySearch(sc.sorted, seq)
	return ok
}

// accept 返回一行在公开面上的视图：须在范围的分支上、（快照）内容未被改写，再经 publicEntry 清洗与密钥遮挡。
// 条目分页、`.md`、扫描、图片与附件授权都只经由它判定，因此「公开的」与「扫过的」恒等。
func (sc *scope) accept(r db.Entry) (transcript.Entry, bool) { return sc.view(r, true) }

// peek 同 accept，但不记入 record：身份这类只读判定不得改动创建快照时固化的扫描结果。
func (sc *scope) peek(r db.Entry) (transcript.Entry, bool) { return sc.view(r, false) }

func (sc *scope) view(r db.Entry, record bool) (transcript.Entry, bool) {
	if !sc.on(r.Seq) || r.Seq > sc.until {
		return transcript.Entry{}, false
	}
	if sc.digest != nil || (record && sc.record != nil) {
		sum := sha256.Sum256(r.Payload)
		if sc.digest != nil && !bytes.Equal(sum[:], sc.digest[r.Seq]) {
			return transcript.Entry{}, false
		}
		if record && sc.record != nil {
			sc.record[r.Seq] = sum[:]
		}
	}
	e, ok := publicEntry(sc.keys, fromDB(r))
	if ok && sc.mask != nil {
		e.Payload = sc.mask.Raw(e.Payload)
	}
	return e, ok
}

// row 读出单条主会话条目并经 accept 判定（图片与附件授权用）。正文读入前按其长度申请全局读取预算；
// 放行时返回的 release 由调用方在用完条目后调用，不放行时已归还（release 为空操作）。
func (sc *scope) row(ctx context.Context, q *db.Queries, seq int64) (transcript.Entry, bool, func(), error) {
	noop := func() {}
	sizes, err := q.ListEntrySizesBySeqs(ctx, db.ListEntrySizesBySeqsParams{ThreadID: sc.thread.ID, Seqs: []int64{seq}})
	if err != nil || len(sizes) == 0 {
		return transcript.Entry{}, false, noop, err
	}
	release, err := sc.reads.acquire(ctx, sizes[0].Size)
	if err != nil {
		return transcript.Entry{}, false, noop, err
	}
	rows, err := q.ListEntriesBySeqs(ctx, db.ListEntriesBySeqsParams{ThreadID: sc.thread.ID, Seqs: []int64{seq}})
	if err != nil || len(rows) == 0 {
		release()
		return transcript.Entry{}, false, noop, err
	}
	pe, ok := sc.accept(rows[0])
	if !ok {
		release()
		return transcript.Entry{}, false, noop, nil
	}
	return pe, true, release, nil
}

// revised 找出范围内 agent 修订过的答复。
func (sc *scope) revised(ctx context.Context, st *store.Store) (transcript.Revised, error) {
	links, err := st.MainBranchLinks(ctx, sc.thread.ID, sc.until)
	if err != nil {
		return nil, err
	}
	links = slices.DeleteFunc(transcript.ActiveBranch(links, sc.leaf), func(e transcript.Entry) bool { return !sc.on(e.Seq) })
	return store.RevisedAnswers(ctx, st.Reader(), sc.thread.ID, links)
}

// references 报告范围内是否有公开（清洗后）的条目内容包含 needle。原始 payload 上的子串查询只用来挑候选，
// 授权以清洗后的内容为准：隐藏条目、display:false 注入消息里的引用不算（B8）。
func (sc *scope) references(ctx context.Context, q *db.Queries, needle []byte) (bool, error) {
	seqs, err := q.ListEntrySeqsContaining(ctx, db.ListEntrySeqsContainingParams{ThreadID: sc.thread.ID, UntilSeq: sc.until, Needle: needle})
	if err != nil {
		return false, err
	}
	for _, seq := range seqs {
		if !sc.on(seq) {
			continue
		}
		pe, ok, release, err := sc.row(ctx, q, seq)
		if err != nil {
			return false, err
		}
		found := ok && bytes.Contains(pe.Payload, needle)
		release()
		if found {
			return true, nil
		}
	}
	return false, nil
}

// page 返回 (after, min(upTo, until)] 内活动分支上的公开条目（经 accept），至多 limit 条、payload 合计至多约 maxBytes，按 seq 升序。
// hasMore 为真表示范围内仍有更多条目。被 accept 拒掉的行（快照里被改写的行）不占名额：本页不满时继续向后取，
// 因此空页只出现在范围末尾。
//
// 字节准入发生在读正文之前：每轮先只读候选 seq 的 payload 长度（不读正文），按预算挑出能纳入本页的 seq，再只取这些行的
// 正文。所以一页驻留的正文不超过 maxBytes，未纳入的行不会先读出来再丢弃、下一页重读，也不会读到不在活动分支上的行。
// 单条超过 maxBytes 的条目（上限是入库的单行上限，约 94MiB）在页首时独占一页返回，不跳过、不截断：内容完整性优先，
// 而它只在自己那一页驻留。maxBytes ≤ 0 表示不按字节限（只按条数）。
//
// 每轮读正文前还要向全局读取预算（sc.reads）申请这批的原始字节数，返回的 release 由调用方在这页用完后调用（出错时已归还）。
// 页里还没有条目时阻塞申请（至多 readBudgetWait，超时 errReadBusy）；已有条目时只尝试申请，拿不到就把这页收在此处，
// 不持有一部分额度再去等更多（避免读者之间互相等待）。
func (sc *scope) page(ctx context.Context, q *db.Queries, after, upTo int64, limit, maxBytes int) ([]transcript.Entry, bool, func(), error) {
	return sc.readPage(ctx, q, after, upTo, limit, maxBytes, sc.accept)
}

// readPage 只负责分支分页和读取预算。公开面固定经过 page → accept；仅私有下载读取未清洗的行。
func (sc *scope) readPage(ctx context.Context, q *db.Queries, after, upTo int64, limit, maxBytes int, project func(db.Entry) (transcript.Entry, bool)) ([]transcript.Entry, bool, func(), error) {
	var held []func()
	fail := func(err error) ([]transcript.Entry, bool, func(), error) {
		releaseAll(held)()
		return nil, false, nil, err
	}
	end := min(upTo, sc.until)
	i, _ := slices.BinarySearch(sc.sorted, after+1) // 下一个未检查的活动分支 seq
	out := make([]transcript.Entry, 0, min(limit, len(sc.sorted)-i, rangeBatch))
	size := 0 // 已纳入条目的公开 payload 字节数
	for len(out) < limit && (maxBytes <= 0 || size < maxBytes) && i < len(sc.sorted) && sc.sorted[i] <= end {
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		j := i
		for j < len(sc.sorted) && sc.sorted[j] <= end && j-i < min(rangeBatch, limit-len(out)) {
			j++
		}
		cand := sc.sorted[i:j]
		sizes, err := q.ListEntrySizesBySeqs(ctx, db.ListEntrySizesBySeqsParams{ThreadID: sc.thread.ID, Seqs: cand})
		if err != nil {
			return fail(err)
		}
		byteOf := make(map[int64]int64, len(sizes))
		for _, s := range sizes {
			byteOf[s.Seq] = s.Size
		}
		// 按 seq 顺序准入；没有对应行的 seq（不在主会话或已不存在）视为已检查
		var pick []int64
		var need int64
		left := int64(maxBytes - size)
		budgetFull := false
		for _, seq := range cand {
			n, ok := byteOf[seq]
			if !ok {
				i++
				continue
			}
			if maxBytes > 0 && n > left && (len(out) > 0 || len(pick) > 0) {
				budgetFull = true
				break
			}
			// 一批合计也不能超过全局读取预算的总量（只有单条超大条目可以独占全部额度）
			if sc.reads != nil && len(pick) > 0 && need+n > sc.reads.limit {
				budgetFull = true
				break
			}
			pick = append(pick, seq)
			need += n
			left -= n
			i++
		}
		if len(pick) > 0 {
			var release func()
			if len(out) == 0 {
				// 页里还没有条目：之前轮次读到的行都被 accept 拒掉、已不驻留，先归还再阻塞申请
				releaseAll(held)()
				held = nil
				if release, err = sc.reads.acquire(ctx, need); err != nil {
					return fail(err)
				}
			} else {
				var ok bool
				if release, ok = sc.reads.tryAcquire(need); !ok {
					i, _ = slices.BinarySearch(sc.sorted, pick[0]) // 这批留给下一页
					break
				}
			}
			held = append(held, release)
			rows, err := q.ListEntriesBySeqs(ctx, db.ListEntriesBySeqsParams{ThreadID: sc.thread.ID, Seqs: pick})
			if err != nil {
				return fail(err)
			}
			for _, r := range rows {
				if pe, ok := project(r); ok {
					out = append(out, pe)
					size += len(pe.Payload)
				}
			}
		}
		// 这批若全被 accept 拒掉，页里仍是空的：不在这里收页（否则空页 + hasMore 会让前端以为到底而停止翻页），
		// 游标已越过这批，继续向后扫；下一轮申请前先归还这批额度
		if budgetFull && len(out) > 0 {
			break
		}
	}
	return out, i < len(sc.sorted) && sc.sorted[i] <= end, releaseAll(held), nil
}

// eachBranchEntry 按分支顺序逐条把公开条目交给 fn，逐页读库（每页 payload 约 maxBytes），不物化整条分支。
// 分支按 seq 递增（常态：子条目总在父条目之后写入）时顺着 seq 分页；否则按分支顺序逐条读。
// 每页（或每条）交给 fn 处理完即归还全局读取预算。
func (sc *scope) eachBranchEntry(ctx context.Context, q *db.Queries, maxBytes int, fn func(transcript.Entry) error) error {
	return sc.walkBranch(ctx, q, 0, maxBytes, sc.accept, fn)
}

func (sc *scope) walkBranch(ctx context.Context, q *db.Queries, after int64, maxBytes int, project func(db.Entry) (transcript.Entry, bool), fn func(transcript.Entry) error) error {
	if after >= sc.until {
		return nil
	}
	if slices.IsSorted(sc.branch) {
		for {
			es, more, release, err := sc.readPage(ctx, q, after, sc.until, rangeBatch, maxBytes, project)
			if err != nil {
				return err
			}
			for _, e := range es {
				if err := fn(e); err != nil {
					release()
					return err
				}
			}
			release()
			if !more || len(es) == 0 {
				return nil
			}
			after = es[len(es)-1].Seq
		}
	}
	for _, seq := range sc.branch {
		if seq <= after || seq > sc.until {
			continue
		}
		es, _, release, err := sc.readPage(ctx, q, seq-1, seq, 1, maxBytes, project)
		if err != nil {
			return err
		}
		if len(es) > 0 {
			err = fn(es[0])
		}
		release()
		if err != nil {
			return err
		}
	}
	return nil
}

func fromDB(e db.Entry) transcript.Entry {
	return transcript.Entry{Seq: e.Seq, File: e.File, EntryID: e.EntryID, ParentID: e.ParentID, Type: e.Type, TS: e.Ts, Payload: e.Payload}
}

// toThreads / fromThreads 在两种条目类型之间做字段拷贝：threads.Entry 另有 Embeds（M51），由调用方按公开规则填写
// （见 embeds.go），fromThreads 丢掉它。
func toThreads(e transcript.Entry) threads.Entry {
	return threads.Entry{Seq: e.Seq, File: e.File, EntryID: e.EntryID, ParentID: e.ParentID, Type: e.Type, TS: e.TS, Payload: e.Payload}
}

func fromThreads(e threads.Entry) transcript.Entry {
	return transcript.Entry{Seq: e.Seq, File: e.File, EntryID: e.EntryID, ParentID: e.ParentID, Type: e.Type, TS: e.TS, Payload: e.Payload}
}
