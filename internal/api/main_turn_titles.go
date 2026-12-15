package api

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// mainTurnTitlesDefault / mainTurnTitlesMax 是 listMainTurnTitles 的缺省与最大页长。
const (
	mainTurnTitlesDefault = 200
	mainTurnTitlesMax     = 500
)

// ListMainTurnTitles 对应 `GET threads/{id}/turn-titles`：主线各回合已生成的标题，按回合时间从新到旧分页。
// 游标是上一页最后一条的 `turnAt:turnEntryId`。
func (s *Server) ListMainTurnTitles(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath, params apigen.ListMainTurnTitlesParams) {
	ctx := r.Context()
	limit := mainTurnTitlesDefault
	if params.Limit != nil {
		if *params.Limit < 1 || *params.Limit > mainTurnTitlesMax {
			WriteError(w, http.StatusBadRequest, "invalid_request", "limit must be 1..500")
			return
		}
		limit = *params.Limit
	}
	q := db.ListMainTurnTitlesParams{ThreadID: id, Limit: int64(limit + 1)}
	if params.Cursor != nil {
		at, eid, ok := strings.Cut(*params.Cursor, ":")
		ts, err := strconv.ParseInt(at, 10, 64)
		if !ok || err != nil || eid == "" {
			WriteError(w, http.StatusBadRequest, "invalid_request", "invalid cursor")
			return
		}
		q.BeforeAt, q.BeforeID = &ts, &eid
	}
	if _, err := s.Store.Q.GetThread(ctx, id); errors.Is(err, sql.ErrNoRows) {
		WriteError(w, http.StatusNotFound, "not_found", "thread not found")
		return
	} else if err != nil {
		writeErr(w, r, err)
		return
	}
	rows, err := s.Store.Q.ListMainTurnTitles(ctx, q)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	page := apigen.MainTurnTitlePage{Items: make([]apigen.MainTurnTitle, 0, min(len(rows), limit))}
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[limit-1]
		next := strconv.FormatInt(last.TurnAt, 10) + ":" + last.TurnEntryID
		page.NextCursor = &next
	}
	for _, t := range rows {
		page.Items = append(page.Items, apigen.MainTurnTitle{
			TurnEntryID: t.TurnEntryID, TurnAt: t.TurnAt, Title: t.Title, Summary: t.Summary, UpdatedAt: t.UpdatedAt,
		})
	}
	WriteJSON(w, http.StatusOK, page)
}

// BackfillMainTurnTitles 对应 `POST threads/{id}/turn-titles/backfill`：主人打开 Bot 主线时，在后台为最近没有标题的回合
// 补生成（coord.BackfillTurnTitles），立即回 202。
func (s *Server) BackfillMainTurnTitles(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	th, err := s.Store.Q.GetThread(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		WriteError(w, http.StatusNotFound, "not_found", "thread not found")
		return
	} else if err != nil {
		writeErr(w, r, err)
		return
	}
	if th.Main != 1 {
		WriteError(w, http.StatusBadRequest, "invalid_request", "not a main conversation")
		return
	}
	svc, ok := s.coordSvc(w)
	if !ok {
		return
	}
	svc.BackfillTurnTitles(id)
	w.WriteHeader(http.StatusAccepted)
}
