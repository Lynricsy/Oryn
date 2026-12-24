#!/bin/bash
# build.sh <完整提交号> [输出目录]：在 /tmp/rv-src 里检出并编出候选，放到 /tmp/rv/bin（或给定目录）。旧环境的程序见 README
set -e; SHA=$1; OUT=${2:-/tmp/rv/bin}; [ -d /tmp/rv-src ] || git -C ~/workspace/repo worktree add --detach /tmp/rv-src "$SHA"
cd /tmp/rv-src; git checkout -q --detach "$SHA"; export GOMAXPROCS=4 GOFLAGS=-p=4; C="taskset -c 0-3 nice -n 10"
$C scripts/fetch-core.sh x64; (cd web && $C bun install --frozen-lockfile); $C make web; $C make build
rm -rf "$OUT"; mkdir -p "$OUT"; cp bin/* "$OUT"/; cp build/core/x64/omp "$OUT"/; git rev-parse HEAD > "$OUT/COMMIT"; "$OUT/omp" --version; echo "BUILD_OK $(cat "$OUT/COMMIT")"
