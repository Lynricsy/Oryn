#!/bin/bash
# one.sh <栈> <脚本> <参数…>：冒烟，只跑一格一遍；已有别的脚本在跑就拒绝。FAKE=名字 跑反例
exec 9>/tmp/rv/one.lock; flock -n 9 || { echo "已有一遍在跑"; exit 2; }
cd /tmp/rv/kit; export RUN=${RUN:-smoke} RV=$1; timeout ${LIMIT:-280} bun $2.ts "${@:3}" 9>&- < /dev/null 2>&1 | cut -c1-${W:-1500}
