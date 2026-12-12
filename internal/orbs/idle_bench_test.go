package orbs

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/jobs"
	"github.com/Lynricsy/Oryn/internal/store"
)

func BenchmarkEvaluateIdle(b *testing.B) {
	ctx := b.Context()
	st, err := store.Open(ctx, b.TempDir())
	require.NoError(b, err)
	b.Cleanup(func() { _ = st.Close() })
	_, err = st.DB.Exec(`INSERT INTO providers(id,name,token_hash,created_at) VALUES('p','local','p',1);
		WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<100)
		INSERT INTO orbs(id,provider_id,type,cpus,memory_mb,image,state,state_changed_at,token_hash,created_at)
		SELECT 'o'||i,'p','m',2,1024,'i','ready',unixepoch()*1000,'o'||i,i FROM n;
		INSERT INTO threads(id,orb_id,title,title_source,state,state_changed_at,session_dir,created_at,updated_at,kind)
		SELECT 't'||id,id,'title','auto','idle',1,'d',1,1,'work' FROM orbs`)
	require.NoError(b, err)
	s := New(Config{Idle: config.Idle{AgentIdle: config.Duration(time.Hour), UserIdle: config.Duration(time.Hour)}}, st, jobs.New(st), nil, nil)
	b.Cleanup(s.Close)
	for b.Loop() {
		s.EvaluateIdle(ctx)
	}
}
