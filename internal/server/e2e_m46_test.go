package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/rooms"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M46 端到端（计划步骤 S8）：真实的 orynd、协调宿主（沙箱里的 fakeomp），假判官模型。主人建两个专职 Bot，与主 Bot 组成
// 三人房间 → 点名两个成员并行回合、一个 @ 第三个出第 2 波 → 链式互 @ 到第 3 波截停、10 帖后 say_in_room 不写入 → 房间回合里
// 出卡只在成员 1:1、房间写只读卡片帖、作答回流带房间上下文 → open 行判官不可用回退全体、判官只挑一个 → Bot 归档离席与恢复 →
// 回合在跑时重启 orynd 续派 → 房间通知去抖合并与 room.watch 抑制 → Bot 经确认卡建房间。
//
// 剧本：房间行投进成员主线后由 fakeomp 执行。一条房间行会投给几个成员，所以剧本行写成 `as <主线 id> hosttool …` /
// `as <主线 id> probe waitfile <路径>`，只有 ORYN_THREAD_ID 相同的 agent 执行。下一波的剧本嵌在上一波 say_in_room 的正文里
// （成员发的帖里再带下一个成员的剧本行）；嵌入的 JSON 把 `@` 与非 ASCII 字符写成 \u 转义（m46JSON），外层行里因此既没有
// `@名字` 也没有裸名，只有解码到那一层的正文才点名。

// m46RoomName 是测试房间的名字。
const m46RoomName = "发布作战室"

type m46Env struct {
	*stack
	judge *m46Judge
	// top 是顶层测试：重启后的组件挂在它的 Cleanup 上（挂在子测试上会在子测试结束时被关掉）
	top *testing.T
	// marks 是 waitfile 标记文件的目录（协调 orb 的 HOME 内：沙箱里的 agent 读得到）
	marks string
	// 三个成员：A 是主 Bot，B、C 是主人新建的专职 Bot
	botA, botB, botC    string
	nameA, nameB, nameC string
	mainA, mainB, mainC string
	room                apigen.Room
}

func TestE2EM46(t *testing.T) {
	s, coordDir := newM9Stack(t)
	e := &m46Env{stack: s, judge: newM46Judge(t), top: t}
	e.setup(t, coordDir)

	steps := []struct {
		name string
		fn   func(*testing.T)
	}{
		{"建房间", e.stepCreateRoom},
		{"点名并行与第2波", e.stepMentions},
		{"链式互at到上限", e.stepChainLimit},
		{"房间回合出卡只在1:1", e.stepCard},
		{"open行判官", e.stepOpenLine},
		{"Bot归档离席", e.stepBotArchive},
		{"重启续派", e.stepRestart},
		{"通知合并与watch抑制", e.stepNotify},
		{"Bot建房间出卡", e.stepBotCreatesRoom},
	}
	for _, st := range steps {
		ok := t.Run(st.name, func(sub *testing.T) {
			e.stack.t = sub
			defer func() { e.stack.t = t }()
			st.fn(sub)
		})
		if !ok {
			t.Fatalf("%s 失败，后续步骤依赖它，停止", st.name)
		}
	}
}

// setup：取主 Bot 的主线与协调 orb 的 HOME，在 HOME 下建 waitfile 标记目录。
func (e *m46Env) setup(t *testing.T, coordDir string) {
	var main apigen.ThreadEnvelope
	e.rest("GET", "/api/v1/assistant/main", nil, &main, 200)
	e.mainA = main.Thread.ID
	e.botA = "bot_primary"
	row := e.threadRow(e.mainA)
	require.NotNil(t, row.OrbID)
	home := filepath.Join(coordDir, "homes", *row.OrbID)
	require.Eventually(t, func() bool {
		fi, err := os.Stat(home)
		return err == nil && fi.IsDir()
	}, 60*time.Second, 50*time.Millisecond, "协调 orb 的 HOME 出现")
	e.marks = filepath.Join(home, ".m46-marks")
	require.NoError(t, os.Mkdir(e.marks, 0o777))
	require.NoError(t, os.Chmod(e.marks, 0o777))
	b, err := e.srv.Store.Q.GetBot(context.Background(), e.botA)
	require.NoError(t, err)
	e.nameA = rooms.BotName(b)
}

// ---------------------------------------------------------------- 步骤

// 1. 主人建第二、第三个 Bot，再建含三个 Bot 的房间；少于 2 个成员（含去重后）→ 400。
func (e *m46Env) stepCreateRoom(t *testing.T) {
	e.botB, e.mainB = e.createBot(t, "侦察兵", "调研员")
	e.botC, e.mainC = e.createBot(t, "写手", "文案")
	e.nameB, e.nameC = "侦察兵", "写手"
	for _, mainID := range []string{e.mainB, e.mainC} {
		row := e.threadRow(mainID)
		require.NotNil(t, row.OrbID)
		require.Equal(t, *e.threadRow(e.mainA).OrbID, *row.OrbID, "三条主线在同一个协调 orb 里（标记目录对它们都可读）")
	}

	e.rest("POST", "/api/v1/rooms", map[string]any{"name": m46RoomName, "botIds": []string{e.botA}}, nil, 400)
	e.rest("POST", "/api/v1/rooms", map[string]any{"name": m46RoomName, "botIds": []string{e.botB, e.botB}}, nil, 400)

	e.rest("POST", "/api/v1/rooms", map[string]any{"name": m46RoomName, "topic": "本周发布",
		"botIds": []string{e.botA, e.botB, e.botC}}, &e.room, 201)
	assert.Equal(t, m46RoomName, e.room.Name)
	assert.Equal(t, "owner", e.room.CreatedBy)
	assert.Regexp(t, `^[a-z2-7]{8}$`, e.room.ShortID)
	require.Len(t, e.room.Members, 3)
	var ids []string
	for _, m := range e.room.Members {
		ids = append(ids, m.BotID)
		assert.True(t, m.Active)
	}
	assert.ElementsMatch(t, []string{e.botA, e.botB, e.botC}, ids)
	var list apigen.RoomList
	e.rest("GET", "/api/v1/rooms", nil, &list, 200)
	require.Len(t, list.Rooms, 1)
	assert.Equal(t, e.room.ID, list.Rooms[0].ID)
}

