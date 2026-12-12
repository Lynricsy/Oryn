#!/usr/bin/env bash
# Android 模拟器冒烟（mobile.yml 的 android-smoke；在 reactivecircus/android-emulator-runner 的 script 里跑，模拟器已启动）。
#
# 用法：bash web/src-tauri/ci/android-smoke.sh <x86_64 debug APK> <mock Web UI 目录（VITE_MOCK=1 的 vite build 产物）>
# 依赖：adb、jq、curl、bun（web/ 已 bun install，用它的 vite 预览 mock Web UI 并跑 android-cdp.mjs）。
#
# 观察面：
#   事件 = App 的事件日志 `cache/events.jsonl`（debug 包，`run-as` 读；Rust 与 Kotlin 同写一个文件）；
#   DOM  = 经 WebView 远程调试（debug 包可调试）：`adb forward tcp:<端口> localabstract:webview_devtools_remote_<pid>`
#          后由 android-cdp.mjs 发 CDP `Runtime.evaluate`；
#   界面 = `dumpsys activity activities` 的前台 Activity。
#
# 步骤：
#   1. 启动：冷启动到连接页，等事件 `launcher.ready`。
#   2. 打开远程页面：runner 上 `vite preview` 提供 mock Web UI，`adb reverse` 让模拟器里的 http://localhost:<端口> 可达；
#      debug 包读缓存目录的 `e2e-url`（mobile.rs 的 e2e_url，仅 debug 构建）跳过配对，经与生产相同的 open_remote 打开它，
#      等 `e2e.open{ok}` 与 `web.ready`。
#   3. 分享出去（M52 S1）：页面里调 `host_share_sheet` → 事件 `share_sheet.shown` 与 `share_sheet.result{shared}`，
#      前台 Activity 是系统选择器（ChooserActivity，包名 android 或 com.android.intentresolver）；按返回键回到 Oryn。
#   4. 分享进来（M52 S2，事件名见 docs/protocol.md「M52：系统分享」）：
#      a. 页面启动时同步落点（host_intake_targets_set）→ 事件 `intake.targets{published ≥ 1}`，
#         `dumpsys shortcut` 里本包有 INTAKE 类别（com.lynricsy.oryn.category.INTAKE）的动态快捷方式；
#      b. `am start -a SEND -t text/plain --es android.intent.extra.TEXT …` → `share.received{source: share}`、
#         `share.delivered{shape: meta}`，DOM 出现 `[data-testid=intake-picker]`；Escape 取消 → 选择页消失、`share.ack{id}`；
#      c. `am start -a PROCESS_TEXT --es android.intent.extra.PROCESS_TEXT …` → `share.received{source: text}`，同样出选择页后取消；
#      d. SEND 带 `--es android.intent.extra.shortcut.ID <a 里的一个工作线程快捷方式>` → `share.received{target: true}`，
#         不出选择页，`location.pathname` 进 `/t/<该线程>`，输入框预填分享的文字，`share.ack{id}`。
#   5. 「在 App 中打开」（M52 S5）：`am start -a VIEW -d 'oryn://go?path=<百分号编码的路径>'` → `deeplink{path}`、
#      `open{delivered: true}`，`location.pathname` 进该路径；不合法的路径（`//evil.example`）→ `deeplink{path: null}`，没有 `open`。
set -euo pipefail

apk=${1:?用法：android-smoke.sh <apk> <mock Web UI 目录>}
dist=$(cd "${2:?用法：android-smoke.sh <apk> <mock Web UI 目录>}" && pwd)
here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
web=$(cd "$here/../.." && pwd)

PKG=com.lynricsy.oryn
ACT=$PKG/.MainActivity
PORT=4173
DEVTOOLS=9222
ORIGIN=http://localhost:$PORT

preview_pid=
cleanup() {
  [[ -n $preview_pid ]] && kill "$preview_pid" 2>/dev/null || true
  adb reverse --remove "tcp:$PORT" >/dev/null 2>&1 || true
  adb forward --remove "tcp:$DEVTOOLS" >/dev/null 2>&1 || true
}
trap cleanup EXIT

# ---------------------------------------------------------------- 工具

events() {
  # 第一次冷启动轮询时日志可能尚未创建；建好后读不到日志必须报错。
  if [[ ${1:-} == launcher.ready ]]; then
    timeout 10 adb shell "run-as $PKG sh -c 'if [ -f cache/events.jsonl ]; then cat cache/events.jsonl; fi'"
  else
    timeout 10 adb shell run-as "$PKG" cat cache/events.jsonl
  fi | tr -d '\r'
}
# 事件日志当前行数：之后的断言只看这一行之后的事件
mark() { events | wc -l | tr -d ' '; }

