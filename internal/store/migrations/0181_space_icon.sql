-- +goose Up
-- Space 图标（单个字形，同 projects.icon；NULL = 未设置，前端回退为名字首字）。
-- Space 内线程的自动标题带卡片图标且 Space 尚无图标时由控制面自动填入一次；手选后不再覆盖。
ALTER TABLE spaces ADD COLUMN icon TEXT;

-- +goose Down
ALTER TABLE spaces DROP COLUMN icon;
