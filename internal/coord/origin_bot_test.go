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

	y := e.newOrb()
	plain := e.threadOn(y, "", "", "")
	res, err = e.c.onThreadCreate(e.ctx, y, raw(apigen.LinkCtlThreadCreateParams{ThreadID: plain.ID, Prompt: "sub"}))
	require.NoError(t, err)
	assert.Nil(t, e.row(res.(apigen.LinkCtlThreadInfo).ID).OriginBotID, "调用方没有 Bot 来源")
}
