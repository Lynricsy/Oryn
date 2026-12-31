#!/usr/bin/env bash
# 直接投递组信号必须核对进程生命周期；例外按文件和调用数限制，防止同文件再添一处。
set -euo pipefail
pattern='(syscall|unix)\.Kill\([[:space:]]*-|procgroup\.(Kill|KillProcess|Terminate|TerminateOne|Suspend|Resume)\('
if hits=$(git grep -nE "$pattern" -- 'cmd/*.go' 'internal/*.go' ':!internal/procgroup/*' ':!*_test.go'); then
  awk -F: '
    BEGIN {
      allow["internal/coordhost/host.go"] = 1          # PID 命名空间
      allow["internal/memory/relayroute/gateway.go"] = 1 # 同一 once 中先清组再 Wait
      allow["internal/orbdrt/guestinit/init.go"] = 1  # PID 1 对 guest 广播
      allow["internal/providerrt/dispatch.go"] = 1    # 允许脚本启动常驻 orbd
      allow["internal/repos/git.go"] = 2             # TERM 后定时升级
      allow["internal/sshgw/sshgwtest/sshgwtest.go"] = 2 # SSH 测试端信号转发
    }
    ++seen[$1] > allow[$1] { print; bad = 1 }
    END { if (bad) { print "禁止直接按组号发信号；请使用 procgroup.Start 返回的 Group"; exit 1 } }
  ' <<< "$hits"
else
  rc=$?
  if (( rc != 1 )); then exit "$rc"; fi
fi
