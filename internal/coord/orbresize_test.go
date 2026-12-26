package coord

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// orb.resize 只登记申请：没有主人答复的全自动线程、不可信线程不能申请；调用方必须在发起 link 的 orb 上。
func TestOnOrbResize(t *testing.T) {
	e := newEnv(t, true)
	_, err := e.st.DB.ExecContext(e.ctx, `UPDATE providers SET orb_types = '[{"name":"small","cpus":2,"memoryMB":4096},{"name":"large","cpus":8,"memoryMB":16384}]'`)
	require.NoError(t, err)
	x := e.newOrb()
	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE orbs SET type = 'small', state = 'ready' WHERE id = ?`, x)
	require.NoError(t, err)
	th := e.threadOn(x, "", "", "")
	call := func(orb, typ string) (any, error) {
		p := apigen.LinkCtlOrbResizeParams{ThreadID: th.ID}
		if typ != "" {
			p.Type, p.Reason = &typ, new("编译内存不够")
		}
		return e.c.onOrbResize(e.ctx, orb, raw(p))
	}

	out, err := call(x, "")
	require.NoError(t, err)
	res := out.(apigen.LinkCtlOrbResizeResult)
	assert.Equal(t, "small", res.Current)
	assert.Len(t, res.Types, 2)
	assert.Nil(t, res.Resize, "只列配置，不提交申请")
	require.NotNil(t, res.Larger)
	assert.Equal(t, "large", res.Larger.Name)
	canRequest := func() bool {
		out, err := call(x, "")
		require.NoError(t, err)
		return *out.(apigen.LinkCtlOrbResizeResult).CanRequest
	}
	assert.True(t, canRequest(), "普通工作线程能申请")
	assert.Empty(t, e.actions())

	_, err = call(e.newOrb(), "large")
	assert.Equal(t, CodeForbidden, ctlCode(t, err), "调用方不在这台 orb 上")

	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE threads SET untrusted = 1 WHERE id = ?`, th.ID)
	require.NoError(t, err)
	_, err = call(x, "large")
	assert.Equal(t, CodeForbidden, ctlCode(t, err), "不可信线程")
	assert.False(t, canRequest(), "不可信线程")
	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE threads SET untrusted = 0 WHERE id = ?`, th.ID)
	require.NoError(t, err)
	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE orbs SET automation = 1 WHERE id = ?`, x)
	require.NoError(t, err)
	assert.False(t, canRequest(), "全自动线程")
	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE orbs SET automation = 0 WHERE id = ?`, x)
	require.NoError(t, err)

	out, err = call(x, "large")
	require.NoError(t, err)
	r := out.(apigen.LinkCtlOrbResizeResult).Resize
	require.NotNil(t, r)
	assert.Equal(t, apigen.OrbResizePending, r.State)
	assert.Equal(t, th.ID, r.ThreadID)
	assert.False(t, canRequest(), "已有一条未处理的申请")
	_, err = call(x, "large")
	assert.Equal(t, threads.CodeResizePending, ctlCode(t, err))
	_, err = call(x, "large")
	assert.Equal(t, threads.CodeResizePending, ctlCode(t, err))
	_, err = call(x, "large")
	assert.Equal(t, CodeRateLimited, ctlCode(t, err), "每小时 3 条")
}
