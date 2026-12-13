package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/gate"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// fakeSummary 是可控的摘要模型：每次调用先报告到 called，再等 release（nil 表示立即返回）。
type fakeSummary struct {
	mu       sync.Mutex
	text     string
	err      error
	calls    int
	refs     []gate.ModelRef
	timeouts []time.Duration
	called   chan struct{}
	release  chan struct{}
}

func (m *fakeSummary) Models(context.Context) ([]gate.ModelRef, error) {
	return []gate.ModelRef{{Provider: "p", ID: "small"}}, nil
}

func (m *fakeSummary) CallTool(ctx context.Context, ref gate.ModelRef, _, _ string, _ gate.ToolSpec, timeout time.Duration) (json.RawMessage, error) {
	m.mu.Lock()
	m.calls++
	m.refs = append(m.refs, ref)
	m.timeouts = append(m.timeouts, timeout)
	text, err, called, release := m.text, m.err, m.called, m.release
	m.mu.Unlock()
	if called != nil {
		called <- struct{}{}
	}
	if release != nil {
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]string{"summary": text})
}

func (m *fakeSummary) callCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

// summaryFixture 建好所有者（通知摘要按 enabled / timeoutSec 设置）、接上 m，并建一条带 assistant 回复的线程。
func summaryFixture(t *testing.T, m *fakeSummary, enabled bool, timeoutSec int64) (*fixture, string) {
	f := newFixture(t)
	require.NoError(t, f.st.Q.CreateOwner(f.ctx, db.CreateOwnerParams{DisplayName: "o", UserHandle: []byte("h"), CreatedAt: 1}))
	on := int64(0)
	if enabled {
		on = 1
	}
	_, err := f.st.Q.SetOwnerNotificationSummary(f.ctx, db.SetOwnerNotificationSummaryParams{NotifySummary: on, NotifySummaryTimeoutMs: timeoutSec * 1000})
	require.NoError(t, err)
	f.s.SetSummaryModel(m)
	id := f.thread("t")
	f.reply(id, 1, "## 结果\n- **PR #57** 已合并\n- CI 全绿")
	return f, id
}

// reply 写入一条 assistant 回复条目（seq 越大越新）。
func (f *fixture) reply(threadID string, seq int64, text string) {
	f.t.Helper()
	line, err := json.Marshal(map[string]any{"type": "message", "id": fmt.Sprintf("a%d", seq),
		"message": map[string]any{"role": "assistant", "content": []map[string]string{{"type": "text", "text": text}}}})
	require.NoError(f.t, err)
	_, err = f.st.Q.UpsertEntry(f.ctx, db.UpsertEntryParams{ThreadID: threadID, File: "s.jsonl", EntryID: fmt.Sprintf("a%d", seq), Type: "message",
		Ts: new(seq), Payload: line})
	require.NoError(f.t, err)
}

// summaryOf 返回线程完成通知定时器上的后台总结。
func (f *fixture) summaryOf(threadID string) *summaryJob {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	pt := f.s.timers[threadID][timerKey{kind: KindDone}]
	require.NotNil(f.t, pt)
	return pt.sum
}

func (f *fixture) settle(threadID string) {
	f.s.StateChanged(threads.StateEvent{ThreadID: threadID, Prev: threads.StateWorking, State: threads.StateIdle})
}

// drainWake 清掉已有的唤醒信号；waitWake 等下一次唤醒（入队）。
func (f *fixture) drainWake() {
	select {
	case <-f.s.wake:
	default:
	}
}

func (f *fixture) waitWake() {
	f.t.Helper()
	select {
	case <-f.s.wake:
	case <-time.After(5 * time.Second):
		f.t.Fatal("没有等到入队")
	}
}

const plainBody = "结果\n• PR #57 已合并\n• CI 全绿"

func TestSummaryUsedWhenReadyBeforeDebounce(t *testing.T) {
	m := &fakeSummary{text: "PR #57 已合并，CI 全绿"}
	f, id := summaryFixture(t, m, true, 8)
	f.settle(id)
	<-f.summaryOf(id).done
	f.flush()
	ns := f.notifications()
	require.Len(t, ns, 1)
	assert.Equal(t, "PR #57 已合并，CI 全绿", ns[0].Body)
	m.mu.Lock()
	defer m.mu.Unlock()
	require.Len(t, m.timeouts, 1)
	assert.LessOrEqual(t, m.timeouts[0], 8*time.Second, "单次调用受设置的超时约束")
	assert.Greater(t, m.timeouts[0], 7*time.Second)
}

