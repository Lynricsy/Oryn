#!/usr/bin/env bash
# run.sh all | timing | withheld | steer：候选上的真实 agent 用例。顶层用例跳过、没跑到都算失败。
set -euo pipefail
magick_() { # Ubuntu 只有第 6 版，命令叫 convert
	command -v magick && return
	command -v convert || { sudo apt-get update -q; sudo apt-get install -yq imagemagick; }
	printf '#!/bin/sh\nexec convert "$@"\n' | sudo tee /usr/local/bin/magick >/dev/null; sudo chmod +x /usr/local/bin/magick
}
magick_
git diff --quiet HEAD && [ "$(git rev-parse HEAD)" = "$(jq -r .ref "$HEAVY/plan.json")" ]
bash "$HEAVY/lib/scene.sh"
trap 'git checkout -q internal/server' EXIT
if [ "$1" = all ]; then
	r=0; scripts/real-omp-tests.sh || r=$?
	cp build/real-omp-tests.log "$HEAVY_ROUND_DIR/"
	exit $r
fi
case $1 in
timing) want='^TestE2EWithheldTimingRealOmp$' skip='^$' n=1 ;;
withheld) want='^TestE2E.*Withheld.*RealOmp$' skip='^TestE2EWithheldTimingRealOmp$' n=10 ;;
steer) want='^TestE2E(SubagentSteer|SteerRecall).*RealOmp$' skip='^$' n=6 ;;
*) exit 2 ;;
esac
export ORYN_REAL_OMP=$PWD/build/core/x64/omp
r=0; go test -count=1 -v -timeout 45m -run "$want" -skip "$skip" ./internal/server >"$HEAVY_ROUND_DIR/test.log" 2>&1 || r=$?
grep -aE -- '^ *--- |^(ok|FAIL|panic)|_test.go:[0-9]+' "$HEAVY_ROUND_DIR/test.log" || true
got=$(grep -acE '^--- PASS' "$HEAVY_ROUND_DIR/test.log" || true)
echo "顶层通过 $got，应有 $n"
[ "$got" = "$n" ] || r=1
exit $r
