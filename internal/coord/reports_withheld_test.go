package coord

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 脱敏用的密钥取不到时，给 Space 协调者的终态回报不能丢，也不能带出任何来自线程的文本；每次回合只送达一次。
func TestWithheldReport(t *testing.T) {
	const title, reply = "TITLE-TEXT", "REPLY-TEXT"
	setup := func(t *testing.T, readErr error) (*env, *fakeReadSecrets, *reportScript, string, string) {
		e := newEnv(t, true)
		chat := e.spaceChat(e.space("s", ""))
		target, err := e.th.Create(e.ctx, threads.CreateParams{Prompt: "w", SpaceID: *chat.SpaceID, Title: title})
		require.NoError(t, err)
		src := &fakeReadSecrets{err: readErr}
		e.c.SetReadSecrets(src, src)
		sc := &reportScript{steps: []string{"ack"}}
		e.c.autoDeliver = reads(e.c, sc.deliver)
		return e, src, sc, target.ID, e.finish(chat, target.ID, reply)
	}
	// 登记已消费，之后的扫描不再投递
	once := func(t *testing.T, e *env, sc *reportScript, id string) string {
		t.Helper()
		require.Eventually(t, func() bool { return !e.hasReport(id) }, 5*time.Second, 10*time.Millisecond, "应答接受后消费登记")
		for range 2 {
			e.clk.Add(reportBackoffMax)
			e.c.retryReports(e.ctx)
		}
		texts := sc.sentTexts()
		require.Len(t, texts, 1)
		return texts[0]
	}
	withheld := func(t *testing.T, text, id, gen, why string) {
		t.Helper()
		assert.Contains(t, text, "[Oryn thread report · automatic] "+id+" is now idle ("+gen+").\n")
		assert.Contains(t, text, `"outcome":"completed"`)
		assert.Contains(t, text, why)
		assert.Contains(t, text, "use read_thread to read what the thread said")
		assert.NotContains(t, text, title)
		assert.NotContains(t, text, reply)
	}

	t.Run("解不开：立即送出状态", func(t *testing.T) {
		e, _, sc, id, gen := setup(t, fmt.Errorf("解密 x: %w", secrets.ErrUnreadable))
		withheld(t, once(t, e, sc, id), id, gen, "tell the owner to re-enter or delete the unreadable secret")
	})
	t.Run("暂时读不到、恢复后送达原回报", func(t *testing.T) {
		e, src, sc, id, gen := setup(t, errors.New("db busy"))
		assert.Empty(t, sc.sentTexts())
		require.NotNil(t, e.report(id).NextAt)
		src.err = nil
		e.clk.Add(reportBackoffBase)
		e.c.retryReports(e.ctx)
		text := once(t, e, sc, id)
		assert.Contains(t, text, "("+gen+")")
		assert.Contains(t, text, `"title":"`+title+`"`)
		assert.Contains(t, text, `"reply":"`+reply+`"`)
	})
	t.Run("一直读不到：次数用尽后送出状态", func(t *testing.T) {
		e, _, sc, id, gen := setup(t, errors.New("db busy"))
		for i := 1; i < reportMaxAttempts; i++ {
			require.True(t, e.hasReport(id), "第 %d 次失败后仍保留", i)
			require.Empty(t, sc.sentTexts())
			e.clk.Add(reportBackoffMax)
			e.c.retryReports(e.ctx)
		}
		withheld(t, once(t, e, sc, id), id, gen, "stored secrets could not be loaded")
	})
	t.Run("出错的回合：错误文本也不带出", func(t *testing.T) {
		e, _, sc, id, _ := setup(t, fmt.Errorf("解密 x: %w", secrets.ErrUnreadable))
		once(t, e, sc, id)
		chat := e.spaceChat(e.space("s2", ""))
		_, err := e.th.Patch(e.ctx, id, apigen.ThreadPatch{SpaceID: chat.SpaceID}) // 只有范围内的线程才走到脱敏
		require.NoError(t, err)
		require.NoError(t, e.st.Q.UpsertThreadReport(e.ctx, db.UpsertThreadReportParams{ThreadID: id, ReportTo: chat.ID, RequestedAt: e.c.nowMs(), Gen: "rep_err_0000"}))
		e.c.TurnEnded(threads.TurnEvent{ThreadID: id, Tag: "rep_err_0000", Status: threads.TurnError, Error: "ERROR-TEXT"})
		e.waitReport(id)
		texts := sc.sentTexts()
		require.Len(t, texts, 2)
		assert.Contains(t, texts[1], `"outcome":"error"`)
		assert.NotContains(t, texts[1], "ERROR-TEXT")
	})
}
