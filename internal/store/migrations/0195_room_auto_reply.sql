-- +goose Up
-- 群聊成员的「自动回复」：关掉（0）后，没有点名的话不再把它交给判官挑，判官不可用时的全员回落也跳过它；
-- @ 它、@所有人、回复它的帖照常叫醒。成员离开再回来沿用原来的设置。
ALTER TABLE room_members ADD COLUMN auto_reply INTEGER NOT NULL DEFAULT 1 CHECK (auto_reply IN (0, 1));

-- +goose Down
ALTER TABLE room_members DROP COLUMN auto_reply;
