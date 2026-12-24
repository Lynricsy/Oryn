package memory

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 按项目停下后台外发。所有项目共用 bank `oryn`，中转收到的请求不带项目，只能从 Hindsight 正在跑哪些任务推断：任务在发出
// 第一个请求之前就已记成 processing。
//   - 写入任务的载荷里有标签，心智模型有自己的标签；属于关闭项目（或已删除的项目、已删除的 document）的一律推迟；
//   - 整理任务缺省一次处理整个 bank。有项目关着时关掉 Hindsight 的自动整理，由 SyncProjects 只对开着的项目与全局记忆
//     提交整理，这样关闭的项目不会连带停掉别人。这一步没做成时，整个 bank 的整理会被推迟，不会放行。

const (
	// maxOps 是一次读取某种状态的任务上限；Hindsight 每页最多 100 条。
	maxOps = 5000
	opPage = 100
	// maxOpFacts 是缓存的任务归属条数上限。
	maxOpFacts = 4096
)

// hsOp 是任务列表里的一条。
type hsOp struct {
	ID          string  `json:"id"`
	Type        string  `json:"task_type"`
	ModelID     string  `json:"mental_model_id"`
	NextRetryAt *string `json:"next_retry_at"`
}

// opFacts 是一个任务涉及的内容；任务提交后不再变化。
type opFacts struct {
	tags []string
	docs []string
	// whole 表示不限标签：要么处理整个 bank，要么没有标明。
	whole bool
	// batch 表示一个写入任务里有多份 document（见 batch.go）。
	batch bool
}

// projectScope 是当前哪些内容可以外发。
type projectScope struct {
	// open 是开着的项目的标签。
	open map[string]bool
	// off 表示有项目关着，或有已删除的项目还没清理完。
	off bool
	// gone 是正在删除、等着清掉排队写入的 document。
	gone map[string]bool
	// purging 是还有内容没删掉的标签（Hindsight 停着时忘掉的）：删完之前整理与刷新会把它们带出去。
	purging map[string]bool
}

func (s *Service) projectScope(ctx context.Context) (projectScope, error) {
	out := projectScope{open: map[string]bool{GlobalTag: true}, gone: map[string]bool{}, purging: map[string]bool{}}
	// 先读关闭与删除、再读开着的：期间被关掉的项目不会漏看
	rows, err := s.cfg.Q.ListMemoryProjects(ctx)
	if err != nil {
		return out, err
	}
	for _, r := range rows {
		out.off = out.off || r.Enabled == 0
	}
	deleted, err := s.cfg.Q.ListMemoryDeletedProjects(ctx)
	if err != nil {
		return out, err
	}
	out.off = out.off || len(deleted) > 0
	tombs, err := s.cfg.Q.ListMemoryTombstones(ctx, BankID)
	if err != nil {
		return out, err
	}
	for _, t := range tombs {
		out.gone[t.DocumentID] = true
		if undeleted(t) {
			out.purging[tombstoneTag(t)] = true
		}
	}
	ids, err := s.cfg.Q.ListMemoryOpenProjects(ctx)
	if err != nil {
		return out, err
	}
	for _, id := range ids {
		out.open[ProjectTag(id)] = true
	}
	return out, nil
}

// blocks 报告任务是否带着不能外发的内容。
func (p projectScope) blocks(f opFacts) bool {
	if len(f.docs) > 0 && allIn(f.docs, p.gone) {
		return true
	}
	if len(f.docs) == 0 && len(p.purging) > 0 && (f.whole || slices.ContainsFunc(f.tags, func(t string) bool { return p.purging[t] })) {
		return true
	}
	return p.off && (f.whole || !allIn(f.tags, p.open))
}

// undeleted 报告重试队列里的一条是否还没从 Hindsight 删掉；已删掉、只等排队任务清掉的不算。
func undeleted(t db.MemoryTombstone) bool {
	return t.LastError == nil || *t.LastError != errQueued.Error() && *t.LastError != errBatchHeld.Error()
}

