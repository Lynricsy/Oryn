package ownermem_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ownermem"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// thread 建一个线程：n 个主人回合（每个回合一条主人消息 + 一条回复），最后一条消息在 lastAgo 之前。
func (e *env) thread(t *testing.T, id, kind, state string, n int, lastAgo time.Duration) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, e.st.Q.CreateThread(ctx, db.CreateThreadParams{
		ID: id, Title: "标题" + id, TitleSource: "auto", State: state, StateChangedAt: 1, SessionDir: "d",
		CreatedAt: 1, UpdatedAt: 1, Kind: kind,
	}))
	e.turns(t, id, 0, n)
	e.touch(t, id, lastAgo)
}

// turns 追加第 from..from+n-1 个回合（条目 id 连成一条链）。
func (e *env) turns(t *testing.T, id string, from, n int) {
	t.Helper()
	ctx := context.Background()
	for i := from; i < from+n; i++ {
		for j, m := range []struct{ role, text string }{
			{"user", fmt.Sprintf("第 %d 个问题：%s", i, strings.Repeat("问", 600))},
			{"assistant", fmt.Sprintf("第 %d 个回答", i)},
		} {
			eid := fmt.Sprintf("e%d", 2*i+j)
			var parent *string
			if 2*i+j > 0 {
				p := fmt.Sprintf("e%d", 2*i+j-1)
				parent = &p
			}
			payload, _ := json.Marshal(map[string]any{"type": "message", "message": map[string]any{
				"role": m.role, "content": []map[string]any{{"type": "text", "text": m.text}},
			}})
			ts := e.now.UnixMilli()
			_, err := e.st.Q.UpsertEntry(ctx, db.UpsertEntryParams{
				ThreadID: id, File: "s.jsonl", EntryID: eid, ParentID: parent, Type: "message", Ts: &ts, Payload: payload,
			})
			require.NoError(t, err)
		}
	}
}

func (e *env) touch(t *testing.T, id string, ago time.Duration) {
	t.Helper()
	_, err := e.st.DB.Exec(`UPDATE threads SET last_message_at = ? WHERE id = ?`, e.now.Add(-ago).UnixMilli(), id)
	require.NoError(t, err)
}

func (e *env) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	_, err := e.st.DB.Exec(q, args...)
	require.NoError(t, err)
}

func (e *env) scan(t *testing.T) int {
	t.Helper()
	n, err := e.svc.Scan(context.Background())
	require.NoError(t, err)
	return n
}

func (e *env) retainCount() int {
	e.hs.mu.Lock()
	defer e.hs.mu.Unlock()
	return len(e.hs.retains)
}

// TestWriterIdleAndArchive:空闲满 30 分钟才写入；归档立即写入；写入带 replace 与来源标签。
func TestWriterIdleAndArchive(t *testing.T) {
	e := newEnv(t, true)
	e.enable(t)
	e.thread(t, "c1", "assistant", "idle", 1, 10*time.Minute)
	e.thread(t, "w1", "work", "working", 1, time.Minute)
	assert.Equal(t, 0, e.scan(t))
	assert.Equal(t, 0, e.retainCount())

	e.now = e.now.Add(25 * time.Minute)
	assert.Equal(t, 1, e.scan(t), "对话空闲满 30 分钟")
	assert.Equal(t, []string{"conv:c1:0"}, e.hs.retainedDocs(0))
	assert.Len(t, e.hs.retains[0], 2, "主人消息与末尾助手回复各一个 item，同属一个 document")
	assert.True(t, e.hs.retainSync[0], "一块多个 item 时同步写入（异步批次不允许重复 document_id）")
	it := e.hs.retains[0][0]
	assert.Equal(t, "replace", it["update_mode"])
	assert.Contains(t, it["tags"], "src:assistant")
	assert.Equal(t, 0, e.scan(t), "没有新消息不重写")

	e.exec(t, `UPDATE threads SET archived_at = ? WHERE id = 'w1'`, e.now.UnixMilli())
	assert.Equal(t, 1, e.scan(t), "归档的线程即使在运行也立即写入")
	assert.Equal(t, []string{"thread:w1:0"}, e.hs.retainedDocs(1))
	assert.False(t, e.hs.retainSync[1], "每块一个 item 的工作线程照常异步写入")
}

