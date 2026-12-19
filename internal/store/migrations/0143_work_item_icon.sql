-- +goose Up
-- 事项图标：建事项时必须指定的单个 Nerd Font 字形（Bot 经 item_add 给 Nerd Fonts 类名，存解析出的字形；主人在 Web 里选）。
-- 引用 chip、右栏行用它；空串 = 没有（此前建的事项），界面退回通用的事项图标。
ALTER TABLE work_items ADD COLUMN icon TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE work_items DROP COLUMN icon;
