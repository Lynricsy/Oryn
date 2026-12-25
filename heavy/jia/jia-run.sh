#!/usr/bin/env bash
# jia-run.sh <格子> [both]：正向，both 时再跑反例
set -uo pipefail
export PATH="/usr/lib/postgresql/16/bin:$HOME/.local/bin:$PATH"
if ! dpkg -s postgresql-16-pgvector >/dev/null 2>&1; then sudo apt-get update -qq; sudo apt-get install -y -qq postgresql-16 postgresql-16-pgvector >/dev/null; fi
command -v uv >/dev/null || curl -LsSf https://astral.sh/uv/install.sh | sh
export JIA_OUT=$HEAVY_ROUND_DIR
bash "$HEAVY/jia/run.sh" "$1" 正; a=$?
b=0; [[ ${2:-} == both ]] && { bash "$HEAVY/jia/run.sh" "$1" 反; b=$?; }
exit $((a | b))
