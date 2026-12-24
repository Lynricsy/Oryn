package orbdrt

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/orbsock"
)

// M9：orb 内 `oryn thread …` / `oryn schedule …` 经 orbd.sock 转成 ctl 请求（v1 4.1）。
// 参数与结果的 JSON 与 ctl 模型相同，orbd 只做转发；联系范围、限额与审计都在控制面。

const (
	// threadWaitDefault / threadWaitMax 是 thread.wait 的缺省与最大等待时长。
	threadWaitDefault = 1800 * time.Second
	threadWaitMax     = 86400 * time.Second
	// ctlForwardTimeout 是单次转发的 ctl 请求上限。
	ctlForwardTimeout = 30 * time.Second
	// threadPullTimeout 是 thread.pull 的上限：控制面要唤醒目标 orb、在那里快照与打包（各至多 5 分钟），再把 bundle 写过来。
	threadPullTimeout = 15 * time.Minute
	// profileUseTimeout 是 profile.use 的上限（M36）：控制面切换 Profile 的整体上限 hookTimeout（150s，含保存旧 Profile、
	// 装载新 Profile），再启动浏览器等 DevTools 就绪（orbd 的 browserStartWait，30s），加余量。CLI 侧不设更短的上限。
	profileUseTimeout = 4 * time.Minute
	// repoAddTimeout 是 repo.add 的上限（M53）：控制面至多等克隆 5 分钟（超时回 pending），加余量。
	repoAddTimeout = 6 * time.Minute
)

// sockToCtl 把 orbd.sock 的方法名映射到 ctl 方法、其参数类型的解码器与转发上限（0 = ctlForwardTimeout）。
var sockToCtl = map[string]struct {
	method  apigen.LinkCtlMethod
	decode  func(json.RawMessage) (any, error)
	timeout time.Duration
}{
	orbsock.MethodThreadNew:      {apigen.MethodThreadCreate, decodeAs[apigen.LinkCtlThreadCreateParams], 0},
	orbsock.MethodThreadSend:     {apigen.MethodThreadSend, decodeAs[apigen.LinkCtlThreadSendParams], 0},
	orbsock.MethodThreadGet:      {apigen.MethodThreadGet, decodeAs[apigen.LinkCtlThreadGetParams], 0},
	orbsock.MethodThreadPull:     {apigen.MethodThreadPull, decodeAs[apigen.LinkCtlThreadPullParams], threadPullTimeout},
	orbsock.MethodThreadList:     {apigen.MethodThreadList, decodeAs[apigen.LinkCtlThreadListParams], 0},
	orbsock.MethodScheduleGet:    {apigen.MethodScheduleGet, decodeAs[apigen.LinkCtlScheduleParams], 0},
	orbsock.MethodScheduleSet:    {apigen.MethodSchedulePut, decodeAs[apigen.LinkCtlSchedulePutParams], 0},
	orbsock.MethodScheduleDelete: {apigen.MethodScheduleDelete, decodeAs[apigen.LinkCtlScheduleParams], 0},
	orbsock.MethodScheduleEnable: {apigen.MethodScheduleEnable, decodeAs[apigen.LinkCtlScheduleEnableParams], 0},
	orbsock.MethodFollowAdd:      {apigen.MethodFollowAdd, decodeAs[apigen.LinkCtlFollowAddParams], 0},
	orbsock.MethodTodoList:       {apigen.MethodTodoList, decodeAs[apigen.LinkCtlTodoListParams], 0},
	orbsock.MethodOrbResize:      {apigen.MethodOrbResize, decodeAs[apigen.LinkCtlOrbResizeParams], 0},
	orbsock.MethodTodoAdd:        {apigen.MethodTodoAdd, decodeAs[apigen.LinkCtlTodoAddParams], 0},
	orbsock.MethodTodoEdit:       {apigen.MethodTodoEdit, decodeAs[apigen.LinkCtlTodoEditParams], 0},
	orbsock.MethodTodoRemove:     {apigen.MethodTodoRemove, decodeAs[apigen.LinkCtlTodoRemoveParams], 0},
	orbsock.MethodTodoDone:       {apigen.MethodTodoDone, decodeAs[apigen.LinkCtlTodoDoneParams], 0},
	orbsock.MethodRepoList:       {apigen.MethodRepoList, decodeAs[apigen.LinkCtlRepoListParams], 0},
	orbsock.MethodRepoAdd:        {apigen.MethodRepoAdd, decodeAs[apigen.LinkCtlRepoAddParams], repoAddTimeout},
	orbsock.MethodProfileList:    {apigen.MethodDesktopProfileList, decodeAs[apigen.LinkCtlProfileListParams], 0},
	orbsock.MethodProfileUse:     {apigen.MethodDesktopProfileUse, decodeAs[apigen.LinkCtlProfileUseParams], profileUseTimeout},
	// M51：runner.sock 也经 handleThreadSock 转发它（serveRunnerSocket），其余线程类方法 runner 不提供
	orbsock.MethodRefsList: {apigen.MethodRefsList, decodeAs[apigen.LinkCtlRefsListParams], 0},
}

