#!/bin/bash
# [DEBUG-d157] 不占满宿主机，直接控制模拟器内被测进程的调度。
set -euo pipefail
ci=web/src-tauri/ci
suite=$ci/ios-e2e/Tests/DownloadE2ETests.swift
source "$ci/ios-sim.sh"
udid=$(pick_iphone | jq -r .udid)
cat > "$RUNNER_TEMP/observe.swift" <<'SWIFT'
    let dir = URL(fileURLWithPath: ProcessInfo.processInfo.environment["PROBE_DIR"]!)
    func stamp(_ name: String) throws {
      try String(Date().timeIntervalSince1970).write(to: dir.appendingPathComponent(name), atomically: true, encoding: .utf8)
    }
    try until("第二张分享面板打开", timeout: 60) { sheet.exists && save.exists }
    try stamp("opened")
    try app.debugDescription.write(to: dir.appendingPathComponent("opened.txt"), atomically: true, encoding: .utf8)
    try XCUIScreen.main.screenshot().pngRepresentation.write(to: dir.appendingPathComponent("opened.png"))
    try stamp("pause")
    _ = try checkpoint("before-dismiss-query")
SWIFT
awk '/^    let dismiss = / {while ((getline s < probe)>0) print s} /^    dismiss.tap/ {print "    try stamp(\"tap\")"} {print}' probe="$RUNNER_TEMP/observe.swift" "verified/$suite" > "$suite"
awk '/^start_runner e2e / {omit=1; print "failed=0"} /^# ---+ 下载（/ {omit=0} omit {next} {print} /^ok download-sheet$/ {print "source \"$RUNNER_TEMP/slow.sh\""} /^finish_runner$/ {print "wait \"$slow_pid\""}' "$ci/ios-e2e-check.sh" > "$ci/download-only.sh"
cat > "$RUNNER_TEMP/slow.sh" <<'SH'
wait_req before-dismiss-query 300
two_downloads() { [[ $(count download) -eq 2 ]]; }
until_ok before-dismiss-query 60 '第二次下载完成' two_downloads
pid=$(app_pid)
echo "$(date +%T) 第二次下载已落盘，暂停查询 $delay 秒" | tee "$out/slow"
sleep "$delay"
(
  trap 'kill -CONT "$pid" 2>/dev/null || true' EXIT
  for _ in {1..180}; do
    kill -STOP "$pid" || break
    sleep 0.09
    kill -CONT "$pid" || break
    sleep 0.03
    if grep -q '"result":"dismissed"' "$log"; then break; fi
  done
  echo "$(date +%T) 已解除调度限制" >> "$out/slow"
) &
slow_pid=$!
echo "$(date +%T) 宿主 $pid 开始减速，准许查询关闭区域" | tee -a "$out/slow"
ok before-dismiss-query
SH
failed=0
for delay in 35 75; do
  export delay
  out="$PWD/results/$delay"
  mkdir -p "$out"
  export TEST_RUNNER_PROBE_DIR="$out"
  if bash "$ci/download-only.sh" ios-build/Oryn.app ios-build/dist-e2e "$out" && [[ -f $out/.complete ]]; then
    jq -se --argjson d "$delay" '[.[]|select(.event=="download" or .event=="download.share")|.ts] | (.[3]-.[2])/1000 as $dt | if $dt >= $d then $dt else error("未减速") end' "$out/download-events.jsonl"
    echo "slow$delay PASS"
  else
    echo "slow$delay 失败"; failed=1
  fi
  data=$(xcrun simctl get_app_container "$udid" com.lynricsy.oryn data)
  xcrun simctl spawn "$udid" log show --last 10m --style compact --info --debug --predicate 'process == "backboardd" AND category == "TouchEvents" AND eventMessage CONTAINS "presence:"' > "$out/dispatch" || true
  jq -n --slurpfile events "$out/download-events.jsonl" --rawfile op "$out/opened" --rawfile p "$out/pause" --rawfile t "$out/tap" --argjson d "$delay" '
    [$op|tonumber] + [($p|tonumber),($t|tonumber),([$events[]|select(.result=="dismissed")|.ts] | last/1000)] |
    if .[0] <= .[1] and .[2]-.[1] >= $d and .[3] > .[2] then . else error("四个时点不满足要求") end' | tee "$out/time.json"
  find "${data%%/Containers/*}/Containers/Shared" -type f -name 'e2e-download*.bin' -delete
done
exit "$failed"