// TestWriterChangedChunksOnly:追加消息只重写变了的块；转录回退后块数变少时删除多出的 document。
func TestWriterChangedChunksOnly(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	e.enable(t)
	e.thread(t, "w", "work", "idle", 16, time.Hour)
	require.Equal(t, 1, e.scan(t))
	first := e.hs.retainedDocs(0)
	require.Greater(t, len(first), 2)
	chunks, err := e.st.Q.ListOwnerMemoryChunks(ctx, "w")
	require.NoError(t, err)
	require.Len(t, chunks, len(first))

	e.now = e.now.Add(2 * time.Hour)
	e.turns(t, "w", 16, 1)
	e.touch(t, "w", time.Hour)
	require.Equal(t, 1, e.scan(t))
	second := e.hs.retainedDocs(1)
	assert.NotEmpty(t, second)
	assert.Less(t, len(second), len(first), "前面的块不变，不重写")
	assert.NotContains(t, second, "thread:w:0")

	// 回到第 1 个回合（活动分支变短），转录版本加一
	e.exec(t, `UPDATE threads SET leaf_entry_id = 'e1', transcript_rev = transcript_rev + 1 WHERE id = 'w'`)
	require.Equal(t, 1, e.scan(t))
	chunks, err = e.st.Q.ListOwnerMemoryChunks(ctx, "w")
	require.NoError(t, err)
	require.Len(t, chunks, 1)
	assert.Equal(t, "thread:w:0", chunks[0].DocumentID)
	assert.Contains(t, e.hs.deletes, "thread:w:1")
	assert.NotContains(t, e.hs.deletes, "thread:w:0")
	src, err := e.st.Q.GetOwnerMemorySource(ctx, "w")
	require.NoError(t, err)
	assert.Equal(t, int64(1), src.Chunks)
}

// TestWriterExclusionForgets:排除对话或所在项目、删除线程后，已写入的 document 被删除，来源记录清掉。
func TestWriterExclusionForgets(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	e.enable(t)
	require.NoError(t, e.st.Q.CreateProject(ctx, db.CreateProjectParams{ID: "p", Name: "P", CreatedAt: 1, UpdatedAt: 1}))
	e.thread(t, "a", "assistant", "idle", 1, time.Hour)
	e.thread(t, "b", "work", "idle", 1, time.Hour)
	e.thread(t, "c", "work", "idle", 1, time.Hour)
	e.exec(t, `UPDATE threads SET project_id = 'p' WHERE id = 'b'`)
	require.Equal(t, 3, e.scan(t))

	require.NoError(t, e.st.Q.InsertOwnerMemoryExclusion(ctx, db.InsertOwnerMemoryExclusionParams{Kind: "thread", TargetID: "a", CreatedAt: 1}))
	require.NoError(t, e.st.Q.InsertOwnerMemoryExclusion(ctx, db.InsertOwnerMemoryExclusionParams{Kind: "project", TargetID: "p", CreatedAt: 1}))
	e.exec(t, `DELETE FROM threads WHERE id = 'c'`)
	e.scan(t)
	assert.ElementsMatch(t, []string{"conv:a:0", "thread:b:0", "thread:c:0"}, e.hs.deletes)
	for _, id := range []string{"a", "b", "c"} {
		_, err := e.st.Q.GetOwnerMemorySource(ctx, id)
		require.Error(t, err, id)
		chunks, err := e.st.Q.ListOwnerMemoryChunks(ctx, id)
		require.NoError(t, err)
		assert.Empty(t, chunks)
	}
	// 被排除的不再写入
	e.touch(t, "a", 40*time.Minute)
	assert.Equal(t, 0, e.scan(t))
}

