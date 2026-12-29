#!/usr/bin/env bash
# 谓词函数经 until_ok 间接调用
# shellcheck disable=SC2329 source-path=SCRIPTDIR
# 同一会话跨过 600px 再折回，状态以网页实际布局、原生滚动和页头记录为准。
# 仅模拟器工具出错且能证明 App 空闲时才换设备重试一次。
# 用法：ios-duo-check.sh <Oryn.app> <mock Web UI 构建目录> <输出目录>
set -euo pipefail
if (($# != 3)); then
  echo "用法：$0 <Oryn.app> <mock Web UI 构建目录> <输出目录>" >&2
  exit 2
fi
mkdir -p "$3"
out=$(cd "$3" && pwd)
if [[ -z ${DUO_ATTEMPT:-} ]]; then
  rc=0
  DUO_ATTEMPT=1 bash "$0" "$@" || rc=$?
  if ((rc != 75)); then exit "$rc"; fi
  mkdir -p "$out/attempt-1"
  # summary.md 是正在写的 Step Summary，留在原处
  find "$out" -mindepth 1 -maxdepth 1 ! -name attempt-1 ! -name summary.md -exec mv {} "$out/attempt-1/" \;
  echo "::warning::iPhone Duo 折叠往返：第 1 次败在模拟器工具上（现场在产物的 attempt-1），换一台新模拟器重做"
  printf '\n- ⚠️ 第 1 次败在模拟器工具上，换一台新模拟器重做\n\n' >>"${GITHUB_STEP_SUMMARY:-/dev/null}"
  DUO_ATTEMPT=2 exec bash "$0" "$@"
fi
app=$1
dist=$(cd "$2" && pwd)
# 命令超时时留下卡住的进程的采样（pg_timeout）
export PG_DUMP=$out
launched=""
bundle=com.lynricsy.oryn
here=$(cd "$(dirname "$0")" && pwd)
web=$(cd "$here/../.." && pwd)
summary=${GITHUB_STEP_SUMMARY:-/dev/null}
# 等待预算倍数，与 ios-e2e-check.sh 相同：只放宽等待，不改判定
wait_scale=${E2E_WAIT_SCALE:-2}
# 与 ios-e2e-check.sh 的 47613 错开，两步不会抢端口
port=47614
origin="http://localhost:$port"
# mock 的 MAIN_THREAD（web/src/mock/fixtures.ts）
thread=T-0193a1b2-0000-7000-8000-00000000a001
wlog="$out/duo-web.jsonl"
work=$(mktemp -d)
started="$work/started"
touch "$started"
server=""
udid=""
log=""
cleanup() {
  if [[ -n $server ]]; then kill "$server" 2>/dev/null || true; fi
  # sim_drop 在 ios-sim.sh（下面 source）：限时并打标记，清理卡住也不拖住整步
  if [[ -n $udid ]]; then sim_drop "$udid"; fi
  rm -rf "$work"
}
trap cleanup EXIT

# shellcheck source=ios-sim.sh
source "$here/ios-sim.sh"

# capture <步骤> <说明>：打出失败说明并留现场（截图、屏幕状态、事件日志、App 主线程采样、宿主机负载、CoreSimulator 日志）
capture() {
  local level=error
  # 第 1 次的工具失败还会重做，不标成错误
  if [[ ${retryable:-} == yes && $DUO_ATTEMPT == 1 ]]; then level=warning; fi
  echo "::${level}::iPhone Duo 折叠往返（${1}）：${2}"
  echo "- ❌ ${1}：${2}" >>"$summary"
  if [[ -n $udid && -n $duoctl ]]; then
    sim_shot "$out/duo-fail-$1.png" 30 || true
    screens "fail-$1"
  fi
  echo "--- 事件日志"
  cat "$log" 2>/dev/null || true
  [[ -n $log ]] && cp "$log" "$out/duo-events.jsonl" 2>/dev/null || true
  echo "--- 网页探针（layout）"
  jq -c 'select(.event == "layout")' "$wlog" 2>/dev/null || true
  app_sample "$out/duo-fail-$1-sample.txt"
  { uptime; pg_timeout 30 top -l 2 -s 1 -o cpu -n 12 -stats pid,command,cpu,mem 2>/dev/null | tail -14; } |
    tee "$out/duo-fail-$1-host.txt" || true
  tail -n 400 "$HOME/Library/Logs/CoreSimulator/CoreSimulator.log" >"$out/duo-fail-$1-coresimulator.log" 2>/dev/null || true
  crashes | while read -r f; do cp "$f" "$out/" || true; done
}
# crashes：本次检查开始之后 Oryn 留下的崩溃报告（模拟器里的 App 是宿主进程，报告在宿主机上）
crashes() { find "$HOME/Library/Logs/DiagnosticReports" -name 'Oryn*' -newer "$started" 2>/dev/null || true; }
fail() {
  capture "$@"
  exit 1
}
# tool_fail <步骤> <说明>：模拟器工具失败。App 启动过的，拿不出「主线程空闲」的采样就按断言失败处理
tool_fail() {
  local retryable=yes sample="$out/duo-fail-$1-sample.txt"
  local why="" report=""
  capture "$@"
  # 系统写崩溃报告要几秒，出错那一刻可能还没有：最多再等 10 秒
  report=$(crashes)
  for _ in 1 2 3 4 5; do
    if [[ -n $report ]]; then break; fi
    sleep 2
    report=$(crashes)
  done
  if [[ -n $report ]]; then
    why="Oryn 崩溃过（$(basename "$(head -1 <<<"$report")")）"
    while read -r f; do cp "$f" "$out/" || true; done <<<"$report"
  elif [[ -z $launched ]]; then
    exit 75
  elif [[ -z $(app_pid) ]]; then
    why="Oryn 已不在运行"
  elif [[ ! -s $sample ]]; then
    why="没有采到 Oryn 的主线程，不能证明 App 没卡住"
  elif ! main_idle "$sample"; then
    why="Oryn 主线程没有空闲"
  else
    exit 75
  fi
  echo "::error::iPhone Duo 折叠往返（${1}）：${why}，按 App 的问题判失败，不重做"
  echo "- ❌ ${1}：${why}，不重做" >>"$summary"
  exit 1
}

# wait_ok <秒> <命令…>：命令成功为止（等待预算 × wait_scale），等不到返回 1
wait_ok() {
  local end=$((SECONDS + $1 * wait_scale))
  shift
  while ((SECONDS < end)); do
    if "$@" >/dev/null 2>&1; then return 0; fi
    sleep 0.5
  done
  return 1
}
# until_ok <步骤> <秒> <说明> <命令…>：等不到就按断言失败处理
until_ok() {
  local step=$1 secs=$2 what=$3
  shift 3
  wait_ok "$secs" "$@" || fail "$step" "$((secs * wait_scale)) 秒内没有等到：${what}"
}

# pose <步骤> <open|close>：动画折叠（iOS 27.1 运行时上瞬间跳变会让模拟器之后切不了屏），读回状态写进摘要。
# duoctl 拨完铰链后每 0.6 秒读一次当前屏，读到两块屏都没亮就直接报 no display is active，
# 不在它自己 8 秒的期限里接着等（runs 46383737516、46383741724 的 Duo 都红在首次合上）。
# duoctl 报错后改由这里等铰链角度到位且目标屏亮起，等不到才判失败。run 46422754343 等了 120 秒仍无亮屏，
# 说明不全是换屏途中的瞬时空档；合上前后的屏幕状态见 screens 写进摘要的记录。
# 只看亮屏不够：首次合上前外屏可能本来就亮着，铰链命令自身失败也会被当成恢复
pose() {
  local screen=inner hinge='.hingeAngle >= 120'
  [[ $2 == close ]] && screen=cover hinge='.hingeAngle <= 30'
  duo "$2" --duration 1 || wait_ok 30 posed "$screen" "$hinge" ||
    tool_fail "$1" "duoctl ${2} 报错，之后 $((30 * wait_scale)) 秒内铰链没有到位（${hinge}）或 ${screen} 屏没有亮起（见上面 duoctl 的报错；Xcode 更新后私有接口可能变了）"
  echo "- ${1}：\`$(duo state | jq -c '{hingeAngle, activeScreen, orientation, sizePoints}')\`" | tee -a "$summary"
}
# posed <cover|inner> <jq 条件>：duoctl state 读到的当前屏是它，且铰链角度满足条件（读不到角度时 null 不满足）
posed() { duo state | jq -e --arg s "$1" "(.activeScreen == \$s) and (.hingeAngle != null) and ($2)"; }
# screens <标记>：记录 devicectl 每块屏的活动标记与背光状态，原文存 duo-screens-<标记>.json。
# run 46422754343 首次合上后 120 秒里一直 no display is active：区分合上前屏就没亮（休眠、没起来）还是合上后外屏没接上
screens() {
  sim_run 120 xcrun devicectl device info displays -d "$udid" --json-output - >"$out/duo-screens-$1.json" || true
  echo "- ${1} 屏幕：\`$(jq -c '[.result.displays[] | {name, active, backlightState, primary}]' "$out/duo-screens-$1.json" 2>/dev/null || echo 'devicectl 没有返回')\`" |
    tee -a "$summary"
}
duo_setup || fail setup "duoctl 准备失败或没有支持 iPhone Duo 的 iOS 运行时（需要 Xcode 27.1+）"
echo "### iPhone Duo 折叠往返（跨 600px 断点）" >>"$summary"
echo "模拟器：iPhone Duo（iOS ${duo_os}），duoctl ${duoctl_rev:0:7}" | tee -a "$summary"
echo >>"$summary"

# mock Web UI 由 Vite 预览，探针把 layout 记到 duo-web.jsonl
(cd "$web" && exec bun "$here/ios-e2e-preview.mjs" "$dist" "$port" "$wlog") >"$out/preview.log" 2>&1 &
server=$!
for _ in $(seq 1 60); do
  curl -fsS -o /dev/null "$origin/" && break
  sleep 0.5
done
curl -fsS -o /dev/null "$origin/" || {
  cat "$out/preview.log"
  fail setup "mock Web UI 没起来（${origin}）"
}

# 关掉同一机器上前序测试用的普通 iPhone，避免和 Duo 争资源。
booted=$(sim_run 60 xcrun simctl list devices booted -j | jq -c '[.devices[][] | {udid, name, state}]') ||
  booted='"simctl list devices booted 没有完成"'
echo "- 开机前已开着的设备：\`${booted}\`" | tee -a "$summary"
for b in $(jq -r 'if type == "array" then .[].udid else empty end' <<<"$booted"); do
  if [[ $b == "$udid" ]]; then continue; fi
  sim_run 120 xcrun simctl shutdown "$b" || echo "::warning::关掉前序设备 ${b} 没有完成，照常开 Duo"
done
sim_run 300 xcrun simctl boot "$udid" || tool_fail setup "simctl boot 没有完成"
sim_run 300 xcrun simctl bootstatus "$udid" -b || tool_fail setup "simctl bootstatus 没有完成"
sim_run 300 xcrun simctl install "$udid" "$app" || tool_fail setup "simctl install 没有完成"
pose folded close
# 与 boot / install 同一上限：Duo 模拟器上 install 返回后 LaunchServices 还在登记，get_app_container 实测卡过 74 秒以上
data=$(sim_run 300 xcrun simctl get_app_container "$udid" "$bundle" data) || tool_fail setup "simctl get_app_container 没有完成"
log="$data/tmp/events.jsonl"
mkdir -p "$data/tmp"
rm -f "$log"
SIMCTL_CHILD_ORYN_E2E_URL="$origin/t/$thread" SIMCTL_CHILD_ORYN_DESKTOP_EVENT_LOG="$log" \
  sim_run 300 xcrun simctl launch "$udid" "$bundle" >/dev/null || {
    # App 起来过（写了事件日志或进程在）就要按 App 的状态判定，不能只当成命令失败；崩溃报告由 tool_fail 查
    if [[ -s $log || -n $(app_pid) ]]; then launched=yes; fi
    tool_fail launch "simctl launch 没有完成"
  }
launched=yes

# 谓词
ev() { grep -F "\"event\":\"$1\"" "$log" 2>/dev/null || true; }
web_ready() { ev web.ready | jq -se --arg o "$origin" 'any(.origin == $o and .bridge >= 8)'; }
# 网页探针的某类事件，按页面（nav）与 seq 排成数组：beacon 到达顺序不保证
probe() { jq -sc --arg e "$1" 'map(select(.event == $e)) | sort_by(.nav, .seq)' "$wlog" 2>/dev/null || echo '[]'; }
# last_layout <true|false>：最后一条 layout 的下沉侧栏有无，且宽度落在对应的一侧（compact < 600 ≤ medium / expanded）
last_layout() { probe layout | jq -e --argjson s "$1" 'last | .info.sink == $s and ((.info.w < 600) == $s)'; }
# last_sink <true|false>：壳的最后一条 sink.set
last_sink() { ev sink.set | tail -1 | jq -e --argjson o "$1" '.on == $o'; }
# 竖栏下外屏的原生页头只剩标题胶囊并已淡入（ios-sim.sh 的 header_titled_in：按事件顺序，淡入须晚于最近一次撤掉）
header_titled() { header_titled_in "$log"; }
# rail_side：壳的最后一条 rail 竖排在某一侧，且竖栏矩形不空
rail_side() { ev rail | tail -1 | jq -e '(.side == "left" or .side == "right") and .frame.width > 0 and .frame.height > 0'; }
cover() {
  until_ok "$1" 60 "外屏未回到窄布局" last_layout true
  until_ok "$1" 30 "原生根滚动未接管" last_sink true
  until_ok "$1" 30 "外屏竖栏未就绪" rail_side
  until_ok "$1" 30 "外屏原生页头未接管标题" header_titled
}
until_ok folded 90 "web.ready（bridge ≥ 8）" web_ready
cover folded
pose open open
until_ok open 60 "展开后 layout sink = false、宽 ≥ 600" last_layout false
until_ok open 30 "原生未撤掉根滚动跟随" last_sink false
pose refolded close
cover refolded
if [[ $DUO_ATTEMPT == 2 ]]; then echo "- ✅ 第 2 次（新模拟器）通过全部断言" | tee -a "$summary"; fi
cp "$log" "$out/duo-events.jsonl"
touch "$out/.complete"
