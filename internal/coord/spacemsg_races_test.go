package coord

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// duringRead 在发送方核对过收件方、正取脱敏用的密钥时执行一次。
type duringRead struct{ do *func() }

func (d duringRead) ThreadSecretsStrict(context.Context, string) ([]secrets.ChatValue, error) {
	if fn := *d.do; fn != nil {
		*d.do = nil
		fn()
	}
	return nil, nil
}

func (duringRead) NamedStrict(context.Context) ([]secrets.ChatValue, error) { return nil, nil }

func (p *spacePeers) archiveB() {
	p.t.Helper()
	_, err := p.c.UpdateSpace(p.ctx, p.b.ID, apigen.SpacePatch{Archived: new(true)})
	require.NoError(p.t, err)
}

func (p *spacePeers) rows(where string) (n int) {
	p.t.Helper()
	require.NoError(p.t, p.st.DB.QueryRowContext(p.ctx, `SELECT COUNT(*) FROM space_messages WHERE `+where).Scan(&n))
	return n
}

// busy 让 conv 有还没处理完的消息；返回的函数让它静止。
func (p *spacePeers) busy(conv apigen.Thread) func() {
	p.t.Helper()
	undo, err := p.th.Deliver(p.ctx, conv.ID, threads.AutoMessage{Text: "owner's turn"}, nil)
	require.NoError(p.t, err)
	return func() { require.True(p.t, undo()) }
}

// 对方在核对之后、写入之前被归档或删除：明确报错，什么也不留下；请求也不算答过。
func TestSpaceGoneWhileSending(t *testing.T) {
	for _, del := range []bool{false, true} {
		p := newSpacePeers(t)
		var gone func()
		p.c.SetReadSecrets(duringRead{&gone}, nil)
		id := p.send(p.chatB, `{"space":"A","message":"ready?","needsReply":true}`)["messageId"].(string)
		p.notices(1)
		code := codeArchived
		gone = p.archiveB
		if del {
			code = CodeSpaceNotFound
			gone = func() { require.NoError(t, p.c.DeleteSpace(p.ctx, p.b.ID)) }
		}
		r := p.call(p.chatA, ToolSendMessage, `{"replyTo":"`+id+`","message":"yes"}`, true)
		require.True(t, r.IsError, r.Text)
		assert.True(t, strings.HasPrefix(r.Text, code+":"), r.Text)
		assert.Zero(t, p.rows(`to_thread = '`+p.chatB.ID+`' OR answered_at IS NOT NULL`))
	}
}

// 几个对话同时在发、对方同时被归档：每条要么报错，要么受理并且发件方知道它的下落，没有悄悄丢掉的。
func TestSpaceArchiveAgainstSenders(t *testing.T) {
	p := newSpacePeers(t)
	var wg sync.WaitGroup
	accepted, first := make(chan string, 40), make(chan struct{})
	var once sync.Once
	for i := range 40 {
		wg.Go(func() {
			r := p.call(p.chatA, ToolSendMessage, fmt.Sprintf(`{"space":"B","message":"m%d","needsReply":%t}`, i, i%2 == 0), true)
			if !r.IsError {
				accepted <- r.Details.(map[string]any)["messageId"].(string)
				once.Do(func() { close(first) })
			} else {
				assert.True(t, strings.HasPrefix(r.Text, codeArchived+":"), r.Text)
			}
		})
		if i == 20 {
			wg.Go(func() { <-first; p.archiveB() }) // 至少受理过一条才归档，否则可能全部被拒、什么也没测到
		}
	}
	wg.Wait()
	close(accepted)
	require.NotEmpty(t, accepted)
	told := strings.Join(p.notices(1), "")
	for id := range accepted {
		assert.Contains(t, told, id)
	}
	p.mu.Lock()
	assert.LessOrEqual(t, len(p.got[p.chatB.ID]), 1, "归档之前最多投出一条")
	p.mu.Unlock()
	assert.Zero(t, p.rows(`to_thread = '`+p.chatB.ID+`' AND settled_at IS NULL`))
}

