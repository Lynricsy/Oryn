package coord

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/refs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M51 控制面引用的发现：orb / Runner 里的 agent 经 list_refs（Core 扩展工具）或 `oryn refs [kind]` 发 refs.list，
// 控制面按调用方线程的权限列出可以写成 `oryn://<kind>/<id>` 的对象（internal/refs）。线程一类与 thread.list 同一规则，
// 由这里的 RefThreads 提供；解析（REST resolveThreadRefs）不经 coord。

// SetRefs 设置控制面引用服务；须在 orb link 接入之前调用。
func (s *Service) SetRefs(r *refs.Service) { s.refs = r }

// RefThreads 实现 refs.Threads：调用方线程可以引用的别的线程，与 thread.list 相同（亲属与同项目 / 同 Space 的可取线程）。
func (s *Service) RefThreads(ctx context.Context, caller db.Thread) ([]refs.Related, error) {
	return s.pullableThreads(ctx, caller, "")
}

// onRefsList 处理 refs.list：调用方须是发起 link 的 orb（含 runner 的常驻 orb）上未归档的工作线程，否则 forbidden；
// kind 不认得 → invalid_params。
func (s *Service) onRefsList(ctx context.Context, orbID string, params json.RawMessage) (any, error) {
	var p apigen.LinkCtlRefsListParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	c, err := s.caller(ctx, orbID, p.ThreadID)
	if err != nil {
		return nil, err
	}
	if s.refs == nil {
		return nil, ctlErr(CodeCoordinatorUnavailable, "references are not available")
	}
	items, err := s.refs.List(ctx, c, derefStr(p.Kind))
	if errors.Is(err, refs.ErrUnknownKind) {
		return nil, ctlErr("invalid_params", err.Error())
	}
	if err != nil {
		return nil, err
	}
	return apigen.LinkCtlRefsListResult{Items: items}, nil
}
