package onepassword

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/store"
)

// orb 内 agent 的 browser_login 经 orbd.sock 发 login.list / login.get，由 orbd 转成 ctl 请求到这里（runner 的 link 不放行）。
// 拒绝以 *link.CtlError 带错误码回到 orbd。

var errForbidden = &link.CtlError{Code: CodeForbidden, Message: "calling thread may not use saved logins"}

// caller 校验调用方：线程存在、见 store.OrbCallerDenied，且线程与 orb 都不是不可信的；否则 forbidden。
func (s *Service) caller(ctx context.Context, orbID, threadID string) error {
	t, err := s.st.Q.GetThread(ctx, threadID)
	if errors.Is(err, sql.ErrNoRows) {
		return errForbidden
	}
	if err != nil {
		return err
	}
	if why := store.OrbCallerDenied(t, orbID); why != "" {
		return &link.CtlError{Code: CodeForbidden, Message: why}
	}
	if t.Untrusted {
		return errForbidden
	}
	o, err := s.st.Q.GetOrb(ctx, orbID)
	if errors.Is(err, sql.ErrNoRows) {
		return errForbidden
	}
	if err != nil {
		return err
	}
	if o.Untrusted {
		return errForbidden
	}
	return nil
}

func decodeCtl(params json.RawMessage, v any) error {
	if err := json.Unmarshal(params, v); err != nil {
		return &link.CtlError{Code: link.CodeInvalidParams, Message: err.Error()}
	}
	return nil
}

// ctlErr 把业务错误转成带错误码的 ctl 错误。
func ctlErr(err error) error {
	if e, ok := AsError(err); ok {
		return &link.CtlError{Code: e.Code, Message: e.Message}
	}
	return err
}

// OnLoginList 处理 ctl login.list：与页面站点匹配的登录项元数据。
func (s *Service) OnLoginList(ctx context.Context, orbID string, params json.RawMessage) (any, error) {
	var p apigen.LinkCtlLoginListParams
	if err := decodeCtl(params, &p); err != nil {
		return nil, err
	}
	if err := s.caller(ctx, orbID, p.ThreadID); err != nil {
		return nil, err
	}
	res, err := s.List(ctx, p.URL)
	if err != nil {
		return nil, ctlErr(err)
	}
	return res, nil
}

// OnLoginGet 处理 ctl login.get：登录项的明文只进应答，日志只记线程、登录项、origin 与字段。
func (s *Service) OnLoginGet(ctx context.Context, orbID string, params json.RawMessage) (any, error) {
	var p apigen.LinkCtlLoginGetParams
	if err := decodeCtl(params, &p); err != nil {
		return nil, err
	}
	if err := s.caller(ctx, orbID, p.ThreadID); err != nil {
		return nil, err
	}
	var origin string
	if t, ok := parseTarget(p.URL); ok {
		origin = t.origin()
	}
	res, err := s.Get(ctx, p.ID, p.URL, p.Field)
	if err != nil {
		code := "error"
		if e, ok := AsError(err); ok {
			code = e.Code
		}
		slog.Warn("1Password 代填取值失败", "thread", p.ThreadID, "orb", orbID, "item", p.ID, "origin", origin,
			"field", string(p.Field), "code", code)
		return nil, ctlErr(err)
	}
	slog.Info("1Password 代填取值", "thread", p.ThreadID, "orb", orbID, "item", p.ID, "origin", origin, "field", string(p.Field))
	return res, nil
}
