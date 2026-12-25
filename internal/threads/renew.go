package threads

import (
	"archive/tar"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"path"
	"slices"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 在新环境继续（kind = renew）：orb 的机器不见了（orbs.Missing），主人决定不再等它。复用搬迁的状态机（swap.go）：建一台新
// orb（重新克隆、跑 setup，停在 resume 之前），用控制面的记录写回各线程的会话与图片，真实打开一次确认能续上，再把线程改绑
// 过去。任何一步失败都删掉新 orb，线程留在原处，可以再试；不会带着空记忆启动 agent。
//
// 原来的 orb 可能还有唯一的数据：它按 keptUntilDeleted 保留，自动清理一律跳过，只有主人删除才删。

// keptUntilDeleted 写进 swap_ops.retain_until，表示被换下的 orb 没有保留期限，一直留到主人删除。与改绑同一事务落库。
const keptUntilDeleted = int64(math.MaxInt64)

// CodeNotMissing：这台 orb 的机器没有不见，不需要换到新环境（409）。
const CodeNotMissing = "orb_not_missing"

// unreachableHost 是「provider 或它的 Docker 本身有问题」的原因：有别的 provider 时，新环境建在别处。
var unreachableHost = []string{"provider_offline", "runtime_unreachable", "status_timeout", "state_unreadable"}

// RenewOrb 对应 POST /api/v1/orbs/{id}/renew：在新环境继续。已经在进行时返回那一次。
func (s *Service) RenewOrb(ctx context.Context, orbID, by string) (OrbSwap, error) {
	by, err := normRequestedBy(by)
	if err != nil {
		return OrbSwap{}, err
	}
	id := ids.New("swp")
	created := false
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		if cur, err := q.GetActiveSwapOpByOrb(ctx, orbID); err == nil && cur.Kind == SwapKindRenew && deref(cur.FromOrbID) == orbID {
			id = cur.ID
			return nil
		}
		o, err := q.GetOrb(ctx, orbID)
		if err != nil {
			return errf("not_found", "orb not found")
		}
		if !swapSourceOK(o) {
			return errf(CodeSwapUnsupported, "only orbs that run work threads can be continued in a new environment")
		}
		if err := swapActiveTx(ctx, q, orbID); err != nil {
			return err
		}
		m, err := orbs.Missing(ctx, q, o)
		if err != nil {
			return err
		}
		if m == nil {
			return errf(CodeNotMissing, "the environment of this orb is not missing")
		}
		rows, err := swapThreadsTx(ctx, q, orbID, CodeSwapUnsupported)
		if err != nil {
			return err
		}
		prov, typ, err := s.renewTarget(ctx, q, o, m)
		if err != nil {
			return err
		}
		if err := q.CreateSwapOp(ctx, db.CreateSwapOpParams{ID: id, Kind: SwapKindRenew, Stage: SwapStageCreateOrb, FromOrbID: &o.ID,
			TargetProvider: prov, TargetType: typ, RequestedBy: by, Now: s.now()}); err != nil {
			return err
		}
		for _, t := range rows {
			if err := q.AddSwapOpThread(ctx, db.AddSwapOpThreadParams{OpID: id, ThreadID: t.ID}); err != nil {
				return err
			}
		}
		created = true
		return nil
	})
	if err != nil {
		return OrbSwap{}, asThreadErr(err)
	}
	if created {
		slog.Info("threads: 在新环境继续", "op", id, "orb", orbID, "by", by)
		s.publishOrbs(ctx, orbID)
	}
	s.go_(func(ctx context.Context) { s.runSwap(ctx, id) })
	return s.swapViewByID(ctx, id)
}

