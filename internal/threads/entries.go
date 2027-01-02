package threads

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/sessiondigest"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// entriesBatch 是单条 WS `entries` 消息的条目上限。
const entriesBatch = 200

// entry_cursors.state 的取值（见迁移 0170）；0 为正常续传。
const (
	cursorVerify  = 1 // 待核对
	cursorRestart = 2 // 重发未完成
)

// restartOffset 大于任何会话文件：tailer（含旧版）发现文件比确认的偏移短，就当作文件被重写，
// 走 entries.reset → 从 0 重发 → entries.reset_done。控制面需要整文件重发时回这个偏移。
const restartOffset = int64(1) << 62

// reset_done 写库失败后主动重做收尾的间隔：从 finishRetryMin 起翻倍，封顶 finishRetryMax（测试可调小）。
var (
	finishRetryMin = 2 * time.Second
	finishRetryMax = time.Minute
)

// entryFile 指一个线程的一个会话文件。
type entryFile struct{ threadID, file string }

// resend 是一个文件进行中的整文件重发。
type resend struct {
	bounds [4]resultBoundary // 重发前的四个游标；可能落在子会话或即将删除的条目上。
	seq    int64             // 本次重发里最后一条的 seq：文件里排在后面的条目 seq 必须更大
	done   bool              // 已收到 reset_done，只差收尾
	retry  time.Duration     // 收尾失败后当前的重做间隔；0 = 还没排过
	nudged bool              // 这个间隔内已因新内容入库提前试过一次
}

// verification 是一个文件进行中的核对：tailer 从 0 重读文件，逐条与库里比较，不写库。
type verification struct {
	offset int64 // 下一批的 baseOffset
	seq    int64 // 上一条的 seq：库里的先后须与文件一致
	seen   map[string]struct{}
	digest string // offset 之前内容的校验值
}

func (s *Service) onCursors(ctx context.Context, orbID string, params json.RawMessage) (any, error) {
	var p apigen.LinkCtlEntriesCursorsParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, &link.CtlError{Code: link.CodeInvalidParams, Message: err.Error()}
	}
	t, err := s.ownThread(ctx, orbID, p.ThreadID)
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	rows, err := s.st.Q.ListEntryCursors(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	clear(t.verifying)
	res := apigen.LinkCtlEntriesCursorsResult{Cursors: make([]apigen.LinkCtlEntryCursor, 0, len(rows))}
	for _, r := range rows {
		offset := r.ByteOffset
		switch r.State {
		case cursorVerify:
			t.verifying[r.File] = &verification{seen: map[string]struct{}{}}
			offset = 0
		case cursorRestart:
			// 只差收尾的不必重发：趁重连再试一次，不成由 retryFinish 接着做
			if rs := t.resetting[r.File]; rs == nil || !rs.done {
				offset = restartOffset
			} else if err := s.finishResetLocked(ctx, t, r.File); err != nil {
				slog.Debug("threads: 重连时收尾 entries.reset_done 失败", "thread", t.id, "file", r.File, "err", err)
			}
		}
		if s.owesReset(t.id, r.File) { // tailer 若也重启过，就不记得文件被重写了
			offset = restartOffset
		}
		cur := apigen.LinkCtlEntryCursor{File: r.File, Offset: offset}
		if offset == r.ByteOffset && r.Digest != "" {
			cur.Digest = &r.Digest
		}
		res.Cursors = append(res.Cursors, cur)
	}
	return res, nil
}

// cursor 返回文件的复制游标；还没有时为零值。
func (s *Service) cursor(ctx context.Context, q *db.Queries, threadID, file string) (db.EntryCursor, error) {
	c, err := q.GetEntryCursor(ctx, db.GetEntryCursorParams{ThreadID: threadID, File: file})
	if errors.Is(err, sql.ErrNoRows) {
		return db.EntryCursor{}, nil
	}
	return c, err
}

// digestAfter 返回入库 p 之后的内容校验值；prev 是 p 之前的（” = 不知道，从头开始的一批除外）。
func digestAfter(prev string, p *apigen.LinkCtlEntriesAppendParams) string {
	d := sessiondigest.Resume(prev)
	if p.BaseOffset == 0 {
		d = sessiondigest.New()
	}
	if d == nil {
		return ""
	}
	for _, l := range p.Lines {
		d.Add([]byte(l))
	}
	return d.Sum()
}

// onAppend 按 D 节入库：baseOffset 必须等于游标，否则要求从游标重发。
func (s *Service) onAppend(ctx context.Context, orbID string, params json.RawMessage) (any, error) {
	var p apigen.LinkCtlEntriesAppendParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, &link.CtlError{Code: link.CodeInvalidParams, Message: err.Error()}
	}
	if p.File == "" || p.EndOffset < p.BaseOffset {
		return nil, &link.CtlError{Code: link.CodeInvalidParams, Message: "invalid file or offsets"}
	}
	t, err := s.ownThread(ctx, orbID, p.ThreadID)
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	// 上一次 entries.reset 没能落库：先补做。仍失败就回错误，tailer 保持待重置、稍后整个重来。
	// 不能让它从旧游标续传，否则新文件前面的部分再也不会补上。
	if err := s.redoResetLocked(ctx, t, p.File); err != nil {
		return nil, err
	}
	c, err := s.cursor(ctx, s.st.Q, t.id, p.File)
	if err != nil {
		return nil, err
	}
	cur := c.ByteOffset
	if v := t.verifying[p.File]; v != nil {
		return s.verifyLocked(ctx, t, p, v, cur)
	}
	if h, held := t.held[p.File]; held || (t.forking > 0 && isMainFile(p.File) && cur == 0 && p.BaseOffset == 0 && t.resetting[p.File] == nil) {
		// fork_from 在途时新出现的主会话文件多半是其产物：先暂存（不推进游标），应答后再决定丢弃或入库
		switch {
		case p.BaseOffset == 0:
			h = []apigen.LinkCtlEntriesAppendParams{p}
		case len(h) > 0 && p.BaseOffset == h[len(h)-1].EndOffset:
			h = append(h, p)
		default:
			delete(t.held, p.File)
			return apigen.LinkCtlEntriesAppendResult{Accepted: false, Offset: 0}, nil
		}
		t.held[p.File] = h
		return apigen.LinkCtlEntriesAppendResult{Accepted: true, Offset: p.EndOffset}, nil
	}
	if p.BaseOffset != cur {
		return apigen.LinkCtlEntriesAppendResult{Accepted: false, Offset: cur}, nil
	}
	if t.ignored[p.File] {
		err := s.st.Q.UpsertEntryCursor(ctx, db.UpsertEntryCursorParams{ThreadID: t.id, File: p.File, ByteOffset: p.EndOffset})
		return apigen.LinkCtlEntriesAppendResult{Accepted: err == nil, Offset: p.EndOffset}, err
	}
	res, err := s.ingestLocked(ctx, t, orbID, p, digestAfter(c.Digest, &p))
	if err != nil {
		return nil, err
	}
	s.nudgeFinishLocked(ctx, t)
	return res, nil
}