// TestWriterRetry:写入失败记下错误并退避 30 秒，期间不重试；恢复后写入成功并清掉错误。
func TestWriterRetry(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	e.enable(t)
	e.thread(t, "c", "assistant", "idle", 1, time.Hour)
	e.hs.mu.Lock()
	e.hs.failRetain = true
	e.hs.mu.Unlock()
	assert.Equal(t, 0, e.scan(t))
	src, err := e.st.Q.GetOwnerMemorySource(ctx, "c")
	require.NoError(t, err)
	require.NotNil(t, src.LastError)
	assert.Contains(t, *src.LastError, "boom")
	assert.Equal(t, e.now.Add(30*time.Second).UnixMilli(), *src.NextAttemptAt)
	st, err := e.svc.Status(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, st.FailingSources)

	e.hs.mu.Lock()
	e.hs.failRetain = false
	e.hs.mu.Unlock()
	e.now = e.now.Add(10 * time.Second)
	assert.Equal(t, 0, e.scan(t), "退避期间不重试")
	e.now = e.now.Add(30 * time.Second)
	assert.Equal(t, 1, e.scan(t))
	src, err = e.st.Q.GetOwnerMemorySource(ctx, "c")
	require.NoError(t, err)
	assert.Nil(t, src.LastError)
	assert.Equal(t, int64(0), src.Attempts)
}

// TestWriterPartialRetainThenExclude:多块对话逐块同步写入，首块成功、次块失败时首块已记下哈希、其余块登记为待写；
// 重试只重写没成功的块；随后排除对话时，全部块（含落库后未确认的）都被删除。
func TestWriterPartialRetainThenExclude(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	e.enable(t)
	e.thread(t, "c", "assistant", "idle", 16, time.Hour)
	e.hs.mu.Lock()
	e.hs.failRetainFrom = 2
	e.hs.mu.Unlock()
	assert.Equal(t, 0, e.scan(t))

	chunks, err := e.st.Q.ListOwnerMemoryChunks(ctx, "c")
	require.NoError(t, err)
	require.Greater(t, len(chunks), 2, "需要多块才能覆盖逐块写入")
	require.Equal(t, 1, e.retainCount())
	assert.True(t, e.hs.retainSync[0])
	assert.Equal(t, []string{"conv:c:0"}, e.hs.retainedDocs(0))
	assert.NotEmpty(t, chunks[0].Hash, "成功写入的首块记下哈希")
	var all []string
	for i, c := range chunks {
		all = append(all, c.DocumentID)
		if i > 0 {
			assert.Empty(t, c.Hash, "未确认的块登记为待写：%s", c.DocumentID)
		}
	}

	// 恢复后重试：首块不再重写，失败与未写的块逐块写入
	e.hs.mu.Lock()
	e.hs.failRetainFrom = 0
	e.hs.mu.Unlock()
	e.now = e.now.Add(31 * time.Second)
	assert.Equal(t, 1, e.scan(t))
	var retried []string
	for i := 1; i < e.retainCount(); i++ {
		retried = append(retried, e.hs.retainedDocs(i)...)
	}
	assert.Equal(t, all[1:], retried)

	// 再写入一次后失败，然后排除：所有块都被删除
	e.hs.mu.Lock()
	e.hs.failRetainFrom = e.hs.retainCalls + 1
	e.hs.mu.Unlock()
	e.now = e.now.Add(2 * time.Hour)
	e.turns(t, "c", 16, 1)
	e.touch(t, "c", time.Hour)
	assert.Equal(t, 0, e.scan(t))
	require.NoError(t, e.st.Q.InsertOwnerMemoryExclusion(ctx, db.InsertOwnerMemoryExclusionParams{Kind: "thread", TargetID: "c", CreatedAt: 1}))
	e.scan(t)
	chunks, err = e.st.Q.ListOwnerMemoryChunks(ctx, "c")
	require.NoError(t, err)
	assert.Empty(t, chunks)
	for _, id := range all {
		assert.Contains(t, e.hs.deletes, id)
	}
}