func tombstoneTag(t db.MemoryTombstone) string {
	if t.ProjectID == nil {
		return GlobalTag
	}
	return ProjectTag(*t.ProjectID)
}

func allIn(xs []string, set map[string]bool) bool {
	return !slices.ContainsFunc(xs, func(x string) bool { return !set[x] })
}

// listOps 返回 bank 里处于 status 的全部任务（不含批次的父任务）。
func (c adminClient) listOps(ctx context.Context, status string) ([]hsOp, error) {
	var out []hsOp
	for {
		var page struct {
			Total int    `json:"total"`
			Items []hsOp `json:"operations"`
		}
		q := url.Values{"status": {status}, "exclude_parents": {"true"}, "limit": {fmt.Sprint(opPage)}, "offset": {fmt.Sprint(len(out))}}
		if err := c.plain().call(ctx, http.MethodGet, c.root()+"/operations?"+q.Encode(), nil, &page); err != nil {
			return nil, err
		}
		out = append(out, page.Items...)
		if len(out) >= page.Total {
			return out, nil
		}
		if len(page.Items) == 0 || len(out) >= maxOps {
			return nil, fmt.Errorf("任务太多，没有读全（%d/%d）", len(out), page.Total)
		}
	}
}

// sends 报告任务会不会发出 purpose 用途的请求。写入、整理、心智模型刷新各有自己的用途；其余用途（嵌入、重排、反思，以及
// 旧 .env 里没有单独设置时的 default）分不出来，都算会。
func (o hsOp) sends(purpose string) bool {
	switch o.Type {
	case "graph_maintenance", "vector_index_maintenance", "webhook_delivery", "export_bank", "export_documents":
		return false
	}
	switch purpose {
	case string(apigen.MemoryPurposeRetain):
		return o.Type != "consolidation" && o.Type != "refresh_mental_model"
	case string(apigen.MemoryPurposeConsolidation):
		return o.Type != "retain" && o.Type != "refresh_mental_model"
	case string(apigen.MemoryPurposeMentalModel):
		return o.Type != "retain" && o.Type != "consolidation"
	}
	return true
}

// facts 查任务涉及的内容；查不到时返回错误，由调用方按关闭处理。
func (s *Service) facts(ctx context.Context, c adminClient, o hsOp) (opFacts, error) {
	s.opsMu.Lock()
	f, ok := s.ops[o.ID]
	s.opsMu.Unlock()
	if ok {
		return f, nil
	}
	switch o.Type {
	case "refresh_mental_model":
		var m hsMentalModel
		if err := c.plain().call(ctx, http.MethodGet, c.mmPath(o.ModelID)+"?detail=metadata", nil, &m); err != nil {
			return f, err
		}
		f.tags = m.Tags
	case "retain", "file_convert_retain", "consolidation":
		var op struct {
			Payload *struct {
				Contents []struct {
					Tags []string `json:"tags"`
					Doc  string   `json:"document_id"`
				} `json:"contents"`
				DocumentTags []string    `json:"document_tags"`
				Scopes       *[][]string `json:"observation_scopes"`
			} `json:"task_payload"`
		}
		if err := c.plain().call(ctx, http.MethodGet, c.root()+"/operations/"+url.PathEscape(o.ID)+"?include_payload=true", nil, &op); err != nil {
			return f, err
		}
		if op.Payload == nil {
			return f, errNoPayload
		}
		f.tags = op.Payload.DocumentTags
		for _, it := range op.Payload.Contents {
			f.tags = append(f.tags, it.Tags...)
			if it.Doc != "" && !slices.Contains(f.docs, it.Doc) {
				f.docs = append(f.docs, it.Doc)
			}
		}
		f.batch = len(f.docs) > 1
		if op.Payload.Scopes != nil {
			f.tags = slices.Concat(*op.Payload.Scopes...)
		}
	}
	f.whole = len(f.tags) == 0
	s.opsMu.Lock()
	if len(s.ops) >= maxOpFacts {
		clear(s.ops)
	}
	s.ops[o.ID] = f
	s.opsMu.Unlock()
	return f, nil
}

