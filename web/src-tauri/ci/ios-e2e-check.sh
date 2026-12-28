#!/usr/bin/env bash
# jq 程序里的 $w / $k / $s / $o 是 jq 变量（单引号是故意的）；谓词函数与 cleanup 经 until_ok / trap 间接调用
# shellcheck disable=SC2016,SC2329 source-path=SCRIPTDIR
# iOS 模拟器里原生底栏、原生页头与可替换图标的端到端检查（mobile.yml 的 ios-sim (e2e)，硬门禁）：真实网页、真实宿主权限、真实触摸。
# 与 ios-header-check.sh 的原生页头演示互补：演示绕过网页直接调插件，这里走生产路径的每一环——
#   - mock Web UI（VITE_MOCK=1 的构建）由本机 vite preview 提供在 http://localhost:<端口>；
#   - debug 包读 ORYN_E2E_URL（mobile.rs 的 e2e_open，仅 debug 构建），跳过配对，经与生产相同的 open_remote 打开它：
#     远程能力与 MOBILE_HOST_PERMISSIONS 照常注入，页面的 host_ready / host_sink_* / host_tab_bar_* / host_header_* 都过权限校验；
#   - 页面认出 iOS 壳（壳注入的 window.__ORYN_HOST__，bridge ≥ 8）并进入 compact 下沉侧栏布局：先 host_sink_set(true) 让原生跟随
#     WKWebView 的根滚动，之后原生底栏（系统 UITabBar，浮在 WebView 之上、右缘随根滚动裁到卡片左缘；被网页内容盖住时隐藏、
#     网页胶囊顶上）与原生页头（线程页三件；首页只有侧栏钮，key = home）才接管（壳在 sink 接管前拒绝非空的 set）；
#   - 卡片开合 = 根滚动视图的横向滚动（<html data-sink-native>，scrollX 最大 = 关闭、0 = 打开）：手指拖动与松手吸附是系统滚动，
#     按钮 / 卡片条 / 再点已选分区这类程序化开合经 host_sink_show 由原生逐帧推进；原生页头与底栏在同一进程里按 contentOffset
#     同帧跟随，网页不再发卡片位置，开合期间也不发 header.show；
#   - 触摸由 XCUITest 合成（ios-e2e/，XcodeGen 生成工程）：经模拟器 HID 与 UIKit 命中测试，网页、原生底栏与原生页头收到的都是真触摸。
# 四个 UI 测试先后各跑一次 xcodebuild（-only-testing），测试与本脚本经共享目录交接（见 E2ESupport.swift）。
# 开合到位由测试的无障碍断言先行（卡片条、页头侧栏按钮、原生侧栏钮的矩形，±1pt），脚本确认事件、连拍到停稳再比像素。
# 底栏（TabBarE2ETests.swift，从首页 / 起步）：
#   loaded   页面就绪：sink.set（on）早于第一条 tabbar.set；首页的原生侧栏钮接管（header.set key = home、header.show alpha 1），
#            截关闭态基线，回传胶囊矩形（来自事件日志 tabbar.set）
#   open     点侧栏钮（此时网页钮已对读屏隐藏，点到的是原生钮）：header.event（op = lead、key = home），sink.show（open）=
#            原生推进，到位后不回弹（no_bounce），截图（卡片条左缘到侧栏宽、原生按钮在、网页胶囊隐藏在测试里断言）
#   closed   点露出的卡片条：sink.show（关），到位后不回弹，截图
#   drag     卡片左缘内起手拖到 0.7 × 侧栏宽并按住：拖动是系统滚动，事件日志里没有信号（也不该有 sink.show）；就绪看截图——
#            胶囊横条连拍两张一致（卡片停住）、与关闭基线不同、又不是打开态（没松手）；松手后按网页探针确认卡片实际平移过半
#   projects 点原生底栏的「项目」：等 tabbar.tap 与网页回发的 tabbar.set（selected = projects），截图（侧栏保持打开在测试里断言）
#   swipe    在原生底栏上按住「项目」横滑到第 1 项再松手（系统透镜换选中）：等 tabbar.tap 与 tabbar.set（selected = threads），截图
#   final    再点已选中的第 1 项收起侧栏（侧栏是 drag 拖开的）：sink.show（关），到位后不回弹，截图
# 页头（HeaderE2ETests.swift，直接打开 mock 的线程页 /t/<MAIN_THREAD>）：
#   h-loaded  sink.set（on）早于第一条 tabbar.set 与 header.set；header.set（key = 线程 id）与 header.show（alpha 1）：
#             原生页头接管，回传三件矩形与侧栏宽
#   h-native  原生三件接管、网页三件隐藏（无障碍树断言在测试里），截图
#   h-menu    点原生标题胶囊：等 header.event（menu = title），截图
#   h-sub     点「颜色」行进子页：此时不应有任何 select，截图
#   h-back    点返回行回主页，截图
#   h-dialog  点「改名」：等 header.event（select / title / rename），网页打开对话框、遮挡探测让原生让位（header.show alpha 0），截图
#   h-return  点遮罩关掉对话框：等 header.show（alpha 1），截图；从这里起数 header.show
#   h-views   点原生视图钮：系统菜单（UIMenu）展开，等 header.event（menu = trail），截图
#   h-view-pick 点系统菜单里当前视图「对话」：等 header.event（select / trail / agent），菜单收起
#   h-sidebar 点原生侧栏钮：等 header.event（lead）与 sink.show（open）；原生页头的位移由原生从根滚动算，没有新的 header.show，截图
#   h-closed  点卡片条关侧栏：sink.show（关），仍没有新的 header.show，截图
#   h-drag    卡片左缘内起手按住拖到 0.7 × 侧栏宽：页头行连拍两张一致、与关闭态不同、又不是打开态；松手后确认实际平移过半；
#             像素断言原生页头行与卡片内容停在同一位移（揭示边左侧是不动的侧栏）
#   h-end     松手吸附到打开、点卡片条关上之后：sink.show（关），自 h-return 起仍没有新的 header.show，截图
#   h-keyboard 点输入框、系统软键盘弹出后（测试确认键盘在无障碍树里）：网页探针的视口采样（sink-web.jsonl 的 viewport）里
#             最后一条是页面没被推走——视觉视口 offsetTop、scrollY 都回到 0，scrollX 与聚焦时一样（侧栏仍关着），
#             键盘占高 > 100pt，输入框底边在键盘上沿之上（lib/viewport.ts：--kb-inset 让位 + settleViewport 拉回），截图
# 可替换图标（AppIconE2ETests.swift，直接打开 mock 的 /settings/appearance）：点「品牌色」、点掉系统提示、
#   等 appicon.set（accent），再点「黑白」同样等 appicon.set（default）；测试自己完成，脚本只核对事件顺序。
# 横屏（OrientationE2ETests.swift）：手机竖着拿，打开线程的「桌面」点「放大」，界面横过来；「竖屏」「横屏」「收回」各转一次。
# 下载（DownloadE2ETests.swift）：点页面上的 <a download>（途中再点一次），等分享面板弹出，选「存储到“文件”」存下；再下一次，关掉面板。
#   脚本核对存下的文件逐字节一致、提示里出现过百分比与速度、两次的结果依次是 shared,dismissed、缓存目录清空。
#   全程冻结模拟器里系统的 Safe Browsing 服务：下载不能等它（它在刚建好的模拟器上会几分钟不答复）。
# 像素断言（逐区域比较，同 ios-region-diff.swift）全部打印并写进 Step Summary，任一不符则退出码 1；
# 全部断言跑完且通过才写 <输出目录>/.complete。
# 事件日志里的 sink.show / tabbar.cover / header.show 只有 debug 包会写（mobile.rs）。就绪靠事件日志与测试的无障碍断言
# （按住拖动靠连拍截图），不靠固定 sleep。
# 用法：ios-e2e-check.sh <Oryn.app> <mock Web UI 构建目录> <输出目录>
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
# 等待预算倍数：until_ok / wait_req 写的秒数是机器正常时的量级，实际等待乘以它；UI 测试的 until 同样乘（TEST_RUNNER_E2E_WAIT_SCALE）。
# CI 的 macOS arm64 机器拥挤时整机慢数倍（同一镜像下原样重跑 rc.6 也会超时），只放宽等待，不改任何判定
wait_scale=${E2E_WAIT_SCALE:-4}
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

