-- +goose Up
-- M48：线程的 Bot 来源。origin_bot_id 是派出这条线程的 Bot（主 Bot 存 bot_primary）。
-- 注意与 0106 的 bot_id 相反：这里 NULL = 没有 Bot 来源（主人手动建的、Space 协调者派的、不交给助手的自动来料），
-- 而不是「主 Bot」。写入点：助手对话的 create_thread（Space 协调者不写）、orb 内 thread.create（继承调用方）、
-- 定时 new_thread（hand_to_assistant = 1 或 created_by = 'agent'）、GitHub 触发与发布哨兵（hand_to_assistant = 1）、
-- fork（继承源线程）。
ALTER TABLE threads ADD COLUMN origin_bot_id TEXT REFERENCES bots (id);
CREATE INDEX threads_origin_bot ON threads (origin_bot_id);

-- 回填。thread_reports 会被消费删除，不作来源；Bot 不存在的（主 Bot 行缺失等）不回填，免得外键落空。bot_id 为 NULL
-- （或空串）时按主 Bot。
-- 1. 定时建的线程：同写入谓词（schedule/loop.go createThread）。agent 建的 new_thread 定时只来自 coord 的 set_schedule
-- （orb 内 schedule.* 只能建 thread 模式，见 coord/orbmethods.go），其中 Space 协调者一定写 space_id、助手（含主 Bot）
-- 一定不写（coord/tools.go prepareSchedule）；主 Bot 的定时 bot_id 为 NULL，所以按 space_id 区分。
UPDATE threads SET origin_bot_id = (
    SELECT b.id FROM schedules s JOIN bots b ON b.id = COALESCE(NULLIF(s.bot_id, ''), 'bot_primary')
    WHERE s.id = threads.schedule_id AND (s.hand_to_assistant = 1 OR (s.created_by = 'agent' AND s.space_id IS NULL))
)
WHERE origin_bot_id IS NULL AND schedule_id IS NOT NULL
  AND EXISTS (
    SELECT 1 FROM schedules s JOIN bots b ON b.id = COALESCE(NULLIF(s.bot_id, ''), 'bot_primary')
    WHERE s.id = threads.schedule_id AND (s.hand_to_assistant = 1 OR (s.created_by = 'agent' AND s.space_id IS NULL))
  );

-- 2. GitHub 触发建的线程：交给助手的规则（规则 id 取 rule_id，旧行回落 trigger_id，同 IsThreadHandedToAssistant）。
-- 发布哨兵的线程（github_releases.thread_id）没有记下规则，不回填。
UPDATE threads SET origin_bot_id = (
    SELECT b.id FROM thread_issues ti JOIN github_triggers g ON g.id = COALESCE(ti.rule_id, ti.trigger_id)
    JOIN bots b ON b.id = COALESCE(NULLIF(g.bot_id, ''), 'bot_primary')
    WHERE ti.thread_id = threads.id AND g.hand_to_assistant = 1
    ORDER BY ti.created_at DESC LIMIT 1
)
WHERE origin_bot_id IS NULL
  AND EXISTS (
    SELECT 1 FROM thread_issues ti JOIN github_triggers g ON g.id = COALESCE(ti.rule_id, ti.trigger_id)
    JOIN bots b ON b.id = COALESCE(NULLIF(g.bot_id, ''), 'bot_primary')
    WHERE ti.thread_id = threads.id AND g.hand_to_assistant = 1
  );

-- 3. 助手对话直接派出的工作线程（不含 fork）：父对话所属的 Bot。
UPDATE threads SET origin_bot_id = (
    SELECT b.id FROM threads p JOIN bots b ON b.id = COALESCE(p.bot_id, 'bot_primary')
    WHERE p.id = threads.parent_thread_id AND p.kind = 'assistant'
)
WHERE origin_bot_id IS NULL AND kind = 'work' AND forked_from_entry_id IS NULL
  AND EXISTS (
    SELECT 1 FROM threads p JOIN bots b ON b.id = COALESCE(p.bot_id, 'bot_primary')
    WHERE p.id = threads.parent_thread_id AND p.kind = 'assistant'
  );

-- 4. 再往下两层（总深度 ≤ 3，与 thread.create 的嵌套上限一致）：orb 内 thread.create 的孙线程与 fork 继承父线程。
-- 每条语句只看语句开始时的父值，两条语句各下沉一层。
UPDATE threads SET origin_bot_id = (SELECT p.origin_bot_id FROM threads p WHERE p.id = threads.parent_thread_id)
WHERE origin_bot_id IS NULL AND kind = 'work'
  AND EXISTS (SELECT 1 FROM threads p WHERE p.id = threads.parent_thread_id AND p.kind = 'work' AND p.origin_bot_id IS NOT NULL);
UPDATE threads SET origin_bot_id = (SELECT p.origin_bot_id FROM threads p WHERE p.id = threads.parent_thread_id)
WHERE origin_bot_id IS NULL AND kind = 'work'
  AND EXISTS (SELECT 1 FROM threads p WHERE p.id = threads.parent_thread_id AND p.kind = 'work' AND p.origin_bot_id IS NOT NULL);

-- +goose Down
DROP INDEX threads_origin_bot;
ALTER TABLE threads DROP COLUMN origin_bot_id;
