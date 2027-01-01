package store

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestHeldAnswersMigration(t *testing.T) {
	ctx := t.Context()
	s := openTemp(t, t.TempDir())
	p := githubProvider(t, s)
	downTo(ctx, t, p, 206)
	_, err := s.DB.Exec(`INSERT INTO threads(id,state,state_changed_at,session_dir,created_at,updated_at) VALUES ('test','idle',1,'d',1,1)`)
	require.NoError(t, err)
	for range 2 {
		_, err = p.UpTo(ctx, 208)
		require.NoError(t, err)
		const insert = `INSERT INTO held_answers(id,thread_id,kind,request_id,key,state,body_enc,held_at,send_at) VALUES (?,'test','ui','r',?,'held',x'01',1,3001)`
		_, err = s.DB.Exec(insert, "id", "key")
		require.NoError(t, err)
		_, err = s.DB.Exec(insert, "id2", "key2")
		require.ErrorContains(t, err, "UNIQUE")
		_, err = s.DB.Exec(`UPDATE held_answers SET state='sent',settled_at=3`)
		require.ErrorContains(t, err, "CHECK")
		_, err = s.DB.Exec(`DELETE FROM threads WHERE id='test'`)
		require.NoError(t, err)
		var n int
		require.NoError(t, s.DB.QueryRow(`SELECT count(*) FROM held_answers`).Scan(&n))
		require.Zero(t, n)
		downTo(ctx, t, p, 206)
		_, err = s.DB.Exec(`INSERT INTO threads(id,state,state_changed_at,session_dir,created_at,updated_at) VALUES ('test','idle',1,'d',1,1)`)
		require.NoError(t, err)
	}
}
