package orbs

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 桌面 App 托管的设备 runner：同一设备反复 ensure 得到同一台 runner、每次换发令牌；删除后再 ensure 新建一台。
func TestEnsureDeviceRunner(t *testing.T) {
	h := newHarnessRun(t, newFakeDriver(), fakeSetup{}, nil, false)
	captureTimers(h.svc)
	ctx := context.Background()
	const dev = "dev_01JZDEVICE0000000000000000"

	r1, tok1, err := h.svc.EnsureDeviceRunner(ctx, dev, "Lynricsy 的 MacBook Pro")
	require.NoError(t, err)
	assert.Equal(t, "lynricsy-macbook-pro", r1.Name)
	require.NotNil(t, r1.DeviceID)
	assert.Equal(t, dev, *r1.DeviceID)
	code, _ := whoami(t, h.svc, tok1)
	assert.Equal(t, http.StatusOK, code)

	// 旧令牌在线时换发：旧 link 被踢下线，旧令牌立即失效
	fr := &fakeRunner{url: h.srv.URL, token: tok1}
	fr.connect(t)
	h.waitState(r1.OrbID, StateReady, 5*time.Second)
	r2, tok2, err := h.svc.EnsureDeviceRunner(ctx, dev, "Lynricsy 的 MacBook Pro")
	require.NoError(t, err)
	assert.Equal(t, r1.ID, r2.ID)
	assert.Equal(t, r1.OrbID, r2.OrbID)
	require.NotNil(t, r2.DeviceID)
	assert.Equal(t, dev, *r2.DeviceID)
	assert.NotEqual(t, tok1, tok2)
	code, _ = whoami(t, h.svc, tok1)
	assert.Equal(t, http.StatusUnauthorized, code)
	code, who := whoami(t, h.svc, tok2)
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, r1.OrbID, who.OrbID)
	require.Eventually(t, func() bool { return !h.svc.Connected(r1.OrbID) }, 5*time.Second, 10*time.Millisecond, "旧 link 没有被踢下线")

	// 列表里带 deviceId；手动建的 runner 不带
	_, _, err = h.svc.CreateRunner(ctx, "manual")
	require.NoError(t, err)
	list, err := h.svc.ListRunners(ctx)
	require.NoError(t, err)
	byName := map[string]apigen.Runner{}
	for _, r := range list {
		byName[r.Name] = r
	}
	require.NotNil(t, byName["lynricsy-macbook-pro"].DeviceID)
	assert.Nil(t, byName["manual"].DeviceID)

	// 删除（名字仍被停用的 provider 占着）后再 ensure：新建一台，名字加后缀
	require.NoError(t, h.svc.DeleteRunner(ctx, r1.ID))
	r3, tok3, err := h.svc.EnsureDeviceRunner(ctx, dev, "Lynricsy 的 MacBook Pro")
	require.NoError(t, err)
	assert.NotEqual(t, r1.ID, r3.ID)
	assert.Equal(t, "lynricsy-macbook-pro-2", r3.Name)
	code, _ = whoami(t, h.svc, tok3)
	assert.Equal(t, http.StatusOK, code)

	// 另一台设备同名：各自一台
	r4, _, err := h.svc.EnsureDeviceRunner(ctx, "dev_01JZDEVICE0000000000000001", "Lynricsy 的 MacBook Pro")
	require.NoError(t, err)
	assert.Equal(t, "lynricsy-macbook-pro-3", r4.Name)
}

func TestDeleteDeviceRunner(t *testing.T) {
	h := newHarnessRun(t, newFakeDriver(), fakeSetup{}, nil, false)
	ctx := context.Background()
	const dev = "dev_01JZDEVICE0000000000000000"

	// 没有绑定的 runner：无事
	require.NoError(t, h.svc.DeleteDeviceRunner(ctx, dev))

	r, tok, err := h.svc.EnsureDeviceRunner(ctx, dev, "work")
	require.NoError(t, err)
	other, _, err := h.svc.EnsureDeviceRunner(ctx, "dev_01JZDEVICE0000000000000001", "home")
	require.NoError(t, err)
	require.NoError(t, h.svc.DeleteDeviceRunner(ctx, dev))
	code, _ := whoami(t, h.svc, tok)
	assert.Equal(t, http.StatusUnauthorized, code)
	list, err := h.svc.ListRunners(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, other.ID, list[0].ID)
	_, err = h.svc.RunnerOrb(ctx, r.ID)
	require.ErrorIs(t, err, ErrNotFound)

	// 再删一次：已经没有在用的，仍无事
	require.NoError(t, h.svc.DeleteDeviceRunner(ctx, dev))
}

func TestDeviceRunnerName(t *testing.T) {
	for in, want := range map[string]string{
		"Lynricsy 的 MacBook Pro": "lynricsy-macbook-pro",
		"--__Work_PC__--":        "work_pc",
		"李的电脑":                   "desktop",
		"":                       "desktop",
		"a  --  b":               "a-b",
		strings.Repeat("x", 100): strings.Repeat("x", 48),
	} {
		assert.Equal(t, want, deviceRunnerName(in), in)
	}
}
