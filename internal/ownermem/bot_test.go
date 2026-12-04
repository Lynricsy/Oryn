package ownermem_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/ownermem"
)

// fakeBotBank 是假 Hindsight 里一个专职 Bot 私有 bank 的状态。
type fakeBotBank struct {
	puts    int
	patches []map[string]any
	docs    []fakeBotDoc     // 按写入顺序
	recalls []map[string]any // recall 请求体
	hits    []map[string]any // recall 返回的结果
}

type fakeBotDoc struct {
	id, text string
	tags     []any
	meta     map[string]any
}

// bot 返回 bank 的状态（不存在时建一个空的）；调用方持有 f.mu。
func (f *fakeHS) bot(bank string) *fakeBotBank {
	if f.bots == nil {
		f.bots = map[string]*fakeBotBank{}
	}
	if f.bots[bank] == nil {
		f.bots[bank] = &fakeBotBank{}
	}
	return f.bots[bank]
}

// botState 加锁读 bank 的状态（不存在时为 nil）。
func (f *fakeHS) botState(bank string) *fakeBotBank {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.bots[bank]
}

// serveBot 处理私有 bank 的请求（调用方持有 f.mu）。bank 没有 PUT 过时写入与读取都 404，用来验证先建后写。
func (f *fakeHS) serveBot(w http.ResponseWriter, r *http.Request, bank string, body map[string]any) {
	root := "/v1/default/banks/" + bank
	b := f.bot(bank)
	if r.Method != http.MethodPut && b.puts == 0 {
		http.Error(w, `{"detail":"bank not found"}`, http.StatusNotFound)
		return
	}
	write := func(v any) {
		raw, _ := json.Marshal(v)
		_, _ = w.Write(raw)
	}
	switch {
	case r.Method == http.MethodPut && r.URL.Path == root:
		b.puts++
		write(map[string]any{})
	case r.Method == http.MethodPatch && r.URL.Path == root+"/config":
		b.patches = append(b.patches, body["updates"].(map[string]any))
		write(map[string]any{})
	case r.Method == http.MethodPost && r.URL.Path == root+"/memories":
		for _, it := range body["items"].([]any) {
			item := it.(map[string]any)
			tags, _ := item["tags"].([]any)
			meta, _ := item["metadata"].(map[string]any)
			b.docs = append(b.docs, fakeBotDoc{id: item["document_id"].(string), text: item["content"].(string), tags: tags, meta: meta})
		}
		write(map[string]any{"operation_id": "op"})
	case r.Method == http.MethodPost && r.URL.Path == root+"/memories/recall":
		b.recalls = append(b.recalls, body)
		hits := b.hits
		if hits == nil {
			hits = []map[string]any{}
		}
		write(map[string]any{"results": hits})
	case r.Method == http.MethodGet && r.URL.Path == root+"/documents":
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		items := []map[string]any{}
		for i := len(b.docs) - 1; i >= 0 && len(items) < limit; i-- {
			for _, tg := range b.docs[i].tags {
				if tg == r.URL.Query().Get("tags") {
					items = append(items, map[string]any{"id": b.docs[i].id})
					break
				}
			}
		}
		write(map[string]any{"items": items, "total": len(b.docs)})
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, root+"/documents/"):
		id := strings.TrimPrefix(r.URL.Path, root+"/documents/")
		for _, d := range b.docs {
			if d.id == id {
				write(map[string]any{"id": id, "original_text": d.text})
				return
			}
		}
		http.NotFound(w, r)
	default:
		http.NotFound(w, r)
	}
}

const botA, botB = "abcdefgh", "zz234567"

// TestBotBankID：专职 Bot 的 bank 是 oryn-bot-<短 id>；主 Bot 与不合法的短 id 没有私有 bank。
func TestBotBankID(t *testing.T) {
	assert.Equal(t, "oryn-bot-abcdefgh", ownermem.BotBankID(botA))
	for _, id := range []string{ownermem.PrimaryShortID, "", "ABCDEFGH", "abcdefg", "abcdefgh1", "abcdefg1", "../owner"} {
		assert.Empty(t, ownermem.BotBankID(id), id)
	}
}