// renewTarget 是新环境的规格：沿用原来的 provider 与类型；原来的 provider 用不了，或它的机器此刻连不上时，换一个在线的。
func (s *Service) renewTarget(ctx context.Context, q *db.Queries, o db.Orb, m *apigen.OrbMissing) (providerID, typ string, err error) {
	list, err := q.ListProviders(ctx)
	if err != nil {
		return "", "", err
	}
	var best *db.Provider
	for i, p := range list {
		same := p.ID == o.ProviderID
		online := p.InstanceID != nil && p.LeaseUntil != nil && *p.LeaseUntil > s.now()
		if !targetProviderOK(p) || !same && !online {
			continue
		}
		if same && online && !slices.Contains(unreachableHost, m.Reason) {
			best = &list[i]
			break
		}
		if best == nil || best.ID == o.ProviderID {
			best = &list[i]
		}
	}
	if best == nil {
		return "", "", nil // orbs.Create 按项目默认解析，没有可用的即 no_provider
	}
	if typeOf(*best, o.Type) {
		typ = o.Type
	}
	return best.ID, typ, nil
}

// renewGiveUp 停止等待原来的 orb：从此它不会自己启动，记录不再变化。
func (s *Service) renewGiveUp(ctx context.Context, from string) error {
	switch err := s.orbs.GiveUp(ctx, from); {
	case errors.Is(err, orbs.ErrNotMissing):
		return swapFail(SwapFailFound, "%w", err)
	case err != nil && ctx.Err() != nil:
		return errSwapStop
	default:
		return err
	}
}

// renewImport（renew）：把各线程的会话与图片写进新 orb。
func (s *Service) renewImport(ctx context.Context, op db.SwapOp) error {
	to := deref(op.ToOrbID)
	if err := s.waitSwapTarget(ctx, op, to); err != nil {
		return err
	}
	tids, err := s.st.Q.ListSwapOpThreads(ctx, op.ID)
	if err != nil {
		return err
	}
	note := ""
	if s.sessionFiles != nil {
		if note, err = s.sessionFiles.CarryCode(ctx, deref(op.FromOrbID), to); err != nil {
			if ctx.Err() != nil {
				return errSwapStop
			}
			return swapFail(SwapFailImport, "putting code that was not pushed back into orb %s failed: %w", to, err)
		}
	}
	pr, pw := io.Pipe()
	// 较早的 orbd 遇到不认识的条目会拒绝整个写回：没能写回的文件与代码的说明只写给认识它们的
	listSkipped := s.orbs.HasFeature(to, orbs.FeatureSessionFiles)
	if !s.orbs.HasFeature(to, orbs.FeatureKeepRepos) {
		note = ""
	}
	go func() { pw.CloseWithError(s.writeSessions(ctx, pw, tids, listSkipped, note)) }()
	res, err := s.orbs.RestoreSessions(ctx, to, pr)
	_ = pr.Close()
	if err != nil {
		if ctx.Err() != nil {
			return errSwapStop
		}
		code := SwapFailImport
		switch {
		case errors.Is(err, orbs.ErrOrbdOutdated):
			code = SwapFailOrbdOutdated
		case errors.Is(err, orbs.ErrHostDiskFull):
			code = SwapFailHostDiskFull
		}
		return swapFail(code, "writing the conversation into orb %s failed: %w", to, err)
	}
	s.refillBlobs(ctx, to, res.MissingBlobs)
	if err := s.restoreAttachments(ctx, deref(op.FromOrbID), to); err != nil {
		if ctx.Err() != nil {
			return errSwapStop
		}
		return swapFail(SwapFailImport, "putting attachments back into orb %s failed: %w", to, err)
	}
	return s.advanceSwap(ctx, op, SwapStageProbe)
}

// restoreAttachments 把投递到原来那台 orb 的附件放回同样的路径：对话里只写着路径，不放回去模型就打不开。不可发送的不放。
func (s *Service) restoreAttachments(ctx context.Context, from, to string) error {
	if s.attach == nil {
		return nil
	}
	rows, err := s.st.Q.ListRestorableOrbCopies(ctx, from)
	if err != nil {
		return err
	}
	for _, r := range rows {
		// 先登记再写：途中打了码的，agent 启动之前会按登记删掉
		if err := s.st.Q.NoteOrbCopy(ctx, db.NoteOrbCopyParams{ThreadID: r.ThreadID, OrbID: to, Dir: r.Dir, Ref: r.Ref, DeliveredAt: time.Now().UnixNano()}); err != nil {
			return err
		}
		if err := s.attach.Restore(ctx, to, r.Dir, r.Ref); err != nil {
			return fmt.Errorf("%s: %w", r.Ref, err)
		}
	}
	return nil
}

