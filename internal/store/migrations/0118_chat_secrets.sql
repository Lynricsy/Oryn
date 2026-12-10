-- +goose Up
-- 对话密钥：主人在输入框里粘贴的凭据，消息里写作 @s:<id>，控制面在把消息写给 agent 之前向 Core 注册真值（oryn_register_secret）。
-- 与 secrets 表（环境 / 出站密钥）是两套：这里的值只经 agent 流交给 Core，不进 orb 的环境。
--   scope = thread：id 为 e-<6 位 base36>，全局唯一；创建时可以不绑定线程（首页新建线程时还没有线程），首次被某线程的消息引用时绑定，
--                   24 小时内没被绑定的由附件清理一并回收。
--   scope = global / project：id 为规范化后的名字；唯一键 (scope, project_id, id)，同一 id 可以同时有全局与各项目的条目。
-- 值以 secrets.Box 加密，附加数据 chat-secret/<scope>/<project_id 或空>/<id>。
CREATE TABLE chat_secrets (
    id         TEXT    NOT NULL,
    scope      TEXT    NOT NULL CHECK (scope IN ('thread', 'global', 'project')),
    project_id TEXT    REFERENCES projects (id) ON DELETE CASCADE,
    thread_id  TEXT    REFERENCES threads (id) ON DELETE CASCADE,
    label      TEXT,                -- 检测器给的凭据种类名（如 GitHub token）
    -- 创建时就带了 thread_id（主人在该线程的输入框里亲手粘贴）。不可信线程（threads.untrusted 或所在 orb 的 orbs.untrusted）
    -- 只解析这种线程级密钥：首次引用才绑定的、命名的一律不解析（见 docs/protocol.md「对话密钥」）。
    pasted     BOOLEAN NOT NULL DEFAULT 0,
    value_enc  BLOB    NOT NULL,
    length     INTEGER NOT NULL,    -- 值的字符数（Unicode 码点）：列表展示，也用来先筛同值候选
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    CHECK ((scope = 'project') = (project_id IS NOT NULL)),
    CHECK (scope = 'thread' OR thread_id IS NULL),
    CHECK (pasted = 0 OR (scope = 'thread' AND thread_id IS NOT NULL))
);
CREATE UNIQUE INDEX chat_secrets_key ON chat_secrets (scope, COALESCE(project_id, ''), id);
CREATE INDEX chat_secrets_id ON chat_secrets (id);
CREATE INDEX chat_secrets_thread ON chat_secrets (thread_id) WHERE thread_id IS NOT NULL;
CREATE INDEX chat_secrets_unbound ON chat_secrets (created_at) WHERE scope = 'thread' AND thread_id IS NULL;

-- 线程用过的对话密钥（按 id；解析顺序：本线程的线程级 → 线程项目的 project → global）。agent 就绪时全部补注册一次。
CREATE TABLE thread_chat_secret_refs (
    thread_id  TEXT    NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    secret_id  TEXT    NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (thread_id, secret_id)
) WITHOUT ROWID;
CREATE INDEX thread_chat_secret_refs_secret ON thread_chat_secret_refs (secret_id);

-- +goose Down
DROP TABLE thread_chat_secret_refs;
DROP TABLE chat_secrets;
