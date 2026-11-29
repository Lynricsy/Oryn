-- +goose Up
-- 认领语句（ClaimNextJobSerial）对每个候选任务做两个同 orb 的 NOT EXISTS（有没有已认领的、有没有更早排队的）。只有 (orb_id)
-- 索引时要把这台 orb 的全部历史任务逐条读出来再比状态，认领耗时随终态历史线性增长（50 → 5,000 条约 742 → 50,242 条 VM 指令）；
-- 按 (orb_id, state, created_at, id) 建索引后两个子查询都是有界的范围查找（约 232 条）。它的前缀覆盖 orb_id，原索引删掉，
-- orbs 删除时的外键级联也走这个索引。
CREATE INDEX jobs_orb_state_created ON jobs (orb_id, state, created_at, id);
-- 启动对账按 (orb, 操作) 只取本状态期间最新的一条任务，不再整台 orb 读全部历史与输出。
CREATE INDEX jobs_orb_op_created ON jobs (orb_id, op, created_at, id);
DROP INDEX jobs_orb_id;
-- 终态任务分批回收（jobs.Queue.Prune）：按完成时间的范围查找，只碰要删的那一批。finished_at 只在终态时写入。
CREATE INDEX jobs_finished_at ON jobs (finished_at) WHERE finished_at IS NOT NULL;

-- +goose Down
DROP INDEX jobs_finished_at;
CREATE INDEX jobs_orb_id ON jobs (orb_id);
DROP INDEX jobs_orb_op_created;
DROP INDEX jobs_orb_state_created;
