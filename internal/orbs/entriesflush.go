package orbs

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// FeatureEntriesFlush 是 hello 特性：认识 ctl entries.flush（把线程的会话文件读到末尾再答）。
const FeatureEntriesFlush = "entries-flush"

// entriesFlushTimeout 比 orbd 一侧的时限长一些：让它自己答没读完。
const entriesFlushTimeout = 70 * time.Second

// FlushEntries 让 orb 把线程的会话文件读到末尾，返回库里的条目是不是已经追平。没有 link 时返回 ErrOrbNotReady，orbd 太旧、不认识这个
// 请求时返回 ErrOrbdOutdated。
func (s *Service) FlushEntries(ctx context.Context, orbID, threadID string) (bool, error) {
	l := s.currentLink(orbID)
	if l == nil {
		return false, fmt.Errorf("%w: orb %s has no link", ErrOrbNotReady, orbID)
	}
	if !slices.Contains(l.hello.Features, FeatureEntriesFlush) {
		return false, ErrOrbdOutdated
	}
	ctx, cancel := context.WithTimeout(ctx, entriesFlushTimeout)
	defer cancel()
	var res apigen.LinkCtlEntriesFlushResult
	if err := l.ctl.Call(ctx, string(apigen.MethodEntriesFlush), apigen.LinkCtlEntriesFlushParams{ThreadID: threadID}, &res); err != nil {
		return false, err
	}
	return res.Current, nil
}
