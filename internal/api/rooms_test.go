package api_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

type roomMemberJSON struct {
	BotID          string  `json:"botId"`
	Active         bool    `json:"active"`
	InactiveReason *string `json:"inactiveReason"`
	Working        bool    `json:"working"`
}

type roomMessageJSON struct {
	Seq        int64   `json:"seq"`
	AuthorKind string  `json:"authorKind"`
	BotID      *string `json:"botId"`
	Kind       string  `json:"kind"`
	Text       string  `json:"text"`
	ReplyToSeq *int64  `json:"replyToSeq"`
	Depth      int64   `json:"depth"`
	Audience   *struct {
		Kind   string   `json:"kind"`
		Named  []string `json:"named"`
		Judged []string `json:"judged"`
		Judge  *struct {
			Model     string `json:"model"`
			LatencyMs int64  `json:"latencyMs"`
		} `json:"judge"`
	} `json:"audience"`
	Card *struct {
		ConfirmationID string `json:"confirmationId"`
		Action         string `json:"action"`
		What           string `json:"what"`
		State          string `json:"state"`
	} `json:"card"`
}

type roomJSON struct {
	ID           string           `json:"id"`
	ShortID      string           `json:"shortId"`
	Name         string           `json:"name"`
	Topic        *string          `json:"topic"`
	CreatedBy    string           `json:"createdBy"`
	Members      []roomMemberJSON `json:"members"`
	Unread       int64            `json:"unread"`
	LastMessage  *roomMessageJSON `json:"lastMessage"`
	Seq          int64            `json:"seq"`
	OwnerReadSeq int64            `json:"ownerReadSeq"`
	ArchivedAt   *int64           `json:"archivedAt"`
}

func createBotID(t *testing.T, e *h2Env, c h2Cred, name string) string {
	t.Helper()
	r := e.do("POST", "/api/v1/bots", c, map[string]any{"name": name})
	require.Equal(t, 201, r.status, string(r.body))
	var out struct {
		Bot botJSON `json:"bot"`
	}
	r.json(t, &out)
	return out.Bot.ID
}

