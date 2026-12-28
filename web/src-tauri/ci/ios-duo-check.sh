#!/usr/bin/env bash
# 谓词函数经 until_ok 间接调用
# shellcheck disable=SC2329 source-path=SCRIPTDIR
# iPhone Duo 折叠往返检查（mobile.yml 的 ios-sim (duo)，硬门禁）：同一次会话里「外屏 → 展开 → 合上」，跨 600px 断点来回一趟，
# 确认换布局不重挂载页面、原生根滚动跟随随之撤掉与重建。只在内屏、外屏各跑一遍抓不到这一类问题。
#   - 新建一台 iPhone Duo 模拟器（ios-sim.sh 的 duo_setup），debug 包经 ORYN_E2E_URL 打开 mock Web UI 的线程页
#     （与 ios-e2e-check.sh 同一条生产路径：open_remote、远程能力、宿主命令权限）；
#   - 合上时外屏不到 600pt 宽：compact 下沉侧栏，原生跟随根滚动（sink.set on）；展开后内屏 ≥ 600pt：列侧栏，
#     SinkLayout 退成普通外框并撤掉跟随（sink.set off）；
#   - 折叠与截图用 duoctl（见 ios-sim.sh）：Xcode 更新后若失效，这一步红在 duoctl 的报错上而不是断言上。
# 断言（网页探针 = ios-e2e-preview.mjs 的 main.mount / layout；壳的事件日志 = sink.set）：
#   folded    外屏：最后一条 layout 是 sink = true（宽 < 600），最后一条 sink.set 是 on
#   open      展开：layout 变成 sink = false（宽 ≥ 600），最后一条 sink.set 是 off
#   refolded  合上：layout 回到 sink = true，最后一条 sink.set 是 on
#   全程      main.mount 只有一条：应用壳的 <main> 只挂载过一次（没重挂载，也没整页重新加载）
#   竖栏      外屏（folded / refolded）壳的最后一条 rail 带 side 与竖栏矩形（RailProbe：系统把工具栏竖排在一侧）；
#             竖栏由原生画（RailOverlay，bridge 13）：网页探针的最后一条 rail 竖排着、网页只留占位（native）、页头里看得见的
#             侧栏开关为 0，壳的最后一条 rail.set 没被遮挡、带着页头操作；
#             folded 时 duoctl 点原生竖栏的侧栏开关（按 RailOverlay 的版式从竖栏矩形算中心）：壳记下 rail.tap lead，
#             下沉卡片打开（data-open），再点一次关上；内屏横放时点信息面板开关，rail.set 里它的开合翻转两次。
#             各姿态的 rail / rail.set 原文（含 probe 原始量测与网页探针）写进 Step Summary
# 三个姿态各截一张，duoctl state（铰链角度、当前屏、尺寸）写进 Step Summary；全部断言通过才写 <输出目录>/.complete。
# 失败分两类：
#   断言失败（fail，退出码 1）：App 或网页没到该有的状态，直接判红，不重做；
#   模拟器工具失败（tool_fail，退出码 75）：开机、安装、启动、折叠、截图的命令超时或报错，转屏、点按的命令超时；
#     App 启动过的，还要采到它的主线程且确实空闲。App 不在了、主线程在忙、采不到样，一律按断言失败判红。
#     换一台新模拟器从头做一次，全部断言照样要过；第 1 次的现场留在 <输出目录>/attempt-1，再失败就判红。
#     依据：2026-11-30 至 12-24 的 52 次失败里这一类约占六成，采到的 App 主线程全部空闲，3 秒采样常只有几十个样本（宿主机抢不到 CPU）。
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
wait_scale=${E2E_WAIT_SCALE:-4}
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
  echo "--- 网页探针（layout / main.mount）"
  jq -c 'select(.event == "layout" or .event == "main.mount")' "$wlog" 2>/dev/null || true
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
# turn <步骤> <portrait|landscape>：转屏。命令超时时屏幕可能已经转好，以读回的方向为准
# 没超时却报错（124 以外）是「界面没有跟着转」，可能是 App 的问题，按断言失败处理
turn() {
  local rc=0
  duo rotate "$2" || rc=$?
  if ((rc == 0)) || wait_ok 30 oriented "$2"; then return 0; fi
  if ((rc == 124)); then tool_fail "$1" "duoctl rotate ${2} 超时，屏幕也没有转过去"; fi
  fail "$1" "duoctl rotate ${2} 失败"
}
oriented() { duo state | jq -e --arg o "$1" '.orientation == $o'; }
# screens <标记>：记录 devicectl 每块屏的活动标记与背光状态，原文存 duo-screens-<标记>.json。
# run 46422754343 首次合上后 120 秒里一直 no display is active：区分合上前屏就没亮（休眠、没起来）还是合上后外屏没接上
screens() {
  sim_run 120 xcrun devicectl device info displays -d "$udid" --json-output - >"$out/duo-screens-$1.json" || true
  echo "- ${1} 屏幕：\`$(jq -c '[.result.displays[] | {name, active, backlightState, primary}]' "$out/duo-screens-$1.json" 2>/dev/null || echo 'devicectl 没有返回')\`" |
    tee -a "$summary"
}
shot() { sim_shot_retry "$out/duo-$1.png" 60 || tool_fail "$1" "duoctl screenshot 连续两次各 60 秒没有返回"; }

