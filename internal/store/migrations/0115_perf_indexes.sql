-- +goose Up
-- Performance indexes eliminating full-table scans & temp B-trees across WS replay, stats, providers overview,
-- artifacts listing, orb failure lookup, workspace archive swaps, and FK cascade deletes.

-- Main-session entry links (covering index for ListMainEntryLinks & ListMainFileTailLeaves without touching payload BLOBs).
CREATE INDEX entries_main_links ON entries (thread_id, seq, file, entry_id, parent_id, type) WHERE instr(file, '/') = 0;
-- Main-session model_change / custom entries for WindowTrail (skips 99% message rows).
CREATE INDEX entries_main_model ON entries (thread_id, seq) WHERE instr(file, '/') = 0 AND type IN ('model_change', 'custom');
-- Composite lookup for thread draft entry checks.
CREATE INDEX entries_thread_entry_id ON entries (thread_id, entry_id);

-- Threads: agent rate-limit (CO2-11), live orb threads, and /stats/output windows.
CREATE INDEX threads_agent_created ON threads (created_at) WHERE parent_thread_id IS NOT NULL AND forked_from_entry_id IS NULL;
CREATE INDEX threads_orb_created ON threads (orb_id, created_at, id) WHERE orb_id IS NOT NULL;
CREATE INDEX threads_work_shipped ON threads (shipped_at, id) WHERE kind = 'work' AND shipped_at IS NOT NULL;
CREATE INDEX threads_work_created ON threads (created_at, id) WHERE kind = 'work';
CREATE INDEX threads_work_archived ON threads (archived_at, id) WHERE kind = 'work' AND archived_at IS NOT NULL;

-- Orbs: live / deleted filtering, failure reason seek (OR2-18), and /stats/orbs setup runs.
CREATE INDEX orbs_live ON orbs (id) WHERE deleted_at IS NULL;
CREATE INDEX orbs_deleted_provider ON orbs (provider_id) WHERE deleted_at IS NOT NULL;
CREATE INDEX orbs_deleted_created ON orbs (deleted_at, created_at);
CREATE INDEX orb_events_failed ON orb_events (orb_id, ts DESC, id DESC) WHERE to_state = 'failed';
CREATE INDEX orb_setup_runs_started_at ON orb_setup_runs (started_at, id);

-- Stats rollups & usage records: per-thread index lookups (thread usage, shipped costs, research cap).
CREATE INDEX usage_q_thread_q ON usage_q (thread_id, q);
CREATE INDEX tool_q_thread_q ON tool_q (thread_id, q);
CREATE INDEX turn_q_thread_q ON turn_q (thread_id, q);
CREATE INDEX usage_records_thread_ts ON usage_records (thread_id, ts) WHERE thread_id IS NOT NULL;

-- Artifacts, published_files FK cascade (DB1-06), swap_ops, thread_issues, and active jobs.
CREATE INDEX artifacts_live_updated ON artifacts (updated_at DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX artifact_versions_author_thread ON artifact_versions (author_thread_id, artifact_id) WHERE author_thread_id IS NOT NULL;
CREATE INDEX published_files_attachment ON published_files (attachment_id);
CREATE INDEX swap_ops_archive ON swap_ops (archive_id, id DESC) WHERE archive_id IS NOT NULL;
CREATE INDEX thread_issues_thread ON thread_issues (thread_id);
CREATE INDEX jobs_active ON jobs (provider_id, state) WHERE state IN ('queued', 'claimed');

-- +goose Down
DROP INDEX jobs_active;
DROP INDEX thread_issues_thread;
DROP INDEX swap_ops_archive;
DROP INDEX published_files_attachment;
DROP INDEX artifact_versions_author_thread;
DROP INDEX artifacts_live_updated;
DROP INDEX usage_records_thread_ts;
DROP INDEX turn_q_thread_q;
DROP INDEX tool_q_thread_q;
DROP INDEX usage_q_thread_q;
DROP INDEX orb_setup_runs_started_at;
DROP INDEX orb_events_failed;
DROP INDEX orbs_deleted_created;
DROP INDEX orbs_deleted_provider;
DROP INDEX orbs_live;
DROP INDEX threads_work_archived;
DROP INDEX threads_work_created;
DROP INDEX threads_work_shipped;
DROP INDEX threads_orb_created;
DROP INDEX threads_agent_created;
DROP INDEX entries_thread_entry_id;
DROP INDEX entries_main_model;
DROP INDEX entries_main_links;
