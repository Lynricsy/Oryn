package threads

import (
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// orbDisk 扮演环境的磁盘：down 时删除请求送不到。
type orbDisk struct {
	mu    sync.Mutex
	down  bool
	files map[string]bool
	asked int
}

func (d *orbDisk) revoke(_, _ string, ids []string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.asked++
	if d.down {
		return errors.New("link lost")
	}
	for _, id := range ids {
		delete(d.files, id)
	}
	return nil
}

func (d *orbDisk) set(down bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.down = down
}

func (d *orbDisk) has(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.files[id]
}

func (q queueScene) leftCopies() []string {
	q.t.Helper()
	list, err := listRecalls(q.ctx, q.st.Q, q.th.id)
	require.NoError(q.t, err)
	for _, r := range list {
		if r.Status == apigen.RecallStatusCopy {
			return r.Images
		}
	}
	return nil
}

// steered 发出一条带图的插话，图已经投递到环境里；之后删除请求送不到。
func steered(t *testing.T) (queueScene, *orbDisk) {
	t.Helper()
	q := newQueueScene(t)
	disk := &orbDisk{down: true, files: map[string]bool{attShot: true, attCat: true}}
	q.s.attach.(*stubAttachments).revoke = disk.revoke
	b, _ := json.Marshal(map[string]any{"type": "steer_subagent", "subagentId": "Scout", "message": "look", "orynAttachments": []string{attShot, attCat}})
	require.NoError(t, q.s.Command(q.ctx, q.th.id, b, func(b json.RawMessage) { q.replies <- b }))
	q.answer(q.recv(), nil)
	<-q.replies
	return q, disk
}

// redactRead 打码，Core 答复那条插话已经被读走。
func (q queueScene) redactRead() {
	q.t.Helper()
	q.redact()
	m := q.recv()
	require.Equal(q.t, "subagent_queue_remove", m.Type)
	q.answer(m, map[string]any{"status": "taken"})
}

// answerAll 扮演 Core，直到收到 until 为止；返回收到它时没遮的副本还在不在。
func (q queueScene) answerAll(until string, disk *orbDisk) (onDisk bool) {
	for {
		m := q.recv()
		if m.Type == until {
			return disk.has(attShot)
		}
		switch m.Type {
		case "get_queue":
			q.answer(m, map[string]any{"steering": []any{}, "followUp": []any{}})
		case "subagent_queue_remove":
			q.answer(m, map[string]any{"status": "taken"})
		}
	}
}

// 打码时环境断着，删除请求没送到：页面写明副本还在；重连后先删掉、再放行新的命令；没打码的图不动。
func TestCopyDeletedBeforeAnythingNewAfterReconnect(t *testing.T) {
	for _, restarted := range []bool{false, true} {
		t.Run(map[bool]string{false: "断线", true: "控制面也重启"}[restarted], func(t *testing.T) {
			q, disk := steered(t)
			q.redactRead()
			require.Eventually(t, func() bool { return len(q.leftCopies()) == 1 }, 10*time.Second, 5*time.Millisecond, "副本没删掉，要告诉主人")
			assert.Equal(t, []string{"shot.png"}, q.leftCopies())
			if restarted {
				f := *q.fixture
				q.s.Close()
				f.s = New(q.s.cfg, q.st, q.orbs)
				t.Cleanup(f.s.Close)
				f.s.SetSink(f.sink)
				f.s.recallWait = 0
				f.s.SetAttachments(q.s.attach)
				th, err := f.s.get(f.ctx, q.th.id)
				require.NoError(t, err)
				q = queueScene{&f, th, q.a, q.replies}
			}
			q = q.reconnect(func() {
				disk.set(false)
				require.NoError(t, q.s.Command(q.ctx, q.th.id, json.RawMessage(`{"type":"abort_retry"}`), nil))
			})
			assert.False(t, q.answerAll("abort_retry", disk), "放行新内容时，没遮的副本还在磁盘上")
			assert.True(t, disk.has(attCat))
			assert.Empty(t, q.leftCopies())
		})
	}
}

// 连上之后头几次仍然失败：等到删成才放行。
func TestCopyDeleteRetriedWhileReady(t *testing.T) {
	q, disk := steered(t)
	q.redactRead()
	require.Eventually(t, func() bool { return len(q.leftCopies()) == 1 }, 10*time.Second, 5*time.Millisecond)
	q = q.reconnect(func() {
		require.NoError(t, q.s.Command(q.ctx, q.th.id, json.RawMessage(`{"type":"abort_retry"}`), nil))
	})
	disk.mu.Lock()
	seen := disk.asked
	disk.mu.Unlock()
	go func() {
		for {
			disk.mu.Lock()
			if disk.asked >= seen+3 {
				disk.down = false
				disk.mu.Unlock()
				return
			}
			disk.mu.Unlock()
			time.Sleep(5 * time.Millisecond)
		}
	}()
	assert.False(t, q.answerAll("abort_retry", disk))
	assert.Empty(t, q.leftCopies())
}

// 环境已经删除：正常结束，不再请求。主人确认可以发送之后，重新投递的那份不能被之前没做完的删除带走。
func TestCopyNoLongerNeedsDeleting(t *testing.T) {
	for _, why := range []string{"环境已删除", "主人确认发送"} {
		t.Run(why, func(t *testing.T) {
			q, disk := steered(t)
			q.redact()
			require.Eventually(t, func() bool { return len(q.leftCopies()) == 1 }, 10*time.Second, 5*time.Millisecond)
			if why == "环境已删除" {
				q.setOrbState(q.th.orbID, orbStateDeleted)
				q.s.applyOrbState(q.th.orbID, orbStateDeleted, 1<<40, false)
			} else {
				q.exec(`UPDATE withheld_attachments SET released = 1`)
			}
			disk.set(false)
			disk.mu.Lock()
			seen := disk.asked
			disk.mu.Unlock()
			assert.False(t, q.s.clearCopies(q.ctx, q.th))
			disk.mu.Lock()
			assert.Equal(t, seen, disk.asked, "不该再发删除请求")
			disk.mu.Unlock()
			assert.True(t, disk.has(attShot))
			assert.Zero(t, q.count(`SELECT COUNT(*) FROM orb_withheld_copies`))
		})
	}
}

// 共享文件在别的对话里只随插话发给了子 agent：打码时那个对话也要重新判定。
func TestSharedFileSteeredElsewhereIsRechecked(t *testing.T) {
	f := newFixture(t, Config{})
	a, b := f.scene(), f.scene()
	a.copyOf(libID("s"), attID("x"))
	f.exec(`INSERT INTO subagent_steers (key, thread_id, subagent_id, message, images, refs, created_at) VALUES ('k1', ?, 'Scout', 'look', 1, json_array(?), 1)`, b.scope, libID("s"))
	using, err := f.st.Q.ListThreadsSentRef(f.ctx, libID("s"))
	require.NoError(t, err)
	assert.Equal(t, []string{b.scope}, using)
	f.exec(`UPDATE subagent_steers SET outcome = 'taken'`)
	using, err = f.st.Q.ListThreadsSentRef(f.ctx, libID("s"))
	require.NoError(t, err)
	assert.Empty(t, using)
}
