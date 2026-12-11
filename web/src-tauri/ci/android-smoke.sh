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

events() { adb shell run-as "$PKG" cat cache/events.jsonl 2>/dev/null | tr -d '\r' || true; }
# 事件日志当前行数：之后的断言只看这一行之后的事件
mark() { events | wc -l | tr -d ' '; }

fail() {
  echo "::error::$*"
  echo "---- 事件日志"
  events || true
  echo "---- logcat"
  adb logcat -d | grep -iE 'oryn|FATAL EXCEPTION|panic|chromium' | tail -200 || true
  exit 1
}

# wait_event <事件名> <jq 条件> <秒> [起始行]：等到起始行之后出现满足条件的事件，打印它；超时失败
wait_event() {
  local name=$1 cond=$2 secs=$3 after=${4:-0} hit
  for ((i = 0; i < secs; i++)); do
    hit=$(events | tail -n +"$((after + 1))" |
      jq -cR --arg n "$name" "fromjson? | select(.event == \$n and ($cond))" | sed -n 1p)
    if [[ -n $hit ]]; then
      echo "  事件 $hit"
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
after=$(mark)
adb shell am start -W -n "$ACT"
wait_event e2e.open '.ok == true' 60 "$after"
wait_event web.ready 'true' 60 "$after"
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

echo "android smoke ok"
events