// 2. 主人 `@A @B`：A、B 各收到一次以 `[Oryn room ` 开头的投递，两个回合同时在跑（都停在 waitfile 上），C 没收到；
// 放行后 A 用 say_in_room 发帖 @C → C 收到第 2 波投递，C 的回帖没点名（Bot 的 open 行，判官不可用 → 谁也不唤醒）。
func (e *m46Env) stepMentions(t *testing.T) {
	mark := e.mark("s2")
	text := "@" + e.nameA + " @" + e.nameB + " 一起过一遍发布清单\n" +
		e.waitLine(e.mainA, mark) + "\n" +
		e.sayLine(e.mainA, "@"+e.nameC+" 请你来写发布说明\n"+e.sayLine(e.mainC, "收到，我来写")) + "\n" +
		e.waitLine(e.mainB, mark)
	owner := e.post(t, text)
	assert.EqualValues(t, 0, owner.Depth)

	require.Eventually(t, func() bool {
		return len(e.deliveries(e.mainA)) == 1 && len(e.deliveries(e.mainB)) == 1 &&
			e.member(e.botA).RunningTag != nil && e.member(e.botB).RunningTag != nil
	}, 90*time.Second, 50*time.Millisecond, "A、B 各收到一次投递且回合同时在跑")
	for _, b := range []string{e.botA, e.botB} {
		var r apigen.Room
		e.rest("GET", "/api/v1/rooms/"+e.room.ID, nil, &r, 200)
		assert.True(t, roomMember(t, r, b).Working, "%s 在忙", b)
	}
	assert.Empty(t, e.deliveries(e.mainC), "没点名 C")
	e.release(mark)

	aPost := e.waitMsg(t, "A 的帖", func(m apigen.RoomMessage) bool { return e.byBot(m, e.botA) && m.Audience != nil })
	cPost := e.waitMsg(t, "C 的帖", func(m apigen.RoomMessage) bool { return e.byBot(m, e.botC) && m.Audience != nil })
	e.quiet(t)

	for _, th := range []string{e.mainA, e.mainB, e.mainC} {
		d := e.deliveries(th)
		require.Len(t, d, 1, "主线 %s 只收到一次房间投递", th)
		assert.True(t, strings.HasPrefix(d[0], "[Oryn room "+m46RoomName+" ("+e.room.ShortID+") · "), d[0])
	}
	assert.Contains(t, e.deliveries(e.mainA)[0], "You were mentioned: please respond in the room.")
	dc := e.deliveries(e.mainC)[0]
	assert.True(t, strings.HasPrefix(dc, "[Oryn room "+m46RoomName+" ("+e.room.ShortID+") · "+e.nameA+" — "), "C 被 A 的帖唤醒：%s", dc)
	assert.Contains(t, dc, fmt.Sprintf("#%d %s: @%s 请你来写发布说明", aPost.Seq, e.nameA, e.nameC))
	assert.Contains(t, dc, "You were mentioned: please respond in the room.")

	// 房间行：主人的行点名 A、B（深度 0）→ A 的帖点名 C（深度 1）→ C 的回帖（深度 2，open，判官不可用、Bot 行不回退）
	msgs := e.messages(t)
	o := msgByID(t, msgs, owner.Seq)
	require.NotNil(t, o.Audience)
	assert.Equal(t, apigen.RoomAudienceKind("named"), o.Audience.Kind)
	assert.ElementsMatch(t, []string{e.botA, e.botB}, o.Audience.Named)
	assert.ElementsMatch(t, []string{e.botA, e.botB}, o.Audience.Woke)
	assert.EqualValues(t, 1, aPost.Depth)
	assert.Equal(t, []string{e.botC}, aPost.Audience.Named)
	assert.Equal(t, []string{e.botC}, aPost.Audience.Woke)
	assert.EqualValues(t, 2, cPost.Depth)
	assert.Equal(t, "收到，我来写", cPost.Text)
	assert.Equal(t, apigen.RoomAudienceKind("open"), cPost.Audience.Kind)
	require.NotNil(t, cPost.Audience.Fallback)
	assert.Equal(t, apigen.RoomAudienceFallback("none"), *cPost.Audience.Fallback)
	require.NotNil(t, cPost.Audience.Judge)
	require.NotNil(t, cPost.Audience.Judge.Error, "e2e 里没有模型配置：判官不可用")
	assert.Empty(t, cPost.Audience.Woke)
	assert.Len(t, msgs, 4, "系统行（建房间）+ 主人 + A + C")
}

