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

// mainMessagesDefault / mainMessagesMax 是 listMainMessages 的缺省与最大页长。
const (
	mainMessagesDefault = 200
	mainMessagesMax     = 500
)

// ListMainMessages 对应 `GET threads/{id}/main-messages`（M41）：主线发给主人的消息，从新到旧分页。
// 游标是上一页最后一条的 `createdAt:id`。
func (s *Server) ListMainMessages(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath, params apigen.ListMainMessagesParams) {
	ctx := r.Context()
	limit := mainMessagesDefault
	if params.Limit != nil {
		if *params.Limit < 1 || *params.Limit > mainMessagesMax {
			WriteError(w, http.StatusBadRequest, "invalid_request", "limit must be 1..500")
			return
		}
		limit = *params.Limit
	}
	q := db.ListMainMessagesParams{ThreadID: id, Limit: int64(limit + 1)}
	if params.Cursor != nil {
		at, mid, ok := strings.Cut(*params.Cursor, ":")
		ts, err := strconv.ParseInt(at, 10, 64)
		if !ok || err != nil || mid == "" {
			WriteError(w, http.StatusBadRequest, "invalid_request", "invalid cursor")
			return
		}
		q.BeforeAt, q.BeforeID = &ts, &mid
	}
	th, err := s.Store.Q.GetThread(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		WriteError(w, http.StatusNotFound, "not_found", "thread not found")
		return
	} else if err != nil {
		writeErr(w, r, err)
		return
	}
	// M44：发言口径取线程所属 Bot 的 speech_since（没有 bot_id 的按主 Bot）
	var bot db.Bot
	if th.BotID != nil {
		bot, err = s.Store.Q.GetBot(ctx, *th.BotID)
	} else {
		bot, err = s.Store.Q.GetPrimaryBot(ctx)
	}
	if err != nil {
		writeErr(w, r, err)
		return
	}
	rows, err := s.Store.Q.ListMainMessages(ctx, q)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	page := apigen.MainMessagePage{Items: make([]apigen.MainMessage, 0, min(len(rows), limit)), SpeechSince: bot.SpeechSince}
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[limit-1]
		next := strconv.FormatInt(last.CreatedAt, 10) + ":" + last.ID
		page.NextCursor = &next
	}
	for _, m := range rows {
		page.Items = append(page.Items, apigen.MainMessage{
			ID: m.ID, Text: m.Text, Source: apigen.MainMessageSource(m.Source),
			ToolCallID: m.ToolCallID, AnchorEntryID: m.AnchorEntryID, CreatedAt: m.CreatedAt,
		})
	}
	WriteJSON(w, http.StatusOK, page)
}
