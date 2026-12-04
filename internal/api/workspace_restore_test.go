package api_test

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/wsarchive"
)

// M39 S8：POST /api/v1/threads/{id}/workspace/restore（restoreThreadWorkspace）的接线：202 OrbSwap（kind = restore、带
// archiveId）、已在恢复时返回同一次、线程有 orb → 409 conflict、没有可恢复的备份 → 409 no_orb；恢复中 Thread.workspace
// 为 restoring 且线程 provisioning，完成后带新 orbId、不带 workspace。状态机本身在 internal/threads 的 TestRestore* 里测。
func TestRestoreThreadWorkspaceAPI(t *testing.T) {
	e := newSwapAPIEnv(t)
	box, err := secrets.LoadOrCreate(filepath.Join(e.dir, "data"))
	require.NoError(t, err)
	wa, err := wsarchive.New(wsarchive.Config{Dir: filepath.Join(e.dir, "data", wsarchive.DirName), Box: box}, e.st, e.o)
	require.NoError(t, err)
	require.NoError(t, wa.Recover(e.ctx))
	e.svc.SetWorkspaceArchives(wa)

	a, x := e.thread("")
	code, body := e.do("POST", "/api/v1/threads/"+a+"/workspace/restore", nil)
	assert.Equal(t, 409, code, string(body))
	assert.Equal(t, "conflict", apiErrCode(t, body), "线程有 orb")

	// 没有备份、orb 已删除 → no_orb
	c, z := e.thread("")
	require.NoError(t, e.o.Delete(e.ctx, z))
	require.Eventually(t, func() bool { r, err := e.st.Q.GetThread(e.ctx, c); return err == nil && r.OrbID == nil },
		10*time.Second, 10*time.Millisecond)
	code, body = e.do("POST", "/api/v1/threads/"+c+"/workspace/restore", nil)
	assert.Equal(t, 409, code, string(body))
	assert.Equal(t, "no_orb", apiErrCode(t, body))

	// 按 S5 的删盘事务回收 x
	arc, err := wa.Begin(e.ctx, x, wsarchive.PurposeReclaim)
	require.NoError(t, err)
	_, err = wa.Write(e.ctx, arc.ID, []string{a})
	require.NoError(t, err)
	require.NoError(t, e.st.Tx(e.ctx, func(q *db.Queries) error {
		if _, err := q.MarkWorkspaceArchiveReady(e.ctx, db.MarkWorkspaceArchiveReadyParams{Now: time.Now().UnixMilli(), ID: arc.ID}); err != nil {
			return err
		}
		_, err := q.AttachArchiveToOrbThreads(e.ctx, db.AttachArchiveToOrbThreadsParams{ArchiveID: arc.ID, OrbID: x})
		return err
	}))
	require.NoError(t, e.o.Delete(e.ctx, x))
	require.Eventually(t, func() bool { r, err := e.st.Q.GetThread(e.ctx, a); return err == nil && r.OrbID == nil },
		10*time.Second, 10*time.Millisecond)
	th := e.getThread(a)
	require.NotNil(t, th.Workspace)
	assert.Equal(t, apigen.ThreadWorkspaceSaved, th.Workspace.State)

	// 受理：目标 orb 停在 requested，恢复停在 create_orb
	e.o.Hold(true)
	code, body = e.do("POST", "/api/v1/threads/"+a+"/workspace/restore", nil)
	require.Equal(t, 202, code, string(body))
	var sw apigen.OrbSwap
	require.NoError(t, json.Unmarshal(body, &sw))
	assert.Equal(t, apigen.OrbSwapKindRestore, sw.Kind)
	assert.Equal(t, x, sw.FromOrbID)
	require.NotNil(t, sw.ArchiveID)
	assert.Equal(t, arc.ID, *sw.ArchiveID)
	assert.Equal(t, []string{a}, sw.ThreadIds)
	assert.False(t, sw.Cancellable)

	code, body = e.do("POST", "/api/v1/threads/"+a+"/workspace/restore", nil)
	require.Equal(t, 202, code, string(body))
	var again apigen.OrbSwap
	require.NoError(t, json.Unmarshal(body, &again))
	assert.Equal(t, sw.ID, again.ID, "已在恢复：返回那一次")

	require.Eventually(t, func() bool {
		th := e.getThread(a)
		return th.State == apigen.ThreadStateProvisioning && th.Workspace != nil && th.Workspace.State == apigen.ThreadWorkspaceRestoring
	}, 10*time.Second, 10*time.Millisecond, "恢复中：provisioning + restoring")

	var to string
	require.Eventually(t, func() bool {
		op, err := e.st.Q.GetSwapOp(e.ctx, sw.ID)
		if err != nil || op.ToOrbID == nil {
			return false
		}
		to = *op.ToOrbID
		return true
	}, 10*time.Second, 10*time.Millisecond)
	e.o.Hold(false)
	e.o.Release(to)
	require.Eventually(t, func() bool {
		th := e.getThread(a)
		return th.OrbID != nil && *th.OrbID == to && th.Workspace == nil
	}, 15*time.Second, 10*time.Millisecond, "完成：新 orbId、没有 workspace")
}

// getThread 读 GET /api/v1/threads/{id}。
func (e *swapAPIEnv) getThread(id string) apigen.Thread {
	e.t.Helper()
	code, body := e.do("GET", "/api/v1/threads/"+id, nil)
	require.Equal(e.t, 200, code, string(body))
	var th apigen.Thread
	require.NoError(e.t, json.Unmarshal(body, &th))
	return th
}

// apiErrCode 取错误响应体的 code。
func apiErrCode(t *testing.T, body []byte) string {
	t.Helper()
	var er apigen.Error
	require.NoError(t, json.Unmarshal(body, &er))
	return er.Code
}
