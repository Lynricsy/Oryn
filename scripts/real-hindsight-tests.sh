#!/usr/bin/env bash
# 用真实的 Hindsight 与假的模型、嵌入、重排服务端跑记忆外发用例（internal/memory 的 TestReal*）。CI 没有 Hindsight，
# 这些用例在那里跳过；升级 Hindsight 版本、改中转的脱敏或暂停之后要跑一次。约 3 分钟，不连接任何外部服务。
#
# 用法：scripts/real-hindsight-tests.sh [go test 的 -run 模式，缺省 TestReal]
# 依赖：go、uv、jq、postgres（initdb、psql）与 pgvector。Hindsight 装在 build/hindsight-<版本>/ 的虚拟环境里；新写入的用例
# 用钉住的真实 omp（scripts/fetch-core.sh 取回），也可以设 ORYN_REAL_OMP。
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."
version="${HINDSIGHT_VERSION:-1.3.2}"
venv="build/hindsight-$version"
if [[ ! -x "$venv/bin/hindsight-api" ]]; then
	uv venv --quiet --python 3.12 "$venv"
	uv pip install --quiet --python "$venv/bin/python" "hindsight-api-slim==$version"
fi
if [[ -z "${ORYN_REAL_OMP:-}" ]]; then
	scripts/fetch-core.sh
	case "$(uname -m)" in aarch64 | arm64) arch=arm64 ;; *) arch=x64 ;; esac
	export ORYN_REAL_OMP="$PWD/build/core/$arch/omp"
fi
ORYN_REAL_HINDSIGHT="$PWD/$venv/bin/hindsight-api" go test ./internal/memory/ -run "${1:-TestReal}" -v -count=1 -timeout 15m
