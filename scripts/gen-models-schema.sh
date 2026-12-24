#!/usr/bin/env bash
# 从 core/source.json 钉住的 omp 导出 models.yml 的结构规则，写到 core/models-schema.json（编进 orynd，逐个 provider 判断写法），
# 并让 Core 自己对一批自动变异的写法下结论，写到 core/testdata/models-schema-cases.json（CI 据此核对控制面的判断）。
# 升级 Core 之后重新运行一次；忘了的话 core 包的测试会失败。
#
# 用法：scripts/gen-models-schema.sh   （先用 scripts/fetch-core.sh 取得钉住的 omp）
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

case "$(uname -m)" in x86_64 | amd64) arch=x64 ;; *) arch=arm64 ;; esac
omp="$PWD/build/core/$arch/omp"
want="$(jq -r ".sha256[\"linux-$arch\"]" core/source.json)"
[ "$(sha256sum "$omp" | cut -d' ' -f1)" = "$want" ] || { echo "$omp 不是 core/source.json 钉住的版本，先运行 scripts/fetch-core.sh $arch" >&2; exit 1; }

home="$(mktemp -d)"
trap 'rm -rf "$home"' EXIT
mkdir -p core/testdata
# 规则作为扩展在 omp 里运行：它内置的模块只有这样才拿得到
env -i HOME="$home" PATH=/usr/bin:/bin PI_NATIVES_DIR="${PI_NATIVES_DIR:-$HOME/.omp/natives}" ORYN_TAG="$(jq -r .tag core/source.json)" ORYN_OUT="$PWD/core" \
	"$omp" models --json -e "$PWD/scripts/models-schema.ext.ts" >/dev/null
[ -e "$home/done" ] || { echo "导出失败：扩展没有运行完" >&2; exit 1; }
ls -l core/models-schema.json core/testdata/models-schema-cases.json