// endForkLocked 在 fork_from 结束（成功或失败）后调用（持有 t.mu）：产物文件 product 此后一律丢弃；
// 最后一个在途 fork 结束时，其余暂存的文件按序补入库。
func (s *Service) endForkLocked(ctx context.Context, t *thread, product string) {
	t.forking--
	if product != "" {
		t.ignored[product] = true
		if h := t.held[product]; len(h) > 0 {
			_ = s.st.Q.UpsertEntryCursor(ctx, db.UpsertEntryCursorParams{ThreadID: t.id, File: product, ByteOffset: h[len(h)-1].EndOffset})
		}
		delete(t.held, product)
	}
	if t.forking > 0 {
		return
	}
	for file, h := range t.held {
		delete(t.held, file)
		digest := ""
		for _, p := range h {
			digest = digestAfter(digest, &p)
			if _, err := s.ingestLocked(ctx, t, t.orbID, p, digest); err != nil {
				slog.Warn("threads: 补入暂存的会话文件失败", "thread", t.id, "file", file, "err", err)
				break
			}
		}
	}
}

// ingestLocked 把一批已通过游标校验的行入库并推送（持有 t.mu）；digest 是入库后的内容校验值，随游标一起提交。
// 条目、游标、活动叶子、自动标题与最近消息时间在同一事务里提交（CP6）：tailer 只会从已推进的游标续传，
// 叶子若在事务外单独写、写失败或在两者之间重启，就再也不会被补上。内存状态与推送在提交成功后才更新。
func (s *Service) ingestLocked(ctx context.Context, t *thread, orbID string, p apigen.LinkCtlEntriesAppendParams, digest string) (apigen.LinkCtlEntriesAppendResult, error) {
	type ingested struct {
		parsed *ParsedEntry
		seq    int64
		// user：主会话文件里新写入、落在活动分支上的 role = user 条目（交给 MessageObserver）
		user bool
		// embeds：推送前要查出该条目登记的快照（带了 embeds 的消息，或重发的可带快照的消息——库里可能有首次的快照）
		embeds bool
	}
	if t.veiled != nil {
		lines, err := s.veilLines(ctx, p.Lines)
		if err != nil {
			return apigen.LinkCtlEntriesAppendResult{}, err
		}
		p.Lines, p.Embeds = lines, nil // 快照是文件原文，遮不了
	}
	main := isMainFile(p.File)
	resending := t.resetting[p.File]
	var resentSeq int64
	prevLast := t.lastSeq
	now := s.now()
	leaf := t.leaf
	titled, leafJumped, roleMoved, roleChanged := false, false, false, false
	var jumped []string
	var lastMsg, lastPrompt *int64
	var rev int64
	// 先在写事务外解析 JSON 与扫描 blob 引用，缩短 SQLite 写锁持有时间。
	// embeds（M51）先校验、按行分组，只有解析成功的助手消息与工具结果（录屏）行可以带；lineEmbeds 与 parsed 按下标对齐（没有任何快照时为 nil）。
	byLine := embedsByLine(p.Embeds, len(p.Lines))
	parsed := make([]ParsedEntry, 0, len(p.Lines))
	var lineEmbeds [][]apigen.EntryEmbed
	for i, line := range p.Lines {
		pe, err := ParseLine(line)
		if err != nil {
			slog.Warn("threads: 跳过无法解析的会话行", "thread", t.id, "file", p.File, "err", err)
			continue
		}
		if pe.Assistant && t.drainingCheck.Load() {
			// 中止可能留下半条回复。仍走原来的条目去重和用量重算，不让正文或工具出现在检查过程里。
			var entry, msg map[string]json.RawMessage
			if err := json.Unmarshal(pe.Payload, &entry); err != nil {
				return apigen.LinkCtlEntriesAppendResult{}, err
			}
			if err := json.Unmarshal(entry["message"], &msg); err != nil {
				return apigen.LinkCtlEntriesAppendResult{}, err
			}
			msg["content"] = json.RawMessage(`[]`)
			entry["message"], _ = json.Marshal(msg)
			pe.Payload, _ = json.Marshal(entry)
			pe.BlobRefs = nil
		}
		parsed = append(parsed, pe)
		es := byLine[i]
		switch {
		case libraryMediaOnly(t.kind, t.research): // 不采信上报的
			es = nil
			if pe.Assistant {
				es = s.replyEmbeds(ctx, t.id, pe.Payload)
			}
		case main && t.main && pe.Assistant && s.lib != nil && strings.Contains(line, "~/library/"):
			es = s.speechEmbeds(ctx, t.id, pe.Payload, es)
		}
		if len(es) > 0 && pe.canEmbed() {
			if lineEmbeds == nil {
				lineEmbeds = make([][]apigen.EntryEmbed, len(p.Lines))
			}
			lineEmbeds[len(parsed)-1] = es
		}
	}
	var embedBlobs []string
	// 只记录实际需要推送的行和序号，提交后再组装 Entry，不在写事务中复制整批解析结果。
	out := make([]ingested, 0, len(parsed))
	var billed []db.InsertUsageBillingParams
	var bounds [4]resultBoundary
	var recovery recoveryBatch
	var checking *db.RegisterThreadRecoveryParams
	var groupStopped []string
	trackRecovery := s.cfg.RecoveryQuota != nil && main && resending == nil && t.kind == KindWork && !t.hidden && !t.main && t.archivedAt == nil
	err := s.st.BatchTx(ctx, len(parsed), func(q *db.Queries) error {
		if resending != nil {
			resentSeq = resending.seq
			bounds = resending.bounds
		}
		for i := range parsed {
			pe := &parsed[i]
			var old []byte
			var released []factRef
			moved := false
			var previous int64
			if resending != nil {
				e, err := q.GetEntry(ctx, db.GetEntryParams{ThreadID: t.id, File: p.File, EntryID: pe.EntryID})
				switch {
				case errors.Is(err, sql.ErrNoRows):
				case err != nil:
					return err
				case e.Seq < resentSeq:
					// 它前面有新插入的条目：换到新 seq，库里的先后与文件一致
					if released, err = deleteFactsAt(ctx, q, t.id, e.Seq); err != nil {
						return err
					}
					if err := q.DeleteEntryAt(ctx, db.DeleteEntryAtParams{ThreadID: t.id, Seq: e.Seq}); err != nil {
						return err
					}
					moved, previous = true, e.Seq
				default:
					old = e.Payload
				}
			}
			seq, err := q.UpsertEntry(ctx, db.UpsertEntryParams{
				ThreadID: t.id, File: p.File, EntryID: pe.EntryID, ParentID: pe.ParentID, Type: pe.Type, Ts: pe.TS, Payload: pe.Payload,
			})
			if err != nil {
				return err
			}
			if moved && main {
				for i, b := range bounds {
					if previous <= b.original && previous > b.nearest {
						bounds[i].nearest, bounds[i].mapped = previous, seq
					}
				}
			}
			resentSeq = seq
			isNew := seq > prevLast
			var embeds []apigen.EntryEmbed
			if lineEmbeds != nil {
				embeds = lineEmbeds[i]
			}
			// 快照先于「内容未变就跳过」写入：旧 orbd 入库过的条目在 reset 重发时也能补上快照；已有的不覆盖（第一次为准）。
			// 新登记的 sha 同一事务登记到线程上（线程删除前不回收），提交后与正文里的 blob 引用一起拉取
			for _, e := range embeds {
				n, err := q.InsertEntryEmbed(ctx, db.InsertEntryEmbedParams{
					ThreadID: t.id, EntryID: pe.EntryID, Target: e.Target, Sha256: e.Sha256, Size: e.Size, Mime: e.Mime, Name: e.Name, CreatedAt: now,
				})
				if err != nil {
					return err
				}
				if n == 0 {
					continue
				}
				if err := q.InsertBlobRef(ctx, db.InsertBlobRefParams{Sha256: e.Sha256, ThreadID: t.id}); err != nil {
					return err
				}
				embedBlobs = append(embedBlobs, e.Sha256)
			}
			if !isNew && old != nil && string(old) == string(pe.Payload) {
				continue
			}
			if !isNew && old != nil { // reset 重发且内容变了：先清掉该条目旧的派生行
				if released, err = deleteFactsAt(ctx, q, t.id, seq); err != nil {
					return err
				}
			}
			if err := writeFacts(ctx, q, t.id, seq, p.File, *pe, now); err != nil {
				return err
			}
			if isNew {
				if b, ok := s.billingOf(orbID, pe, now); ok {
					billed = append(billed, b)
				}
			}
			// 新内容不再产出的旧键回到仍持有它的副本上
			if err := restoreFacts(ctx, q, released, now); err != nil {
				return err
			}
			// 条目引用的 blob 登记到线程上，与条目同一事务：线程删除前 blob 不会被回收（blobgc.go）
			for _, sha := range pe.BlobRefs {
				if err := q.InsertBlobRef(ctx, db.InsertBlobRefParams{Sha256: sha, ThreadID: t.id}); err != nil {
					return err
				}
			}
			out = append(out, ingested{parsed: pe, seq: seq,
				user:   main && isNew && !moved && !pe.OffBranch && pe.TurnTS != nil && !strings.HasPrefix(pe.EntryID, "__"),
				embeds: pe.canEmbed() && (len(embeds) > 0 || !isNew || moved)})
			if !main {
				continue
			}
			if title := cleanTitle(pe.Title); title != "" {
				n, err := q.SetThreadAutoTitle(ctx, db.SetThreadAutoTitleParams{Title: title, UpdatedAt: now, ID: t.id})
				if err != nil {
					return err
				}
				titled = titled || n > 0
			}
			synthetic := strings.HasPrefix(pe.EntryID, "__")
			// 顺着叶子接上的普通条目不改变来源；原位改写、换了位置、接到别处或另起文件的，活动分支可能经过别的来源记录
			roleMoved = roleMoved || !synthetic && (movesRole(*pe) || !isNew || moved || !pe.OffBranch && !eqPtr(pe.ParentID, leaf))
			if isNew && !synthetic {
				if pe.OffBranch {
					// 写在活动分支之外的条目（迟到的 model_usage、oryn-leaf 等）不把自身当作叶子；它记下的叶子为 null 即空分支。
					// 若它把叶子移离紧前位置（如 oryn-leaf 落盘切换），随同一事务递增 transcript_rev，避免应答前崩溃漏掉版本推进。
					next := orEmptyLeaf(pe.ActiveLeaf)
					if !eqPtr(next, leaf) {
						leafJumped = true
						// 只看最后一次切换之后的新失败，批次边界不能改变是否登记。
						recovery = recoveryBatch{input: recovery.input}
						jumped = append(jumped, *next)
					}
					leaf = next
				} else {
					id := pe.EntryID
					leaf = &id
				}
			}
			// 主人运行技能没有配套的 user 消息。只推进时间，不把技能正文交给消息观察者。
			ownerSkill := false
			if isNew && !synthetic && !pe.OffBranch && pe.Type == "custom_message" {
				_, args, ok := transcript.OwnerSkill(transcript.Entry{Type: pe.Type, Payload: pe.Payload})
				ownerSkill = ok && !transcript.IsAutomatedPrompt(args)
			}
			if isNew && (pe.Type == "message" || ownerSkill) {
				if trackRecovery && !synthetic && !pe.OffBranch {
					recovery.input = recovery.input || pe.TurnTS != nil || ownerSkill
					if pe.Assistant {
						if pe.stopReason == "stop" || pe.stopReason == "length" {
							recovery.completed = true
						}
						recovery.answered = recovery.answered || recovery.completed || pe.stopReason == "toolUse"
					}
					if pe.Assistant || pe.TurnTS != nil || ownerSkill {
						recovery.last = pe
					}
				}
				ts := now
				if pe.TS != nil {
					ts = *pe.TS
				}
				lastMsg = &ts
				if pe.TurnTS != nil || ownerSkill {
					// 用户消息（提示）另记 last_prompt_at：侧栏按它排序，agent 的回复与工具调用不让线程重排
					lastPrompt = &ts
				}
			}
		}
		if resending != nil && main && bounds != resending.bounds {
			// 第一批重发可能让起点和终点暂时落在同一行，下一批要分别推进。
			old := resending.bounds
			if err := q.MoveResultBoundary(ctx, db.MoveResultBoundaryParams{
				ThreadID: t.id, OldFrom: old[0].mapped, NewFrom: bounds[0].mapped,
				OldEnd: old[1].mapped, NewEnd: bounds[1].mapped,
				OldActive: old[2].mapped, NewActive: bounds[2].mapped,
				OldCollect: old[3].mapped, NewCollect: bounds[3].mapped,
			}); err != nil {
				return err
			}
		}
		if len(out) > 0 && main {
			if err := q.SetThreadLeaf(ctx, db.SetThreadLeafParams{LeafEntryID: leaf, ID: t.id}); err != nil {
				return err
			}
			if roleMoved || leafJumped {
				var err error
				if roleChanged, err = syncRole(ctx, q, t.id, leaf); err != nil {
					return err
				}
			}
			if leafJumped {
				var err error
				if err = resetResultBranch(ctx, q, t.id); err != nil {
					return err
				}
				if rev, err = q.BumpTranscriptRev(ctx, t.id); err != nil {
					return err
				}
			}
		}
		if trackRecovery && (recovery.last != nil || leafJumped) {
			var err error
			checking, err = ingestRecovery(ctx, q, t, p.File, recovery, leafJumped, now, &groupStopped)
			if err != nil {
				return err
			}
		}
		if lastMsg != nil {
			if err := q.TouchThreadLastMessage(ctx, db.TouchThreadLastMessageParams{LastMessageAt: lastMsg, LastPromptAt: lastPrompt, ID: t.id}); err != nil {
				return err
			}
		}
		return q.UpsertEntryCursor(ctx, db.UpsertEntryCursorParams{ThreadID: t.id, File: p.File, ByteOffset: p.EndOffset, Digest: digest})
	})
	if err != nil {
		return apigen.LinkCtlEntriesAppendResult{}, err
	}
	if resending != nil {
		resending.seq = resentSeq
		resending.bounds = bounds
	}
	// 同一 ID 可原位覆盖父链、类型或正文，不能只靠 lastSeq / transcriptRev 判新旧。
	if main && len(parsed) > 0 {
		t.trailSeqs = nil
	}
	if s.afterIngestCommit != nil {
		s.afterIngestCommit()
	}
	if len(groupStopped) > 0 {
		s.go_(func(ctx context.Context) {
			for _, id := range groupStopped {
				s.publishParent(ctx, id)
			}
		})
	}
	if checking != nil && !recoveryBusy(t) {
		s.go_(func(ctx context.Context) {
			r := db.ThreadRecovery{ThreadID: t.id, ID: checking.ID, Revision: 1, File: checking.File, EntryID: checking.EntryID, Provider: checking.Provider, Model: checking.Model, Since: checking.Since}
			w := recoveryWorker{s: s, now: s.now}
			if err := w.checkInitialRecovery(ctx, t, r); err != nil && ctx.Err() == nil {
				slog.Warn("核对首次额度失败", "thread", t.id, "err", err)
			}
		})
	}
	s.writeBilling(ctx, orbID, billed)

	var blobs []string
	var msgs []UserMessage
	var embedIDs []string
	entries := make([]Entry, 0, len(out))
	for _, in := range out {
		pe := in.parsed
		entry := Entry{Seq: in.seq, File: p.File, EntryID: pe.EntryID, ParentID: pe.ParentID, Type: pe.Type, TS: pe.TS, Payload: transcript.WithoutTrace(pe.Payload)}
		entries = append(entries, entry)
		t.lastSeq = max(t.lastSeq, in.seq)
		blobs = append(blobs, pe.BlobRefs...)
		if in.embeds {
			embedIDs = append(embedIDs, pe.EntryID)
		}
		if main {
			t.live.ApplyEntry(pe.EntryID, pe.Type, pe.Payload)
		}
		if in.user {
			msgs = appendUserMessage(msgs, entry, *pe.TurnTS, now)
		}
	}
	blobs = append(blobs, embedBlobs...)
	// 推送的条目带上库里登记的快照（第一次为准，不一定是本批上报的）；查不到只记日志，条目照常推送，客户端回落到活读
	by, err := EmbedsOf(ctx, s.st.Q, t.id, embedIDs)
	if err == nil {
		by, err = s.visibleEmbeds(ctx, t.id, libraryMediaOnly(t.kind, t.research), by)
	}
	if err != nil {
		slog.Warn("threads: 读取条目快照失败", "thread", t.id, "err", err)
	} else if len(by) > 0 {
		for i := range entries {
			if entries[i].Type == "message" {
				entries[i].Embeds = by[entries[i].EntryID]
			}
		}
	}
	// 先登记缺失 blob 的拉取，再推送条目：客户端收到条目后立即请求的 GET blobs/{sha} 能等到在途的拉取
	if len(blobs) > 0 {
		s.fetchBlobs(orbID, blobs)
	}
	if err == nil {
		s.warmVideoPosters(by)
	}
	if len(entries) > 0 && main && leafJumped {
		// 离分支标记把叶子移到别的分支或空分支：同 switchLeafLocked，以新版本发 transcript.reset，
		// 避免先经 Entries 触发匿名连接以旧版本重建；私有与匿名端收到 reset 后均按新版本整段重拉。
		published := roleChanged || !eqPtr(leaf, t.leaf)
		s.announceTranscriptLocked(ctx, t, leaf, rev, roleChanged)
		t.recordIngestedLeafJumpsLocked(jumped, rev)
		if !published && (titled || lastMsg != nil) {
			s.publish(ctx, t.id)
		}
	} else {
		if len(entries) > 0 && main {
			t.leaf = leaf
		}
		// 每批的 lastSeq 是该批覆盖到的游标：本次之前的条目早已推送，本次新条目的 seq 递增，
		// 因此 ≤ max(prevLast, 本批及之前各批的最大 seq) 的条目都已送达（CP2）
		covered := prevLast
		for i := 0; i < len(entries); i += entriesBatch {
			batch := entries[i:min(i+entriesBatch, len(entries))]
			for _, e := range batch {
				covered = max(covered, e.Seq)
			}
			s.out().Entries(t.id, batch, t.leaf, covered)
		}
		if titled || lastMsg != nil || roleChanged {
			s.publish(ctx, t.id)
		}
	}
	s.recompute(ctx, t)
	if titled {
		t.titlePending = false
		notifyTitle(s.observer(), t.id)
	}
	if len(entries) > 0 {
		if mo, ok := s.observer().(MessageObserver); ok && len(msgs) > 0 {
			mo.UserMessagesAppended(t.id, msgs)
		}
		s.observer().EntriesAppended(t.id)
	}
	if t.draftsWait {
		s.draftsFollowLeafLocked(ctx, t)
	}
	return apigen.LinkCtlEntriesAppendResult{Accepted: true, Offset: p.EndOffset}, nil
}

