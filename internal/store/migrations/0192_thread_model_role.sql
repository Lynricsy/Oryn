-- +goose Up
-- 线程正在用的模型 role：活动分支末端仍然生效的来源记录（oryn-model-source）里的 role 与 alias，供列表显示是谁在做。
-- NULL = 没有记录，或最后一次是手动选的模型。由控制面在来源记录、叶子变化时更新（threads.syncRoleLocked）。
ALTER TABLE threads ADD COLUMN model_role TEXT;
ALTER TABLE threads ADD COLUMN model_role_alias TEXT;

-- 已有线程按入库顺序取最后一条来源记录或模型切换；重试回退、prewalk 是临时切换，不算。
-- 切过分支的线程可能取到别的分支上的记录，下一次选模型或切分支时改正。
-- 先把那条记录的正文放进新列，再从正文里取值。
UPDATE threads SET model_role = (
    SELECT CAST(e.payload AS TEXT) FROM entries e
    WHERE e.thread_id = threads.id AND instr(e.file, '/') = 0 AND e.type IN ('model_change', 'custom')
      AND (e.type = 'model_change' OR instr(e.payload, CAST('oryn-model-source' AS BLOB)) > 0)
      AND CASE WHEN NOT json_valid(CAST(e.payload AS TEXT)) THEN 0
               WHEN e.type = 'custom' THEN COALESCE(json_extract(CAST(e.payload AS TEXT), '$.customType'), '') = 'oryn-model-source'
               ELSE COALESCE(json_extract(CAST(e.payload AS TEXT), '$.role'), '') NOT IN ('fallback', 'prewalk') END
    ORDER BY e.seq DESC LIMIT 1
);
UPDATE threads SET
    model_role = CASE WHEN json_extract(model_role, '$.data.v') = 1
                       AND json_extract(model_role, '$.data.source') IN ('role', 'startup')
                       AND json_type(model_role, '$.data.role') = 'text'
                      THEN NULLIF(json_extract(model_role, '$.data.role'), '') END,
    model_role_alias = CASE WHEN json_extract(model_role, '$.data.v') = 1
                             AND json_extract(model_role, '$.data.source') IN ('role', 'startup')
                             AND json_type(model_role, '$.data.alias') = 'text'
                            THEN NULLIF(NULLIF(json_extract(model_role, '$.data.alias'), ''), json_extract(model_role, '$.data.role')) END
WHERE model_role IS NOT NULL;

-- +goose Down
ALTER TABLE threads DROP COLUMN model_role_alias;
ALTER TABLE threads DROP COLUMN model_role;
