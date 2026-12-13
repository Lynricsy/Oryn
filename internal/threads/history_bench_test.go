package threads

import (
	"fmt"
	"math"
	"strconv"
	"testing"

	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// 模拟长会话：每千条一次模型变更，其余为有父指针的普通消息。建库不计时。
func BenchmarkHistoryWindow(b *testing.B) {
	ctx := b.Context()
	st, err := store.Open(ctx, b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	s := &Service{st: st}
	for _, n := range []int{1200, 12000} {
		id := fmt.Sprintf("T-%d", n)
		if err := st.Q.CreateThread(ctx, db.CreateThreadParams{Kind: "work", ID: id, TitleSource: "auto", State: "idle", SessionDir: "/x"}); err != nil {
			b.Fatal(err)
		}
		_, err := st.DB.ExecContext(ctx, `WITH RECURSIVE nums(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM nums WHERE i < ?)
			INSERT INTO entries(thread_id,seq,file,entry_id,parent_id,type,payload)
			SELECT ?,i,'s.jsonl','e'||i,CASE WHEN i>1 THEN 'e'||(i-1) END,
			CASE WHEN i%1000=1 THEN 'model_change' ELSE 'message' END,
			CASE WHEN i%1000=1 THEN CAST('{"type":"model_change","provider":"p","modelId":"m"}' AS BLOB)
			ELSE CAST('{"type":"message","message":{"role":"assistant","content":"hello"}}' AS BLOB) END FROM nums`, n, id)
		if err != nil {
			b.Fatal(err)
		}
		leaf := "e" + strconv.Itoa(n)
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			for _, mode := range []string{"trail", "repeat"} {
				b.Run(mode, func(b *testing.B) {
					th := &thread{id: id, leaf: &leaf}
					for b.Loop() {
						if mode == "trail" {
							th.trailSeqs = nil
						}
						trail, err := s.windowTrailLocked(ctx, th, int64(n-600))
						if err != nil || len(trail) != (n-600+999)/1000 {
							b.Fatalf("窗口前来源记录：%d, %v", len(trail), err)
						}
					}
				})
			}
			b.Run("links", func(b *testing.B) {
				for b.Loop() {
					links, err := st.MainBranchLinks(ctx, id, math.MaxInt64)
					if err != nil || len(links) != n {
						b.Fatal(err)
					}
				}
			})
			b.Run("branch", func(b *testing.B) {
				links, err := st.MainBranchLinks(ctx, id, math.MaxInt64)
				if err != nil {
					b.Fatal(err)
				}
				for b.Loop() {
					if len(transcript.ActiveBranch(links, &leaf)) != n {
						b.Fatal("分支不完整")
					}
				}
			})
			b.Run("replay600", func(b *testing.B) {
				for b.Loop() {
					for after := n - 600; after < n; after += 200 {
						page, err := s.EntriesRange(ctx, id, int64(after), int64(n), 200)
						if err != nil || len(page) != 200 {
							b.Fatal(err)
						}
					}
				}
			})
		})
	}
}
