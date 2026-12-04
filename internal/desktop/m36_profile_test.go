package desktop

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// M36 S2：保存时随导出头 X-Oryn-Profile-Sites 带回的站点数。
func TestCheckinSiteCount(t *testing.T) {
	e := newEnv(t)
	p := e.profile("work")
	a := e.orb("A")
	e.bind(a, p, "")
	e.svc.BeforeReady(e.ctx, a)
	o := e.fo.orbd(a)
	save := func(content, sites string) {
		t.Helper()
		e.dirty(a, content)
		o.mu.Lock()
		o.exportSites = sites
		o.mu.Unlock()
		e.svc.BeforeShutdown(e.ctx, a)
	}
	sites := func() *int64 { return e.get(p).SiteCount }

	save("v1", "")
	assert.EqualValues(t, 1, e.get(p).Revision)
	assert.Nil(t, sites(), "orbd 没给计数：未知")

	save("v2", "5")
	assert.EqualValues(t, 2, e.get(p).Revision)
	require.NotNil(t, sites())
	assert.EqualValues(t, 5, *sites(), "随新修订写入")

	save("v3", "")
	assert.EqualValues(t, 3, e.get(p).Revision)
	assert.EqualValues(t, 5, *sites(), "没有响应头：保留旧值")

	save("v3", "7")
	assert.EqualValues(t, 3, e.get(p).Revision, "内容不变：不产生新修订")
	assert.EqualValues(t, 7, *sites(), "内容不变但计数变了：只更新计数")

	for _, bad := range []string{"-1", "abc", "1.5"} {
		save("v3", bad)
		assert.EqualValues(t, 7, *sites(), "非法值 %q 视为未知", bad)
	}

	// 导出读完之后、写库之前租约换了代数：计数按同样的围栏条件被挡下
	e.svc.beforeSave = func(string) {
		_, err := e.st.DB.ExecContext(e.ctx, `UPDATE browser_profiles SET fence = fence + 1 WHERE id = ?`, p)
		require.NoError(t, err)
	}
	save("v3", "9")
	e.svc.beforeSave = nil
	assert.EqualValues(t, 7, *sites(), "围栏不符：不写")
}

func TestProfileUpdate(t *testing.T) {
	e := newEnv(t)
	var de *Error
	_, err := e.svc.Create(e.ctx, apigen.BrowserProfileCreate{Name: "bad", AvatarColor: new(apigen.BrowserProfileAvatarColor("black"))})
	require.ErrorAs(t, err, &de)
	assert.Equal(t, "invalid_request", de.Code)

	p, err := e.svc.Create(e.ctx, apigen.BrowserProfileCreate{Name: "work", AvatarColor: new(apigen.BrowserProfileAvatarColorTeal)})
	require.NoError(t, err)
	require.NotNil(t, p.AvatarColor)
	assert.Equal(t, apigen.BrowserProfileAvatarColorTeal, *p.AvatarColor)
	assert.False(t, p.AgentSelectable, "默认不允许 agent 选用")
	assert.Nil(t, p.SiteCount)

	_, err = e.svc.Update(e.ctx, p.ID, apigen.BrowserProfilePatch{})
	require.ErrorAs(t, err, &de)
	assert.Equal(t, "invalid_request", de.Code, "空补丁")
	_, err = e.svc.Update(e.ctx, p.ID, apigen.BrowserProfilePatch{AvatarColor: new("magenta")})
	require.ErrorAs(t, err, &de)
	assert.Equal(t, "invalid_request", de.Code, "颜色不在 8 色之内")

	got, err := e.svc.Update(e.ctx, p.ID, apigen.BrowserProfilePatch{AgentSelectable: new(true)})
	require.NoError(t, err)
	assert.True(t, got.AgentSelectable)
	assert.Equal(t, "work", got.Name, "没出现的字段不变")
	assert.Equal(t, apigen.BrowserProfileAvatarColorTeal, *got.AvatarColor)

	got, err = e.svc.Update(e.ctx, p.ID, apigen.BrowserProfilePatch{AvatarColor: new(""), Name: new("个人")})
	require.NoError(t, err)
	assert.Nil(t, got.AvatarColor, "空串改回自动")
	assert.Equal(t, "个人", got.Name)
	assert.True(t, got.AgentSelectable)

	got, err = e.svc.Update(e.ctx, p.ID, apigen.BrowserProfilePatch{AgentSelectable: new(false), AvatarColor: new("pink")})
	require.NoError(t, err)
	assert.False(t, got.AgentSelectable)
	assert.Equal(t, apigen.BrowserProfileAvatarColorPink, *got.AvatarColor)

	list, err := e.svc.List(e.ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, got, list[0], "列表与单个视图一致")
}