// 3. 链式互 @：A（第 1 波）→ B（第 2 波）→ C（第 3 波）各发 3 帖、最后一帖点名下一个；C 点名 A 是第 4 波，不再派发。
// 之后主人在 B 的 1:1 里让它再发两帖：第 10 帖写入，第 11 帖返回「本轮已到上限」而不写入。
func (e *m46Env) stepChainLimit(t *testing.T) {
	ctx := context.Background()
	aDeliveries := len(e.deliveries(e.mainA))
	cScript := e.sayLine(e.mainC, "接力3a") + "\n" + e.sayLine(e.mainC, "接力3b") + "\n" + e.sayLine(e.mainC, "@"+e.nameA+" 接力3c，该你了")
	bScript := e.sayLine(e.mainB, "接力2a") + "\n" + e.sayLine(e.mainB, "接力2b") + "\n" + e.sayLine(e.mainB, "@"+e.nameC+" 接力2c\n"+cScript)
	aScript := e.sayLine(e.mainA, "接力1a") + "\n" + e.sayLine(e.mainA, "接力1b") + "\n" + e.sayLine(e.mainA, "@"+e.nameB+" 接力1c\n"+bScript)
	owner := e.post(t, "@"+e.nameA+" 接力开始\n"+aScript)

	last := e.waitMsg(t, "C 点名 A 的帖", func(m apigen.RoomMessage) bool {
		return e.byBot(m, e.botC) && strings.HasPrefix(m.Text, "@"+e.nameA+" 接力3c") && m.Audience != nil
	})
	e.quiet(t)
	assert.EqualValues(t, 3, last.Depth)
	assert.Equal(t, []string{e.botA}, last.Audience.Woke)
	mA := e.member(e.botA)
	assert.Equal(t, last.Seq, mA.WokenThrough, "A 被第 3 波的帖唤醒")
	assert.EqualValues(t, 3, mA.WokeDepth)
	assert.Less(t, mA.DispatchedThrough, last.Seq, "第 4 波不派发")
	assert.Len(t, e.deliveries(e.mainA), aDeliveries+1, "A 在本触发里只跑了第 1 波")
	for _, d := range []struct {
		bot   string
		depth int64
	}{{e.botA, 1}, {e.botB, 2}, {e.botC, 3}} {
		n := 0
		for _, m := range e.messages(t) {
			if m.Seq > owner.Seq && e.byBot(m, d.bot) {
				n++
				assert.Equal(t, d.depth, m.Depth, "第 %d 波的帖", d.depth)
			}
		}
		assert.Equal(t, 3, n, "%s 发了 3 帖", d.bot)
	}
	room, err := e.srv.Store.Q.GetRoom(ctx, e.room.ID)
	require.NoError(t, err)
	assert.EqualValues(t, 9, room.TriggerPosts)

	e.prompt(e.mainB, e.hostSay("第十帖")+"\n"+e.hostSay("第十一帖"))
	reply := strings.Split(lastAssistant(t, e.stack, e.mainB), "\n")
	require.Len(t, reply, 2, reply)
	assert.True(t, strings.HasPrefix(reply[0], `host:say_in_room:ok:{"ok":true,"posted":true`), reply[0])
	assert.True(t, strings.HasPrefix(reply[1], "host:say_in_room:ok:"), reply[1])
	assert.Contains(t, reply[1], `"posted":false`)
	assert.Contains(t, reply[1], "post limit for the room is reached; nothing was posted. Stay silent.")
	var texts []string
	for _, m := range e.messages(t) {
		texts = append(texts, m.Text)
	}
	assert.Contains(t, texts, "第十帖")
	assert.NotContains(t, texts, "第十一帖", "预算用完不写入")
	room, err = e.srv.Store.Q.GetRoom(ctx, e.room.ID)
	require.NoError(t, err)
	assert.EqualValues(t, 10, room.TriggerPosts)
	e.quiet(t)
}

// 4. 房间回合里 B 调 update_profile（自动回合须确认）：卡只挂在 B 的 1:1（UI 请求），房间多一条 kind=card、state=pending
// 的帖，不唤醒任何人；主人在 1:1 批准 → 卡片帖变 approved，B 的 1:1 收到的 `[Oryn confirmation` 末尾带房间上下文。
func (e *m46Env) stepCard(t *testing.T) {
	m42 := &m42Env{stack: e.stack}
	before := map[string]int{e.mainA: len(e.deliveries(e.mainA)), e.mainC: len(e.deliveries(e.mainC))}
	e.post(t, "@"+e.nameB+" 把你的头衔改成发布经理\n"+e.hostLine(e.mainB, "update_profile", map[string]any{"title": "发布经理"}))

	card := e.waitMsg(t, "卡片帖", func(m apigen.RoomMessage) bool { return m.Kind == "card" })
	require.NotNil(t, card.Card)
	assert.Equal(t, "pending", card.Card.State)
	assert.Equal(t, "update_profile", card.Card.Action)
	require.NotNil(t, card.BotID)
	assert.Equal(t, e.botB, *card.BotID)
	assert.EqualValues(t, 1, card.Depth, "卡片帖在 B 的第 1 波回合里")
	cfm := card.Card.ConfirmationID

	var frame struct {
		ID     string `json:"id"`
		Method string `json:"method"`
		Oryn   struct {
			Action string `json:"action"`
		} `json:"oryn"`
	}
	require.Eventually(t, func() bool {
		for _, f := range m42.pendingUI(t, e.mainB) {
			if json.Unmarshal(f, &frame) == nil && frame.ID == cfm {
				return true
			}
		}
		return false
	}, 30*time.Second, 50*time.Millisecond, "卡挂在 B 的 1:1")
	assert.Equal(t, "confirm", frame.Method)
	assert.Equal(t, "update_profile", frame.Oryn.Action)
	for _, th := range []string{e.mainA, e.mainC} {
		for _, f := range m42.pendingUI(t, th) {
			assert.NotContains(t, string(f), cfm, "卡不出现在别的成员的 1:1")
		}
	}
	e.quiet(t)
	assert.Nil(t, msgByID(t, e.messages(t), card.Seq).Audience, "卡片帖不算受众")
	for th, n := range before {
		assert.Len(t, e.deliveries(th), n, "卡片帖不唤醒 %s", th)
	}
	for _, b := range []string{e.botA, e.botC} {
		assert.Less(t, e.member(b).WokenThrough, card.Seq)
	}

	frameB, _ := json.Marshal(map[string]any{"type": "extension_ui_response", "id": cfm, "confirmed": true})
	require.NoError(t, e.srv.Threads.UIResponse(context.Background(), e.mainB, frameB))
	require.Eventually(t, func() bool {
		c := msgByID(t, e.messages(t), card.Seq).Card
		return c != nil && c.State == "approved"
	}, 30*time.Second, 50*time.Millisecond, "卡片帖随作答变 approved")
	e.waitEntry(e.mainB, "[Oryn confirmation · automatic] update_profile "+e.botB+": approved and done.", 30*time.Second)
	var got string
	for _, u := range e.userTexts(e.mainB) {
		if strings.HasPrefix(u, "[Oryn confirmation · automatic] update_profile ") {
			got = u
		}
	}
	assert.True(t, strings.HasSuffix(got, fmt.Sprintf("This card came from room %s (%s); you can tell the room the outcome with say_in_room.",
		m46RoomName, e.room.ShortID)), got)
	b, err := e.srv.Store.Q.GetBot(context.Background(), e.botB)
	require.NoError(t, err)
	require.NotNil(t, b.Title)
	assert.Equal(t, "发布经理", *b.Title)
	e.quiet(t)
}