// 去抖到点时总结还没好：不在 emit 里等，也不先发确定性摘要；总结结束后再入队。
func TestDebounceWaitsForRunningSummary(t *testing.T) {
	m := &fakeSummary{text: "PR 已合并", called: make(chan struct{}, 1), release: make(chan struct{})}
	f, id := summaryFixture(t, m, true, 8)
	f.settle(id)
	<-m.called
	f.drainWake()
	f.flush()
	assert.Empty(t, f.notifications(), "总结未结束时不入队")

	close(m.release)
	f.waitWake()
	f.s.processEvents(f.ctx)
	ns := f.notifications()
	require.Len(t, ns, 1)
	assert.Equal(t, "PR 已合并", ns[0].Body)
}

func TestSummaryFallbacks(t *testing.T) {
	t.Run("关闭时不调模型", func(t *testing.T) {
		m := &fakeSummary{text: "x"}
		f, id := summaryFixture(t, m, false, 8)
		f.settle(id)
		<-f.summaryOf(id).done
		f.flush()
		ns := f.notifications()
		require.Len(t, ns, 1)
		assert.Equal(t, plainBody, ns[0].Body)
		assert.Zero(t, m.callCount())
	})

	t.Run("模型失败用确定性摘要", func(t *testing.T) {
		m := &fakeSummary{err: errors.New("boom")}
		f, id := summaryFixture(t, m, true, 8)
		f.settle(id)
		<-f.summaryOf(id).done
		f.flush()
		ns := f.notifications()
		require.Len(t, ns, 1)
		assert.Equal(t, plainBody, ns[0].Body)
	})

	t.Run("总结之后又有新回复：不用过期的总结", func(t *testing.T) {
		m := &fakeSummary{text: "旧结论"}
		f, id := summaryFixture(t, m, true, 8)
		f.settle(id)
		<-f.summaryOf(id).done
		f.reply(id, 2, "**新结论**")
		f.flush()
		ns := f.notifications()
		require.Len(t, ns, 1)
		assert.Equal(t, "新结论", ns[0].Body)
	})

	t.Run("模型输出里的 Markdown 也转成纯文本", func(t *testing.T) {
		m := &fakeSummary{text: "**PR #57** 已合并"}
		f, id := summaryFixture(t, m, true, 8)
		f.settle(id)
		<-f.summaryOf(id).done
		f.flush()
		require.Len(t, f.notifications(), 1)
		assert.Equal(t, "PR #57 已合并", f.notifications()[0].Body)
	})
}

// 设置里的模型与思考档位：选了模型就只用它；没选时用 SummaryModel.Models（default 角色），同样带上档位。
func TestSummaryModelSetting(t *testing.T) {
	for _, tc := range []struct {
		name         string
		model, level *string
		want         gate.ModelRef
	}{
		{"选了模型", new("acme/notify-mini"), new("low"), gate.ModelRef{Provider: "acme", ID: "notify-mini", Level: "low"}},
		{"没选模型时用 default", nil, new("off"), gate.ModelRef{Provider: "p", ID: "small", Level: "off"}},
		{"都没设", nil, nil, gate.ModelRef{Provider: "p", ID: "small"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &fakeSummary{text: "PR 已合并"}
			f, id := summaryFixture(t, m, true, 8)
			_, err := f.st.Q.SetOwnerNotificationSummary(f.ctx, db.SetOwnerNotificationSummaryParams{
				NotifySummary: 1, NotifySummaryTimeoutMs: 8000, NotifySummaryModel: tc.model, NotifySummaryThinkingLevel: tc.level})
			require.NoError(t, err)
			f.settle(id)
			<-f.summaryOf(id).done
			m.mu.Lock()
			defer m.mu.Unlock()
			assert.Equal(t, []gate.ModelRef{tc.want}, m.refs)
		})
	}
}

// 主人在总结期间看了线程：定时器连同总结一起取消，总结结束后也不复活通知。
func TestSeenCancelsSummary(t *testing.T) {
	m := &fakeSummary{text: "x", called: make(chan struct{}, 1), release: make(chan struct{})}
	f, id := summaryFixture(t, m, true, 8)
	f.settle(id)
	job := f.summaryOf(id)
	<-m.called
	f.s.Seen(id)
	<-job.done
	f.flush()
	assert.Empty(t, f.notifications())
	assert.Empty(t, job.text, "取消后不采用结果")
}
