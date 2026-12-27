-- +goose Up
-- 协调者派出去的线程做完要不要换人查：off 主人说了才查；auto 协调者看着办；all 每次都查。只有主人能改。
ALTER TABLE spaces ADD COLUMN review_mode TEXT NOT NULL DEFAULT 'off' CHECK (review_mode IN ('off', 'auto', 'all'));

-- +goose Down
ALTER TABLE spaces DROP COLUMN review_mode;