// projectHeld 报告工程记忆的一个请求是否要推迟，返回原因与时长。没有项目关着、没有删除在等、也没有旧的多条任务时不查 Hindsight。
func (s *Service) projectHeld(ctx context.Context, purpose string, body []byte) (string, int) {
	wait := projectHoldSeconds()
	scope, err := s.projectScope(ctx)
	if err != nil {
		return "读不到项目的记忆开关", wait
	}
	closed := scope.off || len(scope.gone) > 0
	if !closed && s.noBatches.Load() {
		return "", 0
	}
	c, err := s.admin(ctx)
	if err != nil {
		return "读不到正在跑的记忆任务", wait
	}
	ops, err := c.listOps(ctx, "processing")
	if err != nil {
		slog.Warn("记忆中转：读取正在跑的任务失败", "err", err)
		return "读不到正在跑的记忆任务", wait
	}
	var writes, batches []string
	for _, o := range ops {
		if !o.sends(purpose) {
			continue
		}
		f, err := s.facts(ctx, c, o)
		if f.batch {
			batches = append(batches, o.ID)
			s.noBatches.Store(false) // 之前数漏了（数的时候正好换了状态）
			continue
		}
		if err != nil && (closed || o.Type == "retain") || err == nil && scope.blocks(f) {
			return "有项目的记忆已关闭或正在删除", wait
		}
		if o.Type == "retain" {
			writes = append(writes, o.ID)
		}
	}
	if purpose != string(apigen.MemoryPurposeRetain) && !extracts(body) {
		if len(batches) > 0 {
			return errBatchHeld.Error(), wait
		}
		return "", 0
	}
	switch {
	case s.noBatches.Load() || s.fromWrites(ctx, c, writes, body):
		return "", 0
	case s.fromWrites(ctx, c, batches, body):
		return errBatchHeld.Error(), batchHoldSeconds
	case s.countBatches(ctx, c) == nil && s.noBatches.Load(): // 刚启动，还没数过
		return "", 0
	}
	return "认不出这次抽取属于哪个写入任务", wait
}

// projectHoldSeconds 是按项目推迟的时长，5–15 分钟里随机取：同时在跑的其他项目的任务也会被推迟，错开后不会次次撞上。
func projectHoldSeconds() int { return 300 + rand.IntN(600) }

// Sync 请后台循环立即按项目开关对齐一次（见 SyncProjects）。
func (s *Service) Sync() {
	select {
	case s.sync <- struct{}{}:
	default:
	}
}

