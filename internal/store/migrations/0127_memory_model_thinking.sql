-- +goose Up
-- 记忆各用途的思考档位：NULL = 不单独指定（Core 按模型自己的默认）。跟随 default 的用途连同档位一起跟随。
-- 中转把它写进请求体（OpenAI 的 reasoning_effort / reasoning.effort、Anthropic 的 output_config.effort），
-- 经 Core 的 auth-gateway 换成上游各自的思考参数。
ALTER TABLE memory_models ADD COLUMN thinking_level TEXT;

-- +goose Down
ALTER TABLE memory_models DROP COLUMN thinking_level;
