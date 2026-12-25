package threads

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

const autoText = "[Oryn x] 做完了 src_1"

// srcID 是发起方那条记录的编号；它要是一条真的线程，销账借用的表有外键。
const srcID = "src_1"

// autoSender 是自己记着、会重投的发起方：没销账、也不归排队表管的才投。
type autoSender struct{ f *fixture }

func newAutoSender(f *fixture) *autoSender {
	if _, err := f.st.Q.GetThread(f.ctx, srcID); err != nil {
		require.NoError(f.t, f.st.Q.CreateThread(f.ctx, db.CreateThreadParams{Kind: "work", ID: srcID, TitleSource: "auto", State: StateIdle, SessionDir: "x", CreatedAt: 1, UpdatedAt: 1}))
	}
	f.s.SetAutoSource("test", AutoSource{Settle: func(ctx context.Context, q *db.Queries, ids []string) error {
		for _, id := range ids { // 借一张现成的键值表，和真的发起方一样写在同一个事务里
			if err := q.AddReportDrops(ctx, db.AddReportDropsParams{ReportTo: id, N: 1}); err != nil {
				return err
			}
		}
		return nil
	}, Owed: func(ctx context.Context, q *db.Queries, ids []string) (bool, error) {
		n, err := q.CountSameTextSends(ctx, db.CountSameTextSendsParams{ThreadID: srcID, Sha: "gone"}) // 记录还在不在：用例里写一行表示没了
		return n.Total == 0, err
	}})
	return &autoSender{f}
}

func loadSettled(f *fixture) (out []string) {
	f.t.Helper()
	rows, err := f.st.DB.Query(`SELECT report_to FROM report_drops`)
	require.NoError(f.t, err)
	defer rows.Close()
	for rows.Next() {
		var id string
		require.NoError(f.t, rows.Scan(&id))
		out = append(out, id)
	}
	return out
}

// send 投 src_1；不该投的返回 false。
func (a *autoSender) send(threadID, text string, acks chan error) bool {
	held, err := a.f.s.UnansweredAuto(a.f.ctx, threadID, "test")
	require.NoError(a.f.t, err)
	if held[srcID] || slices.Contains(loadSettled(a.f), srcID) {
		return false
	}
	_, err = a.f.s.Deliver(a.f.ctx, threadID, AutoMessage{Text: text, Refs: AutoRefs{Source: "test", IDs: []string{srcID}}}, func(err error) {
		if acks != nil {
			acks <- err
		}
	})
	require.NoError(a.f.t, err)
	return true
}

// forget 让发起方的记录不在了。
func forget(f *fixture) {
	f.t.Helper()
	require.NoError(f.t, f.st.Q.InsertThreadSend(f.ctx, db.InsertThreadSendParams{ThreadID: srcID, Key: "gone", State: sendDone, Attachments: "[]"}))
	_, err := f.st.DB.Exec(`UPDATE thread_sends SET sha = 'gone' WHERE thread_id = ?`, srcID)
	require.NoError(f.t, err)
}

// session 答新进程的 get_state 与 get_branch_messages，直到 done。
func session(f *fixture, th *thread, a *agentConn, file string, texts []string, done func() bool) (frames []string) {
	f.t.Helper()
	msgs := []map[string]string{}
	for _, x := range texts {
		msgs = append(msgs, map[string]string{"entryId": "x", "text": x})
	}
	list, _ := json.Marshal(map[string]any{"messages": msgs})
	require.Eventually(f.t, func() bool {
		for _, fr := range sent(a) {
			frames = append(frames, fr)
			switch typ, _, _ := frameHeader(json.RawMessage(fr)); typ {
			case "get_state":
				f.respond(th, fr, true, fmt.Sprintf(`{"sessionFile":"/s/%s","isStreaming":false,"isSettled":true}`, file))
			case "get_branch_messages":
				f.respond(th, fr, true, string(list))
			}
		}
		return done()
	}, 10*time.Second, 5*time.Millisecond)
	return frames
}

