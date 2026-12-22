-- +goose Up
-- 线程静音：1 = 这条线程不发通知（推送、通知渠道、应用内提示）。Space 协调者与 Bot 用 create_thread 派出的线程缺省静音，
-- 结果由派出方收到回报后决定说不说；主人可以在线程菜单里开关。已有线程保持原样（0）。
ALTER TABLE threads ADD COLUMN muted INTEGER NOT NULL DEFAULT 0 CHECK (muted IN (0, 1));

-- +goose Down
ALTER TABLE threads DROP COLUMN muted;