fail() {
  echo "::error::$*"
  # 模拟器掉线后 adb shell 会立即报 device not found，adb logcat 却会无限期 waiting for device：
  # 先确认设备仍在线，诊断命令再各自限时，失败要尽快落地而不是耗到 job 超时
  if ! timeout 10 adb get-state >/dev/null 2>&1; then
    echo "::error::模拟器已不在线（adb get-state 失败），跳过事件日志与 logcat"
    exit 1
  fi
  echo "---- 事件日志"
  events || true
  echo "---- logcat"
  { timeout 30 adb logcat -d || true; } | grep -iE 'oryn|FATAL EXCEPTION|panic|chromium' | tail -200 || true
  exit 1
}

# wait_event <事件名> <jq 条件> <秒> [起始行]：等到起始行之后出现满足条件的事件，打印它；超时失败
wait_event() {
  local name=$1 cond=$2 secs=$3 after=${4:-0} hit i
  for ((i = 0; i < secs; i++)); do
    hit=$(events "$name" | tail -n +"$((after + 1))" |
      jq -cR --arg n "$name" "fromjson? | select(.event == \$n and ($cond))" | sed -n 1p) ||
      fail "等待 $name 时无法读取事件日志"
    if [[ -n $hit ]]; then
      echo "  事件 $hit"
      EV=$hit
      return 0
    fi
    sleep 1
  done
  fail "$secs 秒内没有事件 $name（条件 $cond）"
}

# 管道里不用 head / grep -q：提前退出会让上游收到 SIGPIPE，在 pipefail 下整条管道算失败
foreground() {
  { adb shell dumpsys activity activities | tr -d '\r' |
    grep -oE '(topResumedActivity|mResumedActivity)[=:] ?ActivityRecord\{[^ ]+ [^ ]+ [^ }]+' |
    sed -n 1p | awk '{print $NF}'; } || true
}

# until_fg <说明> <扩展正则> <秒>：等前台 Activity 匹配
until_fg() {
  local what=$1 re=$2 secs=$3 fg=
  for ((i = 0; i < secs; i++)); do
    fg=$(foreground)
    if [[ $fg =~ $re ]]; then
      echo "  前台 $fg"
      return 0
    fi
    sleep 1
  done
  fail "$secs 秒内前台不是$what（最后是 ${fg:-无}）"
}

# 把 DevTools 端口转发到当前 App 进程的 WebView 调试套接字（进程换了就重转）
cdp_pid=
cdp_forward() {
  local pid socks
  pid=$({ adb shell pidof "$PKG" || true; } | tr -d '\r' | awk '{print $1}')
  [[ -n $pid ]] || return 1
  [[ $pid == "$cdp_pid" ]] && return 0
  for _ in $(seq 1 20); do
    socks=$(adb shell cat /proc/net/unix | tr -d '\r' || true)
    if grep -qE "@webview_devtools_remote_${pid}( |$)" <<<"$socks"; then
      adb forward "tcp:$DEVTOOLS" "localabstract:webview_devtools_remote_$pid" >/dev/null
      cdp_pid=$pid
      return 0
    fi
    sleep 1
  done
  return 1
}

# cdp <表达式>：在远程页面里求值，打印 JSON 结果
cdp() {
  cdp_forward || { echo "WebView 调试套接字不可用" >&2; return 2; }
  (cd "$web" && bun src-tauri/ci/android-cdp.mjs "$DEVTOOLS" "$1")
}

# until_cdp <说明> <表达式（结果为 true 即成功）> <秒>
until_cdp() {
  local what=$1 expr=$2 secs=$3 out=
  for ((i = 0; i < secs; i++)); do
    out=$(cdp "$expr" 2>&1) || true
    if [[ $out == true ]]; then
      echo "  页面 $what"
      return 0
    fi
    sleep 1
  done
  fail "$secs 秒内页面没有满足：$what（最后结果 $out）"
}

# 以 App 身份写缓存目录里的文件（命令走 stdin 交给设备上的 sh，不经参数拼接：各版本 adb 对参数的转义不同）
write_cache() {
  printf 'mkdir -p cache && printf "%%s\\n" %q > cache/%s\n' "$2" "$1" | adb shell -T run-as "$PKG" sh
}

# ---------------------------------------------------------------- 1. 启动到连接页

echo "== 1. 冷启动"
adb install -r -g "$apk"
adb shell am start -W -n "$ACT"
wait_event launcher.ready 'true' 90