// 收下之后没读到、应答丢了、拒收、没写出：每条只有一方负责，执行至多一次，要么有卡片、要么发起方能再投。
func TestAutoRefsOneOwner(t *testing.T) {
	for name, tc := range map[string]struct {
		ack     bool     // 崩溃前 agent 应答过
		same    bool     // 控制面重启后还是同一个进程
		file    string   // 新进程打开的会话文件
		inFile  []string // 新进程列出的主人消息
		synced  bool     // 会话记录里已经有它
		card    bool
		gone    bool // 发起方的记录已经不在（登记被换掉、行被清理）
		resends bool
	}{
		"应答过没读到":       {ack: true, file: "main.jsonl", card: true},
		"应答过读到了":       {ack: true, file: "main.jsonl", inFile: []string{autoText}, synced: true},
		"应答丢了没读到":      {file: "main.jsonl", inFile: []string{"别的"}, resends: true},
		"应答丢了没读到但记录没了": {file: "main.jsonl", gone: true, card: true},
		"应答丢了读到了":      {file: "main.jsonl", inFile: []string{autoText}, synced: true},
		"应答丢了读到了但没同步":  {file: "main.jsonl", inFile: []string{autoText}, card: true},
		"应答丢了只有相近的":    {file: "main.jsonl", inFile: []string{autoText + " 改过"}, card: true},
		"应答丢了换了会话":     {file: "other.jsonl", card: true},
		"应答丢了同一进程":     {same: true},
	} {
		t.Run(name, func(t *testing.T) {
			bothRestarts(t, func(t *testing.T, kill bool) {
				f, th := startingThread(t)
				src := newAutoSender(f)
				a := onProc(th, "bootA.1", f.s)
				f.userEntry(th.id, "e0", "开头")
				_, err := f.st.DB.Exec(`UPDATE entries SET file = 'main.jsonl' WHERE thread_id = ?`, th.id)
				require.NoError(t, err)
				th.mu.Lock()
				th.lastSeq = 1
				th.mu.Unlock()
				acks := make(chan error, 4)
				require.True(t, src.send(th.id, autoText, acks))
				frames := sent(a)
				require.Equal(t, 1, countText(frames, autoText))
				assert.NotContains(t, strings.Join(frames, ""), orynAutoKey, "发起方的记录不交给 agent")
				assert.False(t, src.send(th.id, autoText, nil), "写出之后由排队表负责")
				if tc.ack {
					for _, fr := range frames {
						if countText([]string{fr}, autoText) == 1 {
							f.respond(th, fr, true, `{"agentInvoked":true}`)
						}
					}
					require.NoError(t, <-acks)
					assert.Equal(t, []string{srcID}, loadSettled(f))
				}
				if tc.gone {
					forget(f)
				}
				if tc.synced {
					f.userEntry(th.id, "e1", autoText)
				}
				proc := "bootA.2"
				if tc.same {
					proc = "bootA.1"
				}
				g, a2, _, notices := again(t, f, th.id, proc, kill)
				src = newAutoSender(g)
				th2, err := g.s.get(g.ctx, th.id)
				require.NoError(t, err)
				ran := 0
				frames = session(g, th2, a2, tc.file, tc.inFile, func() bool {
					if tc.same && ran == 0 {
						return true
					}
					held, err := g.s.UnansweredAuto(g.ctx, th.id, "test")
					return err == nil && len(held) == 0
				})
				ran = countText(frames, autoText)
				if tc.same {
					require.Equal(t, 1, ran, "用同一个编号再写一次，由 Core 去重")
					for _, fr := range frames {
						if countText([]string{fr}, autoText) == 1 {
							g.respond(th2, fr, true, `{"agentInvoked":true}`)
						}
					}
				} else {
					assert.Zero(t, ran)
				}
				assert.Equal(t, tc.resends, src.send(th.id, autoText, nil), "发起方能不能再投")
				if tc.card {
					g.waitCopies(th.id, autoText)
					require.Eventually(t, func() bool { return notices.has("自动发来") }, 10*time.Second, 5*time.Millisecond)
				} else {
					time.Sleep(30 * time.Millisecond)
					assert.Empty(t, g.copies(th.id))
				}
				if !tc.resends {
					assert.Equal(t, []string{srcID}, slices.Compact(loadSettled(g)))
				}
			})
		})
	}
}

// 没写出就重启的由发起方再投，排队表不再送；agent 拒收的交还给发起方。
func TestAutoRefsHandedBack(t *testing.T) {
	for name, gone := range map[string]bool{"记录还在": false, "记录没了": true} {
		t.Run(name, func(t *testing.T) {
			bothRestarts(t, func(t *testing.T, kill bool) { autoRefused(t, kill, gone) })
		})
	}
}

func autoRefused(t *testing.T, kill, gone bool) {
	f, th := startingThread(t)
	require.True(t, newAutoSender(f).send(th.id, autoText, nil))
	g, a, _, _ := again(t, f, th.id, "bootA.1", kill)
	assert.Zero(t, countText(sent(a), autoText))
	src := newAutoSender(g)
	acks := make(chan error, 4)
	require.True(t, src.send(th.id, autoText, acks))
	th2, err := g.s.get(g.ctx, th.id)
	require.NoError(t, err)
	frames := sent(a)
	require.Equal(t, 1, countText(frames, autoText))
	if gone {
		forget(g)
	}
	for _, fr := range frames {
		if countText([]string{fr}, autoText) == 1 {
			g.s.onFrame(g.ctx, th2, th2.orbID, fmt.Appendf(nil, `{"type":"response","id":%q,"command":"prompt","success":false,"error":"no"}`, idOf(t, fr)))
		}
	}
	if gone { // 没有人会再投：留给主人
		require.Error(t, <-acks)
		g.waitCopies(th.id, autoText)
		return
	}
	require.Error(t, <-acks)
	assert.Empty(t, loadSettled(g))
	assert.Empty(t, g.copies(th.id))
	assert.True(t, src.send(th.id, autoText, nil))
}

// 主人发过一字不差的话、会话里只有一份：分不清读到的是哪条，自动的按没有确认。
func TestAutoRefsSameText(t *testing.T) {
	f, th := startingThread(t)
	src := newAutoSender(f)
	a := onProc(th, "bootA.1", f.s)
	f.sendKeyed(th.id, "web-key-1", promptText(autoText), noReply)
	require.True(t, src.send(th.id, autoText, nil))
	for _, fr := range sent(a) {
		if countText([]string{fr}, autoText) == 1 {
			f.respond(th, fr, true, `{"agentInvoked":true}`)
		}
	}
	f.userEntry(th.id, "e1", autoText)
	g, _, _, _ := again(t, f, th.id, "bootA.2", true)
	require.Eventually(t, func() bool { return g.openSends(th.id) == 0 }, 10*time.Second, 5*time.Millisecond)
	d, err := g.s.GetComposerDraft(g.ctx, th.id)
	require.NoError(t, err)
	assert.True(t, slices.ContainsFunc(d.Conflicts, func(c ComposerConflict) bool { return c.Auto() }))
}
