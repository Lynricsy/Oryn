-- +goose Up
-- Bot 线程：Bot 用 create_thread 派出的无项目、无 Space 线程缺省只在该 Bot 的界面出现，不进主人的线程侧栏。
-- 其余行为与普通工作线程（kind = work）完全一样；1 = 只在 Bot 界面，0 = 普通线程。
ALTER TABLE threads ADD COLUMN bot_only INTEGER NOT NULL DEFAULT 0 CHECK (bot_only IN (0, 1));

-- +goose Down
ALTER TABLE threads DROP COLUMN bot_only;
