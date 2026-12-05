package api

// bot_memory.go：M49 Bot 的备忘旧版与私有工作日志。助手经 oryn 工具只能读备忘旧版；恢复、日志的列表与删除对 Bot 一律
// deny（见 coord 的 apiPolicy）。

import (
	"errors"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
)

// ListBotNotesVersions 对应 `GET bots/{id}/notes/versions`。
func (s *Server) ListBotNotesVersions(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath) {
	svc, ok := s.botsSvc(w)
	if !ok {
		return
	}
	rows, err := svc.NotesVersions(r.Context(), id)
	if err != nil {
		writeBotErr(w, r, err)
		return
	}
	out := apigen.BotNotesVersionList{Items: make([]apigen.BotNotesVersion, 0, len(rows))}
	for _, v := range rows {
		out.Items = append(out.Items, apigen.BotNotesVersion{
			ID: v.ID, Text: v.Text, NotesUpdatedAt: v.NotesUpdatedAt, SavedAt: v.SavedAt,
			By: apigen.BotNotesVersionBy(v.Actor), ThreadID: v.ThreadID,
		})
	}
	WriteJSON(w, http.StatusOK, out)
}

// RestoreBotNotes 对应 `POST bots/{id}/notes/restore`：当前文本也存为旧版，所以恢复可以再撤。
func (s *Server) RestoreBotNotes(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath) {
	svc, ok := s.botsSvc(w)
	if !ok {
		return
	}
	var in apigen.BotNotesRestore
	if !decodeJSON(w, r, &in) {
		return
	}
	n, err := svc.RestoreNotes(r.Context(), id, in.VersionID)
	if errors.Is(err, bots.ErrNotesVersionNotFound) {
		WriteError(w, http.StatusNotFound, "not_found", "这个 Bot 没有这个备忘旧版")
		return
	}
	if err != nil {
		writeBotErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.AssistantNotes{Text: n.Text, UpdatedAt: n.UpdatedAt})
}

// ListBotJournal 对应 `GET bots/{id}/journal?offset=&limit=`：主 Bot → 400 `primary_bot_no_private_memory`，
// 记忆不可用 → 409 `bot_memory_unavailable`。
func (s *Server) ListBotJournal(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath, params apigen.ListBotJournalParams) {
	mem, ok := s.ownerMemorySvc(w)
	if !ok {
		return
	}
	_, b, ok := s.botByID(w, r, id)
	if !ok {
		return
	}
	offset, limit := 0, 0
	if params.Offset != nil {
		offset = *params.Offset
	}
	if params.Limit != nil {
		limit = *params.Limit
	}
	out, err := mem.BotJournalList(r.Context(), bots.ShortID(b), offset, limit)
	if err != nil {
		writeOwnerMemoryErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// DeleteBotJournal 对应 `DELETE bots/{id}/journal/{docId}`：只删工作日志，不可恢复。
func (s *Server) DeleteBotJournal(w http.ResponseWriter, r *http.Request, id apigen.BotIDPath, docID apigen.BotJournalDocIDPath) {
	mem, ok := s.ownerMemorySvc(w)
	if !ok {
		return
	}
	_, b, ok := s.botByID(w, r, id)
	if !ok {
		return
	}
	if err := mem.DeleteBotJournal(r.Context(), bots.ShortID(b), docID); err != nil {
		writeOwnerMemoryErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
