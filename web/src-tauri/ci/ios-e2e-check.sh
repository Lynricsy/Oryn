#!/usr/bin/env bash
# jq 程序里的 $w / $k / $s / $o 是 jq 变量（单引号是故意的）；谓词函数与 cleanup 经 until_ok / trap 间接调用
# shellcheck disable=SC2016,SC2329 source-path=SCRIPTDIR
# 真触摸冒烟。下载仅在相关原生变更或发版时附加，复用已编好的 UI 测试包。
set -euo pipefail
if (($# != 3)); then
  echo "用法：$0 <Oryn.app> <mock Web UI 构建目录> <输出目录>" >&2
  exit 2
fi
app=$1
dist=$(cd "$2" && pwd)
mkdir -p "$3"
out=$(cd "$3" && pwd)
bundle=com.lynricsy.oryn
here=$(cd "$(dirname "$0")" && pwd)
wait_scale=${E2E_WAIT_SCALE:-2}
web=$(cd "$here/../.." && pwd)
summary=${GITHUB_STEP_SUMMARY:-/dev/null}
port=47613
# 用不带点的主机名：ATS 默认放行（iOS 17 起 IP 字面量不再默认放行）；localhost 也是安全上下文
origin="http://localhost:$port"
work=$(mktemp -d)
sync="$work/sync"
mkdir -p "$sync"
server=""
runner=""
frozen=""
cleanup() {
  if [[ -n $runner ]]; then kill "$runner" 2>/dev/null || true; fi
  if [[ -n $frozen ]]; then kill -CONT "$frozen" 2>/dev/null || true; fi
  if [[ -n $server ]]; then kill "$server" 2>/dev/null || true; fi
  rm -rf "$work"
}
trap cleanup EXIT

command -v xcodegen >/dev/null || brew install xcodegen

# shellcheck source=ios-sim.sh
source "$here/ios-sim.sh"
pick=$(pick_iphone)
udid=$(jq -r .udid <<<"$pick")
echo "### iOS 原生底栏端到端（真实网页 + 触摸）" >>"$summary"
echo "模拟器：$(jq -r '"\(.name)（iOS \(.os)）"' <<<"$pick")" | tee -a "$summary"
echo >>"$summary"

cp -R "$here/ios-e2e" "$work/proj"
(cd "$work/proj" && xcodegen generate --quiet)
xcb=(-project "$work/proj/OrynE2E.xcodeproj" -scheme OrynE2E -destination "id=$udid" -derivedDataPath "$work/dd")
xcodebuild build-for-testing "${xcb[@]}" -quiet
(cd "$web" && exec bun "$here/ios-e2e-preview.mjs" "$dist" "$port" "$out/sink-web.jsonl") >"$out/preview.log" 2>&1 &
server=$!
for _ in $(seq 1 60); do
  curl -fsS -o /dev/null "$origin/" && break
  sleep 0.5
done
curl -fsS -o /dev/null "$origin/" || {
  echo "::error::mock Web UI 没起来（${origin}）"
  cat "$out/preview.log"
  exit 1
}

# 页头测试的 h-keyboard 要系统软键盘真的弹出：模拟器连着 Mac 的硬件键盘时点输入框不出软键盘，开机前断开
defaults write com.apple.iphonesimulator ConnectHardwareKeyboard -bool false
xcrun simctl boot "$udid" 2>/dev/null || true
xcrun simctl bootstatus "$udid" -b
xcrun simctl install "$udid" "$app"
data=$(xcrun simctl get_app_container "$udid" "$bundle" data)
log="$data/tmp/events.jsonl"
mkdir -p "$data/tmp"
rm -f "$log"
rm -f "$out/.complete" "$out/download.complete"
ev() { grep -F "\"event\":\"$1\"" "$log" 2>/dev/null || true; }
last() { ev "$1" | tail -1; }
# fail <步骤> <原因>：先趁 App 还活着落盘诊断，再告诉测试（它读到 .fail 就带着原因抛错、App 随之退出），最后打印现场后退出。
# 顺序要紧：以前先写 .fail，XCTest 立刻结束，之后的截图（可能卡 20 秒）与系统日志（最多 60 秒）跑完才采样，App 早已不在，
# 分不清是 Oryn 主线程空转还是 CoreSimulator 截图挂住
fail() {
  # App 卡住（启动页出不来、截图不返回）时看主线程停在哪
  app_sample "$out/e2e-fail-$1-sample.txt"
  # 宿主机最忙的进程：截图挂住时分清是 Oryn 在占 CPU，还是 CoreSimulator / SimRenderServer 自己卡住。
  # macOS top 第一次采样的 %CPU 全是 0（run 46225262556），采两次（间隔 1 秒），tail 取第二次
  pg_timeout 30 top -l 2 -s 1 -o cpu -n 12 -stats pid,command,cpu,mem 2>/dev/null | tail -14 >"$out/e2e-fail-$1-top.txt" || true
  cp "$log" "$out/$events" 2>/dev/null || true
  printf '%s' "$2" >"$sync/$1.fail"
  echo "::error::端到端（${1}）：${2}"
  echo "- ❌ ${1}：${2}" >>"$summary"
  # 现场截图（限时，截不到不影响报错）：判断是页面没打开、白屏还是原生没接管
  sim_shot "$out/e2e-fail-$1.png" 20 || true
  echo "--- 事件日志"
  cat "$log" 2>/dev/null || true
  echo "--- xcodebuild（末尾）"
  tail -80 "$xlog" || true
  # WebKit 的进程也带上：ATS 拦截、导航失败都记在那里
  echo "--- 系统日志（末尾）"
  pg_timeout 60 xcrun simctl spawn "$udid" log show --last 5m --style compact \
    --predicate 'processImagePath CONTAINS "Oryn" OR processImagePath CONTAINS "WebKit"' 2>/dev/null | tail -200 || true
  exit 1
}

# 等测试走到这一步，测试提前退出也要报错。
wait_req() {
  local secs=$(($2 * wait_scale)) end
  end=$((SECONDS + secs))
  while ((SECONDS < end)); do
    if [[ -f $sync/$1.req ]]; then
      return 0
    fi
    kill -0 "$runner" 2>/dev/null || fail "$1" "UI 测试在走到这一步之前就退出了（见 $(basename "$xlog")）"
    sleep 0.25
  done
  fail "$1" "${secs} 秒内测试没有走到这一步"
}

# until_ok <步骤> <秒> <说明> <命令…>：命令成功为止（按墙钟计时，命令本身可能要等；等待预算 × wait_scale）
until_ok() {
  local step=$1 secs=$(($2 * wait_scale)) what=$3 end
  shift 3
  end=$((SECONDS + secs))
  while ((SECONDS < end)); do
    if "$@" >/dev/null 2>&1; then return 0; fi
    sleep 0.25
  done
  fail "$step" "${secs} 秒内没有等到：${what}"
}

# 最后一条某事件满足 jq 条件（$k = 页头测试打开的线程 id）
last_is() {
  last "$1" | jq -e --arg k "${thread:-}" "$2"
}
# web_ready <最低 bridge>：host_ready 过了远程能力的权限校验才会记 web.ready；bridge 8 = 卡片开合是根滚动、原生按 contentOffset 跟随
web_ready() { ev web.ready | jq -se --arg o "$origin" --argjson b "$1" 'any(.origin == $o and .bridge >= $b)'; }
# clear_of_system <header.set|tabbar.set>：最后一次上报的原生控件避开系统区域（壳量到的安全区，rail 事件的 probe）：
# 页头三件的上沿不高于顶部安全区，底栏的下沿不低于底部安全区。不成立时退出码非 0，输出一句可读的位置对照
clear_of_system() {
  jq -se -r --arg e "$1" '
    (map(select(.event == "rail")) | last | .probe) as $p
    | (map(select(.event == $e and .on)) | last) as $s
    | $p.safeArea.top as $top | ($p.bounds.height - $p.safeArea.bottom) as $bottom
    | (if $e == "header.set" then ([$s.lead, $s.title, $s.trail] | map(select(. != null) | .y) | min) as $y
        | {ok: ($y >= $top), text: "页头上沿 y = \($y)，状态栏下沿 y = \($top)"}
       else ($s.frame | .y + .height) as $y
        | {ok: ($y <= $bottom), text: "底栏下沿 y = \($y)，手势条区上沿 y = \($bottom)"} end)
    | .text, (if .ok then empty else error("overlap") end)' "$log" 2>/dev/null
}
# assert_clear <步骤> <事件>：原生控件压在状态栏 / 手势条上就点不到（安全区晚到而没有重量），等它自己让开，让不开判失败
assert_clear() {
  local end=$((SECONDS + 10 * wait_scale)) seen
  until seen=$(clear_of_system "$2"); do
    ((SECONDS < end)) || fail "$1" "原生控件压在系统区域上，用户点不到：${seen:-缺少 rail 或 $2 事件}"
    sleep 0.25
  done
  echo "- 避让（${1}）：${seen}" >>"$summary"
}
# 底栏可先于 WebKit 提交第一帧；启动基线要等原生实际观察到网页根滚动抵达关闭位。
initial_closed() {
  last sink.trace | jq -se --argjson x "$sink_w" '
    (last // {}) | (.op == "move" or .op == "jump" or .op == "done" or .op == "noop")
    and .to >= ($x - 0.5) and .to <= ($x + 0.5)'
}
wlog="$out/sink-web.jsonl"
wlines() { wc -l <"$wlog" 2>/dev/null | tr -d ' ' || echo 0; }
ok() {
  local body='{}'
  if (($# > 1)); then body=$2; fi
  printf '%s' "$body" >"$sync/$1.tmp"
  mv "$sync/$1.tmp" "$sync/$1.ok"
  echo "- ✅ $1" >>"$summary"
}

# 测试进程就绪后由 simctl 冷启动，避免 XCUIApplication.launch 在 App 已运行时仍等不到 PID。
# 三次握手各用自己的步骤名，不能让后一个用例读到前一次的应答。关掉并行测试，克隆的模拟器没装 App。
start_runner() {
  local phase=$1 suite=$2 url=$3 step="launch-$1"
  rm -rf "$out/$phase.xcresult"
  TEST_RUNNER_E2E_SYNC="$sync" TEST_RUNNER_E2E_WAIT_SCALE="$wait_scale" \
    xcodebuild test-without-building "${xcb[@]}" -only-testing:"OrynE2E/$suite" -parallel-testing-enabled NO \
    -resultBundlePath "$out/$phase.xcresult" >"$xlog" 2>&1 &
  runner=$!
  wait_req "$step" 420
  SIMCTL_CHILD_ORYN_E2E_URL="$url" SIMCTL_CHILD_ORYN_DESKTOP_EVENT_LOG="$log" \
    sim_run 300 xcrun simctl launch "$udid" "$bundle" || fail "$step" "simctl launch 没有完成"
  until_ok "$step" 60 "app.start" last_is app.start '.'
  ok "$step"
}

# finish_runner：等当前这次 xcodebuild 跑完，事件日志存进产物；UI 测试失败则退出
finish_runner() {
  local rc
  set +e
  wait "$runner"
  rc=$?
  set -e
  runner=""
  cp "$log" "$out/$events"
  if ((rc != 0)); then
    echo "::error::UI 测试失败（xcodebuild 退出码 ${rc}）"
    echo "- ❌ UI 测试失败（xcodebuild 退出码 ${rc}，见产物 e2e/$(basename "$xlog")）" >>"$summary"
    tail -120 "$xlog"
    exit 1
  fi
}
xlog="$out/xcodebuild.log"
events=events.jsonl
start_runner e2e TabBarE2ETests "$origin/"
wait_req loaded 420
until_ok loaded 30 "e2e.open" last_is e2e.open '.'
last_is e2e.open '.ok' >/dev/null || fail loaded "ORYN_E2E_URL 没有打开：$(last e2e.open)"
until_ok loaded 60 "web.ready（${origin}，bridge ≥ 8）" web_ready 8
until_ok loaded 60 "sink.set（on：原生跟随根滚动）" last_is sink.set '.on'
until_ok loaded 60 "tabbar.set（原生底栏接管）" last_is tabbar.set '.on and .frame != null'
assert_clear loaded tabbar.set
frame=$(last tabbar.set | jq -c .frame)
sink_w=$(jq '2 * .x + .width' <<<"$frame")
until_ok loaded 120 "根滚动初始落在关闭位（${sink_w}pt）" initial_closed
# 首页左上角的侧栏钮由原生页头接管（只有侧栏钮的 spec，key = home）；显示稳了网页钮才对读屏隐藏，测试点到的就是原生钮
until_ok loaded 30 "header.set（首页原生侧栏钮接管，key = home）" last_is header.set '.on and .key == "home"'
until_ok loaded 30 "header.show（alpha 1：首页原生侧栏钮显示）" last_is header.show '.alpha == 1'
assert_clear loaded header.set
ok loaded "{\"frame\":$frame}"

wait_req open 120
until_ok open 15 "首页侧栏钮未触发" last_is header.event '.op == "lead" and .key == "home"'
until_ok open 15 "侧栏未打开" last_is sink.show '.open == true'
ok open
wait_req projects 120
until_ok projects 15 "原生点击上报 tabbar.tap（projects）" last_is tabbar.tap '.id == "projects"'
until_ok projects 15 "网页切到「项目」后回发 tabbar.set（selected = projects）" \
  last_is tabbar.set '.on and .selected == "projects"'
ok projects
wait_req closed 120
until_ok closed 15 "右上角的按钮没有收起侧栏" last_is sink.show '.open == false'
ok closed
finish_runner
# mock 的 MAIN_THREAD（web/src/mock/fixtures.ts）：有 orb、有视图钮；标题菜单的子页用「颜色」（无 box 的运行环境行直达信息页）
thread=T-0193a1b2-0000-7000-8000-00000000a001
events=header-events.jsonl
xlog="$out/xcodebuild-header.log"
# 每次启动使用独立事件日志。
app_stop || exit 1
rm -f "$log"
start_runner header HeaderE2ETests "$origin/t/$thread"

wait_req h-loaded 420
until_ok h-loaded 30 "e2e.open" last_is e2e.open '.'
last_is e2e.open '.ok' >/dev/null || fail h-loaded "ORYN_E2E_URL 没有打开：$(last e2e.open)"
until_ok h-loaded 60 "web.ready（${origin}，bridge ≥ 8）" web_ready 8
until_ok h-loaded 30 "sink.set（on：原生跟随根滚动）" last_is sink.set '.on'
until_ok h-loaded 30 "header.set（原生页头接管 ${thread}）" last_is header.set '.on and .key == $k'
until_ok h-loaded 30 "header.show（alpha 1：原生页头显示）" last_is header.show '.alpha == 1'
assert_clear h-loaded header.set
hset=$(last header.set)
ok h-loaded "$hset"
wait_req h-menu 60
until_ok h-menu 15 "header.event（menu = title）" last_is header.event '.op == "menu" and .menu == "title" and .key == $k'
ok h-menu
wait_req h-dialog 60
until_ok h-dialog 15 "header.event（select / title / rename）" \
  last_is header.event '.op == "select" and .menu == "title" and .id == "rename" and .key == $k'
until_ok h-dialog 15 "对话框盖住页头后原生让位（header.show alpha 0）" last_is header.show '.alpha == 0'
ok h-dialog
wait_req h-return 60
until_ok h-return 15 "对话框关掉后原生页头回来（header.show alpha 1）" last_is header.show '.alpha == 1'
wmark=$(wlines)
ok h-return
# 自 h-return 放行起网页探针的视口采样（beacon 到达顺序不保证，按 seq 排）
kb_samples() {
  tail -n "+$((wmark + 1))" "$wlog" | jq -sc 'map(select(.event == "viewport")) | sort_by(.seq) | map(.info)'
}
# 聚焦输入框那一刻（键盘弹出之前）的采样：scrollX 是侧栏关闭位，h 是没有键盘时的视觉视口高。
# 还没有这条采样时退出码非 0（先筛出 sx、h 都是数字的，再构造对象；否则 first 的 null 会变成 {sx:null,h:null} 被当成成功）
kb_base() {
  kb_samples | jq -ec 'map(select(.why == "focusin" and .active == "textarea"
    and (.sx | type) == "number" and (.h | type) == "number")) | first // empty | {sx, h}'
}
# 键盘弹出并稳定后：最后一条采样里视觉视口比聚焦时矮了 100pt 以上（键盘真的占了位置）、页面没被推走、横向没动、
# 输入框在键盘上沿之上。键盘高按聚焦前后的视觉视口高之差算，不用 innerHeight − 视觉视口高：实测 iOS 27.2 弹键盘时
# innerHeight 跟着缩（interactive-widget=resizes-content），两者相减恒为 0
kb_settled() {
  kb_samples | jq -e --argjson b "$kb_b" '
    def mag: if . < 0 then -. else . end;
    last | . != null and .active == "textarea" and .scale == 1 and ($b.h - .h) > 100
      and (.top | mag) < 1 and (.sy | mag) < 1 and ((.sx - $b.sx) | mag) < 1 and .bottom <= .h + 1'
}
wait_req h-keyboard 120
until_ok h-keyboard 15 "聚焦输入框时的视口采样（focusin）" kb_base
kb_b=$(kb_base)
kb_end=$((SECONDS + 20 * wait_scale))
until kb_settled >/dev/null 2>&1; do
  ((SECONDS < kb_end)) || fail h-keyboard \
    "软键盘弹出后页面被推走或输入框被键盘挡住（期望视觉视口比聚焦时的 $(jq .h <<<"$kb_b")pt 矮 100pt 以上，offsetTop、scrollY 为 0，scrollX = $(jq .sx <<<"$kb_b")，输入框底边 ≤ 视觉视口高）：$(kb_samples)"
  sleep 0.25
done
echo "- 软键盘：$(kb_samples | jq -c 'last')" | tee -a "$summary"
ok h-keyboard

finish_runner
touch "$out/.complete"
if [[ ${CHECK_DOWNLOAD:-false} != true ]]; then exit 0; fi
events=download-events.jsonl
xlog="$out/xcodebuild-download.log"
app_stop || exit 1
rm -f "$log"
# 冻结 Safe Browsing 服务（没在跑就先拉起来）：App 若又去等它，下载永远不开始，下面等不到分享面板。
# 模拟器里的 pid 就是宿主机的 pid；经模拟器的 launchctl 找，不会碰到宿主机自己的同名服务
sb=com.apple.Safari.SafeBrowsing.Service
for _ in $(seq 1 10); do
  frozen=$(pg_timeout 60 xcrun simctl spawn "$udid" launchctl list | awk -v l="$sb" '$3 == l && $1 ~ /^[0-9]+$/ {print $1}') || true
  [[ -n $frozen ]] && break
  pg_timeout 60 xcrun simctl spawn "$udid" launchctl start "$sb" || true
  sleep 1
done
if [[ -z $frozen ]] || ! kill -STOP "$frozen"; then
  echo "::error::没能冻结模拟器里的 ${sb}（pid ${frozen:-无}），下载检查证明不了什么"
  exit 1
fi
echo "已冻结 ${sb}（pid ${frozen}）"
start_runner download DownloadE2ETests "$origin/settings/appearance?e2e-download"
wait_req download-sheet 420
# 面板关闭会删除文件，在它打开时先核对落盘内容，再验证取消后确实清理。
cached=$(find "$data/Library/Caches" -name 'e2e-download*.bin' -print)
bun -e 'const b = Buffer.alloc(64 << 10); for (let i = 0; i < b.length; i++) b[i] = i % 251; await Bun.write(process.argv[1], b)' "$work/want.bin"
cmp "$cached" "$work/want.bin" || fail download-sheet "下载内容不一致"
ok download-sheet
wait_req download-dismissed 120
until_ok download-dismissed 15 "没有收到分享取消回执" last_is download.share '.result == "dismissed"'
until_ok download-dismissed 15 "关闭后下载缓存未清理" test ! -e "$cached"
ok download-dismissed
finish_runner
# 服务中途被系统换掉的话，上面等于没冻结过
frozen_state=$(ps -o stat= -p "$frozen" 2>/dev/null || true)
kill -CONT "$frozen" 2>/dev/null || true
frozen=""
[[ ${frozen_state:0:1} == T ]] || fail download-dismissed "Safe Browsing 服务没有全程冻结"
touch "$out/download.complete"