# 工具与 UI 测试先编译：工具链问题在启动模拟器之前就暴露
xcrun --sdk macosx swiftc -O "$here/ios-region-diff.swift" -o "$work/region-diff"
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
# 核对自动屏幕采集确实关了（project.yml）：生成的 scheme 与 build-for-testing 写出的 xctestrun 里的采集配置打进日志
echo "--- 自动屏幕采集配置（scheme TestAction / xctestrun）"
sed -n '/<TestAction/,/>/p' "$work/proj/OrynE2E.xcodeproj/xcshareddata/xcschemes/OrynE2E.xcscheme" | grep -E 'ScreenCapture|AttachmentLifetime' || true
for run in "$work"/dd/Build/Products/*.xctestrun; do
  plutil -p "$run" | grep -iE 'ScreenCapture|AttachmentLifetime' || echo "（${run##*/} 里没有采集相关的键）"
done

# mock Web UI 仍由 Vite 预览；探针把网页滚动、焦点与触摸记到单独的制品，和 sink.trace 按 ts 对齐。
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
rm -rf "$out/e2e.xcresult" "$out/header.xcresult" "$out/appicon.xcresult" "$out/download.xcresult"

# ---------------------------------------------------------------- 事件日志与交接

# ev <事件名>：该事件的全部行
ev() { grep -F "\"event\":\"$1\"" "$log" 2>/dev/null || true; }
last() { ev "$1" | tail -1; }
count() { ev "$1" | wc -l | tr -d ' '; }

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

