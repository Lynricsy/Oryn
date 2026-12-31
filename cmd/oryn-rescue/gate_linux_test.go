package main

import (
	"database/sql"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store"
)

// 保持写端打开。即使尚未合并 WAL，门禁也必须读到已提交状态。
func newGateDB(t *testing.T) (string, *sql.DB) {
	t.Helper()
	dir := t.TempDir()
	s, err := store.Open(t.Context(), dir)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	gateExec(t, s.DB, `INSERT INTO threads(id,state,state_changed_at,session_dir,created_at,updated_at)
		VALUES ('source','idle',1,'',1,1), ('recipient','idle',1,'',1,1);
		UPDATE threads SET kind='space' WHERE id='recipient'`)
	return dir, s.DB
}

func gateExec(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	_, err := db.ExecContext(t.Context(), query, args...)
	require.NoError(t, err)
}

func requireGateBlocked(t *testing.T, dir string, policy gatePolicy) {
	t.Helper()
	err := checkGate(dir, policy, time.UnixMilli(10001))
	require.Error(t, err)
	require.NotContains(t, err.Error(), "private-")
}

func TestGateOnline(t *testing.T) {
	dir, db := newGateDB(t)
	policy := gatePolicy{ScheduleGuardSeconds: 30}
	idle := func(t *testing.T) {
		t.Helper()
		require.NoError(t, checkGate(dir, policy, time.UnixMilli(10001)))
	}
	idle(t)
	gateExec(t, db, `INSERT INTO providers(id,name,token_hash,created_at) VALUES('p','fixture','unused',1);
		INSERT INTO orbs(id,provider_id,type,cpus,memory_mb,image,state,state_changed_at,token_hash,created_at)
		VALUES('o','p','test',1,1,'','ready',1,'unused',1);
		INSERT INTO schedules(id,mode,kind,timezone,prompt,next_run_at,created_by,created_at,updated_at)
		VALUES('s','new_thread','once','UTC','private-prompt',40002,'user',1,1);
		INSERT INTO thread_sends(thread_id,key,rev,state,created_at) VALUES('source','k',1,'returned',1);
		INSERT INTO assistant_inbox(id,kind,source_id,source_name,thread_id,outcome,body,created_at,delivered_at)
		VALUES('i','schedule','s','','source','completed','private-body',1,2)`)
	idle(t)
	for _, tc := range []struct{ name, busy, clear string }{
		{"archived working", `UPDATE threads SET state='working',archived_at=1`, `UPDATE threads SET state='idle',archived_at=NULL`},
		{"coordinator awaiting input", `UPDATE threads SET state='awaiting_input'`, `UPDATE threads SET state='idle'`},
		{"provisioning", `UPDATE threads SET state='provisioning' WHERE id='source'`, `UPDATE threads SET state='idle'`},
		{"fork", `UPDATE threads SET fork_op=x'01'`, `UPDATE threads SET fork_op=NULL`},
		{"held send", `UPDATE thread_sends SET state='held'`, `UPDATE thread_sends SET state='returned'`},
		{"accepted send", `UPDATE thread_sends SET state='accepted',frame=x'01'`, `UPDATE thread_sends SET state='done',frame=NULL`},
		{"inbox", `UPDATE assistant_inbox SET delivered_at=NULL`, `UPDATE assistant_inbox SET delivered_at=2`},
		{"space message", `INSERT INTO space_messages(id,kind,to_thread,text,created_at) VALUES('m','message','recipient','private-text',1)`, `UPDATE space_messages SET settled_at=2`},
		{"question answer", `INSERT INTO owner_questions(id,thread_id,question,state,created_at,expires_at,settled_at,message) VALUES('q','recipient','','answered',1,2,2,'private-answer')`, `UPDATE owner_questions SET delivered_at=3`},
		{"host tool", `INSERT INTO host_tool_intents(id,thread_id,call_key,tool_name,class,boot_id,state,started_at) VALUES('h','source','c','tool','redo','b','pending',1)`, `UPDATE host_tool_intents SET state='done'`},
		{"recalled send", `INSERT INTO recalled_messages(key,thread_id,queue_id,proc,message,frame,created_at) VALUES('r','source','q','p','private-recall',x'01',1)`, `DELETE FROM recalled_messages`},
		{"check", `INSERT INTO thread_checks(id,thread_id,state,created_at) VALUES('c','source','preparing',1)`, `UPDATE thread_checks SET state='passed'`},
		{"rework", `INSERT INTO thread_reviews(thread_id,enabled,state,changed_at) VALUES('source',1,'fixing',1)`, `UPDATE thread_reviews SET state='passed'`},
		{"orb", `UPDATE orbs SET state='resuming'`, `UPDATE orbs SET state='frozen'`},
		{"provider job", `INSERT INTO jobs(id,provider_id,op,state,created_at) VALUES('j','p','snapshot','claimed',1)`, `UPDATE jobs SET state='succeeded'`},
		{"workspace", `INSERT INTO workspace_archives(id,orb_id,provider_id,type,purpose,state,started_at) VALUES('a','o','p','test','transfer','verifying',1)`, `UPDATE workspace_archives SET state='ready'`},
		{"swap", `INSERT INTO swap_ops(id,kind,stage,target_provider,target_type,requested_by,created_at,updated_at) VALUES('w','snapshot','quiesce','p','test','owner',1,1)`, `UPDATE swap_ops SET stage='done',finished_at=2`},
		{"resize", `INSERT INTO orb_resizes(id,orb_id,thread_id,from_type,to_type,reason,state,created_at) VALUES('z','o','source','a','b','','applying',1)`, `UPDATE orb_resizes SET state='applied'`},
		{"schedule boundary", `UPDATE schedules SET next_run_at=40001`, `UPDATE schedules SET enabled=0`},
		{"schedule run", `INSERT INTO schedule_runs(id,schedule_id,trigger,scheduled_for,started_at,status) VALUES('r','s','schedule',1,1,'needs_input')`, `UPDATE schedule_runs SET status='completed',finished_at=2`},
		{"research", `INSERT INTO research_runs(id,pipeline,status,started_at) VALUES('r','web','running',1)`, `UPDATE research_runs SET status='failed',finished_at=2`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gateExec(t, db, tc.busy)
			defer gateExec(t, db, tc.clear)
			requireGateBlocked(t, dir, policy)
		})
		idle(t)
	}
	gateExec(t, db, `UPDATE threads SET state='awaiting_input' WHERE kind='work'`)
	idle(t)
	for _, seconds := range []int64{-1, math.MaxInt64} {
		requireGateBlocked(t, dir, gatePolicy{ScheduleGuardSeconds: seconds})
	}
}

