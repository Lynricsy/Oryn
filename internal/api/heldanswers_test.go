package api_test

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/notify"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func TestHeldAnswersAPI(t *testing.T) {
	e, _ := newCoordEnv(t)
	box, err := secrets.LoadOrCreate(e.dir)
	require.NoError(t, err)
	ns, err := notify.New(notify.Config{PublicURL: h2PublicURL, DataDir: e.dir, Box: box}, e.st, e.svc, nopBroadcaster{})
	require.NoError(t, err)
	require.NoError(t, e.svc.StartHeldAnswers(box, e.coordSvc, ns, func(answer apigen.HeldAnswer) {
		t.Logf("暂存回答 %s：%s", answer.ID, answer.State)
	}))
	sp, err := e.coordSvc.CreateSpace(t.Context(), apigen.SpaceCreate{Name: "Alpha"})
	require.NoError(t, err)
	qid := ids.New("oqs")
	require.NoError(t, e.st.Q.InsertOwnerQuestion(t.Context(), db.InsertOwnerQuestionParams{
		ID: qid, ThreadID: sp.ThreadID, Question: "选哪个？", Options: `[{"label":"甲"},{"label":"乙"}]`, CreatedAt: 1, ExpiresAt: 1 << 52,
	}))

	const path = "/api/v1/held-answers"
	web := auth.Principal{Kind: auth.KindWeb, ID: "ws_1"}
	device := auth.Principal{Kind: auth.KindDevice, ID: "dev_1"}
	router := api.NewRouter(e.apiSrv)
	do := func(p auth.Principal, method, url, input string, status int, code string) []byte {
		t.Helper()
		r := httptest.NewRequestWithContext(auth.WithPrincipal(t.Context(), p), method, url, strings.NewReader(input))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		b := w.Body.Bytes()
		require.Equal(t, status, w.Code, "%s %s %s: %s", p.Kind, method, url, b)
		if code != "" {
			assert.Equal(t, code, errCode(b), "%s %s: %s", method, url, b)
		}
		assert.NotContains(t, string(b), "never-echo")
		return b
	}

	question := `"question":{"id":"` + qid + `","threadId":"` + sp.ThreadID + `","text":"never-echo"}`
	input := `{"key":"answer_1",` + question + `}`
	for _, invalid := range []string{
		`{"key":"answer_1","never-echo":0,` + question + `}`,
		`{"key":"answer_1","question":{"id":"` + qid + `","threadId":"` + sp.ThreadID + `","text":"ok","never-echo":true}}`,
		`{"key":"answer_1","notification":{"text":"never-echo"`,
		input + ` {"never-echo":true}`,
		input + `]`,
		`{"key":"answer_1",` + question + `,"ui":{}}`,
		`{"key":"answer_1","notification":{"id":"ntf_1","text":"never-echo","option":0}}`,
		`{"key":"answer_1"}`,
		`{` + question + `}`,
	} {
		do(web, "POST", path, invalid, 400, "invalid_request")
	}
	addNotification := func(id, frame string) string {
		t.Helper()
		ntf := ids.New("ntf")
		_, err := e.st.Q.InsertNotification(t.Context(), db.InsertNotificationParams{
			ID: ntf, ThreadID: &sp.ThreadID, Kind: "input", Title: "t", RequestID: &id, Request: &frame, CreatedAt: 1,
		})
		require.NoError(t, err)
		return `{"key":"answer_1","notification":{"id":"` + ntf + `",`
	}
	approval := addNotification("approve", `{"type":"extension_ui_request","id":"approve","method":"select","title":"Allow tool: bash\nCommand: ls","options":["Approve","Deny"]}`)
	do(web, "POST", path, approval+`"option":0}}`, 422, "not_undoable")
	pick := addNotification("pick", `{"type":"extension_ui_request","id":"pick","method":"ask","questions":[{"id":"q","question":"选哪个？","options":[{"label":"甲"},{"label":"乙"}]}]}`)
	do(web, "POST", path, pick+`"option":2}}`, 400, "invalid_option")
	do(web, "POST", path, pick+`"text":" "}}`, 400, "invalid_text")
	assert.JSONEq(t, `{"answers":[]}`, string(do(web, "GET", path, "", 200, "")))
	do(device, "POST", path+"/"+ids.New("hla")+"/undo", "", 404, "not_found")

	held := decode[apigen.HeldAnswer](t, do(web, "POST", path, input, 200, ""))
	require.NotEmpty(t, held.ID)
	require.Equal(t, apigen.HeldAnswerHeld, held.State)
	assert.Equal(t, "answer_1", held.Key)
	assert.Equal(t, sp.ThreadID, held.ThreadID)
	assert.Equal(t, qid, held.RequestID)
	undo := path + "/" + held.ID + "/undo"
	other := strings.Replace(input, "answer_1", "answer_2", 1)
	for _, p := range []auth.Principal{
		{Kind: auth.KindWeb, ID: "ws_2", Recovery: true},
		{Kind: auth.KindAssistant, ID: "T-1"},
		{Kind: auth.KindToken, ID: "tok_1"},
	} {
		do(p, "GET", path, "", 403, "forbidden")
		do(p, "POST", path, input, 403, "forbidden")
		do(p, "POST", undo, "", 403, "forbidden")
	}
	do(device, "POST", path, other, 409, "answer_held")
	list := decode[apigen.HeldAnswerList](t, do(device, "GET", path, "", 200, ""))
	require.Len(t, list.Answers, 1)
	assert.Equal(t, held.ID, list.Answers[0].ID)
	assert.Equal(t, apigen.HeldAnswerHeld, list.Answers[0].State)
	undone := decode[apigen.HeldAnswer](t, do(device, "POST", undo, "", 200, ""))
	assert.Equal(t, held.ID, undone.ID)
	assert.Equal(t, apigen.HeldAnswerUndone, undone.State)
	assert.Equal(t, 0, undone.RemainingMs)
	assert.Equal(t, undone, decode[apigen.HeldAnswer](t, do(web, "POST", undo, "", 200, "")))
	// 已有结局的 key 原样返回，不再检查作答内容，也不会重新计时。
	assert.Equal(t, undone, decode[apigen.HeldAnswer](t, do(web, "POST", path, `{"key":"answer_1"}`, 200, "")))
	assert.Equal(t, []apigen.HeldAnswer{undone}, decode[apigen.HeldAnswerList](t, do(web, "GET", path, "", 200, "")).Answers)
	require.NoError(t, e.coordSvc.DismissQuestion(t.Context(), sp.ThreadID, qid))
	do(web, "POST", path, other, 409, "question_dismissed")
}