# ---------------------------------------------------------------- 2. 打开 mock Web UI

echo "== 2. 打开 mock Web UI（$ORIGIN）"
(cd "$web" && exec bun node_modules/vite/bin/vite.js preview --outDir "$dist" --host 127.0.0.1 --port "$PORT" --strictPort) &
preview_pid=$!
for _ in $(seq 1 60); do
  curl -fsS -o /dev/null "http://127.0.0.1:$PORT/" && break
  sleep 1
done
curl -fsS -o /dev/null "http://127.0.0.1:$PORT/" || fail "vite preview 没有在 $PORT 上就绪"
adb reverse "tcp:$PORT" "tcp:$PORT"

adb shell am force-stop "$PKG"
write_cache e2e-url "$ORIGIN/"
opened=$(mark)
adb shell am start -W -n "$ACT"
wait_event e2e.open '.ok == true' 60 "$opened"
wait_event web.ready 'true' 60 "$opened"
until_cdp "是 $ORIGIN 且有宿主桥" \
  "location.origin === '$ORIGIN' && typeof window.__TAURI__?.core?.invoke === 'function'" 30

# ---------------------------------------------------------------- 3. 分享出去（S1）

echo "== 3. 分享出去：host_share_sheet 调起系统选择器"
after=$(mark)
# 不等 invoke 的结果：选择器关掉之前 Android 也已回报 shared，这里只把它留在页面上供排查
cdp "(() => { window.__smokeShare = 'pending';
  window.__TAURI__.core.invoke('host_share_sheet',
    { title: 't', text: null, url: 'https://example.com', files: [], anchor: null })
    .then((r) => { window.__smokeShare = r; }, (e) => { window.__smokeShare = 'error:' + e; });
  return true; })()" >/dev/null || fail "页面里调 host_share_sheet 失败"
wait_event share_sheet.shown '.platform == "android" and .url == true and .files == 0' 15 "$after"
until_fg "系统选择器" 'ChooserActivity' 15
wait_event share_sheet.result '.result == "shared"' 15 "$after"
adb shell input keyevent KEYCODE_BACK
until_fg " Oryn" "^$PKG/" 15
echo "  invoke 结果 $(cdp 'window.__smokeShare' 2>&1 || true)"

# ---------------------------------------------------------------- 4. 分享进来（S2）