duo_setup || fail setup "duoctl 准备失败或没有支持 iPhone Duo 的 iOS 运行时（需要 Xcode 27.1+）"
echo "### iPhone Duo 折叠往返（跨 600px 断点）" >>"$summary"
echo "模拟器：iPhone Duo（iOS ${duo_os}），duoctl ${duoctl_rev:0:7}" | tee -a "$summary"
echo >>"$summary"

# mock Web UI 由 Vite 预览，探针把 layout / main.mount 记到 duo-web.jsonl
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

# 开机前：前面的检查（页头、端到端）用的 iPhone 还开着（ios-e2e-check.sh 收尾不关）。Duo 连续两次卡在 bootstatus
# （runs 46225262556、46229779680）。先限时记下开着的设备，再把它们关掉（Duo 是刚建的，此刻开着的都是前序步骤的）：
# 排除两台模拟器争资源，开着的设备列表也留在摘要里对照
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
# 先合上：从外屏起步（合上前的屏幕状态也记下，失败时对照）
screens before-folded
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
# rail_top：最后一条 rail 的内容区顶边只让开横向落在内容区里的遮挡区（probe.occlusions），没有就是 0：
# 内屏横放时系统按竖排状态栏让出整条顶边（82pt），状态栏却在竖栏那一列里（RailProbe.swift）
rail_top() {
  ev rail | tail -1 | jq -e '.probe.bounds.width as $w | .safeArea as $s
    | ([.probe.occlusions[] | select(.x < $w - $s.right and .x + .width > $s.left) | .y + .height] | max // 0) as $t
    | $s.top >= $t - 0.5 and $s.top <= $t + 0.5'
}
# corners <jq 条件>：壳最后一次上报的屏幕圆角（CornerProbe）。合上时外侧两角很圆、靠铰链的两角接近直角；展开后四角都圆
corners() { ev insets | tail -1 | jq -e ".cornerRadii | $1"; }
corners_folded='([.tl, .tr, .bl, .br] | max >= 40 and min < 20)'
corners_open='([.tl, .tr, .bl, .br] | min >= 40)'
# rail_note <姿态>：最后一条 rail 原文进 Step Summary
rail_note() {
  echo "- ${1} rail：\`$(ev rail | tail -1 | jq -c '{side, frame, safeArea, probe}')\`" | tee -a "$summary"
  echo "- ${1} 原生竖栏：\`$(ev rail.set | tail -1 | jq -c 'del(.ts)')\`" | tee -a "$summary"
  echo "- ${1} 网页探针：\`$(probe rail | jq -c 'last | .info')\`" | tee -a "$summary"
}
# native_rail <最少操作数>：原生接管了竖栏——网页探针最后一条 rail 竖排着、网页只留占位、页头里的侧栏开关全藏了；
# 壳最后一条 rail.set 带 key、没被遮挡、页头操作至少这么多个（外屏线程页：视图钮 1 个；内屏横放：会话树与更多，非双段时还有信息面板）
native_rail() {
  probe rail | jq -e 'last | .info | .side != null and .native and .headerToggles == 0' >/dev/null &&
    ev rail.set | tail -1 | jq -e --argjson n "$1" '.key != null and .covered == false and (.actions | length) >= $n'
}
# card_open <true|false>：网页探针最后一条 data-open 的卡片开合
card_open() { probe data-open | jq -e --argjson o "$1" 'last | (.open // false) == $o'; }
# rail_point <i>：原生竖栏上面那根胶囊里第 i 个钮（0 = 侧栏开关，之后按 rail.set 的 actions 顺序）的中心：
# RailOverlay 的胶囊贴竖栏矩形顶边、内边距 4、钮 48pt，水平居中（WebView 坐标 = 屏幕 pt）
rail_point() {
  ev rail | tail -1 | jq -r --argjson i "$1" \
    '.frame | "\(.x + .width / 2 | round) \(.y + 4 + 48 * $i + 24 | round)"'
}
# tapped <part> <行数>：事件日志里第 <行数> 条 rail.tap 之后有这一类点按
tapped() { ev rail.tap | tail -n +"$(($2 + 1))" | jq -se --arg p "$1" 'any(.part == $p)'; }
# tap_rail <步骤> <i> <part>：点原生竖栏上第 i 个钮，等壳记下这一类 rail.tap。以 App 收到点按为准，不看 duoctl 的退出码：
# 宿主机卡顿时点按晚到，duoctl 已被限时终止（run 50785005724：开始 169 秒后 App 收到点按并打开了面板，仍判了失败）
tap_rail() {
  local xy n rc=0
  xy=$(rail_point "$2")
  n=$(ev rail.tap | wc -l)
  # shellcheck disable=SC2086 # xy 是两个数
  duo tap $xy || rc=$?
  if ((rc != 0)); then
    if wait_ok 15 tapped "$3" "$n"; then
      echo "::warning::duoctl tap ${xy} 没有正常返回，但 App 收到了点按，继续"
    elif ((rc == 124)); then
      tool_fail "$1" "duoctl tap ${xy} 超时，App 也没有收到点按"
    else
      # 例如点在屏幕外：坐标来自 App 上报的竖栏矩形
      fail "$1" "duoctl tap ${xy} 失败"
    fi
  fi
  until_ok "$1" 15 "原生竖栏在 (${xy}) 收到点按：rail.tap ${3}" tapped "$3" "$n"
}
# rail_tap <姿态> <true|false>：点原生竖栏的侧栏开关，等卡片开合到位
rail_tap() {
  tap_rail "$1" 0 lead
  until_ok "$1" 30 "点竖栏的侧栏开关后卡片 data-open = $2" card_open "$2"
}
# panel_active <true|false>：壳最后一条 rail.set 里信息面板开关的开合
panel_active() { ev rail.set | tail -1 | jq -e --argjson a "$1" '(.active | index("panel") != null) == $a'; }
# act_tap <姿态>：点原生竖栏里的信息面板开关，等 rail.set 里它的开合翻转
act_tap() {
  local i was
  i=$(ev rail.set | tail -1 | jq '.actions | index("panel") // empty')
  [[ -n $i ]] || fail "$1" "原生竖栏里没有信息面板开关：$(ev rail.set | tail -1 | jq -c .actions)"
  was=$(ev rail.set | tail -1 | jq '.active | index("panel") != null')
  tap_rail "$1" $((i + 1)) action
  until_ok "$1" 30 "点竖栏里的信息面板开关后开合从 ${was} 翻转" panel_active "$([[ $was == true ]] && echo false || echo true)"
}

until_ok folded 90 "web.ready（bridge ≥ 8）" web_ready
until_ok folded 60 "外屏 compact：探针 layout sink = true、宽 < 600" last_layout true
until_ok folded 30 "原生跟随根滚动：最后一条 sink.set 是 on" last_sink true
until_ok folded 30 "外屏竖栏：最后一条 rail 带 side 与矩形" rail_side
until_ok folded 30 "外屏竖栏：内容区顶边只让开内容区里的遮挡区" rail_top
until_ok folded 30 "原生竖栏：视图钮在竖栏里、网页只留占位、页头侧栏开关已隐藏" native_rail 1
until_ok folded 30 "外屏圆角：外侧两角 ≥ 40、铰链侧 < 20" corners "$corners_folded"
until_ok folded 30 "竖栏下原生页头接管外屏标题：header.set 没有侧栏钮、有标题胶囊" header_titled
rail_note folded
rail_tap folded true
rail_tap folded false
shot folded

pose open open
until_ok open 60 "展开后 layout sink = false、宽 ≥ 600" last_layout false
until_ok open 30 "内屏圆角：四角都 ≥ 40" corners "$corners_open"
until_ok open 30 "原生撤掉根滚动跟随：最后一条 sink.set 是 off" last_sink false
rail_note open
shot open

# 内屏横放：系统把工具栏竖排在一侧，展开态页头的操作（会话树、信息面板、更多）进竖栏；点一次有开合状态的那个再点回来
turn landscape landscape
echo "- landscape：\`$(duo state | jq -c '{hingeAngle, activeScreen, orientation, sizePoints}')\`" | tee -a "$summary"
until_ok landscape 30 "内屏横放竖栏：最后一条 rail 带 side 与矩形" rail_side
until_ok landscape 30 "内屏横放竖栏：内容区顶边只让开内容区里的遮挡区（不再按状态栏让出整条顶边）" rail_top
until_ok landscape 30 "内屏横放原生竖栏：页头操作 ≥ 2 个进了竖栏" native_rail 2
rail_note landscape
act_tap landscape
act_tap landscape
shot landscape

pose refolded close
# 内屏转过屏再合上，外屏可能停在横放（run 46220363977：内屏上先 rotate portrait 再合上，外屏仍是 landscape-flipped、678×466，
# 宽 ≥ 600 页面理应是双栏）。往返断言的是竖放的外屏：合上后不是竖放就转回竖放，并确认转好了再断言
if ! oriented portrait >/dev/null; then
  turn refolded portrait
  until_ok refolded 30 "合上后外屏转回竖放" oriented portrait
  echo "- refolded 转回竖放：\`$(duo state | jq -c '{hingeAngle, activeScreen, orientation, sizePoints}')\`" | tee -a "$summary"
fi
until_ok refolded 60 "合上后 layout 回到 sink = true" last_layout true
until_ok refolded 30 "原生重新跟随根滚动：最后一条 sink.set 是 on" last_sink true
until_ok refolded 30 "合上后圆角回到外屏的" corners "$corners_folded"
until_ok refolded 30 "合上后竖栏回来：最后一条 rail 带 side 与矩形" rail_side
until_ok refolded 30 "合上后竖栏：内容区顶边只让开内容区里的遮挡区" rail_top
until_ok refolded 30 "合上后原生竖栏回来（视图钮在竖栏里）" native_rail 1
until_ok refolded 30 "合上后原生页头重新接管外屏标题（没有侧栏钮）" header_titled
rail_note refolded
shot refolded

mounts=$(probe main.mount | jq length)
if [[ $mounts != 1 ]]; then
  fail roundtrip "应用壳的 <main> 挂载了 ${mounts} 次（应为 1）：跨 600px 换布局时页面被重挂载或整页重新加载"
fi
echo "- 往返：<main> 只挂载 1 次，$(probe layout | jq length) 次布局切换" | tee -a "$summary"
if [[ $DUO_ATTEMPT == 2 ]]; then echo "- ✅ 第 2 次（新模拟器）通过全部断言" | tee -a "$summary"; fi
cp "$log" "$out/duo-events.jsonl"
touch "$out/.complete"
