package main

import (
	"bytes"
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

const restoreTestArchive = "wsa_01JCZ8M3W4X5Y6Z7A8B9C0D1E2"

// runThreadRestore 用假服务端执行 `oryn thread restore …`，返回 stdout 与错误。
func runThreadRestore(f *fakeAPI, args ...string) (string, error) {
	cmd := newThreadRestoreCmd(func() (*apiClient, error) { return f.client(), nil })
	var out, errb bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(context.Background())
	return out.String(), err
}

func TestThreadRestore(t *testing.T) {
	t.Setenv("ORYN_ORB", "")
	f := newFakeAPI(t)
	s := sampleOrbSwap()
	s.Kind, s.Stage, s.Cancellable, s.TargetType = apigen.OrbSwapKindRestore, apigen.OrbSwapStageCreateOrb, false, "medium"
	archive := restoreTestArchive
	s.ArchiveID = &archive
	f.json("POST /api/v1/threads/T-1/workspace/restore", http.StatusAccepted, s)

	out, err := runThreadRestore(f, "T-1")
	require.NoError(t, err)
	assert.Equal(t, "id           "+swapTestID+"\n"+
		"kind         restore\n"+
		"stage        create_orb\n"+
		"from         "+swapTestFrom+"\n"+
		"to           -\n"+
		"type         medium\n"+
		"provider     "+swapTestProv+"\n"+
		"threads      2\n"+
		"archive      "+restoreTestArchive+"\n"+
		"cancellable  false\n", out)
	reqs := f.requests()
	require.Len(t, reqs, 1)
	assert.Equal(t, "POST", reqs[0].Method)
	assert.Equal(t, "/api/v1/threads/T-1/workspace/restore", reqs[0].Path)
	assert.Empty(t, reqs[0].Body)

	// --json 原样输出响应
	out, err = runThreadRestore(f, "T-1", "--json")
	require.NoError(t, err)
	assert.JSONEq(t, `{"id":"`+swapTestID+`","kind":"restore","stage":"create_orb","fromOrbId":"`+swapTestFrom+
		`","targetProvider":"`+swapTestProv+`","targetType":"medium","threadIds":["T-1","T-2"],"cancellable":false,`+
		`"archiveId":"`+restoreTestArchive+`","createdAt":1,"updatedAt":1}`, out)
	assert.Len(t, f.requests(), 2)

	// 服务端拒绝：错误码原样带回
	f.json("POST /api/v1/threads/T-2/workspace/restore", http.StatusConflict, apigen.Error{Code: "no_orb", Message: "nothing to restore"})
	_, err = runThreadRestore(f, "T-2")
	var ae *apiError
	require.ErrorAs(t, err, &ae)
	assert.Equal(t, http.StatusConflict, ae.Status)
	assert.Equal(t, "no_orb", ae.Code)
	assert.Len(t, f.requests(), 3)

	// 缺参数、orb 内调用：不发请求
	_, err = runThreadRestore(f)
	require.Error(t, err)
	t.Setenv("ORYN_ORB", "1")
	t.Setenv("ORYN_API_TOKEN", "")
	_, err = runThreadRestore(f, "T-1")
	requireUsageErr(t, err)
	assert.Len(t, f.requests(), 3)
}
