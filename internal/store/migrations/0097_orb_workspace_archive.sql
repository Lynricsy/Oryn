-- +goose Up
-- M39 修复：orbs.workspace_archive_unsupported = 最近一次 hello 没有声明 workspace-archive 特性（M39 之前镜像里的 orbd）。
-- 每次 hello 都按声明重写（orbd 换成新版后的第一次 hello 即清除）；0 = 支持或还不知道（升级后还没连上过）。
-- 为 1 的 orb 不进闲置回收的候选、也不给到期时刻：维护唤醒它只会等不到导出。
ALTER TABLE orbs ADD COLUMN workspace_archive_unsupported BOOLEAN NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE orbs DROP COLUMN workspace_archive_unsupported;
