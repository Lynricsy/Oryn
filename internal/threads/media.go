package threads

import (
	"context"
	"database/sql"
	"errors"
	"path"

	"github.com/Lynricsy/Oryn/internal/embedref"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// MessageMedia 是一条助手消息里内嵌的一个媒体（`![…](本地媒体路径)`）。
type MessageMedia struct {
	// Name 是目标路径的文件名，由 agent 写，不可信。
	Name string
	Mime string
	// SHA256 与 Size 取自快照登记；从未登记过快照时为空、为 0。
	SHA256 string
	Size   int64
	// Saved 为真表示快照的字节在控制面上。
	Saved bool
}

// MessageMediaOf 返回线程这些条目各自的媒体（条目 id → 按正文出现的顺序）。只查控制面的登记，不碰 orb。
func (s *Service) MessageMediaOf(ctx context.Context, threadID string, entries []transcript.Entry) (map[string][]MessageMedia, error) {
	targets := map[string][]string{}
	var ids []string
	for _, e := range entries {
		line := e.Payload
		for _, t := range embedref.MessageTargets(line) {
			if _, _, ok := embedref.MediaOf(t); ok {
				targets[e.EntryID] = append(targets[e.EntryID], t)
			}
		}
		if len(targets[e.EntryID]) > 0 {
			ids = append(ids, e.EntryID)
		}
	}
	embeds, err := EmbedsOf(ctx, s.st.Reader(), threadID, ids)
	if err != nil {
		return nil, err
	}
	saved := map[string]bool{}
	out := make(map[string][]MessageMedia, len(ids))
	for _, id := range ids {
		for _, t := range targets[id] {
			mime, _, _ := embedref.MediaOf(t)
			m := MessageMedia{Name: path.Base(embedref.PathOf(t)), Mime: mime}
			for _, e := range embeds[id] {
				if e.Target != t {
					continue
				}
				m.Mime, m.SHA256, m.Size = e.Mime, e.Sha256, e.Size
				if e.Name != nil {
					m.Name = *e.Name
				}
				ok, seen := saved[e.Sha256]
				if !seen {
					_, err := s.st.Reader().GetBlob(ctx, e.Sha256)
					if err != nil && !errors.Is(err, sql.ErrNoRows) {
						return nil, err
					}
					ok = err == nil
					saved[e.Sha256] = ok
				}
				m.Saved = ok
			}
			out[id] = append(out[id], m)
		}
	}
	return out, nil
}
