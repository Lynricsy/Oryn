#!/usr/bin/env bash
# ios-sim.sh 里不依赖模拟器的部分的自测：app_stop（结束本台模拟器里的 Oryn）与冷启动 run() 的失败分支。
# 用法：bash web/src-tauri/ci/ios-sim-test.sh
# check 的条件以单引号字符串交给 eval（到时才展开）；ios-sim.sh 的全局变量（udid / bundle / out / log）由这里设置、在那边用；
# kill 函数在第 3 组里覆盖 app_stop 调到的 kill
# shellcheck disable=SC2016,SC2034,SC2154,SC2329 source-path=SCRIPTDIR
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=ios-sim.sh
source "$here/ios-sim.sh"

t=$(mktemp -d)
# 只用 Bash 3.2 也有的写法（macOS 的 /bin/bash）：不用负下标，空数组展开带 + 保护（3.2 的 set -u 会把空数组当未定义）
victims=()
trap 'for p in ${victims[@]+"${victims[@]}"}; do builtin kill -9 "$p" 2>/dev/null || true; done; rm -rf "$t"' EXIT
mkdir -p "$t/bin"
cat >"$t/bin/xcrun" <<EOF
#!/bin/sh
echo "\$*" >>"$t/calls"
exit 0
EOF
chmod +x "$t/bin/xcrun"
PATH="$t/bin:$PATH"
bundle=com.lynricsy.oryn
out=$t
log=$t/events.jsonl

failures=0
check() {
  if eval "$2"; then echo "ok   $1"; else echo "FAIL $1"; failures=$((failures + 1)); fi
}
# fake_app <UDID>：起一个可执行文件路径像模拟器 App（…/Devices/<UDID>/…/Oryn.app/Oryn）的进程，pid 放进 last_pid
fake_app() {
  mkdir -p "$t/Devices/$1/data/Containers/Bundle/Application/X/Oryn.app"
  cp "$(type -P sleep)" "$t/Devices/$1/data/Containers/Bundle/Application/X/Oryn.app/Oryn"
  "$t/Devices/$1/data/Containers/Bundle/Application/X/Oryn.app/Oryn" 120 &
  last_pid=$!
  victims+=("$last_pid")
  sleep 0.3
}

# 1. 本台没有 Oryn：terminate 之后直接成功
udid=NONE
check "没有进程时 app_stop 返回 0" 'app_stop 2>/dev/null'

# 2. terminate 没杀掉：SIGKILL 后确认退出、返回 0；别的模拟器里的 Oryn 不受影响
fake_app OTHER
other=$last_pid
fake_app STUCK
stuck=$last_pid
udid=STUCK
check "terminate 后仍在时 SIGKILL 并返回 0" 'app_stop 2>/dev/null'
check "本台的 Oryn 已退出" '! builtin kill -0 "$stuck" 2>/dev/null'
check "别的模拟器里的 Oryn 还在" 'builtin kill -0 "$other" 2>/dev/null'

# 3. SIGKILL 也杀不掉（kill -9 换成空操作）：app_stop 返回 1，run() 不得冷启动
fake_app UNKILLABLE
udid=UNKILLABLE
kill() { if [[ $1 == -9 ]]; then return 0; fi; builtin kill "$@"; }
check "SIGKILL 后仍在时 app_stop 返回 1" '! app_stop 2>/dev/null'
rm -f "$t/calls"
check "run() 在 App 停不下来时返回 1" '! run name web.ready 2>/dev/null'
check "run() 先请求了 simctl terminate" 'grep -q "simctl terminate" "$t/calls"'
check "run() 没有调 simctl launch" '! grep -q "simctl launch" "$t/calls"'
unset -f kill

# 4. header_titled_in：淡入要晚于最近一次撤掉；矩形更新重发 set 不要求再淡入
h=$t/header.jsonl
on='{"event":"header.set","on":true,"key":"T-1","lead":null,"title":{"x":0}}'
off='{"event":"header.set","on":false,"key":null,"lead":null,"title":null}'
shown='{"event":"header.show","alpha":1,"ms":120}'
printf '%s\n' "$on" "$shown" >"$h"
check "挂上后淡入 → 就绪" 'header_titled_in "$h" T-1'
check "key 不是给定线程 → 未就绪" '! header_titled_in "$h" T-2'
printf '%s\n' "$on" "$shown" "$off" "$on" >"$h"
check "再次挂上、还没淡入：不吃上一次的 alpha 1" '! header_titled_in "$h"'
printf '%s\n' "$on" "$shown" "$off" "$on" "$shown" "$on" "not json" >"$h"
check "重挂后淡入，之后只是矩形更新 → 就绪（非 JSON 行忽略）" 'header_titled_in "$h"'
printf '%s\n' '{"event":"header.set","on":true,"key":"T-1","lead":{"x":0},"title":{"x":0}}' "$shown" >"$h"
check "带侧栏钮（没进竖栏）→ 未就绪" '! header_titled_in "$h"'

