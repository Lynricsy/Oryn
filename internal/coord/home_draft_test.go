package coord

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/threads"
)

func TestHomeDraftCreateConversation(t *testing.T) {
	e := newEnv(t, true)
	res, err := e.th.PutComposerDraft(e.ctx, threads.HomeComposerID, threads.ComposerDraftInput{Device: "devA", Text: "查一下天气"})
	require.NoError(t, err)
	require.True(t, res.Saved)

	// 其他入口新建空对话不影响首页草稿。
	e.assistant()
	got, err := e.th.GetComposerDraft(e.ctx, threads.HomeComposerID)
	require.NoError(t, err)
	assert.Equal(t, res.Draft, got)

	p := threads.CoordinatorParams{Prompt: res.Draft.Text, HomeDraft: &apigen.ComposerDraftClaim{Rev: res.Draft.Rev, Device: "devA"}}
	_, err = e.c.CreateConversation(e.ctx, p)
	require.NoError(t, err)
	got, err = e.th.GetComposerDraft(e.ctx, threads.HomeComposerID)
	require.NoError(t, err)
	assert.Empty(t, got.Text)
	assert.EqualValues(t, 2, got.Rev)

	p.HomeDraft = &apigen.ComposerDraftClaim{Rev: res.Draft.Rev, Device: "devB"}
	_, err = e.c.CreateConversation(e.ctx, p)
	var te *threads.Error
	require.ErrorAs(t, err, &te)
	assert.Equal(t, threads.CodeDraftAlreadySent, te.Code)
}
