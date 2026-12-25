package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 换环境后没有发过新消息，退回旧环境：omp 在两边各记过启停，长短对不上也照样能回去，之后的消息接着执行。
func TestE2EOrbRollbackRealOmp(t *testing.T) {
	r := newResendRig(t)
	sameHome(t)
	r.create()
	r.idle(r.id)
	old := r.waitThread(r.id, 10*time.Second, func(v threadView) bool { return v.OrbID != "" }).OrbID
	r.rest("POST", "/api/v1/orbs/"+old+"/swap", map[string]any{"type": "medium"}, nil, 202)
	moved := r.waitThread(r.id, 120*time.Second, func(v threadView) bool { return v.OrbID != "" && v.OrbID != old }).OrbID
	r.idle(r.id)
	time.Sleep(3 * time.Second) // 让新环境里 omp 的启动记录入库

	r.rest("POST", "/api/v1/orbs/"+moved+"/swap/rollback", nil, nil, 202)
	r.waitThread(r.id, 120*time.Second, func(v threadView) bool { return v.OrbID == old })
	r.idle(r.id)
	close(r.llm.gate("back"))
	_, ch := r.send("prompt", "rollback-back-key", "RUN-back")
	require.True(t, r.reply(ch).Success)
	r.idle(r.id)
	assert.Equal(t, 1, r.count("back"))
	files, err := filepath.Glob(filepath.Join(r.drv.HomeDir(old), ".oryn", "threads", r.id, "*.jsonl"))
	require.NoError(t, err)
	require.Len(t, files, 1, "接着用原来那份会话")
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		b, err := os.ReadFile(files[0])
		require.NoError(c, err)
		var disk []string
		for l := range strings.Lines(string(b)) {
			var e struct{ ID, Type string }
			if json.Unmarshal([]byte(l), &e) == nil && e.ID != "" && e.Type != "session" { // 会话头入库时用固定 id
				disk = append(disk, e.ID)
			}
		}
		var got []string
		rows, err := r.srv.Store.DB.QueryContext(t.Context(), `SELECT entry_id FROM entries WHERE thread_id = ? AND file = ? AND entry_id NOT LIKE '\_\_%' ESCAPE '\'`, r.id, filepath.Base(files[0]))
		require.NoError(c, err)
		defer rows.Close()
		for rows.Next() {
			var id string
			require.NoError(c, rows.Scan(&id))
			got = append(got, id)
		}
		require.NoError(c, rows.Err())
		assert.ElementsMatch(c, disk, got)
	}, 20*time.Second, 50*time.Millisecond, "转录与旧盘上的会话一致")
}
