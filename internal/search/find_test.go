package search

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// linked 写一条带父指针的主会话消息。
func (f *fixture) linked(thread, id, parent, role, text string) {
	f.t.Helper()
	var p *string
	if parent != "" {
		p = &parent
	}
	ts := int64(1000)
	payload := fmt.Sprintf(`{"type":"message","id":%q,"message":{"role":%q,"content":%q}}`, id, role, text)
	_, err := f.st.Q.UpsertEntry(f.ctx, db.UpsertEntryParams{
		ThreadID: thread, File: "s.jsonl", EntryID: id, ParentID: p, Type: "message", Ts: &ts, Payload: []byte(payload),
	})
	require.NoError(f.t, err)
}

func (f *fixture) find(thread, q string) []string {
	f.t.Helper()
	res, err := f.svc.FindInThread(f.ctx, thread, q)
	require.NoError(f.t, err)
	ids := []string{}
	for _, h := range res.Hits {
		ids = append(ids, h.EntryID)
	}
	return ids
}

func TestFindInThread(t *testing.T) {
	f := newFixture(t)
	f.thread("T-a", 1)
	f.thread("T-b", 2)
	f.linked("T-a", "a1", "", "user", "请部署 Gateway 服务")
	f.linked("T-a", "a2", "a1", "assistant", "deploy the **gateway\nnow** please")
	f.linked("T-a", "dropped", "a2", "user", "gateway on the abandoned branch")
	f.linked("T-a", "a3", "a2", "user", "the now deploy")
	// 分叉带过来的同一条消息在分叉里也要能找到
	f.linked("T-b", "a1", "", "user", "请部署 Gateway 服务")

	require.Equal(t, []string{"a1", "a2"}, f.find("T-a", "gateway"), "按 seq 升序，不含舍弃的分支")
	require.Equal(t, []string{"a1"}, f.find("T-b", "GATEWAY"), "只查这个线程，不做 fork 去重")
	require.Equal(t, []string{"a2"}, f.find("T-a", " deploy  the gateway now please "), "跨行内记号与换行")
	require.Equal(t, []string{"a3"}, f.find("T-a", "now deploy"), "整段逐字匹配，不切词")
	require.Equal(t, []string{"a1"}, f.find("T-a", "部署"), "短词")
	require.Empty(t, f.find("T-a", "没有这句"))

	for i := range findPage + 5 {
		f.linked("T-b", fmt.Sprintf("m%d", i), map[bool]string{true: "a1", false: fmt.Sprintf("m%d", i-1)}[i == 0], "user", "needle")
	}
	require.Len(t, f.find("T-b", "needle"), findPage+5, "读过一批之后继续")

	_, err := f.svc.FindInThread(f.ctx, "T-a", "  ")
	require.ErrorIs(t, err, ErrInvalid)
	_, err = f.svc.FindInThread(f.ctx, "T-none", "x")
	require.ErrorIs(t, err, sql.ErrNoRows)
	f.svc.timeout = time.Nanosecond
	_, err = f.svc.FindInThread(context.Background(), "T-a", "gateway")
	require.ErrorIs(t, err, ErrTimeout, "超时不能当成没找到")
}
