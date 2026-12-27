package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 提问卡只收主人本人的网页会话与设备：助手、访问令牌、恢复会话一律 403，且卡片不变；已结的卡回 409 与具体的终态。
func TestOwnerQuestionOnlyOwnerAnswers(t *testing.T) {
	me := newMcpRestEnv(t)
	sp, err := me.env.coordSvc.CreateSpace(t.Context(), apigen.SpaceCreate{Name: "Alpha"})
	require.NoError(t, err)
	ids := []string{"oqs_01JD0000000000000000000001", "oqs_01JD0000000000000000000002"}
	for _, id := range ids {
		require.NoError(t, me.env.st.Q.InsertOwnerQuestion(t.Context(), db.InsertOwnerQuestionParams{ID: id, ThreadID: sp.ThreadID, Question: "合并吗？",
			Options: `[{"label":"合并"},{"label":"等等"}]`, Recommended: new(int64(1)), CreatedAt: 1, ExpiresAt: 1 << 52}))
	}
	answer := map[string]any{"threadId": sp.ThreadID, "selected": []int{0}}
	for _, who := range []string{"recovery", "assistant", "token"} {
		for _, op := range []string{"answer", "dismiss"} {
			resp, body := me.do(who, http.MethodPost, "/api/v1/owner-questions/"+ids[0]+"/"+op, answer)
			assert.Equal(t, http.StatusForbidden, resp.StatusCode, "%s %s: %s", who, op, body)
		}
	}
	list := func() []apigen.OwnerQuestion {
		resp, body := me.do("web", http.MethodGet, "/api/v1/owner-questions", nil)
		require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
		var l apigen.OwnerQuestionList
		require.NoError(t, json.Unmarshal(body, &l))
		return l.Questions
	}
	open := list()
	require.Len(t, open, 2)
	assert.Equal(t, new(sp.ID), open[0].SpaceID)
	assert.Equal(t, new(1), open[0].Recommended)

	resp, body := me.do("web", http.MethodPost, "/api/v1/owner-questions/"+ids[0]+"/answer", answer)
	assert.Equal(t, http.StatusNoContent, resp.StatusCode, string(body))
	resp, body = me.do("device", http.MethodPost, "/api/v1/owner-questions/"+ids[1]+"/dismiss", answer)
	assert.Equal(t, http.StatusNoContent, resp.StatusCode, string(body))
	assert.Empty(t, list())
	for i, code := range []string{"question_answered", "question_dismissed"} {
		resp, body = me.do("device", http.MethodPost, "/api/v1/owner-questions/"+ids[i]+"/answer", answer)
		assert.Equal(t, http.StatusConflict, resp.StatusCode)
		assert.Contains(t, string(body), `"`+code+`"`)
	}
}
