package threads_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/threads/threadstest"
)

// diskAttachments 直接删环境家目录里的附件；down 里的环境连不上，stale 里的答应了却没有删（搬走的是删掉之前拍下的磁盘）。
type diskAttachments struct {
	threads.Attachments
	o           *threadstest.Orbs
	mu          sync.Mutex
	down, stale map[string]bool
}

func (d *diskAttachments) Revoke(_ context.Context, orbID, threadID string, ids []string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.down[orbID] {
		return errors.New("offline")
	}
	if !d.stale[orbID] {
		for _, id := range ids {
			_ = os.RemoveAll(filepath.Join(d.o.Home(orbID), ".oryn", "attachments", threadID, id))
		}
	}
	return nil
}

func (d *diskAttachments) DeleteThread(context.Context, string) error { return nil }

func (d *diskAttachments) set(m *map[string]bool, orbID string, on bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if *m == nil {
		*m = map[string]bool{}
	}
	(*m)[orbID] = on
}

// 附件是环境磁盘上的文件，换环境、换到别的 provider、换回去、闲置保存后恢复都会把它带过去：不论打码在搬之前（源环境里没删成，或者
// 删掉了、搬过去的却是更早的磁盘）还是之后，都先删掉再交给 agent 新消息；没打码的不动。同一环境里别的线程的那份也一样。
func TestWithheldCopyFollowsDisk(t *testing.T) {
	red, green, other := "att_"+strings.Repeat("0", 23)+"RED", "att_"+strings.Repeat("0", 21)+"GREEN", "att_"+strings.Repeat("0", 21)+"OTHER"
	const early, stale, after, released = "搬之前没删成", "搬过去的是更早的磁盘", "搬之后才打码", "主人又恢复了"
	for _, how := range []string{"换环境", "换到别的provider", "换环境再换回", "保存后恢复", "恢复登记之前保存的"} {
		for _, when := range []string{early, stale, after, released} {
			t.Run(how+"/"+when, func(t *testing.T) {
				w := newWSEnv(t)
				disk := &diskAttachments{o: w.o}
				w.s.SetAttachments(disk)
				a := w.newThread("")
				x := w.orbOf(a)
				b := w.newThread(x)
				w.waitIdle(b)
				path := func(orb, owner, id string) string {
					return filepath.Join(w.o.Home(orb), ".oryn", "attachments", owner, id, "f.png")
				}
				for id, owner := range map[string]string{red: a, green: a, other: b} {
					require.NoError(t, w.st.Q.InsertAttachment(w.ctx, db.InsertAttachmentParams{ID: id, ThreadID: &owner, Name: "f.png", Mime: "image/png", CreatedAt: 1}))
					require.NoError(t, w.st.Q.NoteOrbCopy(w.ctx, db.NoteOrbCopyParams{ThreadID: owner, OrbID: x, Dir: owner, Ref: id, DeliveredAt: 1}))
					wsWriteFile(t, path(x, owner, id), id)
				}
				// 这台环境是从别的线程复制来的：那份在原来线程的目录里，原线程已经删了
				const gone = "T-gone"
				_, err := w.st.DB.ExecContext(w.ctx, `INSERT INTO orb_attachment_copies (thread_id, orb_id, dir, ref, delivered_at) VALUES (?, ?, ?, ?, 1)`, a, x, gone, red)
				require.NoError(t, err)
				wsWriteFile(t, path(x, gone, red), red)
				// 归档的线程不会再拉起 agent，它的文件别的线程照样读得到
				require.NoError(t, w.s.Archive(w.ctx, b))
				redact := func() {
					for id, owner := range map[string]string{red: a, other: b} {
						_, err := w.s.SetWithheld(w.ctx, owner, threads.WithheldInput{Refs: []string{id}, Marks: []string{"m-" + id[27:]}, Device: "dev"})
						require.NoError(t, err)
					}
				}
				copies := func(orb string, state int64) (n int) {
					require.NoError(t, w.st.DB.QueryRowContext(w.ctx, `SELECT COUNT(*) FROM orb_attachment_copies WHERE orb_id = ? AND state = ? AND ref <> ?`, orb, state, green).Scan(&n))
					return n
				}
				switch when {
				case early, released:
					disk.set(&disk.down, x, true)
					redact()
				case stale:
					disk.set(&disk.stale, x, true)
					redact()
					require.Eventually(t, func() bool { return copies(x, 2) == 3 }, 10*time.Second, 5*time.Millisecond)
				}
				if when == released {
					d, err := w.s.GetComposerDraft(w.ctx, a)
					require.NoError(t, err)
					_, err = w.s.SetWithheld(w.ctx, a, threads.WithheldInput{Refs: []string{red}, Marks: []string{"m-" + red[27:]}, Release: true, SeenRev: d.Withheld.Rev, Device: "dev"})
					require.NoError(t, err)
				}
				done := func(op db.SwapOp) string {
					t.Helper()
					require.Equal(t, threads.SwapStageDone, op.Stage, "error: %v", op.Error)
					return *op.ToOrbID
				}
				var y string
				switch how {
				case "换环境":
					y = done(w.waitFinished(w.swap(x, "large").ID))
				case "换到别的provider":
					y = done(w.waitFinished(w.transfer(x).ID))
				case "换环境再换回":
					y = done(w.waitFinished(w.swap(x, "large").ID))
					w.waitIdle(a)
					disk.set(&disk.down, x, false)
					disk.set(&disk.stale, x, false)
					v, err := w.s.RollbackSwap(w.ctx, y, "owner")
					require.NoError(t, err)
					y = done(w.waitFinished(v.ID))
					require.Equal(t, x, y)
				case "保存后恢复", "恢复登记之前保存的":
					arc := w.reclaim(x)
					require.NoError(t, w.st.Q.DeleteCopiesOfDeletedOrbs(w.ctx), "每小时的清理")
					if how != "保存后恢复" {
						_, err := w.st.DB.ExecContext(w.ctx, `DELETE FROM orb_attachment_copies`)
						require.NoError(t, err)
					}
					_, err := w.s.RestoreWorkspace(w.ctx, a, "owner")
					require.NoError(t, err)
					y = done(w.restoreOp(arc, func(op db.SwapOp) bool { return op.FinishedAt != nil }))
				}
				if when == after {
					require.FileExists(t, path(y, a, red), "图随磁盘过来了")
					redact()
					want := 3
					if how == "恢复登记之前保存的" {
						want = 2
					}
					require.Eventually(t, func() bool { return copies(y, 2) == want }, 10*time.Second, 5*time.Millisecond, "没有删")
				}
				w.prompt(a, "after move")
				w.waitText(a, "after move")
				if when == released {
					assert.FileExists(t, path(y, a, red), "主人确认过可以发送")
				} else {
					assert.NoFileExists(t, path(y, a, red))
					if how != "恢复登记之前保存的" {
						assert.NoFileExists(t, path(y, gone, red))
					}
				}
				assert.NoFileExists(t, path(y, b, other), "同一环境里别的线程的那份，这个 agent 也读得到")
				assert.FileExists(t, path(y, a, green))
			})
		}
	}
}
