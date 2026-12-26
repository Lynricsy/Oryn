-- +goose Up
-- Bot 的角色头像（角色 id）：NULL = 没用角色。用角色时 avatar_image 是它的静态小头像。
ALTER TABLE bots ADD COLUMN avatar_character TEXT;

-- +goose Down
ALTER TABLE bots DROP COLUMN avatar_character;
