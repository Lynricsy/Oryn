package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbs"
)

// GetOrbProcTop 按需采样进程排行。始终按后台请求处理，不计用户交互、不唤醒 orb。
func (s *Server) GetOrbProcTop(w http.ResponseWriter, r *http.Request, id apigen.OrbIDPath, params apigen.GetOrbProcTopParams) {
	limit, sort := 10, apigen.OrbProcSortCPU
	if params.Limit != nil {
		limit = min(*params.Limit, 50)
	}
	if params.Sort != nil {
		sort = *params.Sort
	}
	if limit < 1 || !sort.Valid() {
		WriteError(w, http.StatusBadRequest, "invalid_request", "limit 须为正整数，sort 须为 cpu 或 rss")
		return
	}
	svc, ok := s.orbsSvc(w)
	if !ok {
		return
	}
	if err := svc.EnsureUsable(r.Context(), id, "proc", false, 0); err != nil {
		writeOrbHTTPErr(w, err, true)
		return
	}

	// 只从校验过的整数和枚举构造请求，不透传客户端的查询串、请求头或请求体。
	ctx, cancel := context.WithTimeout(r.Context(), orbCallTimeout)
	defer cancel()
	target := "/proc/top?limit=" + strconv.Itoa(limit) + "&sort=" + string(sort)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	resp, err := svc.Do(ctx, id, req)
	if err == nil {
		defer resp.Body.Close()
		if top, valid := readOrbProcTop(resp, limit); valid {
			w.Header().Set("Cache-Control", "no-store")
			WriteJSON(w, http.StatusOK, top)
			return
		}
		err = errOrbBadResponse
	}
	switch {
	case r.Context().Err() != nil:
		// 客户端已离开。
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		WriteError(w, http.StatusGatewayTimeout, "orbd_timeout", errOrbTimeout.Error())
	case errors.Is(err, orbs.ErrOrbNotReady), errors.Is(err, orbs.ErrOrbdOutdated), errors.Is(err, orbs.ErrOrbGone):
		writeOrbHTTPErr(w, err, true)
	case errors.Is(err, errOrbBadResponse):
		WriteError(w, http.StatusBadGateway, "orbd_bad_response", "orbd 返回了不符合约定的响应")
	default:
		WriteError(w, http.StatusBadGateway, "orbd_unreachable", "无法连接 orbd")
	}
}

// 最多 50 条短记录。只解码并返回约定字段，避免旧版或异常 orbd 夹带命令行、标题或原始错误。
func readOrbProcTop(resp *http.Response, limit int) (apigen.OrbProcTop, bool) {
	const maxBytes = 64 << 10
	var top apigen.OrbProcTop
	if resp.StatusCode != http.StatusOK || resp.ContentLength > maxBytes {
		return top, false
	}
	body, err := io.ReadAll(&cappedBody{ReadCloser: resp.Body, left: maxBytes})
	if err != nil || json.Unmarshal(body, &top) != nil || top.Processes == nil || len(top.Processes) > limit {
		return top, false
	}
	for i := range top.Processes {
		p := &top.Processes[i]
		if p.Pid < 1 || p.CPUPct < 0 || p.RssBytes < 0 {
			return top, false
		}
		o := &p.Owner
		switch o.Kind {
		case apigen.OrbProcService:
			o.ThreadID, o.TerminalID = nil, nil
		case apigen.OrbProcAgent:
			o.ServiceName, o.TerminalID = nil, nil
		case apigen.OrbProcBackground, apigen.OrbProcTerminal:
			o.ServiceName = nil
		case apigen.OrbProcOther:
			*o = apigen.OrbProcessOwner{Kind: apigen.OrbProcOther}
		default:
			return top, false
		}
	}
	return top, true
}
