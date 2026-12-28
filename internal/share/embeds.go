package share

// M51 快照在公开面上的规则（docs/plan-m51.md 契约 2「分享页授权」）：公开条目同样带 embeds，但只带清洗后的公开内容里
// 仍写着的目标（隐藏条目的空壳、display:false 的注入消息一个也不带）；公开 blob 接口除了 payload 子串匹配，
// 还放行「范围内公开条目在 entry_embeds 里登记过、且公开内容里写着其目标」的 sha。两处都只经由 accept 与同一个可见性判定。

import (
	"context"
	"slices"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/embedref"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// publicEmbeds 返回 es 中目标仍出现在公开 payload（助手正文的图片语法、录屏结果的录像路径）里的那些；一个也没有时为 nil。
func publicEmbeds(payload []byte, es []apigen.EntryEmbed) []apigen.EntryEmbed {
	if len(es) == 0 {
		return nil
	}
	targets := embedref.SnapshotTargets(payload)
	var out []apigen.EntryEmbed
	for _, e := range es {
		if slices.Contains(targets, e.Target) {
			out = append(out, e)
		}
	}
	return out
}

// withPublicEmbeds 把一页公开条目转成线路形态，并给消息条目附上公开可见的快照（一次批量查询）。
func withPublicEmbeds(ctx context.Context, q *db.Queries, threadID string, es []transcript.Entry) ([]threads.Entry, error) {
	out := make([]threads.Entry, len(es))
	var ids []string
	for i, e := range es {
		out[i] = toThreads(e)
		if e.Type == "message" {
			ids = append(ids, e.EntryID)
		}
	}
	by, err := threads.EmbedsOf(ctx, q, threadID, ids)
	if err != nil || len(by) == 0 {
		return out, err
	}
	for i := range out {
		if out[i].Type == "message" {
			out[i].Embeds = publicEmbeds(out[i].Payload, by[out[i].EntryID])
		}
	}
	return out, nil
}

// embedded 报告范围内是否有公开条目登记过这个 sha 的快照、且其公开内容里仍写着对应的目标。
func (sc *scope) embedded(ctx context.Context, q *db.Queries, sha string) (bool, error) {
	rows, err := q.ListEntryEmbedSeqsBySha(ctx, db.ListEntryEmbedSeqsByShaParams{ThreadID: sc.thread.ID, Sha256: sha, UntilSeq: sc.until})
	if err != nil {
		return false, err
	}
	for _, r := range rows {
		if !sc.on(r.Seq) {
			continue
		}
		pe, ok, release, err := sc.row(ctx, q, r.Seq)
		if err != nil {
			return false, err
		}
		found := ok && slices.Contains(embedref.SnapshotTargets(pe.Payload), r.Target)
		release()
		if found {
			return true, nil
		}
	}
	return false, nil
}