// verifyLocked 把 tailer 从 0 重读的一批行与库里比较（迁移 0170、0171 标为待核对的文件，每个文件一次；持有 t.mu）。
// 比较条目 id、正文与先后，不看条数或偏移；只读库、不推送。一致则清除标记、记下校验值并从原游标续传；不一致就让 tailer 整文件重发，
// 标记留到重发完成，中途断开或写库失败时下次连接重新核对。
func (s *Service) verifyLocked(ctx context.Context, t *thread, p apigen.LinkCtlEntriesAppendParams, v *verification, cur int64) (any, error) {
	if p.BaseOffset != v.offset {
		return apigen.LinkCtlEntriesAppendResult{Accepted: false, Offset: v.offset}, nil
	}
	known, same, err := s.matchesFile(ctx, t.id, p, v, cur)
	if err != nil {
		return nil, err
	}
	if !same {
		slog.Info("threads: 会话文件与已入库的条目不一致，整文件重发", "thread", t.id, "file", p.File)
		delete(t.verifying, p.File)
		return apigen.LinkCtlEntriesAppendResult{Accepted: false, Offset: restartOffset}, nil
	}
	digest := digestAfter(v.digest, &apigen.LinkCtlEntriesAppendParams{BaseOffset: p.BaseOffset, Lines: p.Lines[:known]})
	if p.EndOffset < cur {
		v.offset, v.digest = p.EndOffset, digest
		return apigen.LinkCtlEntriesAppendResult{Accepted: true, Offset: p.EndOffset}, nil
	}
	if err := s.st.Q.VerifyEntryCursor(ctx, db.VerifyEntryCursorParams{ThreadID: t.id, File: p.File, Digest: digest}); err != nil {
		return nil, err
	}
	delete(t.verifying, p.File)
	return apigen.LinkCtlEntriesAppendResult{Accepted: p.EndOffset == cur, Offset: cur}, nil
}

