#!/bin/bash
# [DEBUG-d157] 只在本次工作流的临时模拟器和 UI 测试进程内减速，不给整机加负载。
set -euo pipefail
ci=web/src-tauri/ci
suite=$ci/ios-e2e/Tests/DownloadE2ETests.swift
source "$ci/ios-sim.sh"
udid=$(pick_iphone | jq -r .udid)
awk '/^start_runner e2e / {omit=1; print "failed=0"} /^# ---+ 下载（/ {omit=0} !omit' "$ci/ios-e2e-check.sh" > "$ci/download-only.sh"
cat > "$RUNNER_TEMP/slow.sh" <<'SH'
if [[ $MODE = slow* ]]; then
  (
    until_ok slow 120 '第二次下载' two_downloads
    pid=$(app_pid)
    tester=$(pgrep -n -f "/Devices/${udid}/.*/OrynE2E-Runner.app/OrynE2E-Runner( |$)")
    trap 'kill -CONT "$pid" "$tester" 2>/dev/null || true' EXIT
    echo "$(date +%T) 测试进程 $tester 取界面前后暂停 ${MODE#slow}s；宿主 $pid 随后按 25% 时间运行" | tee "$out/slow"
    kill -STOP "$tester"
    sleep "${MODE#slow}"
    kill -CONT "$tester"
    for _ in {1..140}; do
      kill -STOP "$pid" || break
      sleep 0.09
      kill -CONT "$pid" || break
      sleep 0.03
      if grep -q '"result":"dismissed"' "$log"; then break; fi
    done
    echo "$(date +%T) 已解除调度限制" >> "$out/slow"
  ) &
  slow_pid=$!
fi
SH
# 反证只改变送往 XCTest 的事件流，真实 JSONL 和网页仍收到系统回执。
cat > "$RUNNER_TEMP/filter.sh" <<'SH'
two_downloads() { [[ $(count download) -eq 2 ]]; }
view_log="$log"
if [[ $MODE = lost ]]; then
  view_log="$out/visible.jsonl"
  touch "$log"
  tail -n +1 -f "$log" | awk '!/"result":"dismissed"/{print;fflush()}' > "$view_log" &
fi
SH
sed -i '' -e 's/TEST_RUNNER_E2E_LOG="$log"/TEST_RUNNER_E2E_LOG="$view_log"/' -e '/^start_runner download /i\
source "$RUNNER_TEMP/filter.sh"
' -e '/^ok download-sheet$/a\
source "$RUNNER_TEMP/slow.sh"
' -e '/^finish_runner$/a\
if [[ $MODE = slow* ]]; then wait "$slow_pid"; fi
' "$ci/download-only.sh"
failed=0
for MODE in slow35 open lost slow75 missing; do
  export MODE
  out="$PWD/results/$MODE"
  mkdir -p "$out"
  cp "verified/$suite" "$suite"
  unset E2E_WAIT_SCALE
  expected=''
  case $MODE in
    open) sed -i '' 's/dismiss.tap()/dismiss.press(forDuration: 1.6)/' "$suite"; expected='点关闭区域后分享面板仍在';;
    lost) expected='分享面板已收起，但没有 download.share（dismissed）';;
    missing) sed -i '' 's/\["PopoverDismissRegion"\]/["MissingRegion"]/' "$suite"; expected='找不到关闭区域';;
  esac
  if [[ -n $expected ]]; then export E2E_WAIT_SCALE=1; fi
  if bash "$ci/download-only.sh" ios-build/Oryn.app ios-build/dist-e2e "$out"; then
    if [[ -z $expected && -f $out/.complete && -s $out/slow ]]; then echo "$MODE PASS"; else echo "$MODE 意外通过或没有施加调度限制"; failed=1; fi
  elif [[ -n $expected ]] && grep -F 'error:' "$out/xcodebuild-download.log" | grep -F "$expected" > "$out/expected.txt"; then
    echo "$MODE 如预期失败：$expected"
    if [[ $MODE = lost ]]; then grep -F '"result":"dismissed"' "$out/download-events.jsonl"; ! grep -F '"result":"dismissed"' "$out/visible.jsonl" || exit 1; fi
  else
    echo "$MODE 异常失败"; failed=1
  fi
  data=$(xcrun simctl get_app_container "$udid" com.lynricsy.oryn data)
  find "${data%%/Containers/*}/Containers/Shared" -type f -name 'e2e-download*.bin' -delete
done
exit "$failed"
