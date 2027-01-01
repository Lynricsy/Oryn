package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// ListThreadResults 返回收件箱里做完的活，不取正文和改动文件。
func (s *Server) ListThreadResults(w http.ResponseWriter, r *http.Request) {
	rows, err := s.Store.ListThreadResults(r.Context())
	if err != nil {
		writeErr(w, r, err)
		return
	}
	results := make([]apigen.ThreadResult, len(rows))
	for i, row := range rows {
		results[i] = apigen.ThreadResult{
			ThreadID: row.ThreadID, Outcome: apigen.ThreadResultOutcome(row.Outcome), FinishedAt: row.FinishedAt,
			Excerpt: row.Excerpt, ChangesPending: row.ChangesPending,
		}
		if row.Changes != nil {
			if err := json.Unmarshal(row.Changes, &results[i].Changes); err != nil {
				writeErr(w, r, err)
				return
			}
		}
	}
	WriteJSON(w, http.StatusOK, apigen.ThreadResultList{Results: results})
}

// GetThreadResult 返回最近一次做完的结论。没有记录时只给空闲工作线程的末轮答复。
func (s *Server) GetThreadResult(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath) {
	row, err := s.Store.GetThreadResult(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		WriteError(w, http.StatusNotFound, "no_result", "没有做完的记录")
		return
	}
	if err != nil {
		writeErr(w, r, err)
		return
	}
	out := apigen.ThreadResultDetail{
		ThreadID: id, Outcome: apigen.ThreadResultOutcome(row.Outcome), FinishedAt: row.FinishedAt,
		Replies: make([]apigen.ThreadResultReply, len(row.Replies)), ChangesPending: row.ChangesPending,
	}
	for i, a := range row.Replies {
		out.Replies[i] = apigen.ThreadResultReply{EntryID: a.EntryID, Text: a.Text, Supplement: a.Supplement}
	}
	if row.Changes != nil {
		if err := json.Unmarshal(row.Changes, &out.Changes); err != nil {
			writeErr(w, r, err)
			return
		}
		if err := json.Unmarshal(row.Files, &out.Files); err != nil {
			writeErr(w, r, err)
			return
		}
	}
	if row.FromTurn != nil && row.ToTurn != nil {
		out.Range = &struct {
			From string `json:"from"`
			To   string `json:"to"`
		}{*row.FromTurn, *row.ToTurn}
	}
	WriteJSON(w, http.StatusOK, out)
}