// M46：房间 REST（建、读、改、成员、归档、发言、分页、已读）与错误映射。
func TestRoomsAPI(t *testing.T) {
	e := newH2Env(t)
	c := h2DeviceToken(t, e)
	ada, bob, cy := createBotID(t, e, c, "Ada"), createBotID(t, e, c, "Bob"), createBotID(t, e, c, "Cy")

	// 校验
	r := e.do("POST", "/api/v1/rooms", c, map[string]any{"name": "  ", "botIds": []string{ada, bob}})
	assert.Equal(t, 400, r.status, string(r.body))
	assert.Equal(t, "invalid_request", r.code(t))
	r = e.do("POST", "/api/v1/rooms", c, map[string]any{"name": "x", "botIds": []string{ada, ada}})
	assert.Equal(t, 400, r.status, string(r.body))
	r = e.do("POST", "/api/v1/bots/"+cy+"/archive", c, nil)
	require.Equal(t, 200, r.status)
	r = e.do("POST", "/api/v1/rooms", c, map[string]any{"name": "x", "botIds": []string{ada, cy}})
	assert.Equal(t, 400, r.status, string(r.body))
	assert.Equal(t, "bot_archived", r.code(t))
	require.Equal(t, 200, e.do("POST", "/api/v1/bots/"+cy+"/unarchive", c, nil).status)
	assert.Equal(t, 403, e.do("POST", "/api/v1/rooms", h2Cred{cookie: e.webSession()}, map[string]any{"name": "x", "botIds": []string{ada, bob}}).status, "写操作要 CSRF")

	r = e.do("POST", "/api/v1/rooms", c, map[string]any{"name": "设计评审", "topic": "首页改版", "botIds": []string{ada, bob}})
	require.Equal(t, 201, r.status, string(r.body))
	var room roomJSON
	r.json(t, &room)
	assert.Regexp(t, `^room_[0-9A-Z]{26}$`, room.ID)
	assert.Regexp(t, `^[a-z2-7]{8}$`, room.ShortID)
	assert.Equal(t, "owner", room.CreatedBy)
	assert.Equal(t, "首页改版", *room.Topic)
	assert.Equal(t, []roomMemberJSON{{BotID: ada, Active: true}, {BotID: bob, Active: true}}, room.Members)
	require.NotNil(t, room.LastMessage)
	assert.Equal(t, "system", room.LastMessage.Kind)
	assert.Equal(t, int64(1), room.Unread)

	// 读：id 与短 id
	for _, id := range []string{room.ID, room.ShortID} {
		r = e.do("GET", "/api/v1/rooms/"+id, c, nil)
		require.Equal(t, 200, r.status, string(r.body))
	}
	assert.Equal(t, 404, e.do("GET", "/api/v1/rooms/room_nope", c, nil).status)

	// 改名、清话题
	r = e.do("PATCH", "/api/v1/rooms/"+room.ID, c, map[string]any{"name": "评审", "topic": ""})
	require.Equal(t, 200, r.status, string(r.body))
	var got roomJSON
	r.json(t, &got)
	assert.Equal(t, "评审", got.Name)
	assert.Nil(t, got.Topic)

	// 成员：换掉 Bob、加入 Cy；有人正在跑本房间的回合 → working
	// 「自动回复」：缺省开着，关掉后留在列表里；缺字段、不在房间里的成员报错
	member := "/api/v1/rooms/" + room.ID + "/members/"
	r = e.do("PATCH", member+bob, c, map[string]any{"autoReply": false})
	require.Equal(t, 200, r.status, string(r.body))
	var auto struct {
		Members []struct {
			BotID     string `json:"botId"`
			AutoReply bool   `json:"autoReply"`
		} `json:"members"`
	}
	r.json(t, &auto)
	require.Len(t, auto.Members, 2)
	for _, m := range auto.Members {
		assert.Equal(t, m.BotID != bob, m.AutoReply)
	}
	assert.Equal(t, 400, e.do("PATCH", member+bob, c, map[string]any{}).status)
	assert.Equal(t, 404, e.do("PATCH", member+cy, c, map[string]any{"autoReply": false}).status)

	r = e.do("PUT", "/api/v1/rooms/"+room.ID+"/members", c, map[string]any{"botIds": []string{ada, cy}})
	require.Equal(t, 200, r.status, string(r.body))
	got = roomJSON{}
	r.json(t, &got)
	require.Len(t, got.Members, 3)
	assert.False(t, got.Members[1].Active)
	assert.Equal(t, "removed", *got.Members[1].InactiveReason)
	assert.Equal(t, "Bob 离开了房间", got.LastMessage.Text)
	r = e.do("PUT", "/api/v1/rooms/"+room.ID+"/members", c, map[string]any{"botIds": []string{ada}})
	assert.Equal(t, 400, r.status, string(r.body))
	_, err := e.st.Q.ClaimRoomMemberTurn(context.Background(), db.ClaimRoomMemberTurnParams{RoomID: room.ID, BotID: ada, Through: 1, RunningTag: "rm_t", Now: 1})
	require.NoError(t, err)
	r = e.do("GET", "/api/v1/rooms/"+room.ID, c, nil)
	got = roomJSON{}
	r.json(t, &got)
	assert.True(t, got.Members[0].Working)

	// 发言
	r = e.do("POST", "/api/v1/rooms/"+room.ID+"/messages", c, map[string]any{"text": "  "})
	assert.Equal(t, 400, r.status, string(r.body))
	r = e.do("POST", "/api/v1/rooms/"+room.ID+"/messages", c, map[string]any{"text": "hi", "replyToSeq": 999})
	assert.Equal(t, 400, r.status, string(r.body))
	r = e.do("POST", "/api/v1/rooms/"+room.ShortID+"/messages", c, map[string]any{"text": "@Ada 看看", "replyToSeq": 1})
	require.Equal(t, 201, r.status, string(r.body))
	var posted roomMessageJSON
	r.json(t, &posted)
	assert.Equal(t, "owner", posted.AuthorKind)
	assert.Equal(t, int64(1), *posted.ReplyToSeq)
	assert.Nil(t, posted.BotID)

	// 引擎写的受众与卡片解析为结构化对象
	_, err = e.st.DB.Exec(`UPDATE room_messages SET audience = ? WHERE room_id = ? AND seq = ?`,
		`{"kind":"named","named":["`+ada+`"],"judge":{"model":"p/m","latencyMs":12}}`, room.ID, posted.Seq)
	require.NoError(t, err)
	_, err = e.st.DB.Exec(`UPDATE rooms SET seq = seq + 1 WHERE id = ?`, room.ID)
	require.NoError(t, err)
	_, err = e.st.DB.Exec(`INSERT INTO room_messages (id, room_id, seq, author_kind, bot_id, kind, text, card, confirmation_id, created_at)
		VALUES ('rmsg_card', ?, ?, 'bot', ?, 'card', '', ?, 'cf_1', 1)`, room.ID, posted.Seq+1, ada,
		`{"confirmationId":"cf_1","action":"send_email","what":"给客户发信","state":"pending"}`)
	require.NoError(t, err)

	// 分页：新到旧，游标为 seq
	r = e.do("GET", "/api/v1/rooms/"+room.ID+"/messages?limit=2", c, nil)
	require.Equal(t, 200, r.status, string(r.body))
	var page struct {
		Items      []roomMessageJSON `json:"items"`
		NextCursor *int64            `json:"nextCursor"`
	}
	r.json(t, &page)
	require.Len(t, page.Items, 2)
	card, line := page.Items[0], page.Items[1]
	assert.Equal(t, "card", card.Kind)
	require.NotNil(t, card.Card)
	assert.Equal(t, "send_email", card.Card.Action)
	assert.Equal(t, "pending", card.Card.State)
	require.NotNil(t, line.Audience)
	assert.Equal(t, "named", line.Audience.Kind)
	assert.Equal(t, []string{ada}, line.Audience.Named)
	assert.Equal(t, "p/m", line.Audience.Judge.Model)
	require.NotNil(t, page.NextCursor)
	r = e.do("GET", fmt.Sprintf("/api/v1/rooms/%s/messages?cursor=%d", room.ID, *page.NextCursor), c, nil)
	require.Equal(t, 200, r.status, string(r.body))
	page.Items, page.NextCursor = nil, nil
	r.json(t, &page)
	assert.Len(t, page.Items, int(line.Seq-1))
	assert.Nil(t, page.NextCursor)
	assert.Equal(t, 400, e.do("GET", "/api/v1/rooms/"+room.ID+"/messages?limit=501", c, nil).status)
	assert.Equal(t, 400, e.do("GET", "/api/v1/rooms/"+room.ID+"/messages?cursor=0", c, nil).status)
	assert.Equal(t, 404, e.do("GET", "/api/v1/rooms/room_nope/messages", c, nil).status)

	// 已读
	r = e.do("GET", "/api/v1/rooms/"+room.ID, c, nil)
	got = roomJSON{}
	r.json(t, &got)
	assert.Equal(t, int64(1), got.Unread, "主人发言之后只剩卡片帖未读")
	r = e.do("POST", "/api/v1/rooms/"+room.ID+"/read", c, map[string]any{"seq": got.Seq})
	require.Equal(t, 204, r.status, string(r.body))
	r = e.do("GET", "/api/v1/rooms/"+room.ID, c, nil)
	got = roomJSON{}
	r.json(t, &got)
	assert.Equal(t, int64(0), got.Unread)
	assert.Equal(t, got.Seq, got.OwnerReadSeq)

	// 归档：列表过滤，发言与改成员 409
	r = e.do("POST", "/api/v1/rooms/"+room.ID+"/archive", c, nil)
	require.Equal(t, 200, r.status, string(r.body))
	got = roomJSON{}
	r.json(t, &got)
	assert.NotNil(t, got.ArchivedAt)
	r = e.do("POST", "/api/v1/rooms/"+room.ID+"/messages", c, map[string]any{"text": "还在吗"})
	assert.Equal(t, 409, r.status, string(r.body))
	assert.Equal(t, "room_archived", r.code(t))
	assert.Equal(t, 409, e.do("PUT", "/api/v1/rooms/"+room.ID+"/members", c, map[string]any{"botIds": []string{ada, bob}}).status)
	assert.Equal(t, 409, e.do("PATCH", "/api/v1/rooms/"+room.ID+"/members/"+ada, c, map[string]any{"autoReply": false}).status)
	listIDs := func(q string) []string {
		r := e.do("GET", "/api/v1/rooms"+q, c, nil)
		require.Equal(t, 200, r.status, string(r.body))
		var out struct {
			Rooms []roomJSON `json:"rooms"`
		}
		r.json(t, &out)
		ids := make([]string, len(out.Rooms))
		for i, room := range out.Rooms {
			ids[i] = room.ID
		}
		return ids
	}
	assert.Empty(t, listIDs(""))
	assert.Equal(t, []string{room.ID}, listIDs("?archived=true"))
	r = e.do("POST", "/api/v1/rooms/"+room.ID+"/unarchive", c, nil)
	require.Equal(t, 200, r.status, string(r.body))
	assert.Equal(t, []string{room.ID}, listIDs(""))
	assert.Equal(t, 404, e.do("POST", "/api/v1/rooms/room_nope/archive", c, nil).status)
	assert.True(t, strings.HasPrefix(room.ID, "room_"))
}