# wait_req <步骤> <秒>：等测试走到这一步，它带来的 JSON 存进 $req（等待预算 × wait_scale）
wait_req() {
  local secs=$(($2 * wait_scale)) end
  end=$((SECONDS + secs))
  while ((SECONDS < end)); do
    if [[ -f $sync/$1.req ]]; then
      req=$(cat "$sync/$1.req")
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
# sink_first <事件>：第一条 sink.set（on）在事件日志里早于第一条该事件——原生底栏 / 页头只在根滚动跟随接管后才 set
# （旧网页连新壳时非空的 set 在这一步被拒，退回网页页头 / 底栏）
sink_first() {
  jq -se --arg e "$1" '
    (to_entries | map(select(.value.event == "sink.set" and .value.on == true)) | first | .key) as $s
    | (to_entries | map(select(.value.event == $e)) | first | .key) as $t
    | $s != null and $t != null and $s < $t' "$log"
}
# sink_shown <true|false>：自上一步放行（$mark = 那时 sink.show 的条数）起有程序化开合请求、最后一条的 open 是给定值。
# 按钮、卡片条、再点已选分区都经 host_sink_show 交给原生逐帧推进；手指拖动与松手吸附是系统滚动，不产生 sink.show
sink_shown() { ev sink.show | tail -n "+$((mark + 1))" | jq -se --argjson o "$1" 'length > 0 and (last | .open == $o)'; }
# 自上一步放行（$lines = 那时事件日志的行数）起的 sink.trace，单行 JSON 数组
step_traces() { tail -n "+$((lines + 1))" "$log" | jq -sc 'map(select(.event == "sink.trace"))'; }
# 到位：原生动画走完（done）、一步落位（jump，含网页截止兜底：CI 上网页命令到原生常晚几百毫秒，兜底会把还在走的动画
# 截住一步落完）、或本来就在终点（noop）
arrived='map(.op == "done" or .op == "jump" or .op == "noop") | index(true)'
trace_arrived() { step_traces | jq -e "($arrived) != null"; }
# 底栏可先于 WebKit 提交第一帧；启动基线要等原生实际观察到网页根滚动抵达关闭位。
initial_closed() {
  last sink.trace | jq -se --argjson x "$sink_w" '
    (last // {}) | (.op == "move" or .op == "jump" or .op == "done" or .op == "noop")
    and .to >= ($x - 0.5) and .to <= ($x + 0.5)'
}
# no_bounce <步骤>：程序化开合第一次到位后，等过网页的截止兜底窗口（请求后 SINK_REQUEST_MS 一步落位，
# CI 上原生与定时器都可能晚到）。拒绝从别处发起的 jump / start，也拒绝从终点
# 离开超过 1pt 的 move：网页可直接用 scrollTo 拉回，不一定再发命令；起点允许 0.5pt 的浮点和像素舍入误差。
bounce_traces() {
  jq -c "
    def absdiff: if . < 0 then -. else . end;
    ($arrived) as \$d
    | .[\$d].to as \$target
    | .[\$d + 1:]
    | map(select(
        ((.op == \"jump\" or .op == \"start\") and ((.x - .to) | absdiff) > 0.5)
        or (.op == \"move\" and ((.x - \$target) | absdiff) <= 0.5
            and ((.to - \$target) | absdiff) > 1)))"
}
no_bounce() {
  local step=$1 bad
  until_ok "$step" 15 "程序化开合到位（sink.trace done / jump / noop）" trace_arrived
  sleep 4
  bad=$(step_traces | bounce_traces)
  [[ $bad == "[]" ]] ||
    fail "$step" "开合到位后卡片又离开终点（回弹）：${bad}；本步轨迹：$(step_traces)"
}

# pt → 截图像素（scale 在 loaded 步骤由基线截图算出）
px() { awk -v v="$1" -v s="$scale" 'BEGIN { printf "%d", v * s + 0.5 }'; }
calc() { awk "BEGIN { print $1 }"; }
# 网页探针的事件（ios-e2e-preview.mjs 写入；beacon 到达顺序不保证，按 seq 排）
wlog="$out/sink-web.jsonl"
wlines() { wc -l <"$wlog" 2>/dev/null | tr -d ' ' || echo 0; }
# transcript_shown：页头测试启动后（$hweb = 那时网页探针日志的行数；日志是追加写，同一输出目录重跑也会留着旧页）
# 最近打开的页面（timeOrigin 最大，按所有事件算）里，网页探针最后一次量到转录可视区里有消息行。
# 这一页还没有 transcript 读数时退出码非 0，继续等，不拿旧页的读数顶替
transcript_shown() {
  tail -n "+$((hweb + 1))" "$wlog" | jq -se '(map(.nav) | max) as $n
    | map(select(.nav == $n and .event == "transcript")) | sort_by(.seq) | last | .info.rows > 0'
}
# drag_card <起始行>：起始行之后第一次松手（touchend；系统滚动接走手势时可能是 touchcancel）时卡片的实际平移（pt）
# = 侧栏宽 − 当时的根横滚位置（手指已按住静止，就是截图时的位置）；还没等到时退出码非 0
drag_card() {
  tail -n "+$(($1 + 1))" "$wlog" 2>/dev/null | jq -se --argjson w "$sink_w" '
    map(select((.event == "touchend" or .event == "touchcancel") and (.info.x | type) == "number"))
    | sort_by(.seq) | first | $w - .info.x'
}
# check_drag <步骤> <起始行> <手指位移>：等到这次拖动的松手，确认卡片实际平移过半（系统按落点吸附：过半到打开、否则回关闭）；
# 结果存进 $card。没过半时直接报出实际平移，不等测试在「松手后期望侧栏打开」上超时
check_drag() {
  until_ok "$1" 60 "拖动松手（网页探针的 touchend）" drag_card "$2"
  card=$(drag_card "$2")
  echo "- $1：手指位移 ${3}pt，松手时卡片实际平移 ${card}pt（侧栏宽 ${sink_w}pt）" | tee -a "$summary"
  awk -v c="$card" -v w="$sink_w" 'BEGIN { exit !(c > w / 2) }' ||
    fail "$1" "松手时卡片只平移 ${card}pt，没过侧栏宽 ${sink_w}pt 的一半（手指位移 ${3}pt，差值是 XCUITest 拖动的起拖滞后）"
}
# rdiff <图 a> <图 b> <x> <y> <宽> <高>（pt）[b 的 x（pt）]：两张图（完整路径）区域的不同像素占比
rdiff() { "$work/region-diff" "$1" "$2" "$(px "$3")" "$(px "$4")" "$(px "$5")" "$(px "$6")" ${7:+"$(px "$7")"}; }
# strip_diff <图 a> <图 b> <x（pt）> <宽（pt）>：胶囊所在横条里同位置区域的不同像素占比
strip_diff() { rdiff "$1" "$2" "$3" "$fy" "$4" "$fh"; }
# at_most <比值> <阈值>
at_most() { awk -v r="$1" -v t="$2" 'BEGIN { exit !(r <= t) }'; }

# 限时截图（见 ios-sim.sh 的 sim_shot_retry：稳定检查点超时重截一次）；普通步骤截不到图直接判失败
shot() { sim_shot_retry "$out/e2e-$1.png" 60 || fail "$1" "截图连续两次各 60 秒没有返回（模拟器卡住）"; }
# steady_shot <步骤> [x y 宽 高（pt）]：程序化开合由原生逐帧推进、系统吸附也没有「停稳」事件；连拍到比较区域前后两张一致（≤ 0.01）
# 才收下后一张。比较区域缺省是胶囊所在的底栏横条；页头基线传页头横条（液态玻璃透出背后的转录，转录还在排版或滚动时页头像素跟着变）。
# 120 秒停稳预算在拿到基线（首张截图与缩放比）之后才开始，且至少比较一次：准备阶段慢不会变成「比较 0 次」。
# 没停稳时把最后比较的一对图存成 e2e-<步骤>-steady-{a,b}.png，报错带比较次数、最后的差异率与各阶段耗时（区分画面在动还是模拟器慢）
steady_shot() {
  local prev="$work/steady-prev.png" next="$work/steady-next.png" older="$work/steady-older.png"
  local t0=$SECONDS t base_s prep_s=0 shot_s=0 shot_max=0 end n=0 ratio=""
  sim_shot_retry "$prev" 60 || fail "$1" "截图连续两次各 60 秒没有返回（模拟器卡住）"
  base_s=$((SECONDS - t0))
  if [[ -z ${scale:-} ]]; then
    t=$SECONDS
    local pw
    pw=$(sips -g pixelWidth "$prev" | awk '/pixelWidth/ { print $2 }')
    scale=$(jq -r --argjson pw "$pw" '$pw / .width' <<<"$req")
    prep_s=$((SECONDS - t))
  fi
  end=$((SECONDS + 120))
  while :; do
    t=$SECONDS
    sim_shot_retry "$next" 60 || fail "$1" "截图连续两次各 60 秒没有返回（模拟器卡住）"
    t=$((SECONDS - t))
    shot_s=$((shot_s + t))
    if ((t > shot_max)); then shot_max=$t; fi
    ratio=$(rdiff "$next" "$prev" "${2:-$fx}" "${3:-$fy}" "${4:-$fw}" "${5:-$fh}") || fail "$1" "比较连拍截图失败（ios-region-diff 退出码非 0）"
    n=$((n + 1))
    if at_most "$ratio" 0.01; then
      mv "$next" "$out/e2e-$1.png"
      return 0
    fi
    mv "$prev" "$older"
    mv "$next" "$prev"
    ((SECONDS < end)) || break
  done
  cp "$older" "$out/e2e-$1-steady-a.png"
  cp "$prev" "$out/e2e-$1-steady-b.png"
  fail "$1" "120 秒内比较区域没有停稳（连拍两张总是不同）：比较 ${n} 次，最后一次差异率 ${ratio}；基线截图 ${base_s} 秒、sips/jq ${prep_s} 秒、连拍截图共 ${shot_s} 秒（单张最长 ${shot_max} 秒），总耗时 $((SECONDS - t0)) 秒"
}

# hold <步骤> <截图名> <x> <y> <宽> <高>（pt）<关闭基线> <打开基线>：测试正按住拖动，连拍到区域停在拖开处——前后两张一致
# （≤ 0.01，卡片停住了）、与关闭基线不同（确实拖开了）、又不是打开基线（打开 = 已松手吸附）——存成 e2e-<截图名>.png，返回 0。
# 截图超过按住时长（40 秒 × wait_scale，与测试的按住时长相同）没返回，或已经松手吸附到打开：返回 1，让测试收起后重拖。
# 两个返回 1 的出口分别写进摘要（截图失败及其耗时 / 判成打开态及差异率，后者留下那张图 e2e-<步骤>-as-open.png）；
# 每张连拍记一行到 hold-<步骤>.tsv：序号、单张截图秒数、与打开基线 / 上一张 / 关闭基线的差异率。
# 拖动与吸附都是系统滚动，按住期间出现 sink.show（网页的程序化开合）直接判失败。
hold() {
  local step=$1 name=$2 x=$3 y=$4 w=$5 h=$6 closed=$7 opened=$8 n k=0 t s d_open d_prev d_closed
  local next="$work/hold-next.png" prev="" end=$((SECONDS + 180 * wait_scale)) trace="$out/hold-$1.tsv"
  printf 'shot\tsecs\td_open\td_prev\td_closed\n' >"$trace"
  n=$(count sink.show)
  while ((SECONDS < end)); do
    k=$((k + 1))
    t=$SECONDS
    if ! sim_shot "$next" $((40 * wait_scale)); then
      echo "- ${step}：第 ${k} 张截图失败（$((SECONDS - t)) 秒，见 sim-shot-failures.log），重拖" >>"$summary"
      return 1
    fi
    s=$((SECONDS - t))
    [[ $(count sink.show) == "$n" ]] ||
      fail "$step" "按住拖动期间出现了程序化开合（拖动应是系统滚动）：$(last sink.show)"
    # hold 在 if 里调用，set -e 不生效：比图失败（输出为空会被 at_most 当成 ≤ 阈值）必须显式报出
    d_open=$(rdiff "$next" "$out/e2e-$opened.png" "$x" "$y" "$w" "$h") ||
      fail "$step" "第 ${k} 张与打开基线 ${opened} 比图失败（region-diff 退出码 $?）"
    d_closed=$(rdiff "$next" "$out/e2e-$closed.png" "$x" "$y" "$w" "$h") ||
      fail "$step" "第 ${k} 张与关闭基线 ${closed} 比图失败（region-diff 退出码 $?）"
    d_prev=-
    if [[ -n $prev ]]; then
      d_prev=$(rdiff "$next" "$prev" "$x" "$y" "$w" "$h") ||
        fail "$step" "第 ${k} 张与上一张比图失败（region-diff 退出码 $?）"
    fi
    printf '%s\t%s\t%s\t%s\t%s\n' "$k" "$s" "$d_open" "$d_prev" "$d_closed" >>"$trace"
    if at_most "$d_open" 0.01; then
      cp "$next" "$out/e2e-$step-as-open.png"
      echo "- ${step}：第 ${k} 张（截图 ${s} 秒）与打开基线 ${opened} 差异率 ${d_open}、与关闭基线 ${d_closed}，判为已松手吸附，重拖" >>"$summary"
      return 1
    fi
    if [[ $d_prev != - ]] && at_most "$d_prev" 0.01 && ! at_most "$d_closed" 0.01; then
      mv "$next" "$out/e2e-$name.png"
      return 0
    fi
    mv "$next" "$work/hold-prev.png"
    prev="$work/hold-prev.png"
  done
  fail "$step" "180 秒内没有在拖开处停稳（一直停在关闭位 = 拖不动卡片），也没有松手吸附到打开"
}

# ok <步骤> [JSON]：放行测试的这一步；先记下此刻 sink.show 的条数（下一步的 sink_shown 从这里数起）
ok() {
  local body='{}'
  if (($# > 1)); then body=$2; fi
  mark=$(count sink.show)
  lines=$(cat "$log" 2>/dev/null | wc -l | tr -d ' ')
  printf '%s' "$body" >"$sync/$1.tmp"
  mv "$sync/$1.tmp" "$sync/$1.ok"
  echo "- ✅ $1" >>"$summary"
}

# 测试进程就绪后由 simctl 冷启动，避免 XCUIApplication.launch 在 App 已运行时仍等不到 PID。
# 三次握手各用自己的步骤名，不能让后一个用例读到前一次的应答。关掉并行测试，克隆的模拟器没装 App。
start_runner() {
  local phase=$1 suite=$2 url=$3 step="launch-$1"
  TEST_RUNNER_E2E_SYNC="$sync" TEST_RUNNER_E2E_LOG="$log" TEST_RUNNER_E2E_WAIT_SCALE="$wait_scale" \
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

# ---------------------------------------------------------------- 步骤

req=""
mark=0
lines=0
xlog="$out/xcodebuild.log"
events=events.jsonl
start_runner e2e TabBarE2ETests "$origin/"
wait_req loaded 420
until_ok loaded 30 "e2e.open" last_is e2e.open '.'
last_is e2e.open '.ok' >/dev/null || fail loaded "ORYN_E2E_URL 没有打开：$(last e2e.open)"
until_ok loaded 60 "web.ready（${origin}，bridge ≥ 8）" web_ready 8
until_ok loaded 60 "sink.set（on：原生跟随根滚动）" last_is sink.set '.on'
until_ok loaded 60 "tabbar.set（原生底栏接管）" last_is tabbar.set '.on and .frame != null'
sink_first tabbar.set >/dev/null ||
  fail loaded "sink.set（on）应早于第一条 tabbar.set：$(ev sink.set | head -1) / $(ev tabbar.set | head -1)"
assert_clear loaded tabbar.set
frame=$(last tabbar.set | jq -c .frame)
read -r fx fy fw fh < <(jq -r '[.x, .y, .width, .height] | @tsv' <<<"$frame")
sink_w=$(awk -v x="$fx" -v w="$fw" 'BEGIN { print 2 * x + w }')
until_ok loaded 120 "根滚动初始落在关闭位（${sink_w}pt）" initial_closed
# 首页左上角的侧栏钮由原生页头接管（只有侧栏钮的 spec，key = home）；显示稳了网页钮才对读屏隐藏，测试点到的就是原生钮
until_ok loaded 30 "header.set（首页原生侧栏钮接管，key = home）" last_is header.set '.on and .key == "home"'
until_ok loaded 30 "header.show（alpha 1：首页原生侧栏钮显示）" last_is header.show '.alpha == 1'
assert_clear loaded header.set
steady_shot closed0
echo "胶囊：${frame}，侧栏宽 ${sink_w}，缩放 ${scale}"
ok loaded "{\"frame\":$frame}"

wait_req open 120
# 测试在第一下轻点没效果（卡片没动）时会再点一次并回传 retry：照常断言，但在日志与 Step Summary 里留痕
if jq -e '.retry == true' <<<"$req" >/dev/null; then
  echo "::warning::打开：第一下轻点没有效果，测试重点了一次（点击前按钮矩形 $(jq -c '[.first, .second]' <<<"$req")）"
  echo "- ⚠️ open：第一下轻点没有效果，重点一次" >>"$summary"
fi
# 网页回退也能打开侧栏，只凭「侧栏打开」不能说明原生接管：要看到原生侧栏钮自己上报的点击
until_ok open 15 "原生侧栏钮上报 header.event（op = lead、key = home）" \
  last_is header.event '.op == "lead" and .key == "home"'
until_ok open 15 "点侧栏按钮打开：sink.show（open）交给原生推进" sink_shown true
no_bounce open
steady_shot open
ok open

wait_req closed 120
until_ok closed 15 "点卡片条关闭：sink.show（关）交给原生推进" sink_shown false
no_bounce closed
steady_shot closed1
ok closed

# 拖动：手指拖动是根滚动视图自己的滚动，按住期间事件日志里没有信号；就绪看截图（见 hold）。
# 卡片跟手 1:1，但 UIScrollView 起拖有一段滞后（M20 探针：手指 176pt 时卡片左缘 166pt；CI 卡顿时实测滞后可达 40pt），
# 所以揭示边不取手指位移：松手后以网页探针 touchend 时的根横滚位置算卡片实际平移（check_drag，同时确认过半），
# 像素断言围绕实际平移取区域。
# 按住 40 × wait_scale 秒：判定用的两张截图都要落在按住期间（松手后吸附到打开，截图与打开态一致即判没赶上）。
# CI 的 macOS 机器会整机卡顿几十秒到几分钟（截图曾卡 3 分钟），没赶上就让测试收起侧栏重拖，最多 3 次；
# 每次的步骤名带序号（drag1 / drag2 / drag3），交接文件不会与上一次混淆。
# 测试先发 req 再起手，XCUITest 起手前可能还要等 App 空闲，所以等 req 放宽；探针起始行在 req 到达时记（重拖前收起的轻点在这之前）
for attempt in 1 2 3; do
  step="drag$attempt"
  wait_req "$step" 300
  dmark=$(wlines)
  edge=$(jq -r .dx <<<"$req")
  if hold "$step" drag "$fx" "$fy" "$fw" "$fh" closed0 open; then
    echo "拖动：手指位移 ${edge}（第 ${attempt} 次）"
    ok "$step"
    check_drag "$step" "$dmark" "$edge"
    break
  fi
  ((attempt < 3)) || fail "$step" "连续 3 次都没能在按住期间连拍到停稳的两张图"
  echo "::warning::第 ${attempt} 次拖动没赶在按住期间截图，收起后重拖"
  ok "$step" '{"retry":true}'
done
drag_dx=$card

# 原生点击 → Rust 记 tabbar.tap 并转给页面 → 页面切分区（路由）→ 页面按新路由回发 spec（selected = projects）；
# 侧栏保持打开（卡片条仍在侧栏宽处）在测试里断言
wait_req projects 120
until_ok projects 15 "原生点击上报 tabbar.tap（projects）" last_is tabbar.tap '.id == "projects"'
until_ok projects 15 "网页切到「项目」后回发 tabbar.set（selected = projects）" \
  last_is tabbar.set '.on and .selected == "projects"'
steady_shot projects
ok projects

# 系统透镜的横滑选中：按住已选中的「项目」横滑到第 1 项（threads）松手 → UITabBar 换选中 → 同一条 tabbar.tap 路径
wait_req swipe 120
until_ok swipe 15 "横滑松手后上报 tabbar.tap（threads）" last_is tabbar.tap '.id == "threads"'
until_ok swipe 15 "网页切到第 1 项后回发 tabbar.set（selected = threads）" \
  last_is tabbar.set '.on and .selected == "threads"'
steady_shot swipe
ok swipe

wait_req final 120
until_ok final 15 "再点已选中的第 1 项收起：sink.show（关）交给原生推进" sink_shown false
no_bounce final
steady_shot final
ok final

finish_runner

# ---------------------------------------------------------------- 像素断言

failed=0
moved=0
# hcheck <说明> <截图 a> <截图 b> <x> <y> <宽> <高>（pt）<shown|same> [b 的区域 x（pt）] [搜索半径（pt，缺省 2）]
# 比值 = 不同像素的占比；shown：≥ 0.01，same：≤ 0.01。给了 b 的 x 时比较横向平移过的内容（卡片、随卡片走的原生页头）：
# 在 b 的 x ± 半径内逐像素取最小值（吸收卡片实际平移与给定值之差及换算到像素的舍入），取到最小值处 a 相对 b 的平移（pt）记进 $moved。
hcheck() {
  local label=$1 a=$2 b=$3 x=$4 y=$5 w=$6 h=$7 want=$8 bx=${9:-$4} r best="" at=0 d ok reach=0
  if [[ -n ${9:-} ]]; then reach=$(px "${10:-2}"); fi
  for ((d = -reach; d <= reach; d++)); do
    r=$("$work/region-diff" "$out/e2e-$a.png" "$out/e2e-$b.png" \
      "$(px "$x")" "$(px "$y")" "$(px "$w")" "$(px "$h")" "$(($(px "$bx") + d))")
    if [[ -z $best ]] || awk -v r="$r" -v b="$best" 'BEGIN { exit !(r < b) }'; then
      best=$r
      at=$d
    fi
  done
  moved=$(awk -v a="$(px "$x")" -v b="$(($(px "$bx") + at))" -v s="$scale" 'BEGIN { printf "%.1f", (a - b) / s }')
  echo "${label}: ${best}（期望 ${want}）"
  echo "- ${label}: ${best}（期望 ${want}）" >>"$summary"
  if [[ $want == shown ]]; then
    ok=$(awk -v r="$best" 'BEGIN { print (r >= 0.01) }')
  else
    ok=$(awk -v r="$best" 'BEGIN { print (r <= 0.01) }')
  fi
  if [[ $ok != 1 ]]; then
    echo "::error::${label} 不符合期望（${want}），差异 ${best}"
    failed=1
  fi
}
# check <说明> <截图 a> <截图 b> <区域 x（pt）> <区域宽（pt）> <shown|same> [b 的区域 x（pt）] [搜索半径（pt）]：
# 区域竖直范围是胶囊所在的横条，其余同 hcheck
check() { hcheck "$1" "$2" "$3" "$4" "$fy" "$5" "$fh" "${@:6}"; }

# 打开：胶囊处不再是卡片（与关闭基线不同）；关闭：回到关闭基线（卡片盖回来，原生底栏裁到 0）
check "打开：胶囊处与关闭基线不同" open closed0 "$fx" "$fw" shown
check "关闭：胶囊处回到关闭基线" closed1 closed0 "$fx" "$fw" same
# 拖动：卡片的实际左缘 = drag_dx（check_drag 由松手时的根横滚位置算出）；左侧区域取 drag_dx − 2 再让出 72pt
# 避开卡片投影（--sh-xl）：与打开态一致（侧栏层不动，原生底栏裁到卡片左缘为止）
lo=$(calc "$drag_dx - 2")
check "拖动：揭示边左侧与打开态一致" drag open "$fx" "$(calc "$lo - 72 - $fx")" same
check "拖动：揭示边左侧与关闭基线不同" drag closed0 "$fx" "$(calc "$lo - 72 - $fx")" shown
# 拖动：揭示边右侧是整体右移的卡片，与关闭基线错位比较一致 = 原生底栏的裁切跟上了卡片、没有画到卡片上。区域从实际左缘 + 16pt 起
# （避开发丝线与卡片左下圆角），b 的 x = 16，即平移 drag_dx，搜 ±3pt 吸收换算到像素的舍入
check "拖动：揭示边右侧是平移的卡片（底栏没透到卡片上）" drag closed0 \
  "$(calc "$drag_dx + 16")" "$(calc "$fx + $fw - $drag_dx - 16")" same 16 3
echo "- 拖动：像素搜出卡片平移 ${moved}pt（松手时实测 ${drag_dx}pt，手指位移 ${edge}pt）" | tee -a "$summary"

# ---------------------------------------------------------------- 原生页头（第二次 xcodebuild，只跑 HeaderE2ETests）

echo >>"$summary"
echo "### iOS 原生页头端到端（真实网页 + 触摸）" >>"$summary"
# mock 的 MAIN_THREAD（web/src/mock/fixtures.ts）：有 orb、有视图钮；标题菜单的子页用「颜色」（无 box 的运行环境行直达信息页）
thread=T-0193a1b2-0000-7000-8000-00000000a001
events=header-events.jsonl
xlog="$out/xcodebuild-header.log"
# 底栏测试留下的 App 先停掉，事件日志从头记；记下网页探针日志此刻的行数，页头步骤只读之后的网页事件
app_stop || exit 1
rm -f "$log"
hweb=$(wlines)
start_runner header HeaderE2ETests "$origin/t/$thread"

# sink.set 先于原生部件接管；header.set 在 Swift 挂好之后才记，key 是线程 id
wait_req h-loaded 420
until_ok h-loaded 30 "e2e.open" last_is e2e.open '.'
last_is e2e.open '.ok' >/dev/null || fail h-loaded "ORYN_E2E_URL 没有打开：$(last e2e.open)"
until_ok h-loaded 60 "web.ready（${origin}，bridge ≥ 8）" web_ready 8
until_ok h-loaded 30 "sink.set（on：原生跟随根滚动）" last_is sink.set '.on'
until_ok h-loaded 30 "header.set（原生页头接管 ${thread}）" last_is header.set '.on and .key == $k'
until_ok h-loaded 30 "header.show（alpha 1：原生页头显示）" last_is header.show '.alpha == 1'
assert_clear h-loaded header.set
hset=$(last header.set)
jq -e '.trail != null' <<<"$hset" >/dev/null || fail h-loaded "线程页没有视图钮（header.set 的 trail 为 null）：${hset}"
read -r lx _ _ _ < <(jq -r '.lead | [.x, .y, .width, .height] | @tsv' <<<"$hset")
read -r tx ty tw th < <(jq -r '.title | [.x, .y, .width, .height] | @tsv' <<<"$hset")
read -r rx _ rw _ < <(jq -r '.trail | [.x, .y, .width, .height] | @tsv' <<<"$hset")
# 页头横条：侧栏钮左缘到视图钮右缘、胶囊的高度
rowx=$lx
roww=$(calc "$rx + $rw - $lx")
# 侧栏宽：根滚动的可滚范围 = 打开位的卡片平移（线程页同样在下沉侧栏布局里）
until_ok h-loaded 30 "tabbar.set（原生底栏接管）" last_is tabbar.set '.on and .frame != null'
sink_w=$(last tabbar.set | jq -r '.frame | 2 * .x + .width')
for e in tabbar.set header.set; do
  sink_first "$e" >/dev/null ||
    fail h-loaded "sink.set（on）应早于第一条 ${e}：$(ev sink.set | head -1) / $(ev "$e" | head -1)"
done
echo "页头：$(jq -c '{lead, title, trail}' <<<"$hset")，侧栏宽 ${sink_w}"
ok h-loaded "$(jq -c --argjson w "$sink_w" '{lead, title, trail, sinkW: $w}' <<<"$hset")"

# 原生三件接管、网页三件隐藏的无障碍树断言在测试里；这里确认原生页头此刻是显示的。后面三处「原生页头原样回来」都拿 h-native 比：
# 液态玻璃页头透出背后的转录，所以先等网页探针量到转录可视区里有消息，再按页头横条连拍到停稳才收下
# （曾在转录还没排出来时截到空白背景，run 46372162539）
wait_req h-native 120
last_is header.show '.alpha == 1' >/dev/null || fail h-native "原生页头不在显示状态：$(last header.show)"
until_ok h-native 60 "转录可视区里有消息（网页探针 transcript.rows > 0）" transcript_shown
steady_shot h-native "$rowx" "$ty" "$roww" "$th"
ok h-native

# 原生点击胶囊 → 插件事件 → Rust 记 header.event 并转给页面
wait_req h-menu 60
until_ok h-menu 15 "header.event（menu = title）" last_is header.event '.op == "menu" and .menu == "title" and .key == $k'
sleep 0.7
shot h-menu
ok h-menu

# 子页是原生本地换页：不回网页，不该有 select
wait_req h-sub 60
selects=$(ev header.event | jq -s 'map(select(.op == "select")) | length')
((selects == 0)) || fail h-sub "进子页不该产生 select：$(ev header.event | tr '\n' ' ')"
sleep 0.7
shot h-sub
ok h-sub

wait_req h-back 60
sleep 0.7
shot h-back
ok h-back

# 选「改名」→ header.event select → 页面在最新菜单项里找回 rename 的回调、打开对话框 → 遮挡探测让原生让位
wait_req h-dialog 60
until_ok h-dialog 15 "header.event（select / title / rename）" \
  last_is header.event '.op == "select" and .menu == "title" and .id == "rename" and .key == $k'
until_ok h-dialog 15 "对话框盖住页头后原生让位（header.show alpha 0）" last_is header.show '.alpha == 0'
sleep 0.5
shot h-dialog
ok h-dialog

wait_req h-return 60
until_ok h-return 15 "对话框关掉后原生页头回来（header.show alpha 1）" last_is header.show '.alpha == 1'
# 之后的开合（按钮、卡片条、按住拖动）期间原生页头的位移全由原生从根滚动算，网页不再发 header.show：从这里起数
shows=$(count header.show)
sleep 0.7
shot h-return
ok h-return

# 视图钮是系统菜单：开合经 UIContextMenuInteraction 的回调上报
wait_req h-views 60
until_ok h-views 15 "header.event（menu = trail）" last_is header.event '.op == "menu" and .menu == "trail" and .key == $k'
sleep 0.7
shot h-views
ok h-views

# 选中后的 select 与系统收起菜单的 menu = null 先后不定：只要求有这条 select
view_picked() {
  ev header.event | jq -se --arg k "$thread" 'any(.op == "select" and .menu == "trail" and .id == "agent" and .key == $k)'
}
wait_req h-view-pick 60
until_ok h-view-pick 15 "header.event（select / trail / agent）" view_picked
ok h-view-pick

# fresh <步骤>：自 h-return 起没有新的 header.show（R2：开合期间网页不发页头的位移，也不让位）
fresh() {
  [[ $(count header.show) == "$shows" ]] ||
    fail "$1" "开合期间网页不该发 header.show：$(ev header.show | tail -n "+$((shows + 1))" | tr '\n' ' ')"
}

# 原生侧栏钮 → header.event lead → 页面开侧栏 → host_sink_show 交给原生推进；原生页头随根滚动右移侧栏宽、不让位
# （右移后的无障碍矩形在测试里断言）
wait_req h-sidebar 60
until_ok h-sidebar 15 "header.event（lead）" last_is header.event '.op == "lead" and .key == $k'
until_ok h-sidebar 15 "开侧栏：sink.show（open）交给原生推进" sink_shown true
fresh h-sidebar
sleep 0.5
shot h-sidebar
ok h-sidebar

# 点卡片条关侧栏 → host_sink_show（关）→ 原生页头随根滚动回到原位
wait_req h-closed 60
until_ok h-closed 15 "关侧栏：sink.show（关）交给原生推进" sink_shown false
fresh h-closed
sleep 0.7
shot h-closed
ok h-closed

# 按住拖动：同底栏的拖动步骤（hold、check_drag 量实际平移并确认过半、最多重拖 3 次），停稳看页头横条，关闭 / 打开基线取 h-closed / h-sidebar
for attempt in 1 2 3; do
  step="h-drag$attempt"
  wait_req "$step" 300
  dmark=$(wlines)
  hedge=$(jq -r .dx <<<"$req")
  if hold "$step" h-drag "$rowx" "$ty" "$roww" "$th" h-closed h-sidebar; then
    fresh "$step"
    echo "页头拖动：手指位移 ${hedge}（第 ${attempt} 次）"
    ok "$step"
    check_drag "$step" "$dmark" "$hedge"
    break
  fi
  ((attempt < 3)) || fail "$step" "连续 3 次都没能在按住期间连拍到停稳的两张图"
  echo "::warning::第 ${attempt} 次页头拖动没赶在按住期间截图，收起后重拖"
  ok "$step" '{"retry":true}'
done
hdrag_dx=$card

# 松手过半吸附到打开（系统滚动，无 sink.show）、点卡片条关上（sink.show 关）；整段没有新的 header.show
wait_req h-end 60
until_ok h-end 15 "拖动后点卡片条关侧栏：sink.show（关）交给原生推进" sink_shown false
fresh h-end
sleep 0.7
shot h-end
# 软键盘步骤只看这之后的网页探针采样
wmark=$(wlines)
ok h-end

# 自 h-end 放行起网页探针的视口采样（beacon 到达顺序不保证，按 seq 排）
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
shot h-keyboard
ok h-keyboard

finish_runner

# 面板区：胶囊下方 14pt 起 200pt 高，左右各让出 8pt
pnx=$(calc "$tx + 8")
pny=$(calc "$ty + $th + 14")
pnw=$(calc "$tw - 16")
hcheck "页头：点胶囊后面板展开" h-menu h-native "$pnx" "$pny" "$pnw" 200 shown
hcheck "页头：子页与主页不同" h-sub h-menu "$pnx" "$pny" "$pnw" 200 shown
hcheck "页头：返回后回到主页" h-back h-menu "$pnx" "$pny" "$pnw" 200 same
hcheck "页头：对话框关掉后原生页头原样回来" h-return h-native "$rowx" "$ty" "$roww" "$th" same
hcheck "页头：点视图钮后系统菜单展开" h-views h-return "$(calc "$rx + $rw - 200")" "$(calc "$ty + $th + 12")" 192 100 shown
hcheck "页头：关侧栏后原生页头原样回来" h-closed h-native "$rowx" "$ty" "$roww" "$th" same
hcheck "页头：拖动开合后原生页头原样回来" h-end h-native "$rowx" "$ty" "$roww" "$th" same
# 按住拖动（R1）：揭示边左侧是不动的侧栏（与打开态一致，区域取法同底栏的拖动）；揭示边右侧的页头横条与卡片内容
# （面板区那一带的转录）都是平移过的关闭态（h-closed），各自搜出平移量——两者一致 = 原生页头与卡片停在同一位移
hlo=$(calc "$hdrag_dx - 2")
hcheck "页头拖动：揭示边左侧与打开态一致（侧栏不动）" h-drag h-sidebar "$rowx" "$ty" "$(calc "$hlo - 72 - $rowx")" "$th" same
# 区域从实际左缘 + 16pt 起、b 的 x = 16（即以实测平移为中心），各自搜 ±10pt 找平移量，再比较两者
hcheck "页头拖动：揭示边右侧的原生页头行是平移的关闭态" h-drag h-closed \
  "$(calc "$hdrag_dx + 16")" "$ty" "$(calc "$rowx + $roww - $hdrag_dx - 16")" "$th" same 16 10
head_dx=$moved
hcheck "页头拖动：揭示边右侧的卡片内容是平移的关闭态" h-drag h-closed \
  "$(calc "$hdrag_dx + 16")" "$pny" "$(calc "$rowx + $roww - $hdrag_dx - 16")" 200 same 16 10
card_dx=$moved
echo "- 页头拖动：原生页头平移 ${head_dx}pt、卡片平移 ${card_dx}pt（松手时实测 ${hdrag_dx}pt，手指位移 ${hedge}pt，期望两者相差 ≤ 1pt）" | tee -a "$summary"
if ! awk -v a="$head_dx" -v b="$card_dx" 'BEGIN { d = a - b; exit !(d <= 1 && d >= -1) }'; then
  echo "::error::按住拖动时原生页头（${head_dx}pt）没有与卡片（${card_dx}pt）停在同一位移"
  failed=1
fi

# ---------------------------------------------------------------- 可替换图标（第三次 xcodebuild，只跑 AppIconE2ETests）
# 测试自己点选、点掉系统提示并等 appicon.set（壳只在 setAlternateIconName 的完成回调成功后才写）；
# 这里再核对先后顺序：先换成品牌色，再换回默认。

echo >>"$summary"
echo "### iOS 可替换图标端到端（设置页点选 + 系统提示）" >>"$summary"
events=appicon-events.jsonl
xlog="$out/xcodebuild-appicon.log"
app_stop || exit 1
rm -f "$log"
start_runner appicon AppIconE2ETests "$origin/settings/appearance"
finish_runner
ids=$(jq -r 'select(.event == "appicon.set") | .id' "$out/$events" | paste -sd, -)
echo "- appicon.set 顺序：${ids:-（无）}（期望 accent,default）" | tee -a "$summary"
if [[ $ids != "accent,default" ]]; then
  echo "::error::可替换图标没有按 品牌色 → 默认 切换：${ids:-（无）}"
  failed=1
else
  echo "- [OK] 可替换图标：品牌色 → 默认" >>"$summary"
fi

# ---------------------------------------------------------------- 横屏（第四次 xcodebuild，只跑 OrientationE2ETests）

echo >>"$summary"
echo "### iOS 放大桌面时横屏端到端（手机竖着拿）" >>"$summary"
events=orientation-events.jsonl
xlog="$out/xcodebuild-orientation.log"
app_stop || exit 1
rm -f "$log"
start_runner orientation OrientationE2ETests "$origin/t/$thread"
wait_req o-land 480
sim_shot "$out/e2e-orientation-land.png" 60 || true
ok o-land
wait_req o-back 240
sim_shot "$out/e2e-orientation-back.png" 60 || true
ok o-back
finish_runner

# ---------------------------------------------------------------- 下载（第五次 xcodebuild，只跑 DownloadE2ETests）

echo >>"$summary"
echo "### iOS 下载端到端（进度 + 分享面板 + 存到「文件」）" >>"$summary"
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
sim_shot "$out/e2e-download-sheet.png" 60 || true
ok download-sheet
finish_runner
# 服务中途被系统换掉的话，上面等于没冻结过
frozen_state=$(ps -o stat= -p "$frozen" 2>/dev/null || true)
kill -CONT "$frozen" 2>/dev/null || true
frozen=""
# check_download <说明> <命令…>：成立记 OK，否则记错误并让整个检查失败
check_download() {
  local what=$1
  shift
  if "$@"; then
    echo "- [OK] $what" | tee -a "$summary"
  else
    echo "::error::下载：${what}不成立"
    echo "- ❌ $what" >>"$summary"
    failed=1
  fi
}
check_download "Safe Browsing 服务全程冻结着（进程状态 ${frozen_state:-已不在}）" [ "${frozen_state:0:1}" = T ]
results=$(jq -r 'select(.event == "download.share") | .result' "$out/$events" | paste -sd, -)
check_download "分享面板的结果依次是 shared,dismissed（实际 ${results:-无}）" [ "$results" = "shared,dismissed" ]
ended=$(jq -r 'select(.event == "download") | .ok' "$out/$events" | paste -sd, -)
check_download "途中再点一次不开第二份、也不报失败（下载结束记录 ${ended:-无}，期望 true,true）" [ "$ended" = "true,true" ]
bun -e 'const b = Buffer.alloc(8 << 20); for (let i = 0; i < b.length; i++) b[i] = i % 251; await Bun.write(process.argv[1], b)' "$work/want.bin"
# 「文件」的「我的 iPhone」在共享容器里
saved=$(find "${data%%/Containers/*}/Containers/Shared" -name 'e2e-download*.bin' -print -quit 2>/dev/null)
check_download "存到「文件」的内容逐字节一致（${saved:+已找到文件}${saved:-没找到文件}）" cmp "${saved:-/dev/null}" "$work/want.bin"
left=$(find "$data/Library/Caches" -name 'e2e-download*.bin' 2>/dev/null)
check_download "缓存里没有留下文件" [ -z "$left" ]
toasts=$(jq -r 'select(.kind == "toast") | .text' "$out/sink-web.jsonl")
echo "$toasts"
check_download "提示里有百分比与速度" grep -qE '[1-9][0-9]?% · .* / 8\.0 MB · .*/s' <<<"$toasts"
check_download "关掉面板后提示收起" jq -se 'map(select(.kind == "toast")) | last | .text == ""' "$out/sink-web.jsonl"

# 走到这里才写完成标记：工作流据此确认脚本跑完了全部断言，防止中途异常退出却返回 0
if ((failed == 0)); then : >"$out/.complete"; fi
exit "$failed"
