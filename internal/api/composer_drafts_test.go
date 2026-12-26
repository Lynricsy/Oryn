package api_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func TestHomeComposerDraftAPI(t *testing.T) {
	e := newThreadsEnv(t)
	const base = "/api/v1/composer/home-draft"
	code, body := e.do("PUT", base, map[string]any{"baseRev": 0, "text": "草稿", "device": "a", "state": ""})
	require.Equal(t, 200, code, string(body))
	code, body = e.do("PUT", base, map[string]any{"baseRev": 0, "text": "另一份", "device": "b", "state": ""})
	require.Equal(t, 200, code, string(body))
	var res apigen.ComposerDraftSaveResult
	require.NoError(t, json.Unmarshal(body, &res))
	require.False(t, res.Saved)
	require.Len(t, res.Draft.Conflicts, 1)
	assert.Equal(t, "另一份", res.Draft.Conflicts[0].Text)
	code, _ = e.do("DELETE", base+"/conflicts/"+res.Draft.Conflicts[0].ID, nil)
	require.Equal(t, 204, code)
	code, body = e.do("GET", base, nil)
	require.Equal(t, 200, code)
	var draft apigen.ComposerDraft
	require.NoError(t, json.Unmarshal(body, &draft))
	assert.Empty(t, draft.Conflicts)
	assert.Equal(t, "草稿", draft.Text)
	code, _ = e.do("GET", "/api/v1/threads/home/composer-draft", nil)
	assert.Equal(t, 404, code)
	derive := map[string]any{"child": "att-x-2", "name": "a-annotated.png", "parents": []string{"att-x-1"}, "redacted": true, "seenRev": 0, "device": "a"}
	code, _ = e.do("POST", "/api/v1/threads/home/composer-draft/derivations", derive)
	assert.Equal(t, 404, code)
	code, body = e.do("POST", base+"/derivations", derive)
	require.Equal(t, 200, code, string(body))
	var withheld apigen.WithheldAttachments
	require.NoError(t, json.Unmarshal(body, &withheld))
	require.Len(t, withheld.Items, 1)
	assert.Equal(t, "att-x-1", withheld.Items[0].Ref, "打码副本登记后，首页的原图不可发送")
	code, body = e.do("GET", base+"/image-history?ref=att-x-1", nil)
	require.Equal(t, 200, code, string(body))
	assert.JSONEq(t, `{"history":"none","fileKept":false}`, string(body))

	create := map[string]any{
		"prompt": "草稿", "executor": map[string]any{"kind": "new_orb"},
		"homeDraft": map[string]any{"rev": draft.Rev, "device": "b", "edited": false},
	}
	code, body = e.do("POST", "/api/v1/threads", create)
	require.Equal(t, 201, code, string(body))
	code, body = e.do("POST", "/api/v1/threads", create)
	require.Equal(t, 409, code, string(body))
	assert.Contains(t, string(body), "draft_already_sent")
	code, body = e.do("GET", base, nil)
	require.Equal(t, 200, code)
	require.NoError(t, json.Unmarshal(body, &draft))
	assert.Empty(t, draft.Text)
	assert.Equal(t, int64(2), draft.Rev)
}

