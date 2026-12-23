-- +goose Up
-- 打码之后撤回子 agent 还没读到的插话（T28）。key 就是交给 Core 的 orynMessageId：全局唯一，不复用。
-- outcome：空 = 还没问过 Core；removed = 撤回了，还没补发完；resent = 去掉不可发送的图后由 resend_key 那条替代；
-- returned = 原来的会话已经不在，放回了输入框；taken = 模型已经读到；unknown = 可能读到了，无法确认；unsupported = Core 不支持撤回；
-- discarded = 子 agent 没读到就结束了，主人丢弃了它。
ALTER TABLE subagent_steers ADD COLUMN outcome TEXT NOT NULL DEFAULT '';
ALTER TABLE subagent_steers ADD COLUMN image_refs TEXT NOT NULL DEFAULT '[]'; -- 内联图片依次的来源
ALTER TABLE subagent_steers ADD COLUMN resend_key TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE subagent_steers DROP COLUMN resend_key;
ALTER TABLE subagent_steers DROP COLUMN image_refs;
ALTER TABLE subagent_steers DROP COLUMN outcome;