// matchesFile 报告这批行里位于游标 cur 之前的部分（前 known 行）是否与库里一致；到达 cur 时另查库里有没有文件里已不存在的条目。
func (s *Service) matchesFile(ctx context.Context, threadID string, p apigen.LinkCtlEntriesAppendParams, v *verification, cur int64) (known int, same bool, err error) {
	q := s.st.Reader()
	pos := p.BaseOffset
	for _, line := range p.Lines {
		if pos >= cur {
			break
		}
		known++
		pos += int64(len(line)) + 1
		payload := []byte(strings.TrimRight(line, "\r\n"))
		pe, err := parseEntry(payload)
		if err != nil || pe.EntryID == EntryIDTitle { // 标题槽由 omp 原地改写，不重发，库里可以是旧标题
			continue
		}
		e, err := q.GetEntry(ctx, db.GetEntryParams{ThreadID: threadID, File: p.File, EntryID: pe.EntryID})
		if errors.Is(err, sql.ErrNoRows) {
			return 0, false, nil
		}
		if err != nil {
			return 0, false, err
		}
		if !bytes.Equal(e.Payload, payload) {
			return 0, false, nil
		}
		if _, dup := v.seen[pe.EntryID]; dup {
			continue
		}
		if e.Seq <= v.seq {
			return 0, false, nil
		}
		v.seen[pe.EntryID], v.seq = struct{}{}, e.Seq
	}
	if p.EndOffset >= cur {
		n, err := q.CountFileEntries(ctx, db.CountFileEntriesParams{ThreadID: threadID, File: p.File})
		if err != nil || n != int64(len(v.seen)) {
			return 0, false, err
		}
	}
	return known, true, nil
}

