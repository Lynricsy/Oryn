#!/bin/bash
# [DEBUG-d157] 仅供下载现场复查，临时工作流调用。
set -euo pipefail
ci=web/src-tauri/ci
suite=$ci/ios-e2e/Tests/DownloadE2ETests.swift
cp "$suite" "$RUNNER_TEMP/original.swift"
awk '/^start_runner e2e / {omit=1; print "failed=0"} /^# ---+ 下载（/ {omit=0} !omit' "$ci/ios-e2e-check.sh" > "$ci/download-only.sh"
source "$ci/ios-sim.sh"
udid=$(pick_iphone | jq -r .udid)
failed=0
for mode in gestures; do
  out="$PWD/results/$mode"
  mkdir -p "$out"
  export TEST_RUNNER_PROBE_DIR="$out" TEST_RUNNER_PROBE_MODE="$mode"
  awk '/^    \/\/ 点面板外/ {while ((getline line < ".github/probe.swift")>0) print line; omit=1} /^    \/\/ 留时间/ {omit=0} !omit' "$RUNNER_TEMP/original.swift" > "$suite"
  if bash "$ci/download-only.sh" ios-build/Oryn.app ios-build/dist-e2e "$out" && [[ -f $out/.complete ]]; then
    echo "$mode 通过"
  else
    echo "$mode 失败"
    failed=1
  fi
  data=$(xcrun simctl get_app_container "$udid" com.lynricsy.oryn data)
  find "$data/Library/Caches" -name 'e2e-download*.bin' > "$out/left.txt"
  find "${data%%/Containers/*}/Containers/Shared" -type f -name 'e2e-download*.bin' -delete
  xcrun simctl spawn "$udid" log show --last 10m --style compact --info --debug --predicate 'process == "Oryn" OR process == "SharingUIService" OR process == "backboardd" AND category == "TouchEvents"' | gzip > "$out/native.gz" || true
done
exit "$failed"