// 5. 主人的 open 行（没有 @）：没有模型配置，判官不可用 → 回退唤醒全体活跃成员（audience.fallback = everyone）。
// 再给 smol 角色配上假模型：判官只挑 C → 只有 C 被唤醒，审计里有模型与挑选结果。
func (e *m46Env) stepOpenLine(t *testing.T) {
	before := e.deliveryCounts()
	line := e.post(t, "大家觉得周四发布来得及吗？")
	got := e.waitMsg(t, "open 行的受众", func(m apigen.RoomMessage) bool { return m.Seq == line.Seq && m.Audience != nil })
	assert.Equal(t, apigen.RoomAudienceKind("open"), got.Audience.Kind)
	require.NotNil(t, got.Audience.Fallback)
	assert.Equal(t, apigen.RoomAudienceFallback("everyone"), *got.Audience.Fallback)
	require.NotNil(t, got.Audience.Judge)
	require.NotNil(t, got.Audience.Judge.Error)
	assert.ElementsMatch(t, []string{e.botA, e.botB, e.botC}, got.Audience.Woke)
	e.waitDeliveries(t, map[string]int{e.mainA: before[e.mainA] + 1, e.mainB: before[e.mainB] + 1, e.mainC: before[e.mainC] + 1})
	e.quiet(t)
	for _, th := range []string{e.mainB, e.mainC} {
		d := e.deliveries(th)
		assert.True(t, strings.HasSuffix(d[len(d)-1], "Speak only if you have something to add; silence is the norm."), d[len(d)-1])
	}
	// A 在上一步第 4 波被 C 点名、没有派发：这次投递补上那一行，仍提示它被点名
	dA := e.deliveries(e.mainA)
	assert.Contains(t, dA[len(dA)-1], "@"+e.nameA+" 接力3c，该你了")
	assert.True(t, strings.HasSuffix(dA[len(dA)-1], "You were mentioned: please respond in the room."), dA[len(dA)-1])

	// 判官上线：smol 角色指向假模型，它只挑 C
	m42 := &m42Env{stack: e.stack}
	m42.putFile(t, "models.yml", "providers:\n  m46judge:\n    baseUrl: "+e.judge.srv.URL+"/v1\n    apiKey: sk-m46-judge\n"+
		"    models:\n      - id: smol-1\n")
	m42.putFile(t, "config.yml", "modelRoles:\n  smol: m46judge/smol-1\n")
	e.judge.pick(func(body string) []string {
		if strings.Contains(body, "谁来写更新日志") {
			return []string{e.botC}
		}
		return []string{}
	})
	before = e.deliveryCounts()
	line = e.post(t, "谁来写更新日志？")
	got = e.waitMsg(t, "判官挑人", func(m apigen.RoomMessage) bool { return m.Seq == line.Seq && m.Audience != nil })
	assert.Equal(t, apigen.RoomAudienceKind("open"), got.Audience.Kind)
	assert.Nil(t, got.Audience.Fallback)
	require.NotNil(t, got.Audience.Judge)
	assert.Nil(t, got.Audience.Judge.Error)
	require.NotNil(t, got.Audience.Judge.Model)
	assert.Equal(t, "m46judge/smol-1", *got.Audience.Judge.Model)
	assert.Equal(t, []string{e.botC}, got.Audience.Judge.Picked)
	assert.Equal(t, []string{e.botC}, got.Audience.Woke)
	calls := e.judge.taken()
	require.Len(t, calls, 1)
	for _, id := range []string{e.botA, e.botB, e.botC} {
		assert.Contains(t, calls[0], id, "候选是全部活跃成员")
	}
	e.waitDeliveries(t, map[string]int{e.mainC: before[e.mainC] + 1})
	e.quiet(t)
	assert.Equal(t, before[e.mainA], len(e.deliveries(e.mainA)), "判官没挑 A")
	assert.Equal(t, before[e.mainB], len(e.deliveries(e.mainB)), "判官没挑 B")
	e.judge.pick(nil) // 之后 Bot 的 open 行判官一律空选
}