// onReset 处理会话文件被重写的通知。通知没有应答：失败时记下来，随后的 append 或 reset_done 先补做。
// 只记在内存里就够：控制面重启会断开 link，tailer 的重发随之失败，它保持待重置、重连后再发一次 entries.reset。
func (s *Service) onReset(ctx context.Context, orbID string, params json.RawMessage) {
	var p apigen.LinkCtlEntriesResetParams
	if json.Unmarshal(params, &p) != nil {
		return
	}
	t, err := s.ownThread(ctx, orbID, p.ThreadID)
	if err == nil {
		t.mu.Lock()
		defer t.mu.Unlock()
		err = s.resetLocked(ctx, t, p.File)
	}
	if ce := (*link.CtlError)(nil); err == nil || errors.As(err, &ce) && ce.Code == "foreign_thread" {
		return
	}
	k := entryFile{p.ThreadID, p.File}
	s.mu.Lock()
	owed := s.resetOwed[k]
	s.resetOwed[k] = true
	s.mu.Unlock()
	if !owed { // tailer 每隔几秒整个重来一次，只记第一次
		slog.Warn("threads: entries.reset 失败，欠着等重发时补做", "thread", p.ThreadID, "file", p.File, "err", err)
	}
}

// owesReset 报告文件的 entries.reset 是否没能落库、还欠着补做。
func (s *Service) owesReset(threadID, file string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.resetOwed[entryFile{threadID, file}]
}

// redoResetLocked 补做没能落库的 entries.reset；没有欠着的就什么也不做（持有 t.mu）。
func (s *Service) redoResetLocked(ctx context.Context, t *thread, file string) error {
	if !s.owesReset(t.id, file) {
		return nil
	}
	return s.resetLocked(ctx, t, file)
}

// resetLocked 把文件的现有条目标为 stale、游标归零并记下「重发未完成」（持有 t.mu）。旧条目留到 reset_done 才删。
func (s *Service) resetLocked(ctx context.Context, t *thread, file string) error {
	rs := &resend{}
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		if isMainFile(file) && s.results.Load() != nil {
			// 上一轮重发只完成了一部分，旧序号和新序号已经混在一起；重启后也以库里的游标为准。
			again, err := q.MainResending(ctx, t.id)
			if err != nil {
				return err
			}
			if again {
				if err := q.ForgetResultBoundary(ctx, t.id); err != nil {
					return err
				}
			}
			row, err := q.ResultBounds(ctx, t.id)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			for i, v := range []*int64{&row.FromSeq, &row.EndSeq, row.ActiveFrom, row.CollectFrom} {
				if v != nil {
					rs.bounds[i] = resultBoundary{original: *v, mapped: *v}
				}
			}
		}
		if _, err := q.MarkEntriesStale(ctx, db.MarkEntriesStaleParams{ThreadID: t.id, File: file}); err != nil {
			return err
		}
		return q.RestartEntryCursor(ctx, db.RestartEntryCursorParams{ThreadID: t.id, File: file})
	})
	if err != nil {
		return err
	}
	t.resetting[file] = rs
	delete(t.verifying, file)
	s.mu.Lock()
	delete(s.resetOwed, entryFile{t.id, file})
	s.mu.Unlock()
	return nil
}

func (s *Service) onResetDone(ctx context.Context, orbID string, params json.RawMessage) {
	var p apigen.LinkCtlEntriesResetDoneParams
	if json.Unmarshal(params, &p) != nil {
		return
	}
	t, err := s.ownThread(ctx, orbID, p.ThreadID)
	if err != nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	// 重写后的文件没有完整的行时，reset 之后直接就是 reset_done
	if err := s.redoResetLocked(ctx, t, p.File); err != nil {
		slog.Warn("threads: 补做 entries.reset 失败", "thread", t.id, "file", p.File, "err", err)
		return
	}
	rs := t.resetting[p.File]
	if rs == nil {
		return
	}
	rs.done = true
	if err := s.finishResetLocked(ctx, t, p.File); err != nil {
		slog.Warn("threads: entries.reset_done 失败，稍后重做收尾", "thread", t.id, "file", p.File, "err", err)
		if rs.retry == 0 {
			s.retryFinishLocked(t, p.File, rs)
		}
	}
}

// finishResetLocked 收尾一次整文件重发：删掉没有重发到的旧条目、清除游标上的「重发未完成」（持有 t.mu）。
func (s *Service) finishResetLocked(ctx context.Context, t *thread, file string) error {
	if err := s.rewriteTranscriptLocked(ctx, t, file, false); err != nil {
		return err
	}
	delete(t.resetting, file)
	s.observer().EntriesAppended(t.id)
	return nil
}

