-- +goose Up
-- 线程正在用的模型 role：活动分支末端仍然生效的来源记录（oryn-model-source）里的 role 与 alias，供列表显示是谁在做。
-- NULL = 没有记录，或最后一次是手动选的模型。由控制面在来源记录、叶子变化时更新（threads.syncRole）。
ALTER TABLE threads ADD COLUMN model_role TEXT;
ALTER TABLE threads ADD COLUMN model_role_alias TEXT;

-- 已有线程由 orynd 启动后在后台从新到旧分批补上（threads.BackfillModelRoles）；值是游标：比它小的线程 id 还没补，补完后删掉这一行。
INSERT INTO stats_state (key, value) VALUES ('model_role_cursor', '~');

-- +goose Down
DELETE FROM stats_state WHERE key = 'model_role_cursor';
ALTER TABLE threads DROP COLUMN model_role_alias;
ALTER TABLE threads DROP COLUMN model_role;