// TestBotJournalWrite：首次写入时建 bank 并写入 mission，之后不再重建；日志是带日期的 document，追溯到写它的对话；
// 主人记忆的 bank 不受影响，也不要求助手记忆开关打开。
func TestBotJournalWrite(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	day := e.now.Format(time.DateOnly)

	id1, err := e.svc.WriteBotJournal(ctx, botA, "T-1", "  整理了 PR #12 的评审意见  ")
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(id1, "journal:"+day+":"), id1)
	id2, err := e.svc.WriteBotJournal(ctx, botA, "", "第二条")
	require.NoError(t, err)
	assert.NotEqual(t, id1, id2)

	b := e.hs.botState(ownermem.BotBankID(botA))
	require.NotNil(t, b)
	assert.Equal(t, 1, b.puts, "bank 只建一次")
	require.Len(t, b.patches, 1)
	assert.Contains(t, b.patches[0]["retain_mission"], "职责与工作日志")
	assert.Contains(t, b.patches[0]["retain_mission"], "不是关于主人的记忆")
	require.Len(t, b.docs, 2)
	assert.Equal(t, id1, b.docs[0].id)
	assert.Equal(t, "["+day+"] 整理了 PR #12 的评审意见", b.docs[0].text)
	assert.Equal(t, "T-1", b.docs[0].meta["thread_id"])
	assert.NotContains(t, b.docs[1].meta, "thread_id")

	e.hs.mu.Lock()
	assert.Zero(t, e.hs.puts, "主人记忆 bank 不动")
	assert.Empty(t, e.hs.retains)
	e.hs.mu.Unlock()

	for _, bad := range []string{"  ", strings.Repeat("字", 2001)} {
		_, err := e.svc.WriteBotJournal(ctx, botA, "", bad)
		var me *ownermem.Error
		require.ErrorAs(t, err, &me)
		assert.Equal(t, http.StatusBadRequest, me.Status)
	}
	_, err = e.svc.WriteBotJournal(ctx, botA, "", strings.Repeat("字", 2000))
	require.NoError(t, err)
}

// TestBotBanksIsolated：两个 Bot 的写入、召回与注入互不串。
func TestBotBanksIsolated(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	_, err := e.svc.WriteBotJournal(ctx, botA, "T-a", "A 的日志")
	require.NoError(t, err)
	_, err = e.svc.WriteBotJournal(ctx, botB, "T-b", "B 的日志")
	require.NoError(t, err)

	a, b := e.hs.botState(ownermem.BotBankID(botA)), e.hs.botState(ownermem.BotBankID(botB))
	require.Len(t, a.docs, 1)
	require.Len(t, b.docs, 1)
	assert.Equal(t, 1, a.puts)
	assert.Equal(t, 1, b.puts)

	got, err := e.svc.RecentBotJournal(ctx, botA, 0, 0)
	require.NoError(t, err)
	assert.Contains(t, got, "A 的日志")
	assert.NotContains(t, got, "B 的日志")

	e.hs.mu.Lock()
	a.hits = []map[string]any{{"id": "m1", "text": "A 整理过评审意见", "type": "experience",
		"mentioned_at": "2027-01-15T00:00:00Z", "metadata": map[string]any{"thread_id": "T-a"}}}
	e.hs.mu.Unlock()
	hits, err := e.svc.RecallBot(ctx, botA, "评审", 0)
	require.NoError(t, err)
	require.Len(t, hits, 1)
	assert.Equal(t, "A 整理过评审意见", hits[0].Text)
	assert.Equal(t, "experience", hits[0].Type)
	assert.Equal(t, "2027-01-15T00:00:00Z", hits[0].When)
	assert.Contains(t, hits[0].Source, "工作日志")
	assert.Contains(t, hits[0].Source, "T-a")
	require.Len(t, a.recalls, 1)
	assert.EqualValues(t, ownermem.BotRecallTokens, a.recalls[0]["max_tokens"])
	assert.Empty(t, b.recalls, "只查自己的 bank")

	hits, err = e.svc.RecallBot(ctx, botB, "评审", 100)
	require.NoError(t, err)
	assert.Empty(t, hits)
	require.Len(t, b.recalls, 1)
	assert.EqualValues(t, 100, b.recalls[0]["max_tokens"])

	// 从未写过的 Bot：bank 不存在时召回与注入都为空，不建 bank
	const botC = "cccccccc"
	hits, err = e.svc.RecallBot(ctx, botC, "x", 0)
	require.NoError(t, err)
	assert.Empty(t, hits)
	got, err = e.svc.RecentBotJournal(ctx, botC, 0, 0)
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.Zero(t, e.hs.botState(ownermem.BotBankID(botC)).puts)
}