// 正要投出时对方被归档：读出待投清单之后才归档的不再投；已经交过去、对方却可能没读到的，告诉发件方。
func TestSpaceArchivedDuringHandover(t *testing.T) {
	p := newSpacePeers(t)
	p.request("one")
	stale := p.send(p.chatA, `{"space":"B","message":"two"}`)["messageId"].(string)
	m, err := p.st.Q.GetSpaceMessage(p.ctx, stale)
	require.NoError(t, err)
	p.archiveB()
	require.NoError(t, p.c.deliverSpaceMessage(p.ctx, m))
	p.texts(p.chatB, 0)

	p = newSpacePeers(t)
	p.c.repMu.Lock()
	p.c.autoDeliver = func(ctx context.Context, conv string, m threads.AutoMessage, ack func(error)) (func() bool, error) {
		if conv != p.chatB.ID {
			return p.deliver(ctx, conv, m, ack)
		}
		p.archiveB()
		return nil, errf(codeArchived, "thread is archived")
	}
	p.c.repMu.Unlock()
	id := p.send(p.chatA, `{"space":"B","message":"three"}`)["messageId"].(string)
	got := p.notices(1)[0]
	assert.Contains(t, got, "): archived.")
	assert.Contains(t, got, "may not have read them: "+id+".")
}

// 已受理的答复不随发件方删除：对方在忙时留着，之后照常送到；删掉的 Space 发出的请求没有人收答复，不再投。
func TestSpaceReplyOutlivesSender(t *testing.T) {
	p := newSpacePeers(t)
	id, _ := p.request("ready?")
	p.ended(id, spaceTurnDone)
	p.notices(1)
	undo := p.busy(p.chatA)
	p.send(p.chatB, `{"replyTo":"`+id+`","message":"THE-ANSWER"}`)
	p.send(p.chatB, `{"space":"A","message":"and you?","needsReply":true}`)
	p.send(p.chatB, `{"replyTo":"`+id+`","message":"MORE-ANSWER","needsReply":true}`)
	p.notices(0)
	require.NoError(t, p.c.DeleteSpace(p.ctx, p.b.ID))
	p.restart()
	undo()
	p.c.SessionSettled(p.chatA.ID)
	got := p.notices(3)
	_, body := parseSpaceMessage(t, got[1])
	assert.Equal(t, "MORE-ANSWER", body.MessageText, "答复里又提了新请求的，答复照常送到")
	assert.False(t, body.NeedsReply, "没有人收答复了")
	assert.Contains(t, got[1], spaceNoAnswer)
	assert.NotContains(t, got[1], "It needs an answer")
	assert.Contains(t, got[0], "THE-ANSWER")
	assert.Contains(t, got[0], `Space "B" (`+p.chatB.ID+`)`)
	assert.Contains(t, got[2], "): deleted.")
}

// 收到终态时读库或写库失败：不丢也不堵。恢复后按会话记录结算，后面的消息照常投。
func TestSpaceSettleFailureRecovers(t *testing.T) {
	for name, tc := range map[string]struct{ fail, fix string }{
		"读不出消息": {`ALTER TABLE space_messages RENAME TO space_messages_gone`, `ALTER TABLE space_messages_gone RENAME TO space_messages`},
		"写不进结局": {`CREATE TRIGGER no_settle BEFORE UPDATE OF settled_at ON space_messages BEGIN SELECT RAISE(ABORT, 'disk I/O error'); END`, `DROP TRIGGER no_settle`},
	} {
		t.Run(name, func(t *testing.T) {
			p := newSpacePeers(t)
			id, text := p.request("one")
			next := p.send(p.chatC, `{"space":"B","message":"two"}`)["messageId"].(string)
			u := p.entry(p.chatB.ID, "", "user", text, "", "", p.c.nowMs()+1)
			p.entry(p.chatB.ID, u, "assistant", "noted", "stop", "", p.c.nowMs()+2)
			p.exec(t, tc.fail)
			p.ended(id, spaceTurnDone)
			p.exec(t, tc.fix)
			p.exec(t, `UPDATE threads SET state_changed_at = ? WHERE id = ?`, p.c.nowMs(), p.chatB.ID)
			p.clk.Add(2 * spaceInterruptedAfter)
			p.c.settleInterruptedSpaceMessages(p.ctx)
			assert.Contains(t, p.notices(1)[0], ": read ("+id+").")
			assert.Contains(t, p.texts(p.chatB, 1)[0], next)
		})
	}
}