// SyncProjects 让 Hindsight 的整理与项目开关一致：有项目关着时关掉自动整理，对开着的项目提交限定标签的整理；都开着时恢复。
// 只看当前状态，可以随时重做；连着开关几次、中途重启都以最后的开关为准。它没做成时由 projectHeld 兜底。只由后台循环调用。
func (s *Service) SyncProjects(ctx context.Context) error {
	if !s.Enabled(ctx) {
		return nil
	}
	c, err := s.admin(ctx)
	if errors.Is(err, ErrNotConfigured) {
		return nil
	}
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, adminTimeout)
	defer cancel()
	// 项目删掉了、记忆还没清理完（删除中途重启、当时连不上）：接着清
	deleted, err := s.cfg.Q.ListMemoryDeletedProjects(ctx)
	if err != nil {
		return err
	}
	for _, id := range deleted {
		if err := s.purgeProject(ctx, id); err != nil {
			return err
		}
	}
	if err := s.countBatches(ctx, c); err != nil {
		return err
	}
	scope, err := s.projectScope(ctx)
	if err != nil {
		return err
	}
	var cfg struct {
		Config struct {
			Auto *bool `json:"enable_auto_consolidation"`
		} `json:"config"`
	}
	err = c.plain().call(ctx, http.MethodGet, c.root()+"/config", nil, &cfg)
	if statusOf(err) == http.StatusNotFound { // 还没有 bank
		return nil
	}
	if err != nil {
		return err
	}
	auto := cfg.Config.Auto == nil || *cfg.Config.Auto
	setAuto := func(on bool) error {
		return c.call(ctx, http.MethodPatch, c.root()+"/config", map[string]any{"updates": map[string]any{"enable_auto_consolidation": on}}, nil)
	}
	if !scope.off {
		if auto {
			return nil
		}
		// 先补一次整个 bank 的整理再恢复：中途停下时设置还没改回，下次会重做
		if err := c.call(ctx, http.MethodPost, c.root()+"/consolidate", map[string]any{}, nil); err != nil {
			return err
		}
		return setAuto(true)
	}
	if auto {
		if err := setAuto(false); err != nil {
			return err
		}
	}
	if err := s.dropConsolidations(ctx, c, scope); err != nil {
		return err
	}
	return s.consolidateOpen(ctx, c, scope)
}

