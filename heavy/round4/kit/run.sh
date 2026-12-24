#!/bin/bash
# run.sh <计划文件>：逐行串行跑「<栈> <脚本> <参数…>」。RUN=结果目录名。有失败停（1），让出停（75），有效遍数不够接着跑下一行（3）
case "${RUN:-smoke}" in smoke*) echo '冒烟一次只跑一格一遍，不能用计划文件'; exit 2;; esac
cd /tmp/rv/kit; while read -r rv s args; do case "$rv" in ''|\#*) continue;; esac; echo "## $(date -u +%T) $rv $s $args"; RV=$rv bun $s.ts $args < /dev/null; c=$?; case $c in 1|75) echo "停在：$rv $s $args（$c）"; exit $c;; esac; done < "$1"; echo "计划跑完"