// TestWriterExclusionWaitsForInflightRetain:首个同步块的请求停在半路时排除对话，排除要等这个请求结束；
// 写入随后放弃剩下的块，排除删掉全部已登记的块（含刚写成的首块），之后既不再写入也不留登记。
func TestWriterExclusionWaitsForInflightRetain(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	e.enable(t)
	e.thread(t, "c", "assistant", "idle", 16, time.Hour)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.hs.mu.Lock()
	e.hs.beforeRetain = func() { once.Do(func() { close(entered); <-release }) }
	e.hs.mu.Unlock()

	scanned := make(chan int, 1)
	go func() {
		n, _ := e.svc.Scan(ctx)
		scanned <- n
	}()
	<-entered
	excluded := make(chan error, 1)
	go func() {
		_, err := e.svc.PutExclusion(ctx, apigen.OwnerMemoryExclusionThread, "c")
		excluded <- err
	}()
	select {
	case err := <-excluded:
		t.Fatalf("排除没有等进行中的写入就返回了：%v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	require.NoError(t, <-excluded)
	assert.Equal(t, 0, <-scanned, "写入被排除打断，不算成功")

	assert.Equal(t, 1, e.retainCount(), "排除登记后不再发下一块")
	assert.Contains(t, e.hs.deletes, "conv:c:0", "刚写成的首块也被删除")
	assert.Contains(t, e.hs.deletes, "conv:c:1", "预登记的块一并删除")
	chunks, err := e.st.Q.ListOwnerMemoryChunks(ctx, "c")
	require.NoError(t, err)
	assert.Empty(t, chunks)
	_, err = e.st.Q.GetOwnerMemorySource(ctx, "c")
	require.Error(t, err, "来源记录随排除删除，失败也没有把它写回")

	e.hs.mu.Lock()
	e.hs.beforeRetain = nil
	e.hs.mu.Unlock()
	e.now = e.now.Add(time.Hour)
	assert.Equal(t, 0, e.scan(t))
	assert.Equal(t, 1, e.retainCount())
}

// TestWriterCanceledFirstRetainStillForgotten:来源第一次写入时请求发出后被取消（Hindsight 照样落库），
// 扫描直接返回、来不及记失败；来源记录已先建好，线程删除后的巡检仍能找到并删掉它的块。
func TestWriterCanceledFirstRetainStillForgotten(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	e.enable(t)
	e.thread(t, "c", "assistant", "idle", 1, time.Hour)
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	e.hs.mu.Lock()
	e.hs.beforeRetain = cancel
	e.hs.mu.Unlock()
	_, err := e.svc.Scan(sctx)
	require.ErrorIs(t, err, context.Canceled)
	src, err := e.st.Q.GetOwnerMemorySource(ctx, "c")
	require.NoError(t, err, "来源记录在写入前建好")
	assert.Nil(t, src.RetainedAt, "没有写成，不能记成已写入")

	e.hs.mu.Lock()
	e.hs.beforeRetain = nil
	e.hs.mu.Unlock()
	e.exec(t, `DELETE FROM threads WHERE id = 'c'`)
	e.scan(t)
	assert.Contains(t, e.hs.deletes, "conv:c:0")
	chunks, err := e.st.Q.ListOwnerMemoryChunks(ctx, "c")
	require.NoError(t, err)
	assert.Empty(t, chunks)
}

// TestWriterProjectExclusionAfterDueCheck:来源第一次写入，项目排除恰好插在最后一次资格检查之后。排除按项目枚举来源时
// 必须已能找到它（来源记录在检查之前建好），于是遗忘等门、删掉写入的全部块，排除返回后不留可召回的内容。
func TestWriterProjectExclusionAfterDueCheck(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	e.enable(t)
	require.NoError(t, e.st.Q.CreateProject(ctx, db.CreateProjectParams{ID: "p", Name: "P", CreatedAt: 1, UpdatedAt: 1}))
	e.thread(t, "c", "assistant", "idle", 16, time.Hour)
	e.exec(t, `UPDATE threads SET project_id = 'p' WHERE id = 'c'`)
	project := "p"
	var listed []string
	excluded := make(chan error, 1)
	e.svc.SetAfterDueCheck(func(string) {
		// 与 PutExclusion 相同的前两步：先记排除，再按项目枚举来源
		require.NoError(t, e.st.Q.InsertOwnerMemoryExclusion(ctx, db.InsertOwnerMemoryExclusionParams{Kind: "project", TargetID: project, CreatedAt: 1}))
		var err error
		listed, err = e.st.Q.ListOwnerMemorySourcesOfProject(ctx, &project)
		require.NoError(t, err)
		go func() {
			_, err := e.svc.PutExclusion(ctx, apigen.OwnerMemoryExclusionProject, project)
			excluded <- err
		}()
	})
	e.scan(t) // 写入可能在首个请求前放弃，也可能写完后才轮到遗忘；两种结局都不能留下内容
	require.NoError(t, <-excluded)
	assert.Equal(t, []string{"c"}, listed, "资格检查之后插入的项目排除枚举得到这个来源")

	e.hs.mu.Lock()
	defer e.hs.mu.Unlock()
	for i := range e.hs.retains {
		for _, it := range e.hs.retains[i] {
			assert.Contains(t, e.hs.deletes, it["document_id"], "写入过的块都被删除")
		}
	}
	chunks, err := e.st.Q.ListOwnerMemoryChunks(ctx, "c")
	require.NoError(t, err)
	assert.Empty(t, chunks)
	_, err = e.st.Q.GetOwnerMemorySource(ctx, "c")
	require.Error(t, err)
}

// TestWriterBackfillWindow:回填只取开启前 30 天内有活动的来源；进度按来源数计算。
func TestWriterBackfillWindow(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	e.thread(t, "old", "assistant", "idle", 1, 31*24*time.Hour)
	e.thread(t, "new", "assistant", "idle", 1, 29*24*time.Hour)
	e.enable(t)
	st, err := e.svc.Status(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, st.BackfillTotal)
	assert.Equal(t, 0, st.BackfillDone)

	assert.Equal(t, 1, e.scan(t))
	assert.Equal(t, []string{"conv:new:0"}, e.hs.retainedDocs(0))
	st, err = e.svc.Status(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, st.BackfillDone)
}

// TestWriterDisabled:助手记忆关闭时不写入。
func TestWriterDisabled(t *testing.T) {
	e := newEnv(t, true)
	e.thread(t, "c", "assistant", "idle", 1, time.Hour)
	assert.Equal(t, 0, e.scan(t))
	assert.Equal(t, 0, e.retainCount())
}

// docsSince 返回第 from 次（含）之后全部 retain 请求涉及的 document id。
func (e *env) docsSince(from int) []string {
	e.hs.mu.Lock()
	n := len(e.hs.retains)
	e.hs.mu.Unlock()
	var out []string
	for i := from; i < n; i++ {
		out = append(out, e.hs.retainedDocs(i)...)
	}
	return out
}

// requireSameAsFullRebuild 清掉进度强制整条重建：增量写入的结果与整条重建一致时不会再有 retain。
func (e *env) requireSameAsFullRebuild(t *testing.T, id string) {
	t.Helper()
	before := e.retainCount()
	e.exec(t, `UPDATE owner_memory_sources SET progress = NULL, last_message_at = NULL WHERE thread_id = ?`, id)
	require.Equal(t, 1, e.scan(t))
	assert.Equal(t, before, e.retainCount(), "增量结果与整条重建一致")
}

// 增量提取：进度签名相符时只读、只重建定稿块之后的条目。把定稿块里的条目载荷改坏后追加消息：
// 定稿块不被重读、不被重写；转录版本变了（签名不符）才整条重建，这时改坏的条目才会改变前面的块。
func TestWriterIncrementalSkipsFrozenPrefix(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	e.enable(t)
	e.thread(t, "w", "work", "idle", 16, time.Hour)
	require.Equal(t, 1, e.scan(t))
	chunks, err := e.st.Q.ListOwnerMemoryChunks(ctx, "w")
	require.NoError(t, err)
	n := len(chunks)
	require.Greater(t, n, 2)
	src, err := e.st.Q.GetOwnerMemorySource(ctx, "w")
	require.NoError(t, err)
	require.NotNil(t, src.Progress, "写入后记下进度")
	lastFrom := chunks[n-1].SeqFrom
	e.exec(t, `UPDATE entries SET payload = '{}' WHERE thread_id = 'w' AND seq < ?`, lastFrom)

	e.now = e.now.Add(2 * time.Hour)
	e.turns(t, "w", 16, 1)
	e.touch(t, "w", time.Hour)
	mark := e.retainCount()
	require.Equal(t, 1, e.scan(t))
	docs := e.docsSince(mark)
	assert.NotEmpty(t, docs)
	for i := range n - 1 {
		assert.NotContains(t, docs, fmt.Sprintf("thread:w:%d", i), "定稿块不重读、不重写")
	}

	e.exec(t, `UPDATE threads SET transcript_rev = transcript_rev + 1 WHERE id = 'w'`)
	mark = e.retainCount()
	require.Equal(t, 1, e.scan(t))
	assert.Contains(t, e.docsSince(mark), "thread:w:0", "转录版本变了：整条重建")
}

// 超出读取预算时先提交已定稿的块、记下进度，来源仍到期；后续几轮接着写完，结果与整条重建一致。
func TestWriterBudgetedPartialRetain(t *testing.T) {
	ctx := context.Background()
	restore := ownermem.SetBudgets(1, 1<<20, 1<<20)
	defer restore()
	e := newEnv(t, true)
	e.enable(t)
	e.thread(t, "w", "work", "idle", 160, time.Hour) // 320 条消息，超过一页载荷

	assert.Equal(t, 0, e.scan(t), "第一轮只写已定稿的块，不算写完")
	partial, err := e.st.Q.ListOwnerMemoryChunks(ctx, "w")
	require.NoError(t, err)
	require.NotEmpty(t, partial)
	src, err := e.st.Q.GetOwnerMemorySource(ctx, "w")
	require.NoError(t, err)
	require.NotNil(t, src.Progress)
	assert.Nil(t, src.RetainedAt, "没写完不记已写入")

	rounds := 1
	for ; rounds < 10 && e.scan(t) == 0; rounds++ {
	}
	require.Less(t, rounds, 10)
	all, err := e.st.Q.ListOwnerMemoryChunks(ctx, "w")
	require.NoError(t, err)
	assert.Greater(t, len(all), len(partial))
	for i, c := range all {
		assert.EqualValues(t, i, c.Idx)
		assert.NotEmpty(t, c.Hash)
	}
	restore() // 整条重建按默认预算一轮写完
	e.requireSameAsFullRebuild(t, "w")
}

// 异步写入按请求预算拆成多个请求，每个请求成功后即提交。
func TestWriterSplitsRetainRequests(t *testing.T) {
	defer ownermem.SetBudgets(32<<20, 1<<20, 2000)()
	e := newEnv(t, true)
	e.enable(t)
	e.thread(t, "w", "work", "idle", 16, time.Hour)
	require.Equal(t, 1, e.scan(t))
	chunks, err := e.st.Q.ListOwnerMemoryChunks(context.Background(), "w")
	require.NoError(t, err)
	require.Greater(t, len(chunks), 2)
	assert.Equal(t, len(chunks), e.retainCount(), "每块超过请求预算：一块一个请求")
	for i := range e.retainCount() {
		assert.Len(t, e.hs.retainedDocs(i), 1)
	}
}

// chain 往线程 x 末尾接条目。
type chain struct {
	e    *env
	leaf *string
	n    int
}

func (c *chain) add(t *testing.T, typ string, payload map[string]any) {
	t.Helper()
	c.n++
	id, ts := fmt.Sprintf("s%d", c.n), c.e.now.UnixMilli()
	payload["type"] = typ
	b, err := json.Marshal(payload)
	require.NoError(t, err)
	_, err = c.e.st.Q.UpsertEntry(context.Background(), db.UpsertEntryParams{
		ThreadID: "x", File: "s.jsonl", EntryID: id, ParentID: c.leaf, Type: typ, Ts: &ts, Payload: b,
	})
	require.NoError(t, err)
	c.leaf = &id
}

func (c *chain) say(t *testing.T, role, text string) {
	t.Helper()
	c.add(t, "message", map[string]any{"message": map[string]any{"role": role, "stopReason": "stop", "content": text}})
}

func (c *chain) skill(t *testing.T, content, args string) {
	t.Helper()
	c.add(t, "custom_message", map[string]any{"customType": "skill-prompt", "attribution": "user", "content": content,
		"details": map[string]any{"name": "review", "args": args}})
}

// scan 过两小时再扫描一次，返回写完的来源数。
func (c *chain) scan(t *testing.T) int {
	t.Helper()
	c.e.now = c.e.now.Add(2 * time.Hour)
	c.e.touch(t, "x", time.Hour)
	return c.e.scan(t)
}

// requireBuilt 确认已写入的块与直接整条重建的逐块相同，返回全部正文。
func (c *chain) requireBuilt(t *testing.T, kind string) string {
	t.Helper()
	ctx := context.Background()
	rows, err := c.e.st.Q.ListEntriesAfter(ctx, db.ListEntriesAfterParams{ThreadID: "x", Limit: 1000})
	require.NoError(t, err)
	var branch []transcript.Entry
	for _, r := range rows {
		branch = append(branch, transcript.Entry{Seq: r.Seq, File: r.File, EntryID: r.EntryID, ParentID: r.ParentID, Type: r.Type, TS: r.Ts, Payload: r.Payload})
	}
	want := ownermem.Build(ownermem.ThreadMeta{ID: "x", Kind: kind, Title: "标题x", State: "idle"}, branch, nil)
	chunks, err := c.e.st.Q.ListOwnerMemoryChunks(ctx, "x")
	require.NoError(t, err)
	require.Len(t, chunks, len(want))
	body := ""
	for i, w := range want {
		assert.Equal(t, w.Hash, chunks[i].Hash, "第 %d 块与整条重建一致", i)
		for _, it := range w.Items {
			body += it.Content + "\n"
		}
	}
	return body
}

// 模拟旧版已经写过带附件的块。升级后首次追加失败，再重试、整条重建，都不应为清洗旧消息而重发旧块。
func TestWriterTailsAcrossUpgrade(t *testing.T) {
	e := newEnv(t, true)
	e.enable(t)
	e.thread(t, "x", "work", "idle", 0, time.Hour)
	c := &chain{e: e}
	const tail = "\n\n<oryn-attachments>\nThe user attached these files. They are stored outside the repository; read them when relevant and do not copy them into the repository unless asked.\n- /home/user/a.png (image/png, 3 bytes)\n</oryn-attachments>"
	c.say(t, "user", "旧要求"+tail)
	for range 4 {
		c.say(t, "user", strings.Repeat("字", 1500))
		c.say(t, "assistant", "好")
	}
	// 先按旧规则写入，再还原成没有清洗分界的旧版进度。
	e.exec(t, `INSERT INTO owner_memory_sources(thread_id, kind, created_at, updated_at, progress) VALUES ('x','thread',1,1,'{"clean_from":10}')`)
	require.Equal(t, 1, c.scan(t))
	require.Contains(t, e.hs.retains[0][0]["content"], "a.png")
	e.exec(t, `UPDATE owner_memory_sources SET progress = NULL WHERE thread_id = 'x'`)
	c.say(t, "user", "新要求"+tail)
	e.setFake(func(f *fakeHS) { f.failRetain = true })
	require.Zero(t, c.scan(t))
	e.setFake(func(f *fakeHS) { f.failRetain = false })
	require.Equal(t, 1, c.scan(t))
	require.Equal(t, 2, e.retainCount())
	assert.NotContains(t, e.hs.retainedDocs(1), "thread:x:0")
	require.Len(t, e.hs.retains[1], 1)
	body := e.hs.retains[1][0]["content"].(string)
	assert.Equal(t, 1, strings.Count(body, "主人：新要求"))
	assert.NotContains(t, body, "a.png")
	e.exec(t, `UPDATE threads SET transcript_rev = transcript_rev + 1 WHERE id = 'x'`)
	require.Equal(t, 1, e.scan(t))
	assert.Equal(t, 2, e.retainCount())
	assert.Empty(t, e.hs.deletes)
}

// 主人用技能提问的几轮边写边存：他写的要求与每轮的答复各自留全，写进去的与直接整条重建的相同；整个线程只靠技能提问也一样。
func TestWriterOwnerSkillTurns(t *testing.T) {
	for _, c := range []struct {
		name, kind string
		before     int // 之前的普通回合数
	}{{"工作线程", "work", 16}, {"对话", "assistant", 16}, {"只靠技能的工作线程", "work", 0}, {"只靠技能的对话", "assistant", 0}} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, true)
			e.enable(t)
			e.thread(t, "x", c.kind, "idle", c.before, time.Hour)
			ch := &chain{e: e}
			if c.before > 0 {
				require.Equal(t, 1, e.scan(t))
				leaf := fmt.Sprintf("e%d", 2*c.before-1)
				ch.leaf = &leaf
			}
			var want []string
			for i := range 8 {
				ask, answer := fmt.Sprintf("第 %d 次要求", i), fmt.Sprintf("第 %d 次技能", i)+strings.Repeat("答", 590)
				want = append(want, "主人："+ask, answer)
				ch.skill(t, "技能正文", ask)
				ch.say(t, "assistant", answer)
				require.Equal(t, 1, ch.scan(t))
			}
			body := ch.requireBuilt(t, c.kind)
			for _, s := range want {
				assert.Contains(t, body, s)
			}
			assert.NotContains(t, body, "技能正文")
		})
	}
}

