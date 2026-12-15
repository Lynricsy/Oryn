-- +goose Up
-- 桌面 App 托管的 runner 绑定到它的设备（devices.id）；手动建的为 NULL。不设外键：devices 靠重建表改 CHECK（见 0055），
-- 多一个子表会让重建更复杂；设备只标记吊销、不删行。已删除的 runner 行仍带 device_id，所以索引不唯一，查找时连 providers 取在用的。
ALTER TABLE runners ADD COLUMN device_id TEXT;
CREATE INDEX runners_device_id ON runners (device_id) WHERE device_id IS NOT NULL;

-- +goose Down
DROP INDEX runners_device_id;
ALTER TABLE runners DROP COLUMN device_id;