// 6. C 归档：房间成员 C 停用（bot_archived）、有系统行，之后 @C 不唤醒；取消归档恢复，@C 又能唤醒。
func (e *m46Env) stepBotArchive(t *testing.T) {
	e.rest("POST", "/api/v1/bots/"+e.botC+"/archive", nil, nil, 200)
	var r apigen.Room
	e.rest("GET", "/api/v1/rooms/"+e.room.ID, nil, &r, 200)
	mc := roomMember(t, r, e.botC)
	assert.False(t, mc.Active)
	require.NotNil(t, mc.InactiveReason)
	assert.Equal(t, apigen.RoomMemberInactiveReason("bot_archived"), *mc.InactiveReason)
	sys := e.lastMsg(t)
	assert.Equal(t, apigen.RoomMessageKind("system"), sys.Kind)
	assert.Equal(t, e.nameC+" 已离席（Bot 已归档）", sys.Text)

	before := e.deliveryCounts()
	line := e.post(t, "@"+e.nameC+" @"+e.nameB+" 还在吗")
	got := e.waitMsg(t, "归档后的点名", func(m apigen.RoomMessage) bool { return m.Seq == line.Seq && m.Audience != nil })
	assert.Equal(t, []string{e.botB}, got.Audience.Woke, "已归档的 C 不被唤醒")
	e.waitDeliveries(t, map[string]int{e.mainB: before[e.mainB] + 1})
	e.quiet(t)
	assert.Equal(t, before[e.mainC], len(e.deliveries(e.mainC)), "C 没收到投递")
	assert.Less(t, e.member(e.botC).WokenThrough, line.Seq, "已归档的 C 的唤醒游标不前进")

	e.rest("POST", "/api/v1/bots/"+e.botC+"/unarchive", nil, nil, 200)
	var r2 apigen.Room // 新变量：省略的 inactiveReason 不会清掉旧值
	e.rest("GET", "/api/v1/rooms/"+e.room.ID, nil, &r2, 200)
	mc = roomMember(t, r2, e.botC)
	assert.True(t, mc.Active)
	assert.Nil(t, mc.InactiveReason)
	sys = e.lastMsg(t)
	assert.Equal(t, apigen.RoomMessageKind("system"), sys.Kind)
	assert.Equal(t, e.nameC+" 回来了", sys.Text)
	line = e.post(t, "@"+e.nameC+" 欢迎回来")
	got = e.waitMsg(t, "恢复后的点名", func(m apigen.RoomMessage) bool { return m.Seq == line.Seq && m.Audience != nil })
	assert.Equal(t, []string{e.botC}, got.Audience.Woke)
	e.waitDeliveries(t, map[string]int{e.mainC: before[e.mainC] + 1})
	e.quiet(t)
}

// 7. 重启续派：B 的房间回合停在 waitfile 上时 C 发帖点名 B（B 在跑 → 欠一回合：唤醒了、没派发）；此时重启 orynd →
// B 在跑的回合按失败处理、游标回退，重启后 B 被派发一次：投递只含本触发的行（之前已看过的不再给），放行后 B 只发一帖。
func (e *m46Env) stepRestart(t *testing.T) {
	// 先让 B 看完已有的行：之后的投递里只该有本步的行
	before := e.deliveryCounts()
	e.post(t, "@"+e.nameB+" 先同步一下")
	e.waitDeliveries(t, map[string]int{e.mainB: before[e.mainB] + 1})
	e.quiet(t)
	require.Equal(t, e.lastMsg(t).Seq, e.member(e.botB).ShownThrough)

	mark := e.mark("s7")
	before = e.deliveryCounts()
	owner := e.post(t, "@"+e.nameB+" @"+e.nameC+" 重启前开工\n"+
		e.waitLine(e.mainB, mark)+"\n"+e.sayLine(e.mainB, "重启后收尾")+"\n"+
		e.sayLine(e.mainC, "@"+e.nameB+" 数据我先备好了"))
	cPost := e.waitMsg(t, "C 点名 B", func(m apigen.RoomMessage) bool {
		return m.Seq > owner.Seq && e.byBot(m, e.botC) && m.Audience != nil
	})
	require.Equal(t, []string{e.botB}, cPost.Audience.Woke)
	require.Eventually(t, func() bool {
		mb, mc := e.member(e.botB), e.member(e.botC)
		return mb.RunningTag != nil && mb.WokenThrough == cPost.Seq && mb.Owed == 1 && mc.RunningTag == nil
	}, 60*time.Second, 50*time.Millisecond, "B 在跑、被 C 唤醒（欠一回合），C 的回合已结束")
	first := e.deliveries(e.mainB)
	require.Len(t, first, before[e.mainB]+1)
	assert.Equal(t, []int64{owner.Seq}, deliverySeqs(first[len(first)-1]))
	mb := e.member(e.botB)
	assert.Less(t, mb.DispatchedThrough, mb.WokenThrough, "唤醒了、还没派发")

	e.stack.t = e.top
	e.restart()
	e.stack.t = t

	// 重启后：B 在跑的回合按失败处理（游标回退）并被续派一次；投递只有本触发的行
	require.Eventually(t, func() bool {
		return len(e.deliveries(e.mainB)) >= before[e.mainB]+2
	}, 90*time.Second, 100*time.Millisecond, "重启后 B 被续派")
	all := e.deliveries(e.mainB)
	resumed := all[before[e.mainB]+1]
	assert.Equal(t, []int64{owner.Seq, cPost.Seq}, deliverySeqs(resumed), "续派给本触发没处理完的行，不重复更早已看过的行")
	assert.Contains(t, resumed, "You were mentioned: please respond in the room.")
	e.release(mark)
	post := e.waitMsg(t, "B 重启后发帖", func(m apigen.RoomMessage) bool { return e.byBot(m, e.botB) && m.Text == "重启后收尾" })
	e.quiet(t)
	n := 0
	for _, m := range e.messages(t) {
		if m.Text == "重启后收尾" {
			n++
		}
	}
	assert.Equal(t, 1, n, "B 只发一帖")
	assert.Len(t, e.deliveries(e.mainB), before[e.mainB]+2, "补派之后不再派发")
	mb = e.member(e.botB)
	assert.Nil(t, mb.RunningTag)
	assert.EqualValues(t, 0, mb.FailedInARow, "完成的回合清零失败计数")
	assert.Equal(t, cPost.Seq, mb.ShownThrough, "展示到续派那次投递的最后一行")
	assert.Equal(t, post.Seq, mb.SeenThrough, "自己的帖算看过")
}

