-- +goose Up
-- 首页命令菜单的补全来源（项目级）：同一项目（project_id = '' 表示无项目）最近一个工作线程的 agent 上报的
-- available_commands_update 里非内置的命令（技能、扩展、自定义 / MCP prompt、文件命令）。只是缓存：项目删除后的
-- 残留行不再被读到，下一次上报覆盖。
CREATE TABLE slash_command_cache (
    project_id TEXT NOT NULL PRIMARY KEY,
    thread_id TEXT NOT NULL,
    commands TEXT NOT NULL,
    updated_at INTEGER NOT NULL
);

-- +goose Down
DROP TABLE slash_command_cache;
