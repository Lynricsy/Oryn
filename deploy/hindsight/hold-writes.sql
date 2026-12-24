-- 升级到 0.4.0 时扣住旧版留下的写入任务：在 Hindsight 的 api 容器停着、还没启动新版之前，对它自己的库执行（不是 oryn.db）。
-- 只改「很久以后再试」这个时间与状态，不删任务、不改内容；整理与心智模型刷新不动。可以重复执行。
-- 原来的状态与时间备份在 oryn_held_writes。执行后跑 check-held-writes.sql，两行都是 0 才可以启动 api。
\set ON_ERROR_STOP on
BEGIN;
CREATE TABLE IF NOT EXISTS oryn_held_writes (
    operation_id  uuid PRIMARY KEY,
    status        text NOT NULL,
    next_retry_at timestamptz,
    documents     int  NOT NULL, -- 1 = 单份任务；大于 1 = 多份任务，0.4.0 不会执行
    held_at       timestamptz NOT NULL DEFAULT now()
);
INSERT INTO oryn_held_writes (operation_id, status, next_retry_at, documents)
SELECT operation_id, status, next_retry_at,
    (SELECT count(DISTINCT c ->> 'document_id') FROM jsonb_array_elements(task_payload -> 'contents') c)
FROM async_operations
WHERE operation_type IN ('retain', 'file_convert_retain') AND status IN ('pending', 'processing') AND task_payload IS NOT NULL
ON CONFLICT (operation_id) DO NOTHING;
-- 强行停止时正在执行的停在 processing，启动后会被立刻重排：一并改回排队
UPDATE async_operations o
SET status = 'pending', worker_id = NULL, claimed_at = NULL, next_retry_at = '2099-01-01'
FROM oryn_held_writes h
WHERE h.operation_id = o.operation_id AND o.status IN ('pending', 'processing');
COMMIT;
SELECT count(*) FILTER (WHERE documents <= 1) AS "单份任务", count(*) FILTER (WHERE documents > 1) AS "多份任务（0.4.0 不能放行）"
FROM oryn_held_writes JOIN async_operations USING (operation_id) WHERE async_operations.status = 'pending';
