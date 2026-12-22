-- M56：没能送达协调对话的线程回报数（限速、投递失败）；下一条送达的回报里注明并清掉，不再悄悄丢失。
-- +goose Up
CREATE TABLE report_drops (
    report_to TEXT    PRIMARY KEY REFERENCES threads (id) ON DELETE CASCADE,
    dropped   INTEGER NOT NULL
);

-- +goose Down
DROP TABLE report_drops;
