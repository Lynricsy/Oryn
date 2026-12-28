#!/bin/bash
# [DEBUG-d157] 隔离测试，只在诊断作业的模拟器内运行。
set -euo pipefail
ci=web/src-tauri/ci
suite=$ci/ios-e2e/Tests/DownloadE2ETests.swift
cp "$suite" "$RUNNER_TEMP/original.swift"
awk '/^    \/\/ 点面板外/ {while ((getline line < ".github/probe.swift")>0) print line; omit=1} /^    \/\/ 留时间/ {omit=0} !omit' "$RUNNER_TEMP/original.swift" > "$suite"
awk '/^start_runner e2e / {omit=1; print "failed=0"} /^# ---+ 下载（/ {omit=0} !omit {print} /^ok download-sheet$/ {exit}' "$ci/ios-e2e-check.sh" > "$ci/download-only.sh"
cat >> "$ci/download-only.sh" <<'SH'
bun -e 'const b = Buffer.alloc(8 << 20); for (let i = 0; i < b.length; i++) b[i] = i % 251; await Bun.write(process.argv[1], b)' "$work/want.bin"
verify_save() {
  local saved
  saved=$(find "${data%%/Containers/*}/Containers/Shared" -name 'e2e-download*.bin' -print -quit)
  cmp "$saved" "$work/want.bin"
  echo "[DEBUG-d157] $1 逐字节一致" | tee -a "$out/status"
  mv "$saved" "$work/$1.bin"
}
wait_req first-saved 300
verify_save first
ok first-saved
for stage in outside drag cancel background; do
  wait_req "$stage" 240
  until_ok "$stage" 15 '提示已收起' jq -se 'map(select(.kind=="toast"))|last|.text==""' "$wlog"
  jq -cs 'map(select(.kind=="toast"))|.[-2:]' "$wlog" >> "$out/status"
  echo "[DEBUG-d157] $stage $(last download.share)" | tee -a "$out/status"
  ok "$stage"
done
wait_req restart 300
verify_save second
find "$data/Library/Caches" -name 'e2e-download*.bin' -print > "$out/pre-kill"
test -s "$out/pre-kill"
kill -KILL "$(app_pid)"
gone() { [[ -z $(app_pid) ]]; }
until_ok restart 30 '旧进程退出' gone
SIMCTL_CHILD_ORYN_E2E_URL="$origin/settings/appearance?e2e-download" SIMCTL_CHILD_ORYN_DESKTOP_EVENT_LOG="$log" sim_run 300 xcrun simctl launch "$udid" "$bundle" || fail restart '启动失败'
started_twice() { [[ $(count app.start) = 2 ]]; }
until_ok restart 60 '第二次启动' started_twice
cache_empty() { [[ -z $(find "$data/Library/Caches" -name 'e2e-download*.bin' -print) ]]; }
until_ok restart 15 '缓存清空' cache_empty
echo '[DEBUG-d157] 重启清空缓存' | tee -a "$out/status"
ok restart
finish_runner
cache_empty
jq -se 'map(select(.event=="download.share")|.result)==["shared","dismissed","dismissed","dismissed","dismissed","shared","dismissed"]' "$log"
jq -se 'map(select(.kind=="toast"))|last|.text==""' "$wlog"
SH
export TEST_RUNNER_PROBE_DIR="$PWD/results"
bash "$ci/download-only.sh" ios-build/Oryn.app ios-build/dist-e2e results
