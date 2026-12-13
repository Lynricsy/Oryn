package store

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// 保留 seq 缺口：工具只回看现存最大 seq 的 500 范围，兜底不受范围限制。
func TestSpeechSearchRangeMigration(t *testing.T) {
	ctx := t.Context()
	s := openTemp(t, t.TempDir())
	p := githubProvider(t, s)
	downTo(ctx, t, p, 122)
	_, err := s.DB.Exec(`UPDATE bots SET speech_since=1 WHERE is_primary=1;
		INSERT INTO threads(id,kind,main,state_changed_at,session_dir,created_at,updated_at)
		VALUES('a','assistant',1,1,'d',1,1);
		INSERT INTO entries(thread_id,seq,file,entry_id,type,ts,payload) VALUES
		('a',1,'s','anchor','message',2,CAST('{"message":{"role":"assistant","content":"draft"}}' AS BLOB)),
		('a',2,'s','old','message',3,CAST('{"message":{"role":"assistant","content":[{"type":"toolCall","name":"tell_owner","id":"oldcall"}]}}' AS BLOB)),
		('a',3,'s','new','message',4,CAST('{"message":{"role":"assistant","content":[{"type":"toolCall","name":"tell_owner","id":"newcall"}]}}' AS BLOB)),
		('a',502,'s','end','custom',5,x'00');
		UPDATE threads SET last_seq=1000 WHERE id='a'`)
	require.NoError(t, err)
	for _, version := range []int64{123, 122, 123} {
		if version == 122 {
			downTo(ctx, t, p, 122)
		} else {
			_, err = p.UpTo(ctx, version)
			require.NoError(t, err)
		}
		tx, err := s.DB.BeginTx(ctx, nil)
		require.NoError(t, err)
		_, err = tx.Exec(`INSERT INTO main_messages(id,thread_id,bot_id,text,source,tool_call_id,anchor_entry_id,created_at) VALUES
			('m1','a','bot_primary','outside','tool','oldcall',NULL,6),
			('m2','a','bot_primary','inside','tool','newcall',NULL,7),
			('m3','a','bot_primary','published','fallback',NULL,'anchor',8)`)
		require.NoError(t, err)
		var hits string
		err = tx.QueryRow(`SELECT group_concat(entry_id || ':' || body, ',' ORDER BY seq) FROM search_docs d JOIN search_fts f ON f.rowid=d.id`).Scan(&hits)
		require.NoError(t, err)
		require.Equal(t, "anchor:published,new:inside", hits)
		require.NoError(t, tx.Rollback())
	}
	require.Zero(t, queryInt(ctx, t, s, `SELECT count(*) FROM pragma_foreign_key_check`))
	var status string
	require.NoError(t, s.DB.QueryRow(`PRAGMA integrity_check`).Scan(&status))
	require.Equal(t, "ok", status)
}
