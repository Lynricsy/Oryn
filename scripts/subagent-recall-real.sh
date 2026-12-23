#!/usr/bin/env bash
# 用某个 oryn-core 引用构建 omp，跑子 agent 插话撤回的真实链路：scripts/subagent-recall-real.sh <oryn-core 目录> <引用> [遍数]
# 目录须是单独的 worktree（会被切到该引用），packages/natives/native 里要有本平台的原生模块。
set -euo pipefail
core=$1 ref=$2 n=${3:-1} root=$(cd "$(dirname "$0")/.." && pwd)
git -C "$core" fetch -q origin
git -C "$core" checkout -q -f --detach "origin/$ref" 2>/dev/null || git -C "$core" checkout -q -f --detach "$ref"
echo "引用 $ref tree $(git -C "$core" rev-parse 'HEAD^{tree}')，未提交的改动：$(git -C "$core" status --porcelain | wc -l)"
(cd "$core" && bun install --frozen-lockfile >/dev/null && cd packages/coding-agent && bun run build >/dev/null)
cd "$root"
# 单独的网络命名空间：假模型端听 7811，不与本机的 orb 出口相撞
ORYN_NEXT_OMP=${ORYN_NEXT_OMP:-$core/packages/coding-agent/dist/omp} unshare -Un --map-current-user --keep-caps sh -c 'ip link set lo up && exec "$@"' sh \
  go test ./internal/server -timeout 100m -count="$n" -run 'SteerRecall|WithheldRecall' -v