// 8. 通知：主人没有 room.watch 时，一次触发里 B 的两帖合并成一条 link = /assistant/rooms/<id> 的通知；
// WS 发了 room.watch 之后不再通知。
func (e *m46Env) stepNotify(t *testing.T) {
	link := "/assistant/rooms/" + e.room.ID
	e.post(t, "@"+e.nameB+" 发两条进展\n"+e.sayLine(e.mainB, "进展一：构建通过")+"\n"+e.sayLine(e.mainB, "进展二：灰度开始"))
	n := e.waitNotification(30*time.Second, func(n apigen.Notification) bool {
		return strings.HasSuffix(n.URL, link) && strings.Contains(n.Body, "进展二：灰度开始")
	})
	assert.Equal(t, apigen.NotificationKind("done"), n.Kind)
	assert.Equal(t, m46RoomName, n.Title)
	assert.Nil(t, n.ThreadID, "房间通知不属于线程")
	assert.Equal(t, e.nameB+" 等 2 条新消息\n"+e.nameB+"：进展二：灰度开始", n.Body)
	e.quiet(t)
	time.Sleep(3500 * time.Millisecond) // 去抖 3 秒：本不该有的第二条此时已发出
	count := 0
	for _, x := range e.notifications() {
		if strings.Contains(x.Body, "进展一") || strings.Contains(x.Body, "进展二") {
			count++
		}
	}
	assert.Equal(t, 1, count, "同一触发的两帖合并成一条")

	ws := e.dial()
	ws.send(map[string]any{"type": "room.watch", "roomId": e.room.ID})
	require.Eventually(t, func() bool { return e.srv.Hub.RoomWatched(e.room.ID) }, 10*time.Second, 20*time.Millisecond)
	e.post(t, "@"+e.nameB+" 再报一条\n"+e.sayLine(e.mainB, "进展三：全量完成"))
	e.waitMsg(t, "进展三", func(m apigen.RoomMessage) bool { return m.Text == "进展三：全量完成" })
	e.quiet(t)
	time.Sleep(3500 * time.Millisecond)
	for _, x := range e.notifications() {
		assert.NotContains(t, x.Body, "进展三", "主人正在看房间时不通知")
	}
	_ = ws.c.CloseNow()
}

// 9. Bot 建房间（R2）：主人在 B 的 1:1 里让它调 create_room → 主人回合也出确认卡，批准前房间不存在；批准后房间存在、
// createdBy = bot:<B>，B 自动成为成员。
func (e *m46Env) stepBotCreatesRoom(t *testing.T) {
	m42 := &m42Env{stack: e.stack}
	e.send(e.mainB, e.hostLine("", "create_room", map[string]any{"name": "侦察小组", "botIds": []string{e.botC}, "topic": "竞品"}))
	var reply string
	e.waitThread(e.mainB, 60*time.Second, func(v threadView) bool {
		text, final := lastAssistantMsg(t, e.stack, e.mainB)
		reply = text
		return v.State == string(apigen.ThreadStateAwaitingInput) && final && strings.HasPrefix(text, "host:create_room:")
	})
	require.True(t, strings.HasPrefix(reply, "host:create_room:ok:"), reply)
	assert.Contains(t, reply, `"confirmationId":"cfm_`, "工具结果只是等主人确认")
	var list apigen.RoomList
	e.rest("GET", "/api/v1/rooms", nil, &list, 200)
	require.Len(t, list.Rooms, 1, "批准之前房间不存在")

	var id string
	require.Eventually(t, func() bool {
		for _, f := range m42.pendingUI(t, e.mainB) {
			var fr struct {
				ID     string `json:"id"`
				Method string `json:"method"`
				Oryn   struct {
					Action string `json:"action"`
				} `json:"oryn"`
			}
			if json.Unmarshal(f, &fr) == nil && fr.Method == "confirm" && fr.Oryn.Action == "create_room" {
				id = fr.ID
				return true
			}
		}
		return false
	}, 30*time.Second, 50*time.Millisecond, "主人回合里 create_room 也出卡")
	frame, _ := json.Marshal(map[string]any{"type": "extension_ui_response", "id": id, "confirmed": true})
	require.NoError(t, e.srv.Threads.UIResponse(context.Background(), e.mainB, frame))
	e.waitEntry(e.mainB, "[Oryn confirmation · automatic] create_room", 30*time.Second)

	e.rest("GET", "/api/v1/rooms", nil, &list, 200)
	require.Len(t, list.Rooms, 2)
	var made *apigen.Room
	for i := range list.Rooms {
		if list.Rooms[i].Name == "侦察小组" {
			made = &list.Rooms[i]
		}
	}
	require.NotNil(t, made)
	assert.Equal(t, "bot:"+e.botB, made.CreatedBy)
	var members []string
	for _, m := range made.Members {
		members = append(members, m.BotID)
		assert.True(t, m.Active)
	}
	assert.ElementsMatch(t, []string{e.botB, e.botC}, members, "调用者自动成为成员")
	e.settledReply(e.mainB)
}

