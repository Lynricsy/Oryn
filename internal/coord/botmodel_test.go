package coord

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

func (e *env) waitModel(threadID, want, msg string) {
	e.t.Helper()
	require.Eventually(e.t, func() bool {
		th, err := e.th.Get(e.ctx, threadID)
		return err == nil && th.State == apigen.ThreadStateIdle && th.Model != nil && th.Model.Provider+"/"+th.Model.ID == want
	}, 10*time.Second, 20*time.Millisecond, msg)
}

func catalogOf(refs ...[2]string) *fakeModelCatalog {
	c := &fakeModelCatalog{}
	for _, r := range refs {
		c.models = append(c.models, ModelInfo{Provider: r[0], ID: r[1]})
	}
	return c
}

// 单独选了模型的 Bot 只换自己的主线；之后改通用设置不覆盖它，回到跟随后用通用设置。
func TestBotModelIsIndependent(t *testing.T) {
	e := newEnv(t, false)
	e.c.SetModelCatalog(catalogOf([2]string{"openai", "gpt-5"}, [2]string{"google", "gemini-3"}, [2]string{"anthropic", "opus"}))
	general := func(p, id string) {
		t.Helper()
		_, err := e.c.PutSettings(e.ctx, apigen.AssistantSettings{WebAccess: true, DisabledMcpServers: []string{}, Model: &apigen.ModelRef{Provider: p, ID: id}})
		require.NoError(t, err)
	}
	general("openai", "gpt-5")
	primary, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	b, mainB := e.specialBot("Ops", bots.CreatedByOwner)
	e.waitModel(mainB.ID, "openai/gpt-5", "没单独选时跟随通用设置")

	own := &apigen.ModelRef{Provider: "anthropic", ID: "opus"}
	got, err := e.c.SetBotModel(e.ctx, b.ID, own)
	require.NoError(t, err)
	assert.Equal(t, apigen.BotModel{Model: own, General: &apigen.ModelRef{Provider: "openai", ID: "gpt-5"}}, got)
	e.waitModel(mainB.ID, "anthropic/opus", "主线换成单独选的模型")
	e.waitModel(primary.ID, "openai/gpt-5", "别的 Bot 不受影响")

	conv, err := e.c.CreateConversation(e.ctx, threads.CoordinatorParams{BotID: b.ID})
	require.NoError(t, err)
	assert.Equal(t, own, conv.Model, "这个 Bot 新开的对话也用它")

	general("google", "gemini-3")
	e.waitModel(primary.ID, "google/gemini-3", "跟随的 Bot 换到新的通用模型")
	e.waitModel(mainB.ID, "anthropic/opus", "改通用设置不覆盖单独选的模型")

	_, err = e.c.SetBotModel(e.ctx, b.ID, nil)
	require.NoError(t, err)
	e.waitModel(mainB.ID, "google/gemini-3", "回到跟随通用设置")
}

// 选的模型用不了时主线改用通用设置并如实报告，恢复后换回来；主人在页头临时换的模型不动。
func TestBotModelFallsBackWhenUnavailable(t *testing.T) {
	e := newEnv(t, false)
	all := catalogOf([2]string{"openai", "gpt-5"}, [2]string{"anthropic", "opus"})
	e.c.SetModelCatalog(all)
	_, err := e.c.PutSettings(e.ctx, apigen.AssistantSettings{WebAccess: true, DisabledMcpServers: []string{}, Model: &apigen.ModelRef{Provider: "openai", ID: "gpt-5"}})
	require.NoError(t, err)
	b, mainB := e.specialBot("Ops", bots.CreatedByOwner)
	_, err = e.c.SetBotModel(e.ctx, b.ID, &apigen.ModelRef{Provider: "anthropic", ID: "opus"})
	require.NoError(t, err)
	e.waitModel(mainB.ID, "anthropic/opus", "")

	e.c.SetModelCatalog(catalogOf([2]string{"openai", "gpt-5"}))
	e.c.settleBotModels(e.ctx)
	e.waitModel(mainB.ID, "openai/gpt-5", "用不了就改用通用设置")
	got, err := e.c.BotModel(e.ctx, b.ID)
	require.NoError(t, err)
	assert.True(t, got.Unavailable)
	require.NotNil(t, got.Model, "主人的选择还在")

	e.c.SetModelCatalog(all)
	e.c.settleBotModels(e.ctx)
	e.waitModel(mainB.ID, "anthropic/opus", "恢复后换回来")

	// 主人在页头换成别的模型：核对与重启都不改它
	done := make(chan json.RawMessage, 1)
	require.NoError(t, e.th.Command(e.ctx, mainB.ID, json.RawMessage(`{"type":"oryn_select_model","provider":"x","modelId":"picked"}`), func(r json.RawMessage) { done <- r }))
	<-done
	require.NoError(t, e.th.Command(e.ctx, mainB.ID, json.RawMessage(`{"type":"get_state"}`), func(r json.RawMessage) { done <- r }))
	<-done
	e.waitModel(mainB.ID, "x/picked", "")
	e.c.settleBotModels(e.ctx)
	e.waitModel(mainB.ID, "x/picked", "页头临时换的模型不动")
}

// 主线没在跑时模型用不了了：启动前先换成通用模型，不带着用不了的模型启动。
func TestBotModelFallsBackBeforeStart(t *testing.T) {
	e := newEnv(t, true)
	e.c.SetModelCatalog(catalogOf([2]string{"openai", "gpt-5"}))
	_, err := e.c.PutSettings(e.ctx, apigen.AssistantSettings{WebAccess: true, DisabledMcpServers: []string{}, Model: &apigen.ModelRef{Provider: "openai", ID: "gpt-5"}})
	require.NoError(t, err)
	b, mainB := e.specialBot("Ops", bots.CreatedByOwner)
	gone := "anthropic/opus"
	_, err = e.st.Q.SetBotModel(e.ctx, db.SetBotModelParams{Model: &gone, ID: b.ID})
	require.NoError(t, err)
	require.NoError(t, e.st.Q.SetThreadModel(e.ctx, db.SetThreadModelParams{Model: &gone, ID: mainB.ID}))

	_, err = e.c.AgentProfile(e.ctx, mainB.ID)
	require.NoError(t, err)
	row, err := e.st.Q.GetThread(e.ctx, mainB.ID)
	require.NoError(t, err)
	require.NotNil(t, row.Model)
	assert.Equal(t, "openai/gpt-5", *row.Model)
}

func TestSetBotModelRejects(t *testing.T) {
	e := newEnv(t, true)
	_, err := e.c.SetBotModel(e.ctx, "bot_none", nil)
	assert.ErrorContains(t, err, CodeNotFound)
	b, _ := e.specialBot("Ops", bots.CreatedByOwner)
	_, err = e.c.SetBotModel(e.ctx, b.ID, &apigen.ModelRef{Provider: "a/b", ID: "x"})
	assert.ErrorContains(t, err, CodeInvalid)
}
