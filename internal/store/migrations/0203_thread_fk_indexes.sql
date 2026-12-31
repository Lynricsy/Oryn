-- +goose Up
-- Index child foreign keys used when deleting a thread. Without these, SQLite scans the full child table.
CREATE INDEX character_jobs_thread ON character_jobs (thread_id);
CREATE INDEX repo_commit_threads_thread ON repo_commit_threads (thread_id) WHERE thread_id IS NOT NULL;
CREATE INDEX repo_pushes_thread ON repo_pushes (thread_id);
CREATE INDEX assistant_confirmations_thread ON assistant_confirmations (thread_id);
CREATE INDEX github_autoclose_thread ON github_autoclose (thread_id);
CREATE INDEX github_outbox_thread ON github_outbox (thread_id);

-- +goose Down
DROP INDEX github_outbox_thread;
DROP INDEX github_autoclose_thread;
DROP INDEX assistant_confirmations_thread;
DROP INDEX repo_pushes_thread;
DROP INDEX repo_commit_threads_thread;
DROP INDEX character_jobs_thread;
