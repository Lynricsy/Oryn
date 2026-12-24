-- +goose Up
-- 公开分享里的密钥：匿名端读到的内容一律先按已知密钥与凭据格式遮挡（internal/share/guard.go）。

-- 这个库从什么时候起记录旧密钥的指纹：更早换掉、删除的值没有留下任何痕迹，之前的内容只能按现有密钥检查。
CREATE TABLE share_protection (
    id    INTEGER PRIMARY KEY CHECK (id = 1),
    since INTEGER NOT NULL
);
INSERT INTO share_protection (id, since) VALUES (1, CAST(strftime('%s', 'now') AS INTEGER) * 1000);

ALTER TABLE thread_shares ADD COLUMN protected_from INTEGER NOT NULL DEFAULT 0;  -- 从这时起匿名端读到的是遮挡后的内容；也从这时起记录访问
ALTER TABLE thread_shares ADD COLUMN checked_seq    INTEGER NOT NULL DEFAULT 0;  -- 后台检查到的 last_seq
ALTER TABLE thread_shares ADD COLUMN masked         INTEGER NOT NULL DEFAULT 0;  -- 最近一次检查遮住的处数
ALTER TABLE thread_shares ADD COLUMN exposed        INTEGER NOT NULL DEFAULT 0;  -- 曾经以明文公开过的处数（只增不减）
ALTER TABLE thread_shares ADD COLUMN notified       INTEGER NOT NULL DEFAULT 0;  -- 已通知到哪一级：0 没有 / 1 遮住了密钥 / 2 曾以明文公开
ALTER TABLE thread_shares ADD COLUMN opens          INTEGER NOT NULL DEFAULT 0;  -- 打开次数（不记访客信息）
ALTER TABLE thread_shares ADD COLUMN last_open_at   INTEGER;
ALTER TABLE thread_shares ADD COLUMN allow_pending  INTEGER NOT NULL DEFAULT 0;  -- 1 = 升级前确认过命中，还没算出 thread_share_allowed
UPDATE thread_shares SET protected_from = (SELECT since FROM share_protection), allow_pending = findings > 0;

-- 主人创建分享时确认过可以公开的值（带服务器密钥的摘要，不是明文）。
CREATE TABLE thread_share_allowed (
    share_id TEXT NOT NULL REFERENCES thread_shares (id) ON DELETE CASCADE,
    mac      BLOB NOT NULL,
    PRIMARY KEY (share_id, mac)
) WITHOUT ROWID;

-- 换掉或删除的密钥：触发器在同一事务里把旧密文放进来，控制面随即换成指纹并删掉这一行；没处理完就重启的，启动后接着处理。
CREATE TABLE retired_secret_values (
    id         INTEGER PRIMARY KEY,
    source_id  TEXT    NOT NULL,       -- 原来那一行的 id
    aad        TEXT    NOT NULL,       -- secrets.Box 的附加数据
    value_enc  BLOB    NOT NULL,
    known_from INTEGER NOT NULL,       -- 这个值从什么时候起在密钥表里
    retired_at INTEGER NOT NULL
);

-- 旧密钥的指纹：带服务器密钥的摘要，只能用来认出同一个值，不能还原。
CREATE TABLE secret_fingerprints (
    id         INTEGER PRIMARY KEY,
    value_mac  BLOB    UNIQUE,         -- 整个值的摘要；NULL = 密文解不开，没有指纹
    key_id     BLOB    NOT NULL,       -- 生成时服务器密钥的标识；对不上即失效
    prints     TEXT    NOT NULL,       -- JSON 数组，redact.Fingerprint
    known_from INTEGER NOT NULL,
    retired_at INTEGER NOT NULL
);

-- 级联删除（删项目、删线程）同样触发。值不变的更新也会进来：换成指纹时按摘要去重，known_from 取最早。
-- +goose StatementBegin
CREATE TRIGGER secrets_retire_update BEFORE UPDATE OF value_enc ON secrets WHEN OLD.secret
BEGIN
    INSERT INTO retired_secret_values (source_id, aad, value_enc, known_from, retired_at)
    VALUES (OLD.id, CASE WHEN OLD.project_id IS NULL THEN OLD.name ELSE 'project:' || OLD.project_id || ':' || OLD.name END,
            OLD.value_enc, OLD.updated_at, CAST(strftime('%s', 'now') AS INTEGER) * 1000);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER secrets_retire_delete BEFORE DELETE ON secrets WHEN OLD.secret
BEGIN
    INSERT INTO retired_secret_values (source_id, aad, value_enc, known_from, retired_at)
    VALUES (OLD.id, CASE WHEN OLD.project_id IS NULL THEN OLD.name ELSE 'project:' || OLD.project_id || ':' || OLD.name END,
            OLD.value_enc, OLD.updated_at, CAST(strftime('%s', 'now') AS INTEGER) * 1000);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER chat_secrets_retire_update BEFORE UPDATE OF value_enc ON chat_secrets
BEGIN
    INSERT INTO retired_secret_values (source_id, aad, value_enc, known_from, retired_at)
    VALUES (OLD.id, 'chat-secret/' || OLD.scope || '/' || COALESCE(OLD.project_id, '') || '/' || OLD.id,
            OLD.value_enc, OLD.updated_at, CAST(strftime('%s', 'now') AS INTEGER) * 1000);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER chat_secrets_retire_delete BEFORE DELETE ON chat_secrets
BEGIN
    INSERT INTO retired_secret_values (source_id, aad, value_enc, known_from, retired_at)
    VALUES (OLD.id, 'chat-secret/' || OLD.scope || '/' || COALESCE(OLD.project_id, '') || '/' || OLD.id,
            OLD.value_enc, OLD.updated_at, CAST(strftime('%s', 'now') AS INTEGER) * 1000);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER ssh_hosts_retire_update BEFORE UPDATE OF updated_at ON ssh_hosts WHEN OLD.password_enc IS NOT NULL
BEGIN
    INSERT INTO retired_secret_values (source_id, aad, value_enc, known_from, retired_at)
    VALUES (OLD.id, 'ssh/host/' || OLD.id || '/password', OLD.password_enc, OLD.updated_at, CAST(strftime('%s', 'now') AS INTEGER) * 1000);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER ssh_hosts_retire_delete BEFORE DELETE ON ssh_hosts WHEN OLD.password_enc IS NOT NULL
BEGIN
    INSERT INTO retired_secret_values (source_id, aad, value_enc, known_from, retired_at)
    VALUES (OLD.id, 'ssh/host/' || OLD.id || '/password', OLD.password_enc, OLD.updated_at, CAST(strftime('%s', 'now') AS INTEGER) * 1000);
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER ssh_hosts_retire_delete;
DROP TRIGGER ssh_hosts_retire_update;
DROP TRIGGER chat_secrets_retire_delete;
DROP TRIGGER chat_secrets_retire_update;
DROP TRIGGER secrets_retire_delete;
DROP TRIGGER secrets_retire_update;
DROP TABLE secret_fingerprints;
DROP TABLE retired_secret_values;
DROP TABLE thread_share_allowed;
ALTER TABLE thread_shares DROP COLUMN allow_pending;
ALTER TABLE thread_shares DROP COLUMN last_open_at;
ALTER TABLE thread_shares DROP COLUMN opens;
ALTER TABLE thread_shares DROP COLUMN notified;
ALTER TABLE thread_shares DROP COLUMN exposed;
ALTER TABLE thread_shares DROP COLUMN masked;
ALTER TABLE thread_shares DROP COLUMN checked_seq;
ALTER TABLE thread_shares DROP COLUMN protected_from;
DROP TABLE share_protection;
