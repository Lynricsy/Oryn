#!/usr/bin/env bash
set -euo pipefail
export PATH="/usr/lib/postgresql/16/bin:$HOME/.local/bin:$PATH"
sudo apt-get update -qq
sudo apt-get install -y -qq postgresql-16 postgresql-16-pgvector >/dev/null
command -v uv >/dev/null || curl -LsSf https://astral.sh/uv/install.sh | sh
RK_OUT="$HEAVY_ROUND_DIR" bash "$HEAVY/memtest/recheck-off/rk.sh" "$1"