// retryFinishLocked 排下一次收尾（持有 t.mu）。reset_done 只来一次，之后可能再没有别的事件，欠着的收尾不能丢：
// 一直做到成功、文件又被重写或线程被删除，间隔逐步拉长。每个文件只有这一条链在跑；到达最长间隔时记一条错误，此后不再重复记。
// 控制面重启时内存里的都没了，由游标上的「重发未完成」让 tailer 整个重来。
func (s *Service) retryFinishLocked(t *thread, file string, rs *resend) {
	rs.retry = min(max(2*rs.retry, finishRetryMin), finishRetryMax)
	rs.nudged = false
	time.AfterFunc(rs.retry, func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if s.ctx.Err() != nil || !s.loaded(t) || t.resetting[file] != rs {
			return
		}
		err := s.finishResetLocked(s.ctx, t, file)
		if err == nil {
			slog.Info("threads: 已补上 entries.reset_done 的收尾", "thread", t.id, "file", file)
			return
		}
		capped := rs.retry == finishRetryMax
		s.retryFinishLocked(t, file, rs)
		if !capped && rs.retry == finishRetryMax {
			slog.Error("threads: entries.reset_done 一直写不进库，网页上会多出已被改写掉的旧条目；标记保留，继续按最长间隔重做",
				"thread", t.id, "file", file, "every", finishRetryMax, "err", err)
		}
	})
}

// nudgeFinishLocked 在本线程刚有内容入库（数据库可写了）时把欠着的收尾提前做掉，每个重做间隔至多一次（持有 t.mu）。
func (s *Service) nudgeFinishLocked(ctx context.Context, t *thread) {
	for file, rs := range t.resetting {
		if rs.done && !rs.nudged {
			rs.nudged = true
			_ = s.finishResetLocked(ctx, t, file) // 不成由 retryFinishLocked 接着做、记日志
		}
	}
}

// loaded 报告 t 是否仍是该线程的内存状态（线程删除后不是）。
func (s *Service) loaded(t *thread) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.threads[t.id] == t
}

// rewriteTranscriptLocked 删除文件中仍为 stale 的条目（mark 为真时先把它的全部条目标为 stale，即整体移除），
// 若活动叶子随之消失则改指最新的主会话条目，并把转录版本加一——同一事务内完成；随后广播 transcript.reset，
// 已缓存旧条目（或在断线期间错过了改写）的客户端据此整线程重拉（CP11）。调用方持有 t.mu。
func (s *Service) rewriteTranscriptLocked(ctx context.Context, t *thread, file string, mark bool) error {
	leaf := t.leaf
	var rev int64
	var roleChanged bool
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		leaf = t.leaf
		if mark {
			if _, err := q.MarkEntriesStale(ctx, db.MarkEntriesStaleParams{ThreadID: t.id, File: file}); err != nil {
				return err
			}
		}
		if _, err := q.DeleteStaleEntries(ctx, db.DeleteStaleEntriesParams{ThreadID: t.id, File: file}); err != nil {
			return err
		}
		if err := q.SettleEntryCursor(ctx, db.SettleEntryCursorParams{ThreadID: t.id, File: file}); err != nil {
			return err
		}
		if err := deleteOrphanFacts(ctx, q, t.id, s.now()); err != nil {
			return err
		}
		if leaf != nil && *leaf != "" { // 空分支没有叶子条目可失效
			n, err := q.EntryIDExists(ctx, db.EntryIDExistsParams{ThreadID: t.id, EntryID: *leaf})
			if err != nil {
				return err
			}
			if n == 0 {
				id, err := q.LastMainEntryID(ctx, t.id)
				switch {
				case errors.Is(err, sql.ErrNoRows):
					leaf = nil
				case err != nil:
					return err
				default:
					leaf = &id
				}
				if err := q.SetThreadLeaf(ctx, db.SetThreadLeafParams{LeafEntryID: leaf, ID: t.id}); err != nil {
					return err
				}
			}
		}
		var err error
		if roleChanged, err = syncRole(ctx, q, t.id, leaf); err != nil {
			return err
		}
		if !eqPtr(leaf, t.leaf) {
			if err = resetResultBranch(ctx, q, t.id); err != nil {
				return err
			}
		}
		rev, err = q.BumpTranscriptRev(ctx, t.id)
		return err
	})
	if err != nil {
		return err
	}
	s.announceTranscriptLocked(ctx, t, leaf, rev, roleChanged)
	return nil
}

// announceTranscriptLocked 在转录版本加一的事务提交后更新内存状态并广播 transcript.reset（叶子或模型 role 变了再推 index.patch）。
// 调用方持有 t.mu。
func (s *Service) announceTranscriptLocked(ctx context.Context, t *thread, leaf *string, rev int64, roleChanged bool) {
	leafChanged := !eqPtr(leaf, t.leaf)
	if leafChanged {
		s.resultBranchChanged(t)
	}
	t.trailSeqs = nil
	t.leaf, t.transcriptRev = leaf, rev
	s.out().TranscriptReset(t.id, rev)
	if leafChanged || roleChanged {
		s.publish(ctx, t.id)
	}
}

// orEmptyLeaf 把 omp 报告的叶子（null / 省略 = 叶子被清空）转成线程叶子：nil 记为 ""，即明确的空分支——
// 线程叶子里 nil 只表示「未知」（还没有条目），读的一方据此回落到最后一条（见 transcript.ActiveBranch）。
func orEmptyLeaf(leaf *string) *string {
	if leaf == nil {
		return new("")
	}
	return leaf
}

// switchLeafLocked 记下 switch_leaf 成功应答给出的叶子，或 navigate_tree 成功后内部 get_tree 查到的叶子。moved 为真（叶子离开了命令受理时的位置：
// 切到别的分支或退回祖先）时与转录重写走同一条路径：同一事务里写叶子并把转录版本加一，随后广播 transcript.reset——
// 只持有旧分支条目的客户端（其它窗口、断线中的匿名观众）重订阅 / 重连时版本不符，整线程按新分支重拉（B7）。
// 调用方持有 t.mu。
func (s *Service) switchLeafLocked(ctx context.Context, t *thread, leaf *string, moved bool) {
	var rev int64
	var roleChanged bool
	write := func(q *db.Queries) error {
		if moved {
			if err := resetResultBranch(ctx, q, t.id); err != nil {
				return err
			}
		}
		if err := q.SetThreadLeaf(ctx, db.SetThreadLeafParams{LeafEntryID: leaf, ID: t.id}); err != nil {
			return err
		}
		var err error
		roleChanged, err = syncRole(ctx, q, t.id, leaf)
		return err
	}
	if moved {
		err := s.st.Tx(ctx, func(q *db.Queries) error {
			if err := write(q); err != nil {
				return err
			}
			var err error
			rev, err = q.BumpTranscriptRev(ctx, t.id)
			return err
		})
		if err == nil {
			if eqPtr(leaf, t.leaf) {
				s.resultBranchChanged(t)
			}
			s.announceTranscriptLocked(ctx, t, leaf, rev, roleChanged)
			return
		}
		slog.Warn("threads: 切换分支后递增转录版本失败", "thread", t.id, "err", err)
	}
	t.trailSeqs = nil
	t.leaf = leaf
	if err := s.st.Tx(ctx, write); err != nil {
		slog.Warn("threads: 写入叶子失败", "thread", t.id, "err", err)
	} else if moved {
		s.resultBranchChanged(t)
	}
	s.publish(ctx, t.id)
}

