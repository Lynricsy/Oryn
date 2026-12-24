package threads

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

func (f *fixture) loseOrb(orbID string) {
	f.t.Helper()
	_, err := f.st.DB.ExecContext(f.ctx, `UPDATE orbs SET lost_at = 1, lost_reason = 'missing: gone' WHERE id = ?`, orbID)
	require.NoError(f.t, err)
	f.setOrbState(orbID, "failed")
}

// 环境丢失时排着的消息：反复重启、过了多久都不退回；机器找回来后只送一次。自动投递当场被拒，发起方马上知道原因。
func TestLostOrbKeepsMessages(t *testing.T) {
	f, th := startingThread(t)
	f.sendKeyed(th.id, "lost-key-1", promptText("等环境回来"), noReply)
	f.loseOrb(th.orbID)
	_, err := f.st.DB.ExecContext(f.ctx, `UPDATE thread_sends SET created_at = 1, resumes = 100`)
	require.NoError(t, err)
	for range 2 {
		f.s.Close()
		f = f.restart()
		asked := make(chan string, 1)
		f.orbs.mu.Lock()
		f.orbs.beforeWakeIf = func(id string) { asked <- id }
		f.orbs.mu.Unlock()
		f.s.ResumeSends()
		select {
		case <-asked: // 核对过一遍、试着叫醒了
		case <-time.After(10 * time.Second):
			t.Fatal("没有核对")
		}
		assert.Empty(t, f.copies(th.id), "没有退回输入框")
	}
	_, err = f.s.Deliver(f.ctx, th.id, AutoMessage{Text: "定时"}, nil)
	var e *Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, CodeOrbLost, e.Code)

	_, err = f.st.DB.ExecContext(f.ctx, `UPDATE orbs SET lost_at = NULL, lost_reason = NULL WHERE id = ?`, th.orbID)
	require.NoError(t, err)
	f.setOrbState(th.orbID, "ready")
	th2, err := f.s.get(f.ctx, th.id)
	require.NoError(t, err)
	a := onProc(th2, "bootA.1", f.s)
	require.Eventually(t, func() bool { return countText(sent(a), "等环境回来") == 1 }, 10*time.Second, 5*time.Millisecond)
	assert.Empty(t, f.copies(th.id))
}

// 机器丢失的原因有自己的归类，页面据此给出处理办法而不是显示原文。
func TestClassifyMachineLost(t *testing.T) {
	cause, _ := classifyFailure(apigen.OrbFailed, "orb_lost: missing: No such container: orb-1")
	assert.Equal(t, apigen.MachineLost, cause)
}