# 本包带 INTAKE 类别的动态快捷方式 id（dumpsys 的 ShortcutInfo 跨多行：id 与 flags 在首行，categories 在后面的行）
intake_shortcuts() {
  { adb shell dumpsys shortcut | tr -d '\r' |
    awk -v pkg="$PKG" -v cat="$PKG.category.INTAKE" '
      $1 == "Package:" { inpkg = ($2 == pkg); id = "" }
      inpkg && match($0, /ShortcutInfo \{id=[^,]+/) {
        id = substr($0, RSTART + 17, RLENGTH - 17)
        dyn = ($0 ~ /flags=0x[0-9a-f]+ \[[A-Za-z]*Dyn/)
      }
      inpkg && id != "" && dyn && index($0, cat) { print id; id = "" }
    '; } || true
}

# 关掉选择页（Escape 走 Dialog 的 onClose，即「取消」）：选择页消失，壳收到 ack 删暂存
cancel_picker() {
  local id=$1 since
  since=$(mark)
  cdp "window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' })), true" >/dev/null ||
    fail "页面里发 Escape 失败"
  until_cdp "选择页已关闭" "!document.querySelector('[data-testid=intake-picker]')" 10
  wait_event share.ack ".id == \"$id\"" 15 "$since"
}

PICKER="!!document.querySelector('[data-testid=intake-picker]')"

echo "== 4a. 落点同步与直达分享目标"
wait_event intake.targets '.published >= 1' 60 "$opened"
mapfile -t shortcuts < <(intake_shortcuts)
[[ ${#shortcuts[@]} -gt 0 ]] || { adb shell dumpsys shortcut | tr -d '\r' | sed -n "/Package: $PKG/,/Package: /p"; fail "dumpsys shortcut 里没有 INTAKE 类别的动态快捷方式"; }
echo "  INTAKE 快捷方式 ${shortcuts[*]}"

echo "== 4b. ACTION_SEND 文本 → 选择页"
after=$(mark)
adb shell am start -a android.intent.action.SEND -t text/plain --es android.intent.extra.TEXT hi -n "$ACT" >/dev/null
wait_event share.received '.source == "share" and .text == true and .files == 0 and .target == false' 20 "$after"
wait_event share.delivered '.shape == "meta"' 20 "$after"
share_id=$(jq -r .id <<<"$EV")
until_cdp "出现选择页" "$PICKER" 20
cancel_picker "$share_id"

echo "== 4c. ACTION_PROCESS_TEXT（选中文字菜单）"
after=$(mark)
adb shell am start -a android.intent.action.PROCESS_TEXT -t text/plain --es android.intent.extra.PROCESS_TEXT hello -n "$ACT" >/dev/null
wait_event share.received '.source == "text" and .text == true' 20 "$after"
wait_event share.delivered '.shape == "meta"' 20 "$after"
share_id=$(jq -r .id <<<"$EV")
until_cdp "出现选择页" "$PICKER" 20
cancel_picker "$share_id"

echo "== 4d. 直达快捷方式 → 不出选择页、进入该线程并预填"
# 快捷方式 id 是「oryn-」加线程 id 末 12 位（Notifier 的规则），对回页面落点列表里的工作线程
threads=$(cdp "fetch('/api/v1/intake/targets').then((r) => r.json())
  .then((j) => j.targets.filter((t) => t.kind === 'thread' && t.threadId).map((t) => t.threadId))") ||
  fail "页面里取不到 intake/targets"
sid='' thread=''
for s in "${shortcuts[@]}"; do
  [[ $s == oryn-* && $s != oryn-assistant ]] || continue
  thread=$(jq -r --arg x "${s#oryn-}" '[.[] | select(endswith($x))][0] // empty' <<<"$threads")
  if [[ -n $thread ]]; then
    sid=$s
    break
  fi
done
[[ -n $sid ]] || fail "INTAKE 快捷方式（${shortcuts[*]}）对不上落点列表里的工作线程（$threads）"
echo "  快捷方式 $sid → 线程 $thread"
after=$(mark)
adb shell am start -a android.intent.action.SEND -t text/plain --es android.intent.extra.TEXT direct-share \
  --es android.intent.extra.shortcut.ID "$sid" -n "$ACT" >/dev/null
wait_event share.received '.source == "share" and .target == true' 20 "$after"
wait_event share.delivered '.shape == "meta"' 20 "$after"
share_id=$(jq -r .id <<<"$EV")
arrived=
for _ in $(seq 1 20); do
  state=$(cdp "[location.pathname, $PICKER]" 2>/dev/null) || state='[]'
  [[ $(jq -r '.[1] // false' <<<"$state") == false ]] || fail "直达分享出现了选择页"
  if [[ $(jq -r '.[0] // ""' <<<"$state") == "/t/$thread" ]]; then
    arrived=1
    break
  fi
  sleep 1
done
[[ -n $arrived ]] || fail "20 秒内没有进入 /t/$thread（最后 $state）"
echo "  页面进入 /t/$thread"
until_cdp "输入框预填了分享的文字" \
  "[...document.querySelectorAll('textarea')].some((t) => t.value.includes('direct-share'))" 15
until_cdp "仍没有选择页" "!($PICKER)" 5
wait_event share.ack ".id == \"$share_id\"" 20 "$after"

# ---------------------------------------------------------------- 5. oryn://go（S5）

echo "== 5. oryn://go?path=… 进入站内路径"
# 此刻页面在 4d 的线程里；换到另一个路径才能看出导航生效
after=$(mark)
# 设备上的 sh 会解释 ? 与 &：整条命令交给 adb shell，链接再加单引号
adb shell "am start -a android.intent.action.VIEW -d 'oryn://go?path=%2Fstats%2Fusage' $PKG" >/dev/null
wait_event deeplink '.path == "/stats/usage"' 20 "$after"
wait_event open '.path == "/stats/usage" and .delivered == true' 20 "$after"
until_cdp "进入 /stats/usage" "location.pathname === '/stats/usage'" 15
after=$(mark)
adb shell "am start -a android.intent.action.VIEW -d 'oryn://go?path=%2F%2Fevil.example%2Fx' $PKG" >/dev/null
wait_event deeplink '.path == null' 20 "$after"
sleep 2
# 必须实际读到本次拒绝事件，不能把掉线或日志丢失当作没有 open。
log=$(events) || fail "校验非法路径时无法读取事件日志"
recent=$(tail -n +"$((after + 1))" <<<"$log")
jq -eRs '[split("\n")[] | fromjson?] | any(.event == "deeplink" and .path == null) and all(.event != "open")' <<<"$recent" >/dev/null ||
  fail "非法路径的拒绝事件丢失或仍然打开了页面：$recent"
echo "  不合法的路径被拒绝"
echo "$log"
echo "android smoke ok"