// movesRole 报告条目本身是不是来源记录或模型切换。
func movesRole(e ParsedEntry) bool {
	if e.Type == "model_change" {
		return true
	}
	_, ok := transcript.ParseModelSource(transcript.Entry{Type: e.Type, Payload: e.Payload})
	return ok
}

// syncRole 按叶子 leaf 所在活动分支末端的来源记录更新线程行上的模型 role，报告有没有变。与条目、叶子的写入同一事务：
// 分开写时中途退出，已推进的游标不会让它再算一次。
func syncRole(ctx context.Context, q *db.Queries, threadID string, leaf *string) (bool, error) {
	role, alias, err := branchRole(ctx, q, threadID, leaf)
	if err != nil {
		return false, err
	}
	n, err := q.SetThreadModelRole(ctx, db.SetThreadModelRoleParams{ModelRole: optStr(role), ModelRoleAlias: optStr(alias), ID: threadID})
	return n > 0, err
}

// branchRole 读出叶子 leaf 所在活动分支末端仍然生效的模型 role 与 alias。
func branchRole(ctx context.Context, q *db.Queries, threadID string, leaf *string) (role, alias string, err error) {
	srcs, err := q.ListModelSourceEntries(ctx, db.ListModelSourceEntriesParams{ThreadID: threadID, UntilSeq: math.MaxInt64})
	if err != nil || len(srcs) == 0 {
		return "", "", err
	}
	bySeq := make(map[int64]transcript.Entry, len(srcs))
	for _, r := range srcs {
		bySeq[r.Seq] = transcript.Entry{Type: r.Type, Payload: r.Payload}
	}
	links, err := store.MainBranchLinks(ctx, q, threadID, math.MaxInt64)
	if err != nil {
		return "", "", err
	}
	var branch []transcript.Entry
	for _, seq := range transcript.BranchSeqs(links, leaf, func(e *transcript.Entry) bool { _, ok := bySeq[e.Seq]; return ok }) {
		branch = append(branch, bySeq[seq])
	}
	role, alias = transcript.CurrentRole(branch)
	return role, alias, nil
}

func copyStr(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// ingestedLeafJump 是已由 entries.append 离分支条目入库的一次叶子切换目标与提交后的转录版本。
type ingestedLeafJump struct {
	leaf string
	rev  int64
}

func isLeafCmd(cmdType string) bool {
	return cmdType == "switch_leaf" || cmdType == "navigate_tree" || cmdType == "get_tree"
}

func (t *thread) minPendingLeafRevBeforeLocked() (int64, bool) {
	var minRev int64
	found := false
	for _, p := range t.pending {
		if !isLeafCmd(p.cmdType) {
			continue
		}
		if !found || p.revBefore < minRev {
			minRev, found = p.revBefore, true
		}
	}
	return minRev, found
}

func (t *thread) pruneIngestedLeafJumpsLocked() {
	minRev, ok := t.minPendingLeafRevBeforeLocked()
	if !ok {
		t.ingestedLeafJumps = nil
		return
	}
	kept := t.ingestedLeafJumps[:0]
	for _, j := range t.ingestedLeafJumps {
		if j.rev > minRev {
			kept = append(kept, j)
		}
	}
	if len(kept) == 0 {
		t.ingestedLeafJumps = nil
		return
	}
	t.ingestedLeafJumps = kept
}

func (t *thread) recordIngestedLeafJumpsLocked(targets []string, rev int64) {
	minRev, ok := t.minPendingLeafRevBeforeLocked()
	if !ok || rev <= minRev {
		t.pruneIngestedLeafJumpsLocked()
		return
	}
	for _, target := range targets {
		t.ingestedLeafJumps = append(t.ingestedLeafJumps, ingestedLeafJump{leaf: target, rev: rev})
	}
	t.pruneIngestedLeafJumpsLocked()
}

// consumeIngestedLeafJumpLocked 匹配并消费在 revBefore 之后已由离分支标记入库的目标叶子切换。
// 即使之后已有新消息继续把 t.leaf 往前推进，仍能准确识别本次切换已入库并跳过迟到的 RPC 应答。
func (t *thread) consumeIngestedLeafJumpLocked(leaf *string, revBefore int64) bool {
	if leaf == nil {
		return false
	}
	target := *leaf
	for i, j := range t.ingestedLeafJumps {
		if j.rev > revBefore && j.leaf == target {
			t.ingestedLeafJumps = append(t.ingestedLeafJumps[:i], t.ingestedLeafJumps[i+1:]...)
			t.pruneIngestedLeafJumpsLocked()
			return true
		}
	}
	t.pruneIngestedLeafJumpsLocked()
	return false
}

// dropFile 删除线程中某文件的全部条目与游标，并丢弃之后对它的追加（fork share 回退时移走新线程里的产物）。
func (s *Service) dropFile(ctx context.Context, t *thread, file string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ignored[file] = true
	if err := s.rewriteTranscriptLocked(ctx, t, file, true); err != nil {
		slog.Warn("threads: 移除会话文件条目失败", "thread", t.id, "file", file, "err", err)
	}
}

// ---- blob ----

// BlobPath 返回 blob 在数据目录中的路径。
func (s *Service) BlobPath(sha string) string {
	return filepath.Join(s.cfg.DataDir, "blobs", sha[:2], sha)
}

// fetchBlobs 对库中缺失的 blob 发 blob.fetch；内容经 orbd 另开的 blob 流到达。
func (s *Service) fetchBlobs(orbID string, shas []string) {
	for _, sha := range shas {
		if _, err := s.st.Q.GetBlob(context.Background(), sha); err == nil {
			continue
		}
		s.mu.Lock()
		if _, busy := s.blobs[sha]; busy {
			s.mu.Unlock()
			continue
		}
		f := &blobFetch{orbID: orbID, done: make(chan struct{})}
		done := f.done
		s.blobs[sha] = f
		s.mu.Unlock()
		s.go_(func(ctx context.Context) {
			defer func() {
				s.mu.Lock()
				if s.blobs[sha] == f {
					delete(s.blobs, sha)
				}
				s.mu.Unlock()
				f.closeDone()
			}()
			ctl, ok := s.orbs.Ctl(orbID)
			if !ok {
				return
			}
			cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()
			var res apigen.LinkCtlBlobFetchResult
			if err := ctl.Call(cctx, "blob.fetch", apigen.LinkCtlBlobFetchParams{Sha256: sha}, &res); err != nil || !res.Found {
				if err != nil {
					slog.Warn("threads: blob.fetch 失败", "sha256", sha, "err", err)
				}
				return
			}
			select {
			case <-done:
			case <-cctx.Done():
				slog.Warn("threads: 等待 blob 流超时", "sha256", sha)
			}
		})
	}
}

// maxBlobBytes 是单个 blob 的上限。
const maxBlobBytes = 1 << 30

// onBlobStream 接收 blob 流：只接受本服务向该 orb 发出、仍在等待的 blob.fetch（M5：orb 不能主动往控制面
// 磁盘塞内容）；校验 sha256 与大小后写入 <data_dir>/blobs/<2>/<sha> 并登记 blobs 行。
func (s *Service) onBlobStream(ctx context.Context, orbID string, h link.StreamHeader, st *link.Stream) {
	s.mu.Lock()
	f := s.blobs[h.SHA256]
	if f == nil || f.orbID != orbID || f.claimed {
		s.mu.Unlock()
		slog.Warn("threads: 拒绝未请求的 blob 流", "orb", orbID, "sha256", h.SHA256)
		_ = st.Close()
		return
	}
	// 同一 fetch 只收一条流；接收期间登记保留，避免重复拉取
	f.claimed = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.blobs[h.SHA256] == f {
			delete(s.blobs, h.SHA256)
		}
		s.mu.Unlock()
		f.closeDone()
	}()
	if err := s.storeBlob(ctx, h.SHA256, h.Size, st); err != nil {
		slog.Warn("threads: 接收 blob 失败", "orb", orbID, "sha256", h.SHA256, "err", err)
	}
}