// writeSessions 把各线程入库的会话文件与留存的附属文件写成 tar；附属文件保留修改时间，放回去之后不会被当成变过再存一遍。
func (s *Service) writeSessions(ctx context.Context, w io.Writer, tids []string, listSkipped bool, note string) error {
	tw := tar.NewWriter(w)
	if note != "" {
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: orbs.RenewNoteEntry, Mode: 0o600, Size: int64(len(note))}); err != nil {
			return err
		}
		if _, err := io.WriteString(tw, note); err != nil {
			return err
		}
	}
	written := map[string]bool{}
	err := s.eachSession(ctx, tids, func(name string, size int64) (io.WriteCloser, error) {
		written[name] = true
		return nopCloser{tw}, tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0o644, Size: size})
	})
	if err != nil {
		return err
	}
	if s.sessionFiles != nil {
		for _, id := range tids {
			skipped, err := s.sessionFiles.Each(ctx, id, func(p string, size int64, mtime time.Time, r io.Reader) error {
				if written[path.Join(id, p)] {
					return nil // 列会话文件之后才建的转录也被当成附属文件存了一份：以入库的为准
				}
				// 只有明写 PAX 才保留到毫秒
				h := &tar.Header{Format: tar.FormatPAX, Typeflag: tar.TypeReg, Name: path.Join(id, p), Mode: 0o644, Size: size, ModTime: mtime, PAXRecords: map[string]string{orbs.KeptFileRecord: "1"}}
				if err := tw.WriteHeader(h); err != nil {
					return err
				}
				_, err := io.Copy(tw, r)
				return err
			})
			if err != nil {
				return err
			}
			if listSkipped && len(skipped) > 0 {
				list, err := json.Marshal(skipped)
				if err != nil {
					return err
				}
				if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: path.Join(orbs.RenewSkippedDir, id), Mode: 0o600, Size: int64(len(list))}); err != nil {
					return err
				}
				if _, err := tw.Write(list); err != nil {
					return err
				}
			}
		}
	}
	return tw.Close()
}

// SessionFiles 是环境没了之后还在的内容（*keep.Service 实现）：Each 给出线程的附属文件（local://、大输出全文、旁问记录、改动
// 日志，path 相对会话目录），内容读不出来的不给 fn、路径在 skipped 里；CarryCode 把没推送的代码放回新环境，返回写给 agent 的说明。
type SessionFiles interface {
	CarryCode(ctx context.Context, fromOrb, toOrb string) (note string, err error)
	Each(ctx context.Context, threadID string, fn func(path string, size int64, mtime time.Time, r io.Reader) error) (skipped []string, err error)
}

// SetSessionFiles 注册附属文件的留存；在接受 link 之前调用一次。
func (s *Service) SetSessionFiles(f SessionFiles) { s.sessionFiles = f }

type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }

// eachSession 按 `<线程 id>/<文件>` 逐个写出入库的会话文件：每行是一条记录的原文，size 是总字节数。
func (s *Service) eachSession(ctx context.Context, tids []string, open func(name string, size int64) (io.WriteCloser, error)) error {
	const page = 200
	q := s.st.Reader()
	for _, id := range tids {
		files, err := q.ListSessionFiles(ctx, id)
		if err != nil {
			return err
		}
		for _, f := range files {
			w, err := open(path.Join(id, f.File), f.Size)
			if err != nil {
				return err
			}
			for after := int64(0); ; {
				rows, err := q.ListFileEntries(ctx, db.ListFileEntriesParams{ThreadID: id, File: f.File, AfterSeq: after, Limit: page})
				if err != nil {
					_ = w.Close()
					return err
				}
				for _, r := range rows {
					if _, err := w.Write(append(r.Payload, '\n')); err != nil {
						_ = w.Close()
						return fmt.Errorf("%s/%s: %w", id, f.File, err)
					}
					after = r.Seq
				}
				if len(rows) < page {
					break
				}
			}
			if err := w.Close(); err != nil {
				return err
			}
		}
	}
	return nil
}