// ---------------------------------------------------------------- 辅助

// createBot 经 REST 建专职 Bot，返回它的 id 与主线。
func (e *m46Env) createBot(t *testing.T, name, title string) (string, string) {
	var created apigen.BotCreated
	e.rest("POST", "/api/v1/bots", map[string]any{"name": name, "title": title, "persona": name + "。"}, &created, 201)
	assert.Equal(t, "owner", created.Bot.CreatedBy)
	var mb apigen.ThreadEnvelope
	e.rest("GET", "/api/v1/bots/"+created.Bot.ID+"/main", nil, &mb, 200)
	return created.Bot.ID, mb.Thread.ID
}

// m46JSON 把 v 编成单行 JSON，`@` 与非 ASCII 字符写成 \u 转义：嵌在外层行里时既不点名也不出现裸名。
func m46JSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	var out strings.Builder
	for _, r := range string(b) {
		if r == '@' || r > 0x7e {
			if r > 0xffff {
				panic("m46JSON: 不支持 BMP 之外的字符")
			}
			fmt.Fprintf(&out, `\u%04x`, r)
			continue
		}
		out.WriteRune(r)
	}
	return out.String()
}

// hostLine 是一行宿主工具调用的剧本；thread 非空时只给那条主线。
func (e *m46Env) hostLine(thread, tool string, args map[string]any) string {
	line := "hosttool " + tool + " " + m46JSON(args)
	if thread != "" {
		line = "as " + thread + " " + line
	}
	return line
}

// sayLine 是主线 thread 在测试房间里发帖的剧本行。
func (e *m46Env) sayLine(thread, text string) string {
	return e.hostLine(thread, "say_in_room", map[string]any{"room": e.room.ShortID, "text": text})
}

// hostSay 是主人回合里在测试房间发帖的剧本行（不限主线）。
func (e *m46Env) hostSay(text string) string {
	return e.hostLine("", "say_in_room", map[string]any{"room": e.room.ShortID, "text": text})
}

// waitLine 让主线 thread 的回合停在 waitfile 上，直到测试建出 path。
func (e *m46Env) waitLine(thread, path string) string {
	return "as " + thread + " probe waitfile " + path
}

// mark 返回一个尚不存在的标记文件路径；release 建出它。
func (e *m46Env) mark(name string) string { return filepath.Join(e.marks, name) }

func (e *m46Env) release(path string) {
	e.t.Helper()
	require.NoError(e.t, os.WriteFile(path, nil, 0o644))
	require.NoError(e.t, os.Chmod(path, 0o644))
}

// post 以主人身份在测试房间发言。
func (e *m46Env) post(t *testing.T, text string) apigen.RoomMessage {
	t.Helper()
	require.LessOrEqual(t, len([]rune(text)), 8000, "主人的行超过 8000 字")
	var m apigen.RoomMessage
	e.rest("POST", "/api/v1/rooms/"+e.room.ID+"/messages", map[string]any{"text": text}, &m, 201)
	assert.Equal(t, apigen.RoomMessageAuthorKind("owner"), m.AuthorKind)
	return m
}

// messages 返回测试房间的全部行（旧在前）。
func (e *m46Env) messages(t *testing.T) []apigen.RoomMessage {
	t.Helper()
	var page apigen.RoomMessagePage
	e.rest("GET", "/api/v1/rooms/"+e.room.ID+"/messages?limit=500", nil, &page, 200)
	require.Nil(t, page.NextCursor)
	out := slices.Clone(page.Items)
	slices.Reverse(out)
	return out
}

func (e *m46Env) lastMsg(t *testing.T) apigen.RoomMessage {
	t.Helper()
	msgs := e.messages(t)
	require.NotEmpty(t, msgs)
	return msgs[len(msgs)-1]
}

// waitMsg 等测试房间出现满足 cond 的行（取最新的一条）。
func (e *m46Env) waitMsg(t *testing.T, what string, cond func(apigen.RoomMessage) bool) apigen.RoomMessage {
	t.Helper()
	var got apigen.RoomMessage
	require.Eventually(t, func() bool {
		msgs := e.messages(t)
		for i := len(msgs) - 1; i >= 0; i-- {
			if cond(msgs[i]) {
				got = msgs[i]
				return true
			}
		}
		return false
	}, 90*time.Second, 50*time.Millisecond, "没有等到%s", what)
	return got
}

func msgByID(t *testing.T, msgs []apigen.RoomMessage, seq int64) apigen.RoomMessage {
	t.Helper()
	for _, m := range msgs {
		if m.Seq == seq {
			return m
		}
	}
	t.Fatalf("房间没有第 %d 行", seq)
	return apigen.RoomMessage{}
}

func (e *m46Env) byBot(m apigen.RoomMessage, bot string) bool {
	return m.AuthorKind == "bot" && m.Kind == "text" && m.BotID != nil && *m.BotID == bot
}

func roomMember(t *testing.T, r apigen.Room, bot string) apigen.RoomMember {
	t.Helper()
	for _, m := range r.Members {
		if m.BotID == bot {
			return m
		}
	}
	t.Fatalf("房间里没有成员 %s", bot)
	return apigen.RoomMember{}
}