// 排除的项目里，用技能说的话同样不写入。
func TestWriterOwnerSkillExcludedProject(t *testing.T) {
	e := newEnv(t, true)
	e.enable(t)
	e.exec(t, `INSERT INTO projects (id, name, created_at, updated_at) VALUES ('p', '项目', 1, 1)`)
	e.thread(t, "x", "work", "idle", 0, time.Hour)
	e.exec(t, `UPDATE threads SET project_id = 'p' WHERE id = 'x'`)
	_, err := e.svc.PutExclusion(context.Background(), apigen.OwnerMemoryExclusionProject, "p")
	require.NoError(t, err)
	c := &chain{e: e}
	c.skill(t, "技能正文", "只看登录")
	c.say(t, "assistant", "看完了")
	require.Equal(t, 0, c.scan(t))
	require.Zero(t, e.retainCount())
}

// 最后一条答复自成一块，之后被更短的一条顶替、放得进前一块：不论停在读完时还是读到预算时，都与整条重建相同。
func TestWriterLastUnitShrinks(t *testing.T) {
	for _, c := range []struct {
		name   string
		before int // 前面主人消息的条数；196 条让一页载荷正好停在那条答复上
		budget int
		first  int // 顶替之前的一次扫描写完几个来源
	}{
		{"读完之后又来", 0, 32 << 20, 1},
		{"停在预算处", 196, 1, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			defer ownermem.SetBudgets(c.budget, 1<<20, 1<<20)()
			e := newEnv(t, true)
			e.enable(t)
			e.thread(t, "x", "assistant", "idle", 0, time.Hour)
			ch := &chain{e: e}
			for range c.before {
				ch.say(t, "user", strings.Repeat("前", 1000))
			}
			ch.say(t, "user", strings.Repeat("问", 1800))
			ch.say(t, "assistant", strings.Repeat("甲", 600))
			ch.skill(t, "技能正文", "")
			ch.say(t, "assistant", strings.Repeat("乙", 600))
			tail := func() {
				ch.say(t, "user", "[Oryn scheduled run]")
				ch.say(t, "assistant", "收到")
			}
			if c.first == 0 {
				tail() // 已经在转录里，只是这一轮读不到
			}
			require.Equal(t, c.first, ch.scan(t))
			if c.first == 1 {
				tail()
			}
			for i := 0; ch.scan(t) == 0; i++ {
				require.Less(t, i, 10)
			}
			assert.Contains(t, ch.requireBuilt(t, "assistant"), "助手：收到")
		})
	}
}