func (s *Service) storeBlob(ctx context.Context, sha string, size int64, r io.Reader) error {
	if len(sha) != 64 || strings.Trim(sha, "0123456789abcdef") != "" {
		return errors.New("invalid sha256")
	}
	if size < 0 || size > maxBlobBytes {
		return fmt.Errorf("invalid size %d", size)
	}
	if _, err := s.st.Q.GetBlob(ctx, sha); err == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(r, size))
		return nil
	}
	// 在途字节预算：先占额度再落盘，同时接收的 blob 合计不超过 maxBlobInflightBytes（等额度有上限，超时放弃这次拉取）
	wctx, cancel := context.WithTimeout(ctx, blobBudgetWait)
	err := s.blobBudget.acquire(wctx, size)
	cancel()
	if err != nil {
		return fmt.Errorf("blob inflight budget: %w", err)
	}
	defer s.blobBudget.release(size)
	path := s.BlobPath(sha)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), blobTmpPrefix+"*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	hsh := sha256.New()
	var head [512]byte
	n, err := io.ReadFull(io.LimitReader(r, size), head[:min(int64(len(head)), size)])
	if err != nil {
		f.Close()
		return err
	}
	_, _ = hsh.Write(head[:n])
	if _, err := f.Write(head[:n]); err != nil {
		f.Close()
		return err
	}
	m, err := io.Copy(io.MultiWriter(f, hsh), io.LimitReader(r, size-int64(n)))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if int64(n)+m != size {
		return fmt.Errorf("short blob: %d of %d bytes", int64(n)+m, size)
	}
	if got := hex.EncodeToString(hsh.Sum(nil)); got != sha {
		return fmt.Errorf("sha256 mismatch: got %s", got)
	}
	// 发布文件与登记行在 blobMu 下进行，回收（deleteBlob）同样持锁：删行与删文件之间不会插进一次重新发布
	s.blobMu.Lock()
	defer s.blobMu.Unlock()
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	return s.st.Q.InsertBlob(ctx, db.InsertBlobParams{Sha256: sha, Size: size, Mime: http.DetectContentType(head[:n]), CreatedAt: s.now()})
}

// blobWaitMax 是 Blob 等待在途 blob.fetch 的上限。
const blobWaitMax = 30 * time.Second

// Blob 返回 blob 元数据与文件路径；库中尚无而该 blob 正在从 orb 拉取时，等拉取结束（≤blobWaitMax）再查。
// 若无在途拉取，依次向引用该 blob 的线程所在 orb 与协调宿主中在线者按需补拉（入库后首次拉取因断链失败、
// 或历史会话中因早期未放行 blob.fetch 而缺失的图片；已提交的条目不会重发，只能在此回源）。
func (s *Service) Blob(ctx context.Context, sha string) (db.Blob, string, error) {
	deadline := time.NewTimer(blobWaitMax)
	defer deadline.Stop()
	var sources []string
	loaded := false
	var poll *time.Ticker
	defer func() {
		if poll != nil {
			poll.Stop()
		}
	}()
	for {
		b, err := s.st.Reader().GetBlob(ctx, sha)
		if err == nil {
			return b, s.BlobPath(sha), nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return b, "", err
		}
		s.mu.Lock()
		f := s.blobs[sha]
		s.mu.Unlock()
		if f == nil {
			if !loaded {
				loaded = true
				if sources, err = s.blobSources(ctx, sha); err != nil {
					return b, "", err
				}
			}
			fetched := false
			for len(sources) > 0 && !fetched {
				orbID := sources[0]
				sources = sources[1:]
				if _, ok := s.orbs.Ctl(orbID); ok {
					s.fetchBlobs(orbID, []string{sha})
					fetched = true
				}
			}
			if fetched {
				continue
			}
			return b, "", errf("not_found", "blob not found")
		}
		// TH1-16：等待在途拉取结束时不反复查询 SQLite；仅在登记被移除而未关闭 done 的兜底路径上每 200ms 检查一次内存表。
		if poll == nil {
			poll = time.NewTicker(200 * time.Millisecond)
		}
		for {
			select {
			case <-f.done:
				goto recheck
			case <-poll.C:
				s.mu.Lock()
				still := s.blobs[sha] == f
				s.mu.Unlock()
				if !still {
					goto recheck
				}
			case <-deadline.C:
				return b, "", errf("not_found", "blob not found")
			case <-ctx.Done():
				return b, "", ctx.Err()
			}
		}
	recheck:
	}
}

// blobSources 返回可按需补拉 blob 的 orb：引用它的线程所在 orb，其后是协调宿主（若不在其中）。
func (s *Service) blobSources(ctx context.Context, sha string) ([]string, error) {
	q := s.st.Reader()
	orbs, err := q.ListBlobRefOrbs(ctx, sha)
	if err != nil {
		return nil, err
	}
	if o, err := q.GetCoordinatorOrb(ctx); err == nil && !slices.Contains(orbs, o.ID) {
		orbs = append(orbs, o.ID)
	}
	return orbs, nil
}
