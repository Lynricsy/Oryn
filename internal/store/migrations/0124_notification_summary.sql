-- +goose Up
-- 通知摘要：线程完成通知在去抖期间请小模型把最后一条回复总结成一两句再推送（缺省关闭）。
-- owner.notify_summary：开关；owner.notify_summary_timeout_ms：单次总结的超时（毫秒，缺省 8 秒），超时或失败时回落
-- 到按 Markdown 直接转换的纯文本摘要。
ALTER TABLE owner ADD COLUMN notify_summary INTEGER NOT NULL DEFAULT 0 CHECK (notify_summary IN (0, 1));
ALTER TABLE owner ADD COLUMN notify_summary_timeout_ms INTEGER NOT NULL DEFAULT 8000
    CHECK (notify_summary_timeout_ms BETWEEN 1000 AND 60000);

-- +goose Down
ALTER TABLE owner DROP COLUMN notify_summary_timeout_ms;
ALTER TABLE owner DROP COLUMN notify_summary;
