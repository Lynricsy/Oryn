package threads

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func TestHomeDraftCreateRollsBackAndDedupes(t *testing.T) {
	f := newFixture(t, Config{})
	saved, draft := f.putComposer(HomeComposerID, 0, "整理会议记录", "devA")
	require.True(t, saved)
	rec := &composerSinkRec{}
	f.s.SetSink(rec)
	boom := errors.New("初始化失败")
	p := CreateParams{
		Prompt:    draft.Text,
		HomeDraft: &apigen.ComposerDraftClaim{Rev: draft.Rev, Device: "devA"},
		InitTx:    func(context.Context, *db.Queries, string) error { return boom },
	}
	_, err := f.s.Create(f.ctx, p)
	require.ErrorIs(t, err, boom)
	assert.Equal(t, draft, f.composer(HomeComposerID), "创建失败时草稿和版本一起回滚")
	assert.Empty(t, rec.take(), "事务回滚不通知其他设备清空")

	p.InitTx = nil
	created, err := f.s.Create(f.ctx, p)
	require.NoError(t, err)
	cleared := f.composer(HomeComposerID)
	assert.Empty(t, cleared.Text)
	assert.EqualValues(t, 2, cleared.Rev)
	assert.Equal(t, []string{"sent@2"}, rec.take())

	p.HomeDraft = &apigen.ComposerDraftClaim{Rev: draft.Rev, Device: "devB"}
	_, err = f.s.Create(f.ctx, p)
	requireCode(t, err, CodeDraftAlreadySent)
	all, err := f.s.List(f.ctx, ListFilter{Kind: "all"})
	require.NoError(t, err)
	require.Len(t, all, 1, "另一台设备重复发送不会多建线程")
	assert.Equal(t, created.ID, all[0].ID)
	assert.Empty(t, rec.take())
}

func TestHomeDraftOlderSendKeepsNewInputAndSpare(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	sp := f.readySpare(orb, fakeAgent(16))
	saved, old := f.putComposer(HomeComposerID, 0, "第一件事", "devA")
	require.True(t, saved)
	saved, newer := f.putComposer(HomeComposerID, old.Rev, "下一件事", "devB")
	require.True(t, saved)
	rec := &composerSinkRec{}
	f.s.SetSink(rec)

	// 旧版先建了工作线程，另一台设备仍用旧版开助手对话时，既不能重复发送也不能占掉备用对话。
	_, err := f.s.Create(f.ctx, CreateParams{Prompt: old.Text, HomeDraft: &apigen.ComposerDraftClaim{Rev: old.Rev, Device: "devA"}})
	require.NoError(t, err)
	_, err = f.s.ClaimSpare(f.ctx, sp.id, CoordinatorParams{Prompt: old.Text, HomeDraft: &apigen.ComposerDraftClaim{Rev: old.Rev, Device: "devB"}})
	requireCode(t, err, CodeDraftAlreadySent)
	newer.SentRev, newer.SentDevice = old.Rev, "devA"
	assert.Equal(t, newer, f.composer(HomeComposerID))
	assert.Empty(t, rec.take())

	_, err = f.s.ClaimSpare(f.ctx, sp.id, CoordinatorParams{Prompt: newer.Text, HomeDraft: &apigen.ComposerDraftClaim{Rev: newer.Rev, Device: "devB"}})
	require.NoError(t, err, "被拒后原备用对话仍可认领")
	assert.Empty(t, f.composer(HomeComposerID).Text)
	assert.Equal(t, []string{"sent@3"}, rec.take())
}
