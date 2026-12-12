package api_test

import (
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store"
)

// 包含列表查询、视图装配与 JSON 响应；同一 provider 上每台机器各有一个线程。
func BenchmarkOrbList(b *testing.B) {
	for _, count := range []int{1, 50} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			st, err := store.Open(b.Context(), b.TempDir())
			require.NoError(b, err)
			b.Cleanup(func() { _ = st.Close() })
			_, err = st.DB.Exec(`INSERT INTO providers(id,name,token_hash,created_at,orb_types)
				VALUES('p','local','p',1,'[{"name":"m","features":["docker"]}]')`)
			require.NoError(b, err)
			_, err = st.DB.Exec(`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<?)
				INSERT INTO orbs(id,provider_id,type,cpus,memory_mb,image,state,state_changed_at,token_hash,created_at)
				SELECT 'o'||i,'p','m',2,1024,'i','ready',1,'o'||i,i FROM n`, count)
			require.NoError(b, err)
			_, err = st.DB.Exec(`INSERT INTO threads(id,orb_id,title,title_source,state,state_changed_at,session_dir,created_at,updated_at,kind)
				SELECT 't'||id,id,'title','auto','idle',1,'d',1,1,'work' FROM orbs`)
			require.NoError(b, err)
			s := &api.Server{Deps: api.Deps{Store: st}}
			r := httptest.NewRequest("GET", "/api/v1/orbs", nil)
			for b.Loop() {
				w := httptest.NewRecorder()
				s.ListOrbs(w, r, apigen.ListOrbsParams{})
				if w.Code != 200 {
					b.Fatal(w.Body.String())
				}
			}
		})
	}
}