// 核对对方有没有收到时读库失败：不说成「无法确认」，恢复后按会话记录如实说。
func TestSpaceSeenLookupFails(t *testing.T) {
	p := newSpacePeers(t)
	id, text := p.request("one")
	p.entry(p.chatB.ID, "", "user", text, "", "", p.c.nowMs()+1)
	p.exec(t, `ALTER TABLE entries RENAME TO entries_gone`)
	p.ended(id, threads.TurnEvent{Status: threads.TurnError, Error: "agent exited"})
	p.exec(t, `ALTER TABLE entries_gone RENAME TO entries`)
	p.notices(0)
	p.exec(t, `UPDATE threads SET state_changed_at = ? WHERE id = ?`, p.c.nowMs(), p.chatB.ID)
	p.clk.Add(2 * spaceInterruptedAfter)
	p.c.settleInterruptedSpaceMessages(p.ctx)
	assert.Contains(t, p.notices(1)[0], ": stopped ("+id+").")
}

// 确定没有送达的退避后按原来的先后再投，发件方不会先收到「无法确认」；一直不行才告诉它。
func TestSpaceMessageResentWhenNotRun(t *testing.T) {
	for _, fails := range []int{2, reportMaxAttempts} {
		p := newSpacePeers(t)
		left := fails
		p.c.repMu.Lock()
		p.c.autoDeliver = func(ctx context.Context, conv string, m threads.AutoMessage, ack func(error)) (func() bool, error) {
			if conv != p.chatB.ID || left == 0 {
				return p.deliver(ctx, conv, m, ack)
			}
			left--
			assert.Contains(t, m.Text, "FIRST")
			p.c.TurnEnded(threads.TurnEvent{ThreadID: conv, Tag: m.Tag, Status: threads.TurnError, Error: "expired", NotRun: true})
			return func() bool { return false }, nil
		}
		p.c.repMu.Unlock()
		id := p.send(p.chatA, `{"space":"B","message":"FIRST"}`)["messageId"].(string)
		p.send(p.chatA, `{"space":"B","message":"SECOND"}`)
		// 每次失败由后台循环或这里结算，先后不定：拨钟在前时下次可投的时间也往后挪，所以推到有结果为止，不按固定轮数
		to := p.chatB.ID
		if fails == reportMaxAttempts {
			to = p.chatA.ID
		}
		require.Eventually(t, func() bool {
			p.clk.Add(reportBackoffMax)
			p.c.spaceMailDue.Store(true)
			p.c.flushSpaceMessages(p.ctx)
			p.c.processReports(p.ctx)
			p.mu.Lock()
			defer p.mu.Unlock()
			return len(p.got[to]) > 0
		}, 10*time.Second, 5*time.Millisecond)
		if fails == reportMaxAttempts {
			assert.Contains(t, p.notices(1)[0], ": undelivered ("+id+").")
			assert.Contains(t, p.texts(p.chatB, 1)[0], "SECOND")
			continue
		}
		assert.Contains(t, p.texts(p.chatB, 1)[0], "FIRST")
		p.notices(0)
	}
}

