package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/rooms"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 群聊房间（M46）：只给主人用。助手经 oryn 调用一律被拒（见 coord 的 apiPolicy），Bot 在房间里说话、读历史、建房间、
// 改成员走它自己的宿主工具。

// ListRooms 对应 `GET rooms?archived=`。
func (s *Server) ListRooms(w http.ResponseWriter, r *http.Request, params apigen.ListRoomsParams) {
	svc, ok := s.roomsSvc(w)
	if !ok {
		return
	}
	list, err := svc.List(r.Context(), params.Archived != nil && *params.Archived)
	if err != nil {
		writeRoomErr(w, r, err)
		return
	}
	out := apigen.RoomList{Rooms: make([]apigen.Room, 0, len(list))}
	for _, room := range list {
		out.Rooms = append(out.Rooms, roomJSON(room))
	}
	WriteJSON(w, http.StatusOK, out)
}

// CreateRoom 对应 `POST rooms`：主人建房间。
func (s *Server) CreateRoom(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.roomsSvc(w)
	if !ok {
		return
	}
	var req apigen.RoomCreate
	if !decodeJSON(w, r, &req) {
		return
	}
	room, err := svc.Create(r.Context(), rooms.CreateParams{Name: req.Name, Topic: req.Topic, BotIDs: req.BotIds, CreatedBy: rooms.CreatedByOwner})
	if err != nil {
		writeRoomErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusCreated, roomJSON(room))
}

// GetRoom 对应 `GET rooms/{id}`（id 或短 id）。
func (s *Server) GetRoom(w http.ResponseWriter, r *http.Request, id apigen.RoomIDPath) {
	svc, ok := s.roomsSvc(w)
	if !ok {
		return
	}
	room, err := svc.Get(r.Context(), id)
	if err != nil {
		writeRoomErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, roomJSON(room))
}

// UpdateRoom 对应 `PATCH rooms/{id}`：省略的字段不变，topic 空串即清除。
func (s *Server) UpdateRoom(w http.ResponseWriter, r *http.Request, id apigen.RoomIDPath) {
	svc, ok := s.roomsSvc(w)
	if !ok {
		return
	}
	var req apigen.RoomUpdate
	if !decodeJSON(w, r, &req) {
		return
	}
	var topic **string
	if req.Topic != nil {
		topic = &req.Topic
	}
	room, err := svc.Update(r.Context(), id, req.Name, topic)
	if err != nil {
		writeRoomErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, roomJSON(room))
}

// ArchiveRoom 对应 `POST rooms/{id}/archive`。
func (s *Server) ArchiveRoom(w http.ResponseWriter, r *http.Request, id apigen.RoomIDPath) {
	s.setRoomArchived(w, r, id, (*rooms.Service).Archive)
}

// UnarchiveRoom 对应 `POST rooms/{id}/unarchive`。
func (s *Server) UnarchiveRoom(w http.ResponseWriter, r *http.Request, id apigen.RoomIDPath) {
	s.setRoomArchived(w, r, id, (*rooms.Service).Unarchive)
}

func (s *Server) setRoomArchived(w http.ResponseWriter, r *http.Request, id string, op func(*rooms.Service, context.Context, string) (rooms.Room, error)) {
	svc, ok := s.roomsSvc(w)
	if !ok {
		return
	}
	room, err := op(svc, r.Context(), id)
	if err != nil {
		writeRoomErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, roomJSON(room))
}

