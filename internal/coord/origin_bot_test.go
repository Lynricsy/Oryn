package coord

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
)

// M48：create_thread 记下派出它的 Bot——主 Bot 的对话写 bot_primary，专职 Bot 的对话写它自己；Space 协调者不是 Bot，不写。
func TestCreateThreadOriginBot(t *testing.T) {
	e := newEnv(t, true)
	b, botConv := e.botConv("Writer")
	sp := e.space("Alpha", "")
	for _, tc := range []struct {
		name string
		conv apigen.Thread
		want string
	}{
		{"主 Bot", e.assistant(), bots.PrimaryID},
		{"专职 Bot", botConv, b.ID},
		{"Space 协调者", e.spaceChat(sp), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := details(t, e.call(tc.conv, ToolCreateThread, `{"prompt":"do x"}`, true))["threadId"].(string)
			assert.Equal(t, tc.want, deref(e.row(id).OriginBotID))
			got, err := e.th.Get(e.ctx, id)
			require.NoError(t, err)
			assert.Equal(t, tc.want, deref(got.OriginBotID), "Thread.originBotId")
		})
	}
}

// Bot 线程：Bot 派出的无项目、无 Space 线程缺省只在 Bot 界面；showInThreadList、项目、Space 都让它进线程侧栏。
func TestCreateThreadBotOnly(t *testing.T) {
	e := newEnv(t, true)
	_, botConv := e.botConv("Writer")
	e.project("Alpha")
	sp := e.space("Beta", "")
	for _, tc := range []struct {
		name, args string
		conv       apigen.Thread
		want       bool
	}{
		{"主 Bot 无项目", `{"prompt":"x"}`, e.assistant(), true},
		{"专职 Bot 无项目", `{"prompt":"x"}`, botConv, true},
		{"显式进线程列表", `{"prompt":"x","showInThreadList":true}`, botConv, false},
		{"项目里", `{"prompt":"x","project":"Alpha"}`, botConv, false},
		{"Space 里", `{"prompt":"x","space":"Beta"}`, botConv, false},
		{"Space 协调者", `{"prompt":"x"}`, e.spaceChat(sp), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := details(t, e.call(tc.conv, ToolCreateThread, tc.args, true))
			id := d["threadId"].(string)
			assert.Equal(t, tc.want, e.row(id).BotOnly == 1)
			assert.Equal(t, tc.want, d["botOnly"] == true, "结果告诉 Bot 线程在哪")
			got, err := e.th.Get(e.ctx, id)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got.BotOnly != nil && *got.BotOnly, "Thread.botOnly")
		})
	}
}

// Space 协调者与 Bot 派出的线程缺省静音，notify: true 时照常通知；orb 内派出的子线程跟随调用方线程。
func TestCreateThreadMuted(t *testing.T) {
	e := newEnv(t, true)
	sp := e.space("Beta", "")
	_, botConv := e.botConv("Writer")
	for _, tc := range []struct {
		name, args string
		conv       apigen.Thread
		want       bool
	}{
		{"主 Bot", `{"prompt":"x"}`, e.assistant(), true},
		{"专职 Bot", `{"prompt":"x"}`, botConv, true},
		{"Space 协调者", `{"prompt":"x"}`, e.spaceChat(sp), true},
		{"Bot 要求通知", `{"prompt":"x","notify":true}`, botConv, false},
		{"Space 要求通知", `{"prompt":"x","notify":true}`, e.spaceChat(sp), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := details(t, e.call(tc.conv, ToolCreateThread, tc.args, true))["threadId"].(string)
			got, err := e.th.Get(e.ctx, id)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got.Muted != nil && *got.Muted, "Thread.muted")

			x := e.newOrb()
			_, err = e.st.DB.ExecContext(e.ctx, `UPDATE threads SET orb_id = ? WHERE id = ?`, x, id)
			require.NoError(t, err)
			res, err := e.c.onThreadCreate(e.ctx, x, raw(apigen.LinkCtlThreadCreateParams{ThreadID: id, Prompt: "sub"}))
			require.NoError(t, err)
			assert.Equal(t, tc.want, e.row(res.(apigen.LinkCtlThreadInfo).ID).Muted == 1, "子线程跟随调用方")
		})
	}
}

// M48：orb 内 thread.create 的子线程继承调用方的 Bot 来源；调用方没有来源时子线程也没有。
func TestOrbThreadCreateInheritsOriginBot(t *testing.T) {
	e := newEnv(t, true)
	b, botConv := e.botConv("Writer")
	parentID := details(t, e.call(botConv, ToolCreateThread, `{"prompt":"do x"}`, true))["threadId"].(string)
	require.Equal(t, b.ID, deref(e.row(parentID).OriginBotID))
	x := e.newOrb()
	_, err := e.st.DB.ExecContext(e.ctx, `UPDATE threads SET orb_id = ? WHERE id = ?`, x, parentID)
	require.NoError(t, err)
	res, err := e.c.onThreadCreate(e.ctx, x, raw(apigen.LinkCtlThreadCreateParams{ThreadID: parentID, Prompt: "sub"}))
	require.NoError(t, err)
	assert.Equal(t, b.ID, deref(e.row(res.(apigen.LinkCtlThreadInfo).ID).OriginBotID), "继承调用方")
	assert.EqualValues(t, 1, e.row(res.(apigen.LinkCtlThreadInfo).ID).BotOnly, "Bot 线程的子线程仍只在 Bot 界面")

	y := e.newOrb()
	plain := e.threadOn(y, "", "", "")
	res, err = e.c.onThreadCreate(e.ctx, y, raw(apigen.LinkCtlThreadCreateParams{ThreadID: plain.ID, Prompt: "sub"}))
	require.NoError(t, err)
	assert.Nil(t, e.row(res.(apigen.LinkCtlThreadInfo).ID).OriginBotID, "调用方没有 Bot 来源")
}
