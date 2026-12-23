package orbdrt

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 刚连上、还没收到 setup.run / resume.run 的 orb（保存工作区时唤醒的就停在这里）不起显示栈与 dockerd；deferResume 的
// setup.run（等着导入工作区的 orb）只起 dockerd（setup 脚本要用），显示栈等 resume.run。
func TestQuietUntilConfigured(t *testing.T) {
	fd := newFakeDocker(t)
	cp := newFakeCP(t)
	rt := startQuiet(t, cp, func(c *Config) { c.NestedDocker = true })
	helloFeatures(t, cp)
	time.Sleep(200 * time.Millisecond)
	assert.Zero(t, fd.starts(), "没有起 dockerd")
	opened := func(l *latch) bool { l.mu.Lock(); defer l.mu.Unlock(); return l.on }
	assert.False(t, opened(&rt.desktopOn))

	var res apigen.LinkCtlSetupRunResult
	require.NoError(t, cp.call(t, "setup.run", apigen.LinkCtlSetupRunParams{DeferResume: new(true)}, &res))
	require.Eventually(t, func() bool { return fd.starts() == 1 }, 10*time.Second, 10*time.Millisecond)
	assert.False(t, opened(&rt.desktopOn), "显示栈等 resume")
	require.NoError(t, cp.call(t, "resume.run", apigen.LinkCtlSetupRunParams{}, &res))
	assert.True(t, opened(&rt.desktopOn))
}
