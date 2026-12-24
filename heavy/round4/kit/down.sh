#!/bin/bash
# down.sh <名字>：停掉一套栈，确认它的进程都没了（按数据目录认，不碰别的栈）
T=/var/tmp/oryn-rv-$1
for f in provider orynd proxy; do [ -f $T/$f.pid ] && kill $(cat $T/$f.pid) 2>/dev/null; done; sleep 2
left() { for p in /proc/[0-9]*; do i=${p#/proc/}; [ $i = $$ ] && continue; { tr '\0' ' ' < $p/cmdline; tr '\0' ' ' < $p/environ; } 2>/dev/null | grep -q "$T/" && echo $i; done; }
P=$(left); [ -n "$P" ] && kill -CONT $P 2>/dev/null; [ -n "$P" ] && kill $P 2>/dev/null; sleep 2; P=$(left); [ -n "$P" ] && kill -9 $P 2>/dev/null; sleep .5
rm -f $T/*.pid; echo "DOWN $1 剩余进程 $(left | wc -l)"