// dropConsolidations 取消带着关闭项目的整理任务：它们每次到期都只会再被推迟，还会绊住同时在跑的其他任务。整理任务不带内容，
// 要整理什么由记忆自己的状态决定；「自动整理已关」这个设置就是要补做的记录，重新打开时先补一次整个 bank 的整理。
// 只取消还没到重试时间的，不会碰上刚好被领走的。
func (s *Service) dropConsolidations(ctx context.Context, c adminClient, scope projectScope) error {
	ops, err := c.listOps(ctx, "pending")
	if err != nil {
		return err
	}
	for _, o := range ops {
		if o.Type != "consolidation" || !waiting(o, s.cfg.Now()) {
			continue
		}
		f, err := s.facts(ctx, c, o)
		if errors.Is(err, errNoPayload) {
			continue
		}
		if err != nil {
			return err
		}
		if scope.blocks(f) {
			if err := c.call(ctx, http.MethodDelete, c.root()+"/operations/"+url.PathEscape(o.ID), nil, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

// consolidateOpen 对开着的项目与全局记忆提交一次整理；没有新内容、或上一次还没做完时不提交。
func (s *Service) consolidateOpen(ctx context.Context, c adminClient, scope projectScope) error {
	var st struct {
		Pending   int64  `json:"pending_consolidation"`
		LastWrite string `json:"last_memory_write_at"`
	}
	if err := c.plain().call(ctx, http.MethodGet, c.root()+"/stats", nil, &st); err != nil {
		return err
	}
	if st.Pending == 0 {
		return nil
	}
	tags := make([]string, 0, len(scope.open))
	for t := range scope.open {
		tags = append(tags, t)
	}
	slices.Sort(tags)
	// 待整理数里也有关闭项目的，光看它不为 0 会不停提交；每小时另补一次，免得失败的那次没人再提
	key := fmt.Sprint(strings.Join(tags, ","), st.Pending, st.LastWrite, s.cfg.Now().Unix()/3600)
	if key == s.consolidated {
		return nil
	}
	if busy, err := s.consolidating(ctx, c, scope); err != nil || busy {
		return err
	}
	scopes := make([][]string, len(tags))
	for i, t := range tags {
		scopes[i] = []string{t}
	}
	if err := c.call(ctx, http.MethodPost, c.root()+"/consolidate", map[string]any{"observation_scopes": scopes}, nil); err != nil {
		return err
	}
	s.consolidated = key
	return nil
}

// consolidating 报告是否有能做完的整理在途；带着关闭项目、一直被推迟的不算。
func (s *Service) consolidating(ctx context.Context, c adminClient, scope projectScope) (bool, error) {
	for _, status := range []string{"pending", "processing"} { // 先 pending：期间推进的只会被多看到一次
		ops, err := c.listOps(ctx, status)
		if err != nil {
			return false, err
		}
		for _, o := range ops {
			if o.Type != "consolidation" {
				continue
			}
			if !scope.off {
				return true, nil
			}
			f, err := s.facts(ctx, c, o)
			if errors.Is(err, errNoPayload) {
				continue
			}
			if err != nil {
				return false, err
			}
			if !scope.blocks(f) {
				return true, nil
			}
		}
	}
	return false, nil
}

// errNoPayload 表示任务没有载荷：Hindsight 不会再执行它。
var errNoPayload = errors.New("任务没有载荷")

// errQueued 表示要删除的 document 还有写入任务没清掉，做完会把它写回来。
var errQueued = errors.New("还有排队的写入任务，等它停下后再清理")

// dropWrites 清掉只写 docs（和已在重试队列里的 document）的任务，返回还没清掉的 document 与原因：任务还会把它写回来，或者
// 它和要留的内容在同一个扣住的旧任务里（见 batch.go）。
// 正在跑的不能取消：取消只改状态，它还会接着发，而出口从此认不出它。所以等出口把它推迟之后再取消；没到重试时间的任务不会被领走，
// 这时取消没有竞争。已放弃的也要删，否则重试会把内容写回来。
func (s *Service) dropWrites(ctx context.Context, c adminClient, docs []string) (map[string]error, error) {
	gone := map[string]bool{}
	for _, d := range docs {
		gone[d] = true
	}
	tombs, err := s.cfg.Q.ListMemoryTombstones(ctx, c.bank)
	if err != nil {
		return nil, err
	}
	for _, t := range tombs {
		gone[t.DocumentID] = true
	}
	queued := map[string]error{}
	for _, status := range []string{"pending", "processing", "failed", "cancelled"} {
		ops, err := c.listOps(ctx, status)
		if statusOf(err) == http.StatusNotFound { // 还没有 bank
			return queued, nil
		}
		if err != nil {
			return nil, err
		}
		for _, o := range ops {
			if o.Type != "retain" && o.Type != "file_convert_retain" {
				continue
			}
			f, err := s.facts(ctx, c, o)
			if err != nil {
				if errors.Is(err, errNoPayload) && status != "processing" {
					continue // 没有东西可重试
				}
				return nil, err
			}
			if !slices.ContainsFunc(f.docs, func(d string) bool { return gone[d] }) {
				continue
			}
			path := c.root() + "/operations/" + url.PathEscape(o.ID)
			err = errQueued
			if allIn(f.docs, gone) {
				switch {
				case status == "pending" && waiting(o, s.cfg.Now()):
					if err = c.call(ctx, http.MethodDelete, path, nil, nil); err == nil {
						err = c.call(ctx, http.MethodDelete, path+"/delete", nil, nil)
					}
				case status == "failed" || status == "cancelled":
					err = c.call(ctx, http.MethodDelete, path+"/delete", nil, nil)
				}
				if err == nil && f.batch {
					// 之前先删的那几份在等这个任务：现在可以了结了
					for _, d := range f.docs {
						if err := s.cfg.Q.DelayMemoryTombstone(ctx, db.DelayMemoryTombstoneParams{NextAttemptAt: s.cfg.Now().Unix(), DocumentID: d}); err != nil {
							return nil, err
						}
					}
				}
			} else {
				err = errBatchHeld // 同一批里还有要留的 document，不能删；这个任务不会再执行
			}
			if err != nil {
				for _, d := range f.docs {
					queued[d] = err
				}
			}
		}
	}
	return queued, nil
}

// waiting 报告排队的任务是否还没到重试时间；留 30 秒余量。
func waiting(o hsOp, now time.Time) bool {
	if o.NextRetryAt == nil {
		return false
	}
	at, err := time.Parse(time.RFC3339, *o.NextRetryAt)
	return err == nil && at.Sub(now) > 30*time.Second
}
