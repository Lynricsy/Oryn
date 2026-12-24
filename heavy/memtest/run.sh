#!/usr/bin/env bash
# 独立复核 #467：off = 外发为 0、任务不丢、主人的操作；negative = 放开这道关必须报失败。
set -euo pipefail
export PATH="/usr/lib/postgresql/16/bin:$HOME/.local/bin:$PATH"
# 机器自带 initdb 但没有 pgvector：不能凭 initdb 在不在决定装不装
sudo apt-get update -qq
sudo apt-get install -y -qq postgresql-16 postgresql-16-pgvector >/dev/null
command -v uv >/dev/null || curl -LsSf https://astral.sh/uv/install.sh | sh
mkdir -p scripts; cp -r "$HEAVY/memtest/recheck-off" scripts/
RC_OUT="$HEAVY_ROUND_DIR" bash scripts/recheck-off/run.sh "$1"
