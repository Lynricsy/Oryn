package realtime_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// M46：rooms.changed 与 room.message 发给全部私有连接；room.watch / room.unwatch 与断开维护 RoomWatched。
func TestRoomEventsAndWatch(t *testing.T) {
	e := newEnv(t)
	a := e.dial("dev_a")
	b := e.dial("dev_b")
	const room = "room_01J0000000000000000000000A"

	e.hub.RoomsChanged(room)
	e.hub.RoomsChanged("")
	e.hub.RoomMessage(room, 7)
	for _, c := range []*client{a, b} {
		var ev struct {
			RoomID *string `json:"roomId"`
			Seq    int64   `json:"seq"`
		}
		require.NoError(t, json.Unmarshal(c.next(func(m msg) bool { return m.Type == "rooms.changed" }).raw, &ev))
		require.NotNil(t, ev.RoomID)
		assert.Equal(t, room, *ev.RoomID)
		ev.RoomID = nil
		require.NoError(t, json.Unmarshal(c.next(func(m msg) bool { return m.Type == "rooms.changed" }).raw, &ev))
		assert.Nil(t, ev.RoomID, "空 roomId 不带")
		require.NoError(t, json.Unmarshal(c.next(func(m msg) bool { return m.Type == "room.message" }).raw, &ev))
		assert.Equal(t, room, *ev.RoomID)
		assert.Equal(t, int64(7), ev.Seq)
	}

	assert.False(t, e.hub.RoomWatched(room))
	a.send(map[string]any{"type": "room.watch", "roomId": room})
	b.send(map[string]any{"type": "room.watch", "roomId": room})
	b.send(map[string]any{"type": "room.watch", "roomId": room})
	require.Eventually(t, func() bool { return e.hub.RoomWatched(room) }, 5*time.Second, 10*time.Millisecond)

	b.send(map[string]any{"type": "room.watch", "roomId": "nope"})
	assert.Equal(t, "bad_message", b.next(func(m msg) bool { return m.Type == "error" }).Code)

	// a unwatch 后 b 仍在看
	a.send(map[string]any{"type": "room.unwatch", "roomId": room})
	a.send(map[string]any{"type": "ping"})
	a.next(func(m msg) bool { return m.Type == "pong" })
	assert.True(t, e.hub.RoomWatched(room))

	// 断开等于全部 unwatch
	require.NoError(t, b.ws.CloseNow())
	require.Eventually(t, func() bool { return !e.hub.RoomWatched(room) }, 5*time.Second, 10*time.Millisecond)
}
