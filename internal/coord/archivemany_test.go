package coord

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/threads"
)

func TestArchiveManyMixed(t *testing.T) {
	e := newSpaceScopeEnv(t)
	args := fmt.Sprintf(`{"threadIds":[%q,%q,"T-missing",%q,%q,%q,%q,%q],"outcome":"shipped"}`,
		e.in.ID, e.other.ID, e.runner.ID, e.bound.ID, e.sibling.ID, " "+e.in.ID, e.free.ID)
	r := e.call(e.bound, ToolArchiveThread, args, true)
	require.False(t, r.IsError, r.Text)
	order, status, reason := manyResults(t, r)
	assert.Equal(t, []string{e.in.ID, e.other.ID, "T-missing", e.runner.ID, e.bound.ID, e.sibling.ID, e.free.ID}, order)
	assert.Equal(t, map[string]string{
		e.in.ID: "shipped", e.sibling.ID: "shipped", e.other.ID: CodeForbidden, e.free.ID: CodeForbidden,
		"T-missing": CodeForbidden, e.runner.ID: threads.CodeRunnerUnsupported, e.bound.ID: CodeInvalidTarget,
	}, status)
	actions := e.actions()
	for _, id := range order {
		ok := status[id] == "shipped"
		if !ok {
			assert.NotEmpty(t, reason[id])
		}
		if id != "T-missing" {
			row := e.row(id)
			assert.Equal(t, ok, row.ArchivedAt != nil, id)
			assert.Equal(t, ok, row.ShippedAt != nil, id)
		}
		count := 0
		for _, a := range actions {
			if a.Action == ToolArchiveThread && deref(a.TargetThreadID) == id {
				count++
				assert.Equal(t, ok, a.Ok)
				assert.Equal(t, "owner", a.Origin)
				if !ok {
					assert.Equal(t, status[id], deref(a.Error))
				}
			}
		}
		assert.Equal(t, 1, count, id)
	}
}

func TestArchiveManyArguments(t *testing.T) {
	e := newEnv(t, true)
	chat := e.assistant()
	id := e.work("待归档").ID
	ids := []string{id}
	for i := range maxSendThreads {
		ids = append(ids, fmt.Sprintf("T-missing-%d", i))
	}
	for _, tc := range []struct{ args, want string }{
		{`{}`, "threadIds"},
		{`{"threadIds":[]}`, "threadIds"},
		{`{"threadId":"` + id + `","threadIds":[]}`, "threadIds"},
		{`{"threadId":"` + id + `","threadIds":["T-b"]}`, "threadIds"},
		{`{"threadIds":["` + id + `"],"outcome":"delete"}`, "outcome"},
		{jsonText(obj{"threadIds": ids}), fmt.Sprint(maxSendThreads)},
	} {
		r := e.call(chat, ToolArchiveThread, tc.args, false)
		assert.True(t, r.IsError, tc.args)
		assert.Contains(t, r.Text, tc.want, tc.args)
		assert.Nil(t, e.row(id).ArchivedAt, tc.args)
	}
	r := e.call(chat, ToolArchiveThread, jsonText(obj{"threadIds": ids[:maxSendThreads]}), false)
	require.False(t, r.IsError, r.Text)
	order, status, _ := manyResults(t, r)
	assert.Equal(t, ids[:maxSendThreads], order)
	assert.Equal(t, "archived", status[id])
	assert.Equal(t, CodeNotFound, status[ids[1]])
	assert.NotNil(t, e.row(id).ArchivedAt)
	assert.Nil(t, e.row(id).ShippedAt)
	single := e.call(chat, ToolArchiveThread, jsonText(obj{"threadId": id}), false)
	assert.JSONEq(t, `{"ok":true,"threadIds":["`+id+`"]}`, single.Text)
}

func TestArchiveManyAllFailed(t *testing.T) {
	e := newSpaceScopeEnv(t)
	r := e.call(e.free, ToolArchiveThread, jsonText(obj{"threadIds": []string{e.sibling.ID, "T-unknown"}}), false)
	require.True(t, r.IsError)
	order, status, reason := manyResults(t, r)
	assert.Equal(t, []string{e.sibling.ID, "T-unknown"}, order)
	assert.Equal(t, CodeForbidden, status[e.sibling.ID])
	assert.Equal(t, CodeForbidden, status["T-unknown"])
	assert.Equal(t, strings.ReplaceAll(reason[e.sibling.ID], e.sibling.ID, "T-unknown"), reason["T-unknown"])
	assert.Nil(t, e.row(e.sibling.ID).ArchivedAt)
}

func TestArchiveManyKeepsLiveThreads(t *testing.T) {
	e := newSpaceScopeEnv(t)
	for id, state := range map[string]string{e.in.ID: threads.StateWorking, e.sibling.ID: threads.StateAwaitingInput} {
		_, err := e.st.DB.ExecContext(e.ctx, `UPDATE threads SET state = ? WHERE id = ?`, state, id)
		require.NoError(t, err)
	}
	ids := []string{e.in.ID, e.sibling.ID, e.elsewhere.ID}
	r := e.call(e.bound, ToolArchiveThread, jsonText(obj{"threadIds": ids}), false)
	require.False(t, r.IsError, r.Text)
	var body struct {
		Results []struct{ ThreadID, Status, Note string }
	}
	require.NoError(t, json.Unmarshal([]byte(r.Text), &body))
	require.Len(t, body.Results, len(ids))
	for i, item := range body.Results {
		assert.Equal(t, ids[i], item.ThreadID)
		assert.Equal(t, "archived", item.Status)
		assert.NotNil(t, e.row(item.ThreadID).ArchivedAt)
	}
	assert.Contains(t, body.Results[0].Note, "还在运行")
	assert.Contains(t, body.Results[1].Note, "还在等主人回答")
	assert.Empty(t, body.Results[2].Note)
}
