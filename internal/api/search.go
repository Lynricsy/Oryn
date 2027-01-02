package api

import (
	"database/sql"
	"errors"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/search"
)

// SearchDeps 是对话内容全文搜索的依赖。
type SearchDeps struct {
	Service *search.Service
}

// SearchMessages 对应 `GET search?q=&limit=&cursor=`。
func (s *Server) SearchMessages(w http.ResponseWriter, r *http.Request, params apigen.SearchMessagesParams) {
	if s.Search == nil || s.Search.Service == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "search service not configured")
		return
	}
	p := search.Params{Q: params.Q}
	if params.Limit != nil {
		if *params.Limit < 1 || *params.Limit > search.MaxLimit {
			WriteError(w, http.StatusBadRequest, "invalid_request", "limit 须在 1–50 之间")
			return
		}
		p.Limit = *params.Limit
	}
	if params.Cursor != nil {
		p.Cursor = *params.Cursor
	}
	res, err := s.Search.Service.Search(r.Context(), p)
	writeSearch(w, res, err)
}

// FindInThread 对应 `GET threads/{id}/find?q=`。
func (s *Server) FindInThread(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath, params apigen.FindInThreadParams) {
	if s.Search == nil || s.Search.Service == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "search service not configured")
		return
	}
	res, err := s.Search.Service.FindInThread(r.Context(), id, params.Q)
	if errors.Is(err, sql.ErrNoRows) {
		WriteError(w, http.StatusNotFound, "not_found", "thread not found")
		return
	}
	writeSearch(w, res, err)
}

// GetThreadOutline 对应 `GET threads/{id}/outline`。
func (s *Server) GetThreadOutline(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	if s.Search == nil || s.Search.Service == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "search service not configured")
		return
	}
	res, err := s.Search.Service.ThreadOutline(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		WriteError(w, http.StatusNotFound, "not_found", "thread not found")
		return
	}
	if errors.Is(err, search.ErrOutlineTimeout) {
		// 读过的部分已经在系统缓存里，再来一次会快得多
		w.Header().Set("Retry-After", "1")
		WriteError(w, http.StatusServiceUnavailable, "outline_timeout", "对话太长，这次没读完，再试一次")
		return
	}
	writeSearch(w, res, err)
}

func writeSearch(w http.ResponseWriter, res any, err error) {
	if err != nil {
		if errors.Is(err, search.ErrInvalid) {
			WriteError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		if errors.Is(err, search.ErrTimeout) {
			// 期限到时语句已中断、连接已让出；稍后重试或换更具体的词
			w.Header().Set("Retry-After", "5")
			WriteError(w, http.StatusServiceUnavailable, "search_timeout", "搜索超时，请换更具体的词或稍后重试")
			return
		}
		writeInternalErr(w, "搜索失败", err)
		return
	}
	WriteJSON(w, http.StatusOK, res)
}