// 技能正文不写入，再大也不占读取预算：否则一直没有新主人消息的线程会因为定稿不了一块而写不进去。
func TestWriterSkillBodyOutsideBudget(t *testing.T) {
	defer ownermem.SetBudgets(4000, 1<<20, 1<<20)()
	e := newEnv(t, true)
	e.enable(t)
	e.thread(t, "x", "work", "idle", 0, time.Hour)
	c := &chain{e: e}
	c.say(t, "user", "问")
	for range 101 { // 超过一页载荷
		c.skill(t, strings.Repeat("s", 1000), "")
		c.say(t, "assistant", "好")
	}
	require.Equal(t, 1, c.scan(t))
	c.requireBuilt(t, "work")
}

// 增量写入（从最后一块重建）与整条重建结果一致：工作线程与助手对话两种分块都验证。
func TestWriterIncrementalMatchesFullRebuild(t *testing.T) {
	for _, kind := range []string{"work", "assistant"} {
		t.Run(kind, func(t *testing.T) {
			e := newEnv(t, true)
			e.enable(t)
			e.thread(t, "x", kind, "idle", 16, time.Hour)
			require.Equal(t, 1, e.scan(t))
			for round := range 3 {
				e.now = e.now.Add(2 * time.Hour)
				e.turns(t, "x", 16+round*3, 3)
				e.touch(t, "x", time.Hour)
				require.Equal(t, 1, e.scan(t))
			}
			e.requireSameAsFullRebuild(t, "x")
		})
	}
}
