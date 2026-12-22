package coord

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/threads/threadstest"
)

func contentService(t testing.TB) (*Service, db.Thread) {
	t.Helper()
	ctx := t.Context()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, st.Close()) })
	o, err := threadstest.NewOrbs(st, "", t.TempDir())
	require.NoError(t, err)
	t.Cleanup(o.Close)
	th := threads.New(threads.Config{}, st, o)
	t.Cleanup(th.Close)
	require.NoError(t, st.Q.CreateThread(ctx, db.CreateThreadParams{
		ID: "work", Kind: threads.KindWork, State: threads.StateIdle, TitleSource: "auto", SessionDir: "/a", CreatedAt: 1, UpdatedAt: 1,
	}))
	row, err := st.Q.GetThread(ctx, "work")
	require.NoError(t, err)
	return &Service{st: st, th: th}, row
}

func TestReadMessagesAcrossFiles(t *testing.T) {
	s, th := contentService(t)
	ctx := t.Context()
	add := func(file, id, parent, role, text string) {
		t.Helper()
		p := db.UpsertEntryParams{ThreadID: th.ID, File: file, EntryID: id, Type: "message",
			Payload: []byte(fmt.Sprintf(`{"message":{"role":%q,"content":%q}}`, role, text))}
		if parent != "" {
			p.ParentID = &parent
		}
		_, err := s.st.Q.UpsertEntry(ctx, p)
		require.NoError(t, err)
	}
	// 活动分支上的可见消息顺序是 1, 5, 2, 3。旧文件末条迟到，parent 指向废弃分支。
	add("a.jsonl", "u", "", "user", "first")
	add("b.jsonl", "u", "", "user", "second")
	add("b.jsonl", "answer", "u", "assistant", "latest")
	add("a.jsonl", "tool", "u", "toolResult", "hidden")
	add("a.jsonl", "reply", "tool", "assistant", "earlier")
	add("a.jsonl", "abandoned", "u", "assistant", "discarded")
	_, err := s.st.Q.UpsertEntry(ctx, db.UpsertEntryParams{ThreadID: th.ID, File: "a.jsonl", EntryID: "usage", ParentID: new("abandoned"),
		Type: "model_usage", Payload: []byte(`{"activeLeafId":"reply"}`)})
	require.NoError(t, err)
	add("b.jsonl", "blank", "answer", "assistant", "  ")
	for _, tc := range []struct {
		name           string
		around, before *int64
		want           []int64
	}{
		{"tail", nil, nil, []int64{2, 3}},
		{"before", nil, new(int64(4)), []int64{1}},
		{"around", new(int64(4)), nil, []int64{1, 5}},
		{"around start", new(int64(1)), nil, []int64{1, 5}},
		{"before hidden", nil, new(int64(8)), []int64{2, 3}},
		{"hidden anchor", new(int64(8)), nil, []int64{3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			visible, err := s.messageText(ctx, th, nil)
			require.NoError(t, err)
			page, err := s.readMessages(ctx, th, 2, tc.around, tc.before, visible)
			require.NoError(t, err)
			var got []int64
			for _, m := range page.Messages {
				got = append(got, m.Seq)
			}
			require.Equal(t, tc.want, got)
		})
	}
	text, err := s.lastAssistantText(ctx, th, maxInfoRunes)
	require.NoError(t, err)
	require.Equal(t, "latest", text)
}

// 模拟 thread.wait 查询有大量工具结果的工作线程；每十条有一条可见回答。
func BenchmarkBranchRead(b *testing.B) {
	for _, count := range []int{500, 2000} {
		b.Run(strconv.Itoa(count), func(b *testing.B) {
			s, th := contentService(b)
			ctx := b.Context()
			tool := []byte(`{"message":{"role":"toolResult","content":"` + strings.Repeat("x", 8192) + `"}}`)
			answer := []byte(`{"message":{"role":"assistant","content":"done"}}`)
			require.NoError(b, s.st.BatchTx(ctx, count, func(q *db.Queries) error {
				p := db.UpsertEntryParams{ThreadID: th.ID, File: "main.jsonl", Type: "message"}
				for i := 1; i <= count; i++ {
					p.EntryID, p.Payload = strconv.Itoa(i), tool
					if i%10 == 0 {
						p.Payload = answer
					}
					if _, err := q.UpsertEntry(ctx, p); err != nil {
						return err
					}
					p.ParentID = new(p.EntryID)
				}
				return nil
			}))
			b.Run("threadInfo", func(b *testing.B) {
				for b.Loop() {
					info, err := s.threadInfo(ctx, th.ID)
					if err != nil || info.LastAssistantText == nil || *info.LastAssistantText != "done" {
						b.Fatalf("threadInfo: %+v, %v", info, err)
					}
				}
			})
			b.Run("recent", func(b *testing.B) {
				for b.Loop() {
					page, err := s.recentMessages(ctx, th, 6)
					if msgs := page.Messages; err != nil || len(msgs) != 6 || msgs[0].Seq != int64(count-50) {
						b.Fatalf("recent: %+v, %v", page, err)
					}
				}
			})
		})
	}
}