// member 读测试房间里成员 bot 的游标行。
func (e *m46Env) member(bot string) db.RoomMember {
	e.t.Helper()
	m, err := e.srv.Store.Q.GetRoomMember(context.Background(), db.GetRoomMemberParams{RoomID: e.room.ID, BotID: bot})
	require.NoError(e.t, err)
	return m
}

// userTexts 返回线程里 user 消息的正文（入库顺序）。
func (e *m46Env) userTexts(threadID string) []string {
	e.t.Helper()
	rows, err := e.srv.Store.Q.ListEntriesAfter(context.Background(), db.ListEntriesAfterParams{ThreadID: threadID, AfterSeq: 0, Limit: 5000})
	require.NoError(e.t, err)
	var out []string
	for _, row := range rows {
		var p struct {
			Message *struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if row.Type != "message" || json.Unmarshal(row.Payload, &p) != nil || p.Message == nil || p.Message.Role != "user" {
			continue
		}
		var blocks []struct{ Type, Text string }
		var s string
		switch {
		case json.Unmarshal(p.Message.Content, &blocks) == nil:
			var parts []string
			for _, b := range blocks {
				if b.Type == "text" {
					parts = append(parts, b.Text)
				}
			}
			out = append(out, strings.Join(parts, "\n"))
		case json.Unmarshal(p.Message.Content, &s) == nil:
			out = append(out, s)
		}
	}
	return out
}

// deliveries 返回主线收到的房间投递（以 `[Oryn room ` 开头的 user 消息）。
func (e *m46Env) deliveries(threadID string) []string {
	var out []string
	for _, u := range e.userTexts(threadID) {
		if strings.HasPrefix(u, "[Oryn room ") {
			out = append(out, u)
		}
	}
	return out
}

func (e *m46Env) deliveryCounts() map[string]int {
	return map[string]int{e.mainA: len(e.deliveries(e.mainA)), e.mainB: len(e.deliveries(e.mainB)), e.mainC: len(e.deliveries(e.mainC))}
}

// waitDeliveries 等各主线的房间投递数达到 want。
func (e *m46Env) waitDeliveries(t *testing.T, want map[string]int) {
	t.Helper()
	require.Eventually(t, func() bool {
		for th, n := range want {
			if len(e.deliveries(th)) < n {
				return false
			}
		}
		return true
	}, 90*time.Second, 50*time.Millisecond, "投递数没有达到 %v", want)
}

// m46LineRe 匹配投递里引擎生成的房间行（顶格的 `#<seq> `）。
var m46LineRe = regexp.MustCompile(`(?m)^#(\d+) `)

// deliverySeqs 返回投递里的房间行号。
func deliverySeqs(d string) []int64 {
	var out []int64
	for _, m := range m46LineRe.FindAllStringSubmatch(d, -1) {
		n, _ := strconv.ParseInt(m[1], 10, 64)
		out = append(out, n)
	}
	return out
}

// quiet 等测试房间静下来：成员都没有在跑的房间回合、三条主线都不在 working，并持续 1.5 秒（结算与唤醒是异步的）。
func (e *m46Env) quiet(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(120 * time.Second)
	var since time.Time
	for {
		calm := true
		for _, b := range []string{e.botA, e.botB, e.botC} {
			if m := e.member(b); m.RunningTag != nil {
				calm = false
			}
		}
		for _, th := range []string{e.mainA, e.mainB, e.mainC} {
			if p, ok := e.srv.Threads.Progress(th); ok && p.Working {
				calm = false
			}
		}
		switch {
		case !calm:
			since = time.Time{}
		case since.IsZero():
			since = time.Now()
		case time.Since(since) >= 1500*time.Millisecond:
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("房间没有静下来：A=%+v B=%+v C=%+v", e.member(e.botA), e.member(e.botB), e.member(e.botC))
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// ---------------------------------------------------------------- 假判官模型

// m46Judge 是 OpenAI 兼容的假模型（`POST /v1/chat/completions`）：总是调用 pick_responders，memberIds 由剧本按请求体给出
// （没有剧本时为空选）；记下每次请求体。
type m46Judge struct {
	srv    *httptest.Server
	mu     sync.Mutex
	calls  []string
	script func(body string) []string
}

func newM46Judge(t *testing.T) *m46Judge {
	t.Helper()
	j := &m46Judge{}
	j.srv = httptest.NewServer(http.HandlerFunc(j.serve))
	t.Cleanup(j.srv.Close)
	return j
}

func (j *m46Judge) serve(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
		http.Error(w, "unexpected request "+r.URL.Path, http.StatusNotFound)
		return
	}
	j.mu.Lock()
	j.calls = append(j.calls, string(b))
	script := j.script
	j.mu.Unlock()
	picked := []string{}
	if script != nil {
		picked = script(string(b))
	}
	args, _ := json.Marshal(map[string]any{"memberIds": picked})
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id": "chatcmpl-m46", "object": "chat.completion", "model": "smol-1",
		"choices": []any{map[string]any{"index": 0, "finish_reason": "stop", "message": map[string]any{
			"role": "assistant", "content": nil, "tool_calls": []any{map[string]any{
				"id": "call_m46", "type": "function", "function": map[string]any{"name": "pick_responders", "arguments": string(args)},
			}},
		}}},
		"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 1},
	})
}

// pick 换上剧本并清空已记录的请求。
func (j *m46Judge) pick(script func(body string) []string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.script, j.calls = script, nil
}

func (j *m46Judge) taken() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return slices.Clone(j.calls)
}
