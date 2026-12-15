-- +goose Up
-- 1Password 代填登录的账号（单行）：控制面以它经 op CLI 登录主人的个人账号，会话过期时自动重新登录。
-- Secret Key 与主密码以主密钥加密，附加数据分别为 onepassword/secret_key、onepassword/password。
CREATE TABLE onepassword_account (
    id             INTEGER PRIMARY KEY CHECK (id = 1),
    address        TEXT    NOT NULL,
    email          TEXT    NOT NULL,
    secret_key_enc BLOB    NOT NULL,
    password_enc   BLOB    NOT NULL,
    created_at     INTEGER NOT NULL,
    updated_at     INTEGER NOT NULL
);

-- +goose Down
DROP TABLE onepassword_account;