func decodeAs[T any](raw json.RawMessage) (any, error) {
	var v T
	if err := decodeSock(raw, &v); err != nil {
		return nil, err
	}
	return v, nil
}

// handleThreadSock 处理线程、定时、跟进登记、项目待办、关联仓库、浏览器 Profile 与可引用对象的二十个方法；ok=false 表示不是这类方法。
func (r *Runtime) handleThreadSock(ctx context.Context, method string, params json.RawMessage) (any, bool, error) {
	if method == orbsock.MethodThreadWait {
		var p orbsock.ThreadWaitParams
		if err := decodeSock(params, &p); err != nil {
			return nil, true, err
		}
		res, err := r.threadWait(ctx, p)
		return res, true, err
	}
	m, ok := sockToCtl[method]
	if !ok {
		return nil, false, nil
	}
	p, err := m.decode(params)
	if err != nil {
		return nil, true, err
	}
	timeout := m.timeout
	if timeout == 0 {
		timeout = ctlForwardTimeout
	}
	res, err := r.ctlForwardFor(ctx, m.method, p, timeout)
	return res, true, err
}

// ctlForward 经当前 link 发一次 ctl 请求（上限 ctlForwardTimeout）；控制面的 *link.CtlError 原样映射为控制口错误。
func (r *Runtime) ctlForward(ctx context.Context, method apigen.LinkCtlMethod, params any) (json.RawMessage, error) {
	return r.ctlForwardFor(ctx, method, params, ctlForwardTimeout)
}

// ctlForwardFor 同 ctlForward，上限为 timeout。
func (r *Runtime) ctlForwardFor(ctx context.Context, method apigen.LinkCtlMethod, params any, timeout time.Duration) (json.RawMessage, error) {
	c := r.current()
	if c == nil {
		return nil, orbsock.Errorf(orbsock.CodeOffline, "orbd is not connected to the control plane")
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var res json.RawMessage
	if err := c.ctl.Call(cctx, string(method), params, &res); err != nil {
		var ce *link.CtlError
		if errors.As(err, &ce) {
			return nil, &orbsock.Error{Code: ce.Code, Message: ce.Message, RetryAt: ce.RetryAt}
		}
		return nil, orbsock.Errorf(orbsock.CodeOffline, "%s: %v", method, err)
	}
	if len(res) == 0 {
		res = json.RawMessage("{}")
	}
	return res, nil
}

// threadWait 每 ThreadPollInterval 调一次 thread.get，目标静止即返回其信息；到时回 timeout，
// 调用方断开（ctx 取消）即停。link 暂时断开不算失败，继续等到超时。
func (r *Runtime) threadWait(ctx context.Context, p orbsock.ThreadWaitParams) (apigen.LinkCtlThreadInfo, error) {
	timeout := threadWaitDefault
	if p.TimeoutSeconds > 0 {
		timeout = min(time.Duration(p.TimeoutSeconds)*time.Second, threadWaitMax)
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	get := apigen.LinkCtlThreadGetParams{ThreadID: p.ThreadID, Target: p.Target}
	for {
		raw, err := r.ctlForward(ctx, apigen.MethodThreadGet, get)
		var se *orbsock.Error
		switch {
		case err == nil:
			var info apigen.LinkCtlThreadInfo
			if err := json.Unmarshal(raw, &info); err != nil {
				return info, orbsock.Errorf(orbsock.CodeInternal, "thread.get: %v", err)
			}
			if info.Settled {
				return info, nil
			}
		case errors.As(err, &se) && se.Code == orbsock.CodeOffline:
			if ctx.Err() != nil {
				return apigen.LinkCtlThreadInfo{}, ctx.Err()
			}
		default:
			return apigen.LinkCtlThreadInfo{}, err
		}
		t := time.NewTimer(r.cfg.ThreadPollInterval)
		select {
		case <-t.C:
		case <-deadline.C:
			t.Stop()
			return apigen.LinkCtlThreadInfo{}, orbsock.Errorf(orbsock.CodeTimeout, "thread %s did not settle within %s", p.Target, timeout)
		case <-ctx.Done():
			t.Stop()
			return apigen.LinkCtlThreadInfo{}, ctx.Err()
		}
	}
}
