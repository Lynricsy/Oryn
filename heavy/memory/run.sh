#!/usr/bin/env bash
# 记忆全关的验证。当前目录是被测提交的干净检出。
#   off | negative | agent   复核线程的 recheck-off/run.sh（真实 Hindsight 1.3.2 + 假下游），判断标准不改
set -euo pipefail
mode=$1
case $mode in
off | negative | agent)
	export PATH="/usr/lib/postgresql/16/bin:$HOME/.local/bin:$PATH"
	if ! command -v initdb >/dev/null || [ ! -f /usr/share/postgresql/16/extension/vector.control ]; then
		sudo apt-get update -qq
		sudo apt-get install -y -qq postgresql-16 postgresql-16-pgvector >/dev/null
	fi
	command -v uv >/dev/null || curl -LsSf https://astral.sh/uv/install.sh | sh
	initdb --version; uv --version
	mkdir -p scripts; cp -r "$HEAVY/memory/recheck-off" scripts/
	RC_OUT="$HEAVY_ROUND_DIR" bash scripts/recheck-off/run.sh "$mode" ;;
*) echo "不认识 $mode"; exit 2 ;;
esac
