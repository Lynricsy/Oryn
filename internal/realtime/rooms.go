package realtime

import (
	"regexp"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// maxRoomWatches 是单连接同时观看的房间上限。
const maxRoomWatches = 32

var roomIDRe = regexp.MustCompile(`^room_[0-9A-Z]{26}$`)

// RoomsChanged 实现 rooms.Config.Changed：房间的成员、归档、名字、未读或成员「在忙」变了，广播给全部私有连接（M46）。
// roomID 为空时不带 roomId（全部房间失效）。
func (h *Hub) RoomsChanged(roomID string) {
	msg := apigen.WsServerRoomsChanged{Type: apigen.WsServerRoomsChangedTypeRoomsChanged}
	if roomID != "" {
		msg.RoomID = &roomID
	}
	h.toAll(msg)
}

// RoomMessage 实现 rooms.Config.Message：房间新写入了第 seq 行，广播给全部私有连接（M46）。
func (h *Hub) RoomMessage(roomID string, seq int64) {
	h.toAll(apigen.WsServerRoomMessage{Type: apigen.WsServerRoomMessageTypeRoomMessage, RoomID: roomID, Seq: seq})
}

// RoomWatched 报告是否有私有连接正在观看房间 roomID（主人正打开它；通知据此抑制）。
func (h *Hub) RoomWatched(roomID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.roomWatches[roomID]) > 0
}

// watchRoom 处理 `room.watch {roomId}`：登记观看（重复发送无副作用）。
func (h *Hub) watchRoom(c *conn, roomID string) {
	if !roomIDRe.MatchString(roomID) {
		c.sendError("bad_message", "room.watch requires a valid room id", nil, "")
		return
	}
	if !h.addRoomWatch(c, roomID) {
		c.sendError("too_many_watches", "too many rooms watched on one connection", nil, "")
	}
}

// addRoomWatch 登记 c 观看 roomID；单连接的观看数已到上限时返回 false。
func (h *Hub) addRoomWatch(c *conn, roomID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	m := h.roomWatches[roomID]
	if _, had := m[c]; had {
		return true
	}
	if c.roomWatches >= maxRoomWatches {
		return false
	}
	if h.roomWatches == nil {
		h.roomWatches = map[string]map[*conn]struct{}{}
	}
	if m == nil {
		m = map[*conn]struct{}{}
		h.roomWatches[roomID] = m
	}
	m[c] = struct{}{}
	c.roomWatches++
	return true
}

// unwatchRoom 处理 `room.unwatch {roomId}`；没在观看时什么也不做。
func (h *Hub) unwatchRoom(c *conn, roomID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.unwatchRoomLocked(c, roomID)
}

func (h *Hub) unwatchRoomLocked(c *conn, roomID string) {
	m := h.roomWatches[roomID]
	if _, had := m[c]; !had {
		return
	}
	delete(m, c)
	c.roomWatches--
	if len(m) == 0 {
		delete(h.roomWatches, roomID)
	}
}

// unwatchRooms 在连接断开时清除它的全部房间观看。
func (h *Hub) unwatchRooms(c *conn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for id := range h.roomWatches {
		h.unwatchRoomLocked(c, id)
	}
}
