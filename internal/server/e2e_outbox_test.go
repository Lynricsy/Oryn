package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 消息叫醒停着的 orb、还没写给 agent 时控制面重启：没有人再打开页面，启动后自己接着唤醒并送达，恰好一次（真实控制面 + orbd + fakeomp）。
func TestE2EOutboxResumesOnStart(t *testing.T) {
	s, _ := newM9Stack(t)
	th := s.newThread(map[string]any{"prompt": "hello"})
	orb := s.idle(th.ID).OrbID
	s.rest("POST", "/api/v1/orbs/"+orb+"/pause", map[string]string{"mode": "stop"}, nil, 202)
	s.waitOrbState(orb, "stopped", 60*time.Second)
	require.NoError(t, s.srv.Threads.CommandKeyed(context.Background(), th.ID, "outbox-e2e-1", json.RawMessage(`{"type":"prompt","message":"after the restart"}`), nil))
	s.restartWith(func() { // 唤醒还没来得及登记
		conn, err := sql.Open("sqlite", filepath.Join(s.cfg.DataDir, store.FileName))
		require.NoError(t, err)
		defer conn.Close()
		_, err = conn.Exec("DELETE FROM jobs WHERE orb_id = ? AND state IN ('queued', 'claimed'); UPDATE orbs SET state = 'stopped' WHERE id = ?", orb, orb)
		require.NoError(t, err)
	})
	count := func() (n int) {
		rows, err := s.srv.Store.Q.ListEntriesAfter(context.Background(), db.ListEntriesAfterParams{ThreadID: th.ID, Limit: 1000})
		require.NoError(t, err)
		for _, e := range rows {
			if strings.Contains(string(e.Payload), `"role":"user"`) && strings.Contains(string(e.Payload), "after the restart") {
				n++
			}
		}
		return n
	}
	require.Eventually(t, func() bool { return count() == 1 }, 90*time.Second, 50*time.Millisecond)
	s.idle(th.ID)
	assert.Equal(t, 1, count())
}
