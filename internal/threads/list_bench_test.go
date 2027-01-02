package threads

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/storetest"
)

// 混合新旧线程，模拟 WS 首屏、未归档列表及按项目筛选。旧线程的归档清单不属于 API 摘要。
func BenchmarkThreadList(b *testing.B) {
	ctx := b.Context()
	st := storetest.Open(b, ctx, b.TempDir())
	b.Cleanup(func() { _ = st.Close() })
	_, err := st.DB.ExecContext(ctx, `
		INSERT INTO providers(id,name,token_hash,created_at) VALUES('p','local','p',1);
		INSERT INTO orbs(id,provider_id,type,cpus,memory_mb,image,state,state_changed_at,token_hash,created_at)
		VALUES('o','p','m',2,1024,'i','deleted',2,'o',1);
		INSERT INTO projects(id,name,shallow_clone,created_at,updated_at) VALUES('project','test',1,1,1);
		WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<500)
		INSERT INTO workspace_archives(id,orb_id,provider_id,type,purpose,state,started_at,ready_at,manifest)
		-- JSON 外壳占 23 字节，补足为 4096 字节的清单。
		SELECT 'a'||i,'o','p','m','reclaim','ready',1,2,CAST(printf('{"version":2,"data":"%04073d"}',i) AS BLOB)
		FROM n WHERE i%10<>0;
		WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<500)
		INSERT INTO threads(id,title,title_source,state,state_changed_at,session_dir,created_at,updated_at,kind,archived_at,workspace_archive_id,project_id)
		SELECT 't'||i,'thread '||i,'auto','idle',1,'d',i,i,'work',CASE WHEN i%10<>0 THEN i END,
			CASE WHEN i%10<>0 THEN 'a'||i END, CASE WHEN i%100=0 THEN 'project' END FROM n;`)
	require.NoError(b, err)
	s := &Service{st: st}
	for _, tc := range []struct {
		name string
		want int
		f    ListFilter
	}{
		{"index", 500, ListFilter{Kind: "all"}},
		{"active", 50, ListFilter{}},
		{"project", 5, ListFilter{Project: "project"}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			for b.Loop() {
				rows, err := s.list(ctx, tc.f, tc.name == "index")
				if err != nil || len(rows) != tc.want {
					b.Fatalf("线程数 %d，预期 %d：%v", len(rows), tc.want, err)
				}
			}
		})
	}
}

// 过滤不影响子线程计数；归档、隐藏以及标签里的 SQL 通配符均不能改变列表语义。
func TestThreadListFilteredSummary(t *testing.T) {
	f := newFixture(t, Config{})
	for _, id := range []string{"parent", "child", "hidden", "pinned"} {
		f.seedEntries(id, 0)
	}
	_, err := f.st.DB.Exec(`UPDATE threads SET parent_thread_id='parent', archived_at=5, pinned=1 WHERE id='child';
		UPDATE threads SET parent_thread_id='parent', hidden=1, state='working' WHERE id='hidden';
		UPDATE threads SET pinned=1 WHERE id='pinned';
		INSERT INTO thread_labels(thread_id,label) VALUES('parent','Ä_%')`)
	require.NoError(t, err)
	list, err := f.s.List(f.ctx, ListFilter{Q: "ä_%", Project: "none", State: "idle"})
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.Equal(t, "parent", list[0].ID)
	require.Equal(t, [2]int{2, 1}, childCountPair(list[0]))
	idx, err := f.s.Index(f.ctx)
	require.NoError(t, err)
	var got []string
	for _, th := range idx {
		got = append(got, th.ID)
	}
	require.Equal(t, []string{"pinned", "parent", "child"}, got)
}

func TestListWorkspaceLatestOperation(t *testing.T) {
	f := newFixture(t, Config{})
	f.seedEntries("saved", 0)
	_, err := f.st.DB.Exec(`INSERT INTO workspace_archives(id,orb_id,provider_id,type,purpose,state,started_at,ready_at,size_bytes)
		VALUES('arc',?,'p','m','reclaim','ready',1,2,42);
		UPDATE threads SET workspace_archive_id='arc' WHERE id='saved';
		INSERT INTO swap_ops(id,kind,stage,target_provider,target_type,requested_by,created_at,updated_at,finished_at,archive_id,error)
		VALUES('a','restore','failed','p','m','owner',3,3,4,'arc','failure'),('b','transfer','done','p','m','owner',3,3,4,'arc',NULL)`, f.orb("ready"))
	require.NoError(t, err)
	for _, state := range []string{"saved", "restore_failed", "restoring"} {
		switch state {
		case "restore_failed":
			_, err = f.st.DB.Exec(`DELETE FROM swap_ops WHERE id='b'`)
		case "restoring":
			_, err = f.st.DB.Exec(`UPDATE swap_ops SET stage='import', finished_at=NULL WHERE id='a'`)
		}
		require.NoError(t, err)
		list, err := f.s.List(f.ctx, ListFilter{})
		require.NoError(t, err)
		require.Len(t, list, 1)
		w := list[0].Workspace
		require.NotNil(t, w)
		require.EqualValues(t, state, w.State)
		require.EqualValues(t, 42, w.SizeBytes)
		if state == "restore_failed" {
			require.Equal(t, new("failure"), w.Error)
		} else {
			require.Nil(t, w.Error)
		}
		single, err := f.s.Get(f.ctx, "saved")
		require.NoError(t, err)
		require.Equal(t, single, list[0])
	}
}