// 重启后才知道的「没有执行」同实时的一样退避重投；次数与下次时间在库里，重启多少次都不重来。
func TestSpaceMessageRetriesSurviveRestart(t *testing.T) {
	p := newSpacePeers(t)
	id := p.send(p.chatA, `{"space":"B","message":"FIRST"}`)["messageId"].(string)
	p.send(p.chatA, `{"space":"B","message":"SECOND"}`)
	for i := range reportMaxAttempts {
		require.Contains(t, p.texts(p.chatB, 1)[0], "FIRST", i)
		p.exec(t, `UPDATE tagged_inputs SET failed = 'agent is busy' WHERE tag = ?`, id)
		p.exec(t, `UPDATE thread_sends SET state = 'returned' WHERE key = ?`, id)
		p.restart()
		p.c.EntriesAppended(p.chatB.ID)
		p.c.SessionSettled(p.chatB.ID)
		p.rested(p.chatB.ID)
		p.c.settleInterruptedSpaceMessages(p.ctx)
		if i == reportMaxAttempts-1 {
			break
		}
		p.notices(0)
		m, err := p.st.Q.GetSpaceMessage(p.ctx, id)
		require.NoError(t, err)
		require.EqualValues(t, i+1, m.Attempts)
		p.restart()
		p.texts(p.chatB, 0) // 还在退避，后面的也不越过它
		p.clk.Add(reportBackoffMax)
		p.c.spaceMailDue.Store(true)
	}
	assert.Contains(t, p.notices(1)[0], ": undelivered ("+id+").")
	assert.Contains(t, p.texts(p.chatB, 1)[0], "SECOND")
}

// 不知道送达没有的不重投，只告诉发件方一次，重启多少次、别的消息引用它的编号都不变；证据迟到时更正一次。
func TestSpaceMessageUnconfirmed(t *testing.T) {
	for _, ask := range []bool{true, false} {
		p := newSpacePeers(t)
		id := p.send(p.chatA, fmt.Sprintf(`{"space":"B","message":"FIRST","needsReply":%t}`, ask))["messageId"].(string)
		text := p.texts(p.chatB, 1)[0]
		p.unsure(id)
		p.restart()

		p.orbs.SetBehind(true)
		p.rest()
		p.notices(0) // 会话记录还没追平
		p.orbs.SetBehind(false)
		p.rest()
		assert.Contains(t, p.notices(1)[0], ": unconfirmed ("+id+").")

		p.c.read(p.ctx, p.chatB.ID, id+" 是什么？")
		p.c.read(p.ctx, p.chatB.ID, "> "+text)
		for range 3 {
			p.restart()
			p.clk.Add(time.Hour)
			p.rest()
		}
		p.notices(0)
		p.texts(p.chatB, 0)

		p.c.read(p.ctx, p.chatB.ID, text)
		p.c.settleInterruptedSpaceMessages(p.ctx)
		got := p.notices(1)[0]
		assert.Contains(t, got, ": delivered ("+id+").")
		assert.Equal(t, ask, strings.Contains(got, "stays open"))
		p.restart()
		p.rest()
		p.notices(0)
		p.texts(p.chatB, 0)
	}
}

// 没能送到发件方的状态通知不无限重发，下一次 list_spaces 交代一次。
func TestSpaceLostNoticeListed(t *testing.T) {
	p := newSpacePeers(t)
	id, _ := p.request("ready?")
	p.c.repMu.Lock()
	p.c.autoDeliver = func(ctx context.Context, conv string, m threads.AutoMessage, _ func(error)) (func() bool, error) {
		p.c.sent(ctx, conv, m, "written")
		p.exec(t, `UPDATE thread_sends SET state = 'returned', unsure = 1 WHERE key = ?`, m.Key)
		return func() bool { return false }, nil
	}
	p.c.repMu.Unlock()
	p.ended(id, spaceTurnDone)
	require.Eventually(t, func() bool { return p.rows(`kind = 'status' AND sent_at IS NOT NULL`) == 1 }, 5*time.Second, 5*time.Millisecond)
	p.restart()
	p.rested(p.chatA.ID)
	p.c.settleInterruptedSpaceMessages(p.ctx)
	p.notices(0)
	assert.Contains(t, p.call(p.chatA, ToolListSpaces, `{}`, true).Text, ": read ("+id+").")
	assert.NotContains(t, p.call(p.chatA, ToolListSpaces, `{}`, true).Text, id)
}