type roomBoardJSON struct {
	Version      int64   `json:"version"`
	Text         string  `json:"text"`
	AuthorKind   *string `json:"authorKind"`
	BotID        *string `json:"botId"`
	RestoredFrom *int64  `json:"restoredFrom"`
	UpdatedAt    *int64  `json:"updatedAt"`
}

// 房间白板 REST：读、改（乐观并发 409 board_conflict、超长 400）、版本列表、恢复（不保留的版本 404）、归档后只读。
func TestRoomBoardAPI(t *testing.T) {
	e := newH2Env(t)
	c := h2DeviceToken(t, e)
	ada, bob := createBotID(t, e, c, "Ada"), createBotID(t, e, c, "Bob")
	r := e.do("POST", "/api/v1/rooms", c, map[string]any{"name": "评审", "botIds": []string{ada, bob}})
	require.Equal(t, 201, r.status, string(r.body))
	var room struct {
		ID           string `json:"id"`
		BoardVersion int64  `json:"boardVersion"`
	}
	r.json(t, &room)
	assert.Zero(t, room.BoardVersion)
	board := func(r h2Resp) roomBoardJSON {
		t.Helper()
		require.Equal(t, 200, r.status, string(r.body))
		var b roomBoardJSON
		r.json(t, &b)
		return b
	}
	base := "/api/v1/rooms/" + room.ID + "/board"

	b := board(e.do("GET", base, c, nil))
	assert.Equal(t, roomBoardJSON{}, b, "从没写过：version 0，其余省略")

	b = board(e.do("PUT", base, c, map[string]any{"text": "## 结论\n- 周五发版", "baseVersion": 0}))
	assert.EqualValues(t, 1, b.Version)
	assert.Equal(t, "owner", *b.AuthorKind)
	assert.Nil(t, b.BotID)
	assert.NotNil(t, b.UpdatedAt)
	assert.Equal(t, 403, e.do("PUT", base, h2Cred{cookie: e.webSession()}, map[string]any{"text": "x", "baseVersion": 1}).status, "写操作要 CSRF")

	r = e.do("PUT", base, c, map[string]any{"text": "别的", "baseVersion": 0})
	assert.Equal(t, 409, r.status, string(r.body))
	assert.Equal(t, "board_conflict", r.code(t))
	r = e.do("PUT", base, c, map[string]any{"text": strings.Repeat("字", 4001), "baseVersion": 1})
	assert.Equal(t, 400, r.status, string(r.body))
	assert.Equal(t, "invalid_request", r.code(t))

	board(e.do("PUT", base, c, map[string]any{"text": "第二版", "baseVersion": 1}))
	r = e.do("GET", base+"/versions", c, nil)
	require.Equal(t, 200, r.status, string(r.body))
	var list struct {
		Items []roomBoardJSON `json:"items"`
	}
	r.json(t, &list)
	require.Len(t, list.Items, 2)
	assert.EqualValues(t, 2, list.Items[0].Version, "从新到旧")

	b = board(e.do("POST", base+"/restore", c, map[string]any{"version": 1, "baseVersion": 2}))
	assert.EqualValues(t, 3, b.Version)
	assert.Equal(t, "## 结论\n- 周五发版", b.Text)
	assert.EqualValues(t, 1, *b.RestoredFrom)
	r = e.do("POST", base+"/restore", c, map[string]any{"version": 9, "baseVersion": 3})
	assert.Equal(t, 404, r.status, string(r.body))

	r = e.do("GET", "/api/v1/rooms/"+room.ID, c, nil)
	r.json(t, &room)
	assert.EqualValues(t, 3, room.BoardVersion)

	require.Equal(t, 200, e.do("POST", "/api/v1/rooms/"+room.ID+"/archive", c, nil).status)
	r = e.do("PUT", base, c, map[string]any{"text": "x", "baseVersion": 3})
	assert.Equal(t, 409, r.status, string(r.body))
	assert.Equal(t, "room_archived", r.code(t))
	assert.EqualValues(t, 3, board(e.do("GET", base, c, nil)).Version, "归档后仍能读")
	assert.Equal(t, 404, e.do("GET", "/api/v1/rooms/room_nope/board", c, nil).status)
}
