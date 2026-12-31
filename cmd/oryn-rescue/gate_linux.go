package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/url"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"

	"github.com/Lynricsy/Oryn/internal/store"
)

type gatePolicy struct {
	Startup              map[string]string
	Reports              map[string]string
	ScheduleGuardSeconds int64
}

// 只读同一份在线 WAL 快照，不能用会触发迁移的 store.Open。
func checkGate(dataDir string, policy gatePolicy, now time.Time) error {
	seconds := policy.ScheduleGuardSeconds
	if seconds < 0 || seconds > math.MaxInt64/1000 || now.UnixMilli() > math.MaxInt64-seconds*1000 {
		return errors.New("invalid schedule guard")
	}
	path, err := filepath.Abs(filepath.Join(dataDir, store.FileName))
	if err != nil {
		return errors.New("cannot resolve gate database path")
	}
	dsn := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=foreign_keys(1)&_pragma=query_only(1)"}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return errors.New("cannot open gate database")
	}
	defer db.Close()
	tx, err := db.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return errors.New("cannot begin gate snapshot")
	}
	defer tx.Rollback()
	var reason string
	if err := tx.QueryRow(gateBusySQL, now.UnixMilli()+seconds*1000).Scan(&reason); err != nil {
		return errors.New("cannot query gate snapshot")
	}
	if reason != "" {
		return fmt.Errorf("gate blocked: %s", reason)
	}
	if err := checkGateStartup(tx, policy.Startup); err != nil {
		return err
	}
	if err := checkGateReports(tx, policy.Reports); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return errors.New("cannot finish gate snapshot")
	}
	return nil
}

// 仅输出固定标签，不在诊断信息中包含实际内容或数据库错误原文。
const gateBusySQL = `SELECT CASE
 WHEN (SELECT query_only FROM pragma_query_only) IS NOT 1
   OR (SELECT foreign_keys FROM pragma_foreign_keys) IS NOT 1 THEN 'connection settings'
 WHEN EXISTS (SELECT 1 FROM threads WHERE state = 'working'
    OR (state = 'awaiting_input' AND kind <> 'work')
    OR (archived_at IS NULL AND (state = 'provisioning' OR (state = 'error' AND kind <> 'work')))
    OR length(fork_op) > 0) THEN 'threads'
 WHEN EXISTS (SELECT 1 FROM thread_sends WHERE state IN ('queued','written','accepted','held') OR frame IS NOT NULL) THEN 'thread_sends'
 WHEN EXISTS (SELECT 1 FROM recalled_messages) THEN 'recalled_messages'
 WHEN EXISTS (SELECT 1 FROM assistant_inbox WHERE delivered_at IS NULL) THEN 'assistant_inbox'
 WHEN EXISTS (SELECT 1 FROM space_messages WHERE settled_at IS NULL) THEN 'space_messages'
 WHEN EXISTS (SELECT 1 FROM owner_questions WHERE message IS NOT NULL AND delivered_at IS NULL) THEN 'owner_questions'
 WHEN EXISTS (SELECT 1 FROM host_tool_intents WHERE state = 'pending') THEN 'host_tool_intents'
 WHEN EXISTS (SELECT 1 FROM thread_checks WHERE state IN ('preparing','running')) THEN 'thread_checks'
 WHEN EXISTS (SELECT 1 FROM thread_reviews WHERE state IN ('working','checking','fixing')) THEN 'thread_reviews'
 WHEN EXISTS (SELECT 1 FROM thread_asides WHERE status = 'running') THEN 'thread_asides'
 WHEN EXISTS (SELECT 1 FROM character_jobs WHERE state IN ('drafting','making','checking')) THEN 'character_jobs'
 WHEN EXISTS (SELECT 1 FROM bot_recap_runs WHERE status = 'queued') THEN 'bot_recap_runs'
 WHEN EXISTS (SELECT 1 FROM room_members m JOIN rooms r ON r.id = m.room_id WHERE m.running_tag IS NOT NULL
    OR (r.archived_at IS NULL AND m.inactive_reason IS NULL AND m.woken_through > m.dispatched_through)) THEN 'room_members'
 WHEN EXISTS (SELECT 1 FROM notification_deliveries WHERE status = 'pending') THEN 'notification_deliveries'
 WHEN EXISTS (SELECT 1 FROM github_outbox WHERE delivered_at IS NULL) THEN 'github_outbox'
 WHEN EXISTS (SELECT 1 FROM github_deliveries WHERE outcome = 'pending' OR outcome GLOB 'quota:*' OR outcome GLOB 'replay:*') THEN 'github_deliveries'
 WHEN EXISTS (SELECT 1 FROM orbs WHERE state NOT IN ('ready','frozen','stopped','failed','deleted')) THEN 'orbs'
 WHEN EXISTS (SELECT 1 FROM jobs WHERE state IN ('queued','claimed')) THEN 'jobs'
 WHEN EXISTS (SELECT 1 FROM workspace_archives WHERE state IN ('exporting','verifying')) THEN 'workspace_archives'
 WHEN EXISTS (SELECT 1 FROM swap_ops WHERE finished_at IS NULL) THEN 'swap_ops'
 WHEN EXISTS (SELECT 1 FROM orb_resizes WHERE state = 'applying') THEN 'orb_resizes'
 WHEN EXISTS (SELECT 1 FROM sandboxes WHERE state IN ('creating','destroying')) THEN 'sandboxes'
 WHEN EXISTS (SELECT 1 FROM project_snapshots WHERE state = 'building') THEN 'project_snapshots'
 WHEN EXISTS (SELECT 1 FROM project_prebuilds WHERE orb_id IS NOT NULL) THEN 'project_prebuilds'
 WHEN EXISTS (SELECT 1 FROM box_deploys WHERE state IN ('prepared','transferring','activating')) THEN 'box_deploys'
 WHEN EXISTS (SELECT 1 FROM schedules WHERE enabled = 1 AND next_run_at <= ?) THEN 'schedules'
 WHEN EXISTS (SELECT 1 FROM schedule_runs WHERE status IN ('pending','running','needs_input') OR finished_at IS NULL) THEN 'schedule_runs'
 WHEN EXISTS (SELECT 1 FROM research_runs WHERE status = 'running' OR finished_at IS NULL) THEN 'research_runs'
 ELSE '' END`

func gateDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8])
}

func checkGateStartup(tx *sql.Tx, expected map[string]string) error {
	rows, err := tx.Query(`SELECT id, startup_frames,
		kind = 'work' AND archived_at IS NOT NULL AND state = 'error' AND last_seq = 0
		AND NOT EXISTS (SELECT 1 FROM entries e WHERE e.thread_id = t.id)
		FROM threads t WHERE length(CAST(startup_frames AS BLOB)) > 0`)
	if err != nil {
		return errors.New("cannot query startup_frames")
	}
	defer rows.Close()
	matched := 0
	for rows.Next() {
		var id string
		var frame sql.RawBytes
		var eligible bool
		if rows.Scan(&id, &frame, &eligible) != nil || !eligible || id == "" || expected[id] == "" || expected[id] != gateDigest(frame) {
			return errors.New("gate blocked: unexpected or changed startup_frames")
		}
		matched++
	}
	if rows.Err() != nil || matched != len(expected) {
		return errors.New("gate blocked: missing or unreadable startup_frames")
	}
	return nil
}

func checkGateReports(tx *sql.Tx, expected map[string]string) error {
	// 摘要只覆盖回报行。另查来源当前状态，来源消失也不放行。
	rows, err := tx.Query(`SELECT EXISTS (SELECT 1 FROM threads t WHERE t.id = r.thread_id
		AND t.archived_at IS NOT NULL AND t.state = 'idle'), r.* FROM thread_reports r`)
	if err != nil {
		return errors.New("cannot query thread_reports")
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return errors.New("cannot read thread_reports columns")
	}
	var eligible bool
	values := make([]any, len(cols))
	dest := make([]any, len(cols))
	dest[0] = &eligible
	for i := 1; i < len(cols); i++ {
		dest[i] = &values[i]
	}
	row := make(map[string]any, len(cols)-1)
	// 主键还含来源，单个编号的授权只能使用一次。
	missing := maps.Clone(expected)
	for rows.Next() {
		if len(missing) == 0 || rows.Scan(dest...) != nil || !eligible {
			return errors.New("gate blocked: unexpected or unreadable thread_reports")
		}
		for i, column := range cols[1:] {
			v := values[i+1]
			switch v.(type) {
			case nil, string, int64:
				row[column] = v
			default:
				return errors.New("gate blocked: unsupported thread_reports value")
			}
		}
		gen, _ := row["gen"].(string)
		if gen == "" || missing[gen] == "" || row["phase"] != "late" || row["unconfirmed"] != int64(1) {
			return errors.New("gate blocked: unexpected thread_reports")
		}
		// 兼容旧摘要：按键排序，两个分隔符后留空格，不转义 HTML 和 JS 行分隔符。
		data, err := json.Marshal(row, json.Deterministic(true), jsontext.SpaceAfterColon(true), jsontext.SpaceAfterComma(true))
		if err != nil || missing[gen] != gateDigest(data) {
			return errors.New("gate blocked: changed thread_reports")
		}
		delete(missing, gen)
	}
	if rows.Err() != nil || len(missing) != 0 {
		return errors.New("gate blocked: missing or unreadable thread_reports")
	}
	return nil
}