// UpdateRoomMember 对应 `PATCH rooms/{id}/members/{botId}`：改一个成员的「自动回复」。
func (s *Server) UpdateRoomMember(w http.ResponseWriter, r *http.Request, id apigen.RoomIDPath, botID apigen.BotID) {
	svc, ok := s.roomsSvc(w)
	if !ok {
		return
	}
	var req struct {
		AutoReply *bool `json:"autoReply"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.AutoReply == nil {
		WriteError(w, http.StatusBadRequest, "invalid_request", "缺少 autoReply")
		return
	}
	room, err := svc.SetAutoReply(r.Context(), id, botID, *req.AutoReply)
	if err != nil {
		writeRoomErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, roomJSON(room))
}

// PutRoomMembers 对应 `PUT rooms/{id}/members`：整体替换成员。
func (s *Server) PutRoomMembers(w http.ResponseWriter, r *http.Request, id apigen.RoomIDPath) {
	svc, ok := s.roomsSvc(w)
	if !ok {
		return
	}
	var req apigen.RoomMembersInput
	if !decodeJSON(w, r, &req) {
		return
	}
	room, err := svc.SetMembers(r.Context(), id, req.BotIds)
	if err != nil {
		writeRoomErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, roomJSON(room))
}

// ListRoomMessages 对应 `GET rooms/{id}/messages?limit&cursor`：从新到旧，游标是上一页最旧一行的 seq。
func (s *Server) ListRoomMessages(w http.ResponseWriter, r *http.Request, id apigen.RoomIDPath, params apigen.ListRoomMessagesParams) {
	svc, ok := s.roomsSvc(w)
	if !ok {
		return
	}
	limit := rooms.DefaultPageSize
	if params.Limit != nil {
		if *params.Limit < 1 || *params.Limit > rooms.MaxPageSize {
			WriteError(w, http.StatusBadRequest, "invalid_request", "limit must be 1..500")
			return
		}
		limit = *params.Limit
	}
	if params.Cursor != nil && *params.Cursor < 1 {
		WriteError(w, http.StatusBadRequest, "invalid_request", "invalid cursor")
		return
	}
	rows, next, err := svc.Messages(r.Context(), id, params.Cursor, limit)
	if err != nil {
		writeRoomErr(w, r, err)
		return
	}
	out := apigen.RoomMessagePage{Items: make([]apigen.RoomMessage, 0, len(rows)), NextCursor: next}
	for _, m := range rows {
		out.Items = append(out.Items, roomMessageJSON(m))
	}
	WriteJSON(w, http.StatusOK, out)
}

// PostRoomMessage 对应 `POST rooms/{id}/messages`：主人发言（开新触发，调度引擎随后按受众唤醒成员）。
func (s *Server) PostRoomMessage(w http.ResponseWriter, r *http.Request, id apigen.RoomIDPath) {
	svc, ok := s.roomsSvc(w)
	if !ok {
		return
	}
	var req apigen.RoomPost
	if !decodeJSON(w, r, &req) {
		return
	}
	m, err := svc.PostOwner(r.Context(), id, req.Text, req.ReplyToSeq)
	if err != nil {
		writeRoomErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusCreated, roomMessageJSON(m))
}

// MarkRoomRead 对应 `POST rooms/{id}/read`：推进主人读到的位置。
func (s *Server) MarkRoomRead(w http.ResponseWriter, r *http.Request, id apigen.RoomIDPath) {
	svc, ok := s.roomsSvc(w)
	if !ok {
		return
	}
	var req apigen.RoomReadInput
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := svc.MarkRead(r.Context(), id, req.Seq); err != nil {
		writeRoomErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// GetRoomBoard 对应 `GET rooms/{id}/board`：当前白板（从没写过时 version 0）。
func (s *Server) GetRoomBoard(w http.ResponseWriter, r *http.Request, id apigen.RoomIDPath) {
	svc, ok := s.roomsSvc(w)
	if !ok {
		return
	}
	b, err := svc.Board(r.Context(), id)
	if err != nil {
		writeRoomErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, roomBoardJSON(b))
}

// PutRoomBoard 对应 `PUT rooms/{id}/board`：主人整体改写白板（带上看到的版本）。
func (s *Server) PutRoomBoard(w http.ResponseWriter, r *http.Request, id apigen.RoomIDPath) {
	svc, ok := s.roomsSvc(w)
	if !ok {
		return
	}
	var req apigen.RoomBoardInput
	if !decodeJSON(w, r, &req) {
		return
	}
	b, _, err := svc.SetBoard(r.Context(), rooms.SetBoardParams{RoomID: id, Text: req.Text, BaseVersion: req.BaseVersion})
	if err != nil {
		writeRoomErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, roomBoardJSON(b))
}

// ListRoomBoardVersions 对应 `GET rooms/{id}/board/versions`：保留的版本，从新到旧。
func (s *Server) ListRoomBoardVersions(w http.ResponseWriter, r *http.Request, id apigen.RoomIDPath) {
	svc, ok := s.roomsSvc(w)
	if !ok {
		return
	}
	list, err := svc.BoardVersions(r.Context(), id)
	if err != nil {
		writeRoomErr(w, r, err)
		return
	}
	out := apigen.RoomBoardVersionList{Items: make([]apigen.RoomBoard, 0, len(list))}
	for _, b := range list {
		out.Items = append(out.Items, roomBoardJSON(b))
	}
	WriteJSON(w, http.StatusOK, out)
}

// RestoreRoomBoard 对应 `POST rooms/{id}/board/restore`：把旧版本的正文恢复为新的一版。
func (s *Server) RestoreRoomBoard(w http.ResponseWriter, r *http.Request, id apigen.RoomIDPath) {
	svc, ok := s.roomsSvc(w)
	if !ok {
		return
	}
	var req apigen.RoomBoardRestore
	if !decodeJSON(w, r, &req) {
		return
	}
	b, _, err := svc.RestoreBoard(r.Context(), id, req.Version, req.BaseVersion)
	if err != nil {
		writeRoomErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, roomBoardJSON(b))
}

// roomsSvc 取房间服务；未启用时已写出 501。
func (s *Server) roomsSvc(w http.ResponseWriter) (*rooms.Service, bool) {
	if s.Rooms == nil || s.Rooms.Service == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "房间服务未启用")
		return nil, false
	}
	return s.Rooms.Service, true
}

// writeRoomErr 把房间服务的哨兵错误映射为 REST 错误。
func writeRoomErr(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, rooms.ErrNotFound):
		WriteError(w, http.StatusNotFound, "not_found", "房间不存在")
	case errors.Is(err, rooms.ErrArchived):
		WriteError(w, http.StatusConflict, "room_archived", "房间已归档")
	case errors.Is(err, rooms.ErrBoardConflict):
		WriteError(w, http.StatusConflict, "board_conflict", "白板已被更新，请载入最新版本后再改")
	case errors.Is(err, rooms.ErrBoardVersionNotFound):
		WriteError(w, http.StatusNotFound, "not_found", "白板版本不存在或已不保留")
	case errors.Is(err, rooms.ErrMemberNotFound):
		WriteError(w, http.StatusNotFound, "not_found", "它不在这个房间里")
	case errors.Is(err, rooms.ErrTooFewMembers):
		WriteError(w, http.StatusBadRequest, "invalid_request", "房间至少要有 2 个 Bot")
	case errors.Is(err, rooms.ErrTooManyMembers):
		WriteError(w, http.StatusBadRequest, "invalid_request", "房间至多 6 个 Bot")
	case errors.Is(err, rooms.ErrBotArchived):
		WriteError(w, http.StatusBadRequest, "bot_archived", "成员里有已归档的 Bot")
	case errors.Is(err, rooms.ErrInvalid):
		WriteError(w, http.StatusBadRequest, "invalid_request", rooms.InvalidReason(err))
	default:
		writeErr(w, r, err)
	}
}

func roomJSON(room rooms.Room) apigen.Room {
	out := apigen.Room{
		ID: room.ID, ShortID: room.ShortID, Name: room.Name, Topic: room.Topic, CreatedBy: room.CreatedBy,
		Members: make([]apigen.RoomMember, 0, len(room.Members)), Unread: room.Unread, Seq: room.Seq,
		OwnerReadSeq: room.OwnerReadSeq, BoardVersion: room.BoardVersion, ArchivedAt: room.ArchivedAt, CreatedAt: room.CreatedAt, UpdatedAt: room.UpdatedAt,
	}
	for _, m := range room.Members {
		mem := apigen.RoomMember{BotID: m.BotID, Active: m.InactiveReason == nil, Working: m.RunningTag != nil, AutoReply: m.AutoReply != 0}
		if m.InactiveReason != nil {
			reason := apigen.RoomMemberInactiveReason(*m.InactiveReason)
			mem.InactiveReason = &reason
		}
		out.Members = append(out.Members, mem)
	}
	if room.Last != nil {
		last := roomMessageJSON(*room.Last)
		out.LastMessage = &last
	}
	return out
}

func roomMessageJSON(m db.RoomMessage) apigen.RoomMessage {
	out := apigen.RoomMessage{
		Seq: m.Seq, AuthorKind: apigen.RoomMessageAuthorKind(m.AuthorKind), BotID: m.BotID, Kind: apigen.RoomMessageKind(m.Kind),
		Text: m.Text, ReplyToSeq: m.ReplyToSeq, Depth: m.Depth, CreatedAt: m.CreatedAt,
	}
	// audience / card 是引擎写的 JSON；解析不了时省略（只影响审计与卡片展示）
	if m.Audience != nil {
		var a apigen.RoomAudience
		if json.Unmarshal([]byte(*m.Audience), &a) == nil && a.Kind != "" {
			out.Audience = &a
		}
	}
	if m.Card != nil {
		var c apigen.RoomCard
		if json.Unmarshal([]byte(*m.Card), &c) == nil {
			out.Card = &c
		}
	}
	return out
}

func roomBoardJSON(b db.RoomBoardVersion) apigen.RoomBoard {
	out := apigen.RoomBoard{Version: b.Version, Text: b.Text, BotID: b.BotID, RestoredFrom: b.RestoredFrom}
	if b.Version > 0 {
		kind := apigen.RoomBoardAuthorKind(b.AuthorKind)
		out.AuthorKind, out.UpdatedAt = &kind, &b.CreatedAt
	}
	return out
}
