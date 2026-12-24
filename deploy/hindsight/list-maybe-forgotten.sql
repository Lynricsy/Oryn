-- 只读，对 oryn.db 执行（0.3.4 的库就能用，升级之前或之后都行）：
--   sqlite3 -readonly oryn.db < list-maybe-forgotten.sql
-- 列出「可能忘掉之后又聊过」的线程：它的会话记忆登记得比对话开始晚，说明那条登记可能是忘掉之后重建的。
-- 只是线索：中途才启用记忆、或记忆停过一段时间的线程也会列出来。只输出线程编号与数量，不带标题与正文。
.headers on
.mode column
SELECT d.thread_id AS "线程",
    count(*) AS "登记之前的主人消息数",
    (min(d.created_at) - min(e.ts) / 1000) / 60 AS "晚了几分钟"
FROM memory_documents d
JOIN entries e ON e.thread_id = d.thread_id AND e.type = 'message' AND e.ts < d.created_at * 1000
WHERE d.document_id NOT LIKE 'omp-retain-%' AND d.document_id NOT LIKE '%~%'
  AND json_extract(CAST(e.payload AS TEXT), '$.message.role') = 'user'
GROUP BY d.thread_id
HAVING count(*) > 3
ORDER BY 2 DESC;
