-- +goose Up
-- 守门人的记录与卡面只存遮掉密钥的请求；主人批准后要用原参数重放，所以待批且含密钥的请求另存一份加密原文。
-- sealed 由密钥库的主密钥加密，附加数据绑定 review_id 与该记录的目标、请求、卡面（internal/coord/gate_secret.go），挪到别的
-- 记录或改了卡面都解不开。expires_at 是兜底：正常情况下记录一离开待批状态就由触发器在同一事务里删除。
CREATE TABLE gate_sealed_requests (
    review_id  TEXT    PRIMARY KEY REFERENCES gate_reviews (id) ON DELETE CASCADE,
    thread_id  TEXT    NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    sealed     BLOB    NOT NULL,
    expires_at INTEGER NOT NULL
);
CREATE INDEX gate_sealed_requests_thread ON gate_sealed_requests (thread_id);

-- +goose StatementBegin
CREATE TRIGGER gate_sealed_requests_settled AFTER UPDATE OF outcome ON gate_reviews
WHEN NEW.outcome NOT IN ('queued', 'carded')
BEGIN
    DELETE FROM gate_sealed_requests WHERE review_id = NEW.id;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER gate_sealed_requests_settled;
DROP TABLE gate_sealed_requests;
