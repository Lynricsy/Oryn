-- +goose Up
-- M47：输入框的常用语与习惯学习、Bot 导入台账、主人级输入设置。

-- 常用语：账号级（不按 Bot 绑定），主人手动维护、可拖动排序。key 是去重用的归一化键（忽略大小写与空白，由服务算），
-- 唯一；position 从 0 起，越小越靠前（重排时在一个事务里逐条改写，不设唯一约束，避免中途冲突）。
CREATE TABLE composer_phrases (
    id         TEXT    PRIMARY KEY,                       -- phr_<ULID>
    text       TEXT    NOT NULL CHECK (length(text) BETWEEN 1 AND 120),
    key        TEXT    NOT NULL UNIQUE CHECK (length(key) >= 1),
    position   INTEGER NOT NULL CHECK (position >= 0),
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE INDEX composer_phrases_position ON composer_phrases (position, id);

-- 习惯：从主人亲手发的消息里学到的短句。scope 为 bot:<id> / project:<id> / owner（没有项目的工作线程与 Space）；
-- key 是归一化键（NFKC、小写、折叠空白、去首尾标点），text 是最近一次的原文；count 为出现次数，last_seen_at 为最近
-- 一次出现（毫秒）。shown / taps / ignores 是展示、接受、忽略的次数，淘汰与分数都由服务计算。
CREATE TABLE composer_habits (
    scope        TEXT    NOT NULL CHECK (scope = 'owner' OR scope GLOB 'bot:?*' OR scope GLOB 'project:?*'),
    key          TEXT    NOT NULL CHECK (length(key) >= 1),
    text         TEXT    NOT NULL CHECK (length(text) BETWEEN 1 AND 120),
    count        INTEGER NOT NULL DEFAULT 1 CHECK (count >= 1),
    last_seen_at INTEGER NOT NULL,
    shown        INTEGER NOT NULL DEFAULT 0 CHECK (shown >= 0),
    taps         INTEGER NOT NULL DEFAULT 0 CHECK (taps >= 0),
    ignores      INTEGER NOT NULL DEFAULT 0 CHECK (ignores >= 0),
    PRIMARY KEY (scope, key)
);
CREATE INDEX composer_habits_seen ON composer_habits (last_seen_at);

-- 每个 scope 最近一次展示给主人的候选（JSON 字符串数组），供「主人直接打字发送」时结算忽略次数；结算时取出即删。
CREATE TABLE composer_pending (
    scope      TEXT    PRIMARY KEY CHECK (scope = 'owner' OR scope GLOB 'bot:?*' OR scope GLOB 'project:?*'),
    shown      TEXT    NOT NULL CHECK (json_valid(shown) AND json_type(shown) = 'array'),
    created_at INTEGER NOT NULL
);

-- Bot 导入台账：source_key 取导入包里的 sourceId，没有时取小写名。再导入同一来源时合并进 bot_id 指向的 Bot；
-- 该 Bot 被归档 / 删除后 generation + 1 并改指新建的 Bot。digests（JSON）记已导入过的技能 / 例程摘要，
-- 主人删掉的不会因再导入而复活。bot_id 引用 bots，不级联。
CREATE TABLE bot_imports (
    source_key TEXT    PRIMARY KEY CHECK (length(source_key) >= 1),
    bot_id     TEXT    NOT NULL REFERENCES bots (id),
    generation INTEGER NOT NULL DEFAULT 1 CHECK (generation >= 1),
    digests    TEXT    NOT NULL DEFAULT '{}' CHECK (json_valid(digests)),
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE INDEX bot_imports_bot ON bot_imports (bot_id);

-- 主人级输入设置：「从我发的消息里学习」与「显示常用语」，缺省都开。
ALTER TABLE owner ADD COLUMN composer_learning INTEGER NOT NULL DEFAULT 1 CHECK (composer_learning IN (0, 1));
ALTER TABLE owner ADD COLUMN composer_phrases_enabled INTEGER NOT NULL DEFAULT 1 CHECK (composer_phrases_enabled IN (0, 1));

-- +goose Down
ALTER TABLE owner DROP COLUMN composer_phrases_enabled;
ALTER TABLE owner DROP COLUMN composer_learning;
DROP INDEX bot_imports_bot;
DROP TABLE bot_imports;
DROP TABLE composer_pending;
DROP INDEX composer_habits_seen;
DROP TABLE composer_habits;
DROP INDEX composer_phrases_position;
DROP TABLE composer_phrases;