// TestBotNoPrivateBank：主 Bot 没有私有 bank；M16 记忆不可用时返回哨兵错误；都不访问 Hindsight。
func TestBotNoPrivateBank(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	_, err := e.svc.WriteBotJournal(ctx, ownermem.PrimaryShortID, "T-1", "x")
	require.ErrorIs(t, err, ownermem.ErrPrimaryBotNoBank)
	_, err = e.svc.RecallBot(ctx, ownermem.PrimaryShortID, "x", 0)
	require.ErrorIs(t, err, ownermem.ErrPrimaryBotNoBank)
	_, err = e.svc.RecentBotJournal(ctx, ownermem.PrimaryShortID, 0, 0)
	require.ErrorIs(t, err, ownermem.ErrPrimaryBotNoBank)
	e.hs.mu.Lock()
	assert.Empty(t, e.hs.bots)
	e.hs.mu.Unlock()

	off := newEnv(t, false)
	_, err = off.svc.WriteBotJournal(ctx, botA, "", "x")
	require.ErrorIs(t, err, ownermem.ErrBotMemoryUnavailable)
	_, err = off.svc.RecallBot(ctx, botA, "x", 0)
	require.ErrorIs(t, err, ownermem.ErrBotMemoryUnavailable)
	_, err = off.svc.RecentBotJournal(ctx, botA, 0, 0)
	require.ErrorIs(t, err, ownermem.ErrBotMemoryUnavailable)
}

// TestRecentBotJournal：注入取最近 5 条、按时间先后排列；超出字数时丢掉较旧的，最新一条单独超长时截断到上限。
func TestRecentBotJournal(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	day := e.now.Format(time.DateOnly)
	for i := 1; i <= 7; i++ {
		_, err := e.svc.WriteBotJournal(ctx, botA, "", "日志"+strconv.Itoa(i))
		require.NoError(t, err)
	}
	got, err := e.svc.RecentBotJournal(ctx, botA, 0, 0)
	require.NoError(t, err)
	var want []string
	for i := 3; i <= 7; i++ {
		want = append(want, "- ["+day+"] 日志"+strconv.Itoa(i))
	}
	assert.Equal(t, strings.Join(want, "\n"), got)

	// 每行 18 字（"- [YYYY-MM-DD] 日志N"），两行加换行 37 字：上限 40 时只放得下最新两条
	got, err = e.svc.RecentBotJournal(ctx, botA, 0, 40)
	require.NoError(t, err)
	assert.Equal(t, "- ["+day+"] 日志6\n- ["+day+"] 日志7", got)

	_, err = e.svc.WriteBotJournal(ctx, botA, "", strings.Repeat("长", 2000))
	require.NoError(t, err)
	got, err = e.svc.RecentBotJournal(ctx, botA, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, ownermem.BotJournalChars, utf8.RuneCountInString(got))
	assert.True(t, strings.HasPrefix(got, "- ["+day+"] 长长"), got[:40])
	assert.True(t, strings.HasSuffix(got, "…"))
	assert.NotContains(t, got, "日志7", "最新一条已占满，不再放旧的")
}
