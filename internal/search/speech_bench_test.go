package search

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store"
)

// 主线长期追加后工具发言和兜底发言的落库成本。事务回滚以便每次都在相同历史上测量。
func BenchmarkSpeechIndex(b *testing.B) {
	ctx := b.Context()
	st, err := store.Open(ctx, b.TempDir())
	require.NoError(b, err)
	b.Cleanup(func() { _ = st.Close() })
	_, err = st.DB.Exec(`INSERT INTO threads(id,kind,main,state_changed_at,session_dir,created_at,updated_at)
		VALUES('a','assistant',1,1,'d',1,1);
		WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<1500)
		INSERT INTO entries(thread_id,seq,file,entry_id,type,payload)
		SELECT 'a',i,'s.jsonl','e'||i,'custom',zeroblob(4096) FROM n;
		INSERT INTO entries(thread_id,seq,file,entry_id,type,payload,ts) VALUES('a',1501,'s.jsonl','anchor','message',
		CAST('{"message":{"role":"assistant","content":[{"type":"toolCall","name":"tell_owner","id":"call"}]}}' AS BLOB),9000000000000)`)
	require.NoError(b, err)
	for _, source := range []string{"tool", "fallback"} {
		b.Run(source, func(b *testing.B) {
			for b.Loop() {
				tx, err := st.DB.BeginTx(ctx, nil)
				if err != nil {
					b.Fatal(err)
				}
				_, err = tx.Exec(`INSERT INTO main_messages(id,thread_id,bot_id,text,source,tool_call_id,anchor_entry_id,created_at)
					VALUES('m','a','bot_primary','result',?,'call','anchor',1)`, source)
				if err != nil {
					b.Fatal(err)
				}
				if err := tx.Rollback(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
