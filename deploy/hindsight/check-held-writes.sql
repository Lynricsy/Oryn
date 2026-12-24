-- 核对旧写入是否都扣住了（只读）。启动 api 之前与启动之后各跑一次：两个数都必须是 0，否则不要启动，或立刻停下 api。
-- 「没登记」只在启动之前有意义：启动之后新写入也会算进去。
\set ON_ERROR_STOP on
SELECT
    (SELECT count(*) FROM oryn_held_writes h JOIN async_operations o USING (operation_id)
     WHERE o.status = 'processing' OR o.status = 'pending' AND (o.next_retry_at IS NULL OR o.next_retry_at < '2099-01-01')) AS "扣住后又被放出来",
    (SELECT count(*) FROM async_operations o
     WHERE o.operation_type IN ('retain', 'file_convert_retain') AND o.status IN ('pending', 'processing') AND o.task_payload IS NOT NULL
       AND NOT EXISTS (SELECT 1 FROM oryn_held_writes h WHERE h.operation_id = o.operation_id)) AS "没登记";