# 5. sim_shot：截图命令写好 PNG 却挂到超时（CI 上 simctl 写完不退出）时，只有 stderr 报了写到本次临时路径、且 PNG 完整才照用
mkdir -p "$t/bin-hang"
png1=iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==
# 假 xcrun：simctl io <udid> screenshot <文件>，写完都挂住。SHOT=full 写完整 1×1 PNG 并报 Wrote；cut 只写到 IDAT 中间
# （IHDR 合法、像素截断）并报 Wrote；silent 写完整 PNG 但不报；none 什么都不写；
# once 第一次什么都不写就挂住，之后写完整 PNG 立即退出（计数在 $t/hang-calls）
cat >"$t/bin-hang/xcrun" <<EOF
#!/bin/sh
f=\$5
full() { echo "$png1" | base64 -D 2>/dev/null || echo "$png1" | base64 -d; }
echo x >>"$t/hang-calls"
case "\${SHOT:-none}" in
  full) full >"\$f"; echo "Wrote screenshot to: \$f" >&2 ;;
  cut) full | head -c 45 >"\$f"; echo "Wrote screenshot to: \$f" >&2 ;;
  silent) full >"\$f" ;;
  once) if [ "\$(wc -l <"$t/hang-calls")" -gt 1 ]; then full >"\$f"; exit 0; fi ;;
esac
sleep 30
EOF
chmod +x "$t/bin-hang/xcrun"
PATH="$t/bin-hang:$PATH"
udid=TEST-UDID
rm -f "$t/sim-shot-failures.log"
check "写完不退出：报了写到本次路径、PNG 完整 → 照用" 'SHOT=full sim_shot "$t/hang-ok.png" 2 2>/dev/null && png_complete "$t/hang-ok.png"'
check "写完不退出记进 sim-shot-failures.log" 'grep -q "写完未退出" "$t/sim-shot-failures.log"'
check "IHDR 合法但像素截断 → 失败、不留图" '! SHOT=cut sim_shot "$t/hang-cut.png" 2 2>/dev/null && [[ ! -e $t/hang-cut.png && ! -e $t/hang-cut.part.png ]]'
check "PNG 完整但没报写到本次路径 → 失败" '! SHOT=silent sim_shot "$t/hang-silent.png" 2 2>/dev/null && [[ ! -e $t/hang-silent.png ]]'
check "没写出图的超时 → 失败、不留临时文件" '! SHOT=none sim_shot "$t/hang-none.png" 2 2>/dev/null && [[ ! -e $t/hang-none.png && ! -e $t/hang-none.part.png ]]'
rm -f "$t/hang-calls"
check "sim_shot 只截一次（按住连拍不重截）：超时返回 2" 'rc=0; SHOT=none sim_shot "$t/hang-single.png" 2 2>/dev/null || rc=$?; ((rc == 2)) && [[ $(wc -l <"$t/hang-calls") -eq 1 ]]'
rm -f "$t/hang-calls"
check "sim_shot_retry：没写出图的超时只重截一次" '! SHOT=none sim_shot_retry "$t/hang-twice.png" 2 2>/dev/null && [[ $(wc -l <"$t/hang-calls") -eq 2 ]]'
rm -f "$t/hang-calls" "$t/sim-shot-failures.log"
check "sim_shot_retry：第一次超时、重截成功 → 成功" 'SHOT=once sim_shot_retry "$t/hang-once.png" 2 2>/dev/null && png_complete "$t/hang-once.png"'
check "重截前的超时记进 sim-shot-failures.log（第 1 次）" 'grep -q "hang-once.png 第 1 次" "$t/sim-shot-failures.log"'
PATH=${PATH#"$t/bin-hang:"}

# 6. main_idle：只看主线程，过半样本停在运行循环等事件才算空闲
cat >"$t/idle.txt" <<'EOF'
Call graph:
    100 Thread_1   DispatchQueue_1: com.apple.main-thread  (serial)
    + 98 CFRunLoopRun  (in CoreFoundation)
    + ! 90 __CFRunLoopServiceMachPort  (in CoreFoundation) + 160  [0x1]
    + !   90 mach_msg2_trap  (in libsystem_kernel.dylib) + 8  [0x1]
    + 2 layout  (in UIKitCore)
    100 Thread_2: worker
    + 100 compute  (in Oryn)
EOF
sed -e 's/90 __CFRunLoopServiceMachPort/90 busy/' -e 's/100 compute/100 __CFRunLoopServiceMachPort/' "$t/idle.txt" >"$t/busy.txt"
sed 's/90 __CFRunLoopServiceMachPort/90 IPC::Connection::sendSyncMessage/' "$t/idle.txt" >"$t/sync.txt"
check "主线程在等事件 → 空闲" 'main_idle "$t/idle.txt"'
check "主线程在忙、别的线程在等事件 → 不算空闲" '! main_idle "$t/busy.txt"'
check "主线程卡在同步 IPC → 不算空闲" '! main_idle "$t/sync.txt"'
check "没有主线程记录 → 不算空闲" '! main_idle /dev/null'

# 7. pg_timeout：设了 PG_DUMP 时超时前留下进程组清单，退出码仍是 124
mkdir -p "$t/dump"
check "超时返回 124 并留下卡住的进程" 'rc=0; PG_DUMP=$t/dump pg_timeout 1 sleep 30 || rc=$?; ((rc == 124)) && grep -q "sleep 30" "$t"/dump/hang-*-ps.txt'

if ((failures > 0)); then
  echo "${failures} 项失败" >&2
  exit 1
fi
echo "全部通过"
