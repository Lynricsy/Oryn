-- +goose Up
-- Bot 的工作内容（duties）：它负责什么、怎么做这份工作，与 persona（语气与风格）分开写；空串 = 未设置。
ALTER TABLE bots ADD COLUMN duties TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE bots DROP COLUMN duties;
