#!/bin/bash
# daemons.sh：常驻的假模型端（:7998）与磁盘停顿记录器；前台运行，交给受管服务
cd /tmp/rv/kit; mkdir -p /tmp/rv/logs; trap 'kill 0' EXIT; bun llm.ts & bun disk.ts & bun hs.ts & echo READY; wait -n; echo 有一个退出了; exit 1
