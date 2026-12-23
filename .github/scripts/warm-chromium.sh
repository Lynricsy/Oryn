#!/usr/bin/env bash
# 启动两次无头 Chromium，各等到它在 stderr 报出 DevTools 端点再整组杀掉，并打印耗时（第一次是冷启动，第二次文件已在页缓存）。
# 可执行文件的查找顺序与 internal/orbdrt/loginfill_test.go 的 realChromium 相同；没装时什么也不做（用例自己会跳过）。
set -euo pipefail

bin=""
for n in chromium chromium-browser google-chrome-stable google-chrome; do
  if bin=$(command -v "$n"); then break; fi
done
if [ -z "$bin" ]; then
  echo "没有安装 Chromium，跳过预热"
  exit 0
fi
"$bin" --version

dir=$(mktemp -d)
pid=""
cleanup() {
  [ -z "$pid" ] || kill -KILL -- "-$pid" 2>/dev/null || true
  rm -rf "$dir" 2>/dev/null || true
}
trap cleanup EXIT

for round in 冷启动 热启动; do
  log="$dir/$round.log"
  : >"$log"
  began=$(date +%s%N)
  setsid "$bin" --headless=new --remote-debugging-address=127.0.0.1 --remote-debugging-port=0 \
    --user-data-dir="$dir/$round" --no-first-run --no-default-browser-check --disable-gpu --no-sandbox \
    --disable-extensions about:blank >/dev/null 2>"$log" &
  pid=$!
  until grep -q '^DevTools listening on ' "$log"; do
    if ! kill -0 "$pid" 2>/dev/null || (($(date +%s%N) - began > 180000000000)); then
      echo "::error::Chromium 没有启动起来（$round）"
      cat "$log" /proc/loadavg /proc/pressure/io 2>/dev/null || true
      exit 1
    fi
    sleep 0.05
  done
  echo "$round：$((($(date +%s%N) - began) / 1000000)) ms"
  kill -KILL -- "-$pid"
  wait "$pid" 2>/dev/null || true
  pid=""
done