func TestComposerDraftAPI(t *testing.T) {
	e := newThreadsEnv(t)
	ctx := t.Context()
	th := ids.Thread()
	require.NoError(t, e.st.Q.CreateThread(ctx, db.CreateThreadParams{
		Kind: "work", ID: th, Title: "t", TitleSource: "user", State: "idle", SessionDir: "/s/" + th, CreatedAt: 1, UpdatedAt: 1,
	}))
	base := "/api/v1/threads/" + th + "/composer-draft"

	code, body := e.do("GET", base, nil)
	require.Equal(t, 200, code, string(body))
	assert.JSONEq(t, `{"rev":0,"text":"","state":"","updatedAt":0,"conflicts":[],"withheld":{"rev":0,"items":[],"redactions":[],"recalls":[]}}`, string(body))

	state := `{"tokens":[],"attachments":[{"key":"att-x-1","name":"a.pdf"}]}`
	code, body = e.do("PUT", base, map[string]any{"baseRev": 0, "text": "明天", "state": state, "device": "devA"})
	require.Equal(t, 200, code, string(body))
	var res apigen.ComposerDraftSaveResult
	require.NoError(t, json.Unmarshal(body, &res))
	assert.True(t, res.Saved)
	assert.Equal(t, int64(1), res.Draft.Rev)
	assert.Equal(t, state, res.Draft.State, "state 原样存取，不重新编码")
	require.NotNil(t, res.Draft.Device)
	assert.Equal(t, "devA", *res.Draft.Device)

	// 过期保存：200 + saved=false，带上冲突副本
	code, body = e.do("PUT", base, map[string]any{"baseRev": 0, "text": "开会", "state": "", "device": "devB"})
	require.Equal(t, 200, code, string(body))
	require.NoError(t, json.Unmarshal(body, &res))
	assert.False(t, res.Saved)
	assert.Equal(t, "明天", res.Draft.Text)
	require.Len(t, res.Draft.Conflicts, 1)
	conflict := res.Draft.Conflicts[0].ID

	for _, c := range []struct {
		method, path string
		body         any
		status       int
		code         string
	}{
		{"PUT", base, map[string]any{"baseRev": 1, "text": "x", "state": "{", "device": "devA"}, 400, "invalid_composer_draft"},
		{"PUT", base, map[string]any{"baseRev": 1, "text": "x", "state": "", "device": "a b"}, 400, "invalid_composer_draft"},
		{"GET", "/api/v1/threads/thr_missing/composer-draft", nil, 404, "not_found"},
		{"DELETE", base + "/conflicts/tcc_missing", nil, 404, "composer_conflict_not_found"},
	} {
		code, body := e.do(c.method, c.path, c.body)
		assert.Equal(t, c.status, code, "%s %s: %s", c.method, c.path, body)
		assert.Contains(t, string(body), `"code":"`+c.code+`"`)
	}

	code, body = e.do("DELETE", base+"/conflicts/"+conflict, nil)
	require.Equal(t, 204, code, string(body))
	code, body = e.do("GET", base, nil)
	require.Equal(t, 200, code)
	assert.Contains(t, string(body), `"conflicts":[]`)
}

// 没有送达的自动消息不混在冲突副本里：不认识 autoCopies 的旧网页看不到它，也就不会放进输入框当成主人的话发出；内容照样留着，
// 主人取回的时候只能复制或丢弃。主人自己写的仍是冲突副本。
func TestAutoCopiesListedApart(t *testing.T) {
	e := newThreadsEnv(t)
	ctx := t.Context()
	th := ids.Thread()
	require.NoError(t, e.st.Q.CreateThread(ctx, db.CreateThreadParams{
		Kind: "work", ID: th, Title: "t", TitleSource: "user", State: "idle", SessionDir: "/s/" + th, CreatedAt: 1, UpdatedAt: 1,
	}))
	for i, device := range []string{"unsent-tcc_0-unknown-auto", "unsent-tcc_1-unknown", "recalled-tcc_2-main-auto", "recalled-tcc_3-Scout"} {
		require.NoError(t, e.st.Q.InsertThreadComposerConflict(ctx, db.InsertThreadComposerConflictParams{ThreadID: th, ID: ids.New("tcc"), Device: device, Text: device, CreatedAt: int64(i)}))
	}
	base := "/api/v1/threads/" + th + "/composer-draft"
	get := func() (own, auto []string, first string) {
		code, body := e.do("GET", base, nil)
		require.Equal(t, 200, code, string(body))
		var d apigen.ComposerDraft
		require.NoError(t, json.Unmarshal(body, &d))
		for _, c := range d.Conflicts {
			own = append(own, c.Text)
		}
		for _, c := range d.AutoCopies {
			auto = append(auto, c.Text)
		}
		if len(d.AutoCopies) > 0 {
			first = d.AutoCopies[0].ID
		}
		return own, auto, first
	}
	own, auto, first := get()
	assert.Equal(t, []string{"unsent-tcc_1-unknown", "recalled-tcc_3-Scout"}, own)
	assert.Equal(t, []string{"unsent-tcc_0-unknown-auto", "recalled-tcc_2-main-auto"}, auto)

	code, _ := e.do("DELETE", base+"/conflicts/"+first, nil)
	require.Equal(t, 204, code)
	_, auto, _ = get()
	assert.Equal(t, []string{"recalled-tcc_2-main-auto"}, auto)
}