func TestGateExactExceptions(t *testing.T) {
	dir, db := newGateDB(t)
	// 由原始字节和独立的 Python 序列化生成，覆盖空值、空格、中文和 <&>。
	policy := gatePolicy{
		Startup: map[string]string{"startup": "2f7d83676ebe597b"},
		Reports: map[string]string{"g1": "f20a9c770fc3b96c", "g2": "a91f1be046f229a8"},
	}
	reset := func(t *testing.T) {
		gateExec(t, db, `DELETE FROM threads WHERE id<>'recipient';
			INSERT INTO threads(id,state,state_changed_at,session_dir,created_at,updated_at,archived_at,startup_frames)
			VALUES ('source','idle',1,'',1,1,2,NULL), ('startup','error',1,'',1,1,2,CAST('private-startup<&>消息' AS BLOB));
			INSERT INTO thread_reports(thread_id,report_to,requested_at,gen,sent_at,phase,unconfirmed,note_key,reported_at)
			VALUES ('source','recipient',1,'g1',2,'late',1,'private-note<&>消息',3), ('source','recipient',1,'g2',NULL,'late',1,'',NULL)`)
	}
	reset(t)
	requireGateBlocked(t, dir, gatePolicy{})
	requireGateBlocked(t, dir, gatePolicy{Startup: policy.Startup})
	requireGateBlocked(t, dir, gatePolicy{Reports: policy.Reports})
	require.NoError(t, checkGate(dir, policy, time.UnixMilli(10001)))
	for _, tc := range []struct{ name, change, changedHash string }{
		{"assistant error", `INSERT INTO threads(id,kind,state,state_changed_at,session_dir,created_at,updated_at) VALUES('old','assistant','error',1,'',1,1)`, ""},
		{"startup gone", `DELETE FROM threads WHERE id='startup'`, ""},
		{"startup changed", `UPDATE threads SET startup_frames=x'ff' WHERE id='startup'`, ""},
		{"startup unarchived", `UPDATE threads SET archived_at=NULL WHERE id='startup'`, ""},
		{"startup idle", `UPDATE threads SET state='idle' WHERE id='startup'`, ""},
		{"startup has entry", `INSERT INTO entries(thread_id,seq,file,entry_id,payload) VALUES('startup',1,'a','e',x'01')`, ""},
		{"extra startup", `UPDATE threads SET startup_frames=x'01' WHERE id='recipient'`, ""},
		{"source unarchived", `UPDATE threads SET archived_at=NULL WHERE id='source'`, ""},
		{"source not idle", `UPDATE threads SET state='error' WHERE id='source'`, ""},
		{"report gone", `DELETE FROM thread_reports WHERE gen='g1'`, ""},
		{"report changed", `UPDATE thread_reports SET next_at=42 WHERE gen='g1'`, ""},
		{"report malformed", `UPDATE thread_reports SET note_key=x'ff' WHERE gen='g1'`, ""},
		{"reused generation", `INSERT INTO thread_reports(thread_id,report_to,requested_at,gen,phase,unconfirmed) VALUES('recipient','source',1,'g1','late',1)`, ""},
		{"third report", `INSERT INTO thread_reports(thread_id,report_to,requested_at,gen,phase,unconfirmed) VALUES('source','recipient',2,'g3','late',1)`, ""},
		{"wrong phase even if pinned", `UPDATE thread_reports SET phase='report' WHERE gen='g1'`, "4d9127e1cb39d3de"},
		{"confirmed even if pinned", `UPDATE thread_reports SET unconfirmed=0 WHERE gen='g1'`, "f061449482f26e2e"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reset(t)
			gateExec(t, db, tc.change)
			p := policy
			if tc.changedHash != "" {
				p.Reports = map[string]string{"g1": tc.changedHash, "g2": policy.Reports["g2"]}
			}
			requireGateBlocked(t, dir, p)
		})
	}
}

func TestGateReadFailures(t *testing.T) {
	empty := t.TempDir()
	requireGateBlocked(t, empty, gatePolicy{})
	require.NoFileExists(t, filepath.Join(empty, store.FileName))
	dir, db := newGateDB(t)
	gateExec(t, db, `DROP TABLE thread_reports`)
	requireGateBlocked(t, dir, gatePolicy{})
}