// swapCursors 是探测时各会话文件应有的长度：写回的文件只含入库的记录，与原来的游标无关。
func (s *Service) swapCursors(ctx context.Context, kind, threadID string) ([]apigen.LinkCtlEntryCursor, error) {
	out := []apigen.LinkCtlEntryCursor{}
	if kind == SwapKindRenew {
		files, err := s.st.Q.ListSessionFiles(ctx, threadID)
		for _, f := range files {
			out = append(out, apigen.LinkCtlEntryCursor{File: f.File, Offset: f.Size})
		}
		return out, err
	}
	cs, err := s.st.Q.ListEntryCursors(ctx, threadID)
	for _, c := range cs {
		if kind == SwapKindRollback {
			// 旧盘与新 orb 在搬走之后各自添过 omp 自己的记录（会话启停），长度对不上是正常的：只核对打开的是同一份会话，
			// 内容由改绑后的 orbd 从旧盘重新同步
			c.ByteOffset = 0
		}
		out = append(out, apigen.LinkCtlEntryCursor{File: c.File, Offset: c.ByteOffset})
	}
	return out, err
}

// renewCursorsTx 让新 orb 从写回的内容之后接着同步（那里是 orbd 追加的说明），连上时先逐条核对一次。
func renewCursorsTx(ctx context.Context, q *db.Queries, rows []db.Thread) error {
	for _, r := range rows {
		files, err := q.ListSessionFiles(ctx, r.ID)
		if err != nil {
			return err
		}
		for _, f := range files {
			if err := q.RenewEntryCursor(ctx, db.RenewEntryCursorParams{ThreadID: r.ID, File: f.File, ByteOffset: f.Size}); err != nil {
				return err
			}
		}
		if err := q.SettleThreadEntries(ctx, r.ID); err != nil {
			return err
		}
	}
	return nil
}

// keptView 是保留到主人删除的旧 orb（Orb.kept）：原来在它上面的线程，与最后一次采样的磁盘用量。
func (s *Service) keptView(ctx context.Context, op db.SwapOp) (*apigen.OrbKept, error) {
	tids, err := s.st.Reader().ListSwapOpThreads(ctx, op.ID)
	if err != nil {
		return nil, err
	}
	k := &apigen.OrbKept{ThreadIds: tids, Since: deref(op.FinishedAt)}
	if k.ThreadIds == nil {
		k.ThreadIds = []string{}
	}
	switch m, err := s.st.Reader().GetLatestOrbSample(ctx, deref(op.FromOrbID)); {
	case err == nil:
		k.DiskUsedMB = new(float32(m.DiskUsedMb))
	case !errors.Is(err, sql.ErrNoRows):
		return nil, err
	}
	return k, nil
}

// KeptOrbs 是保留到主人删除的旧 orb，按 orb id。
func (s *Service) KeptOrbs(ctx context.Context) (map[string]*apigen.OrbKept, error) {
	ops, err := s.st.Reader().ListRetainedSwapOps(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]*apigen.OrbKept{}
	for _, op := range ops {
		if deref(op.RetainUntil) != keptUntilDeleted {
			continue
		}
		if out[deref(op.FromOrbID)], err = s.keptView(ctx, op); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// keptOrbsOf 是线程换走时留下的旧 orb，随快照交给打开这个线程的客户端：它们不再属于任何线程，别处不会推送。
func (s *Service) keptOrbsOf(ctx context.Context, threadID string) ([]apigen.Orb, error) {
	kept, err := s.KeptOrbs(ctx)
	if err != nil {
		return nil, err
	}
	var out []apigen.Orb
	for id, k := range kept {
		if !slices.Contains(k.ThreadIds, threadID) {
			continue
		}
		o, err := s.st.Reader().GetOrb(ctx, id)
		if err != nil {
			return nil, err
		}
		if o.DeletedAt == nil {
			out = append(out, s.orbAPI(ctx, o))
		}
	}
	return out, nil
}
