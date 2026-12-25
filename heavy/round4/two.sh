#!/bin/bash
# two.sh <反例计划|-> <正式计划>：先跑反例（分目录 c/），再跑正式的（分目录 run/）；乱序按已知问题计数
[ "${BROWSER:-}" = webkit ] && { (cd web && bunx playwright install --with-deps webkit) || exit 1; }
R=$HEAVY_ROUND_DIR; e=0; [ "${STRICT:-}" ] || export NO463=1
if [ "$1" != - ]; then mkdir -p $R/c; HEAVY_ROUND_DIR=$R/c COUNTER=1 bash $HEAVY/round4/ci.sh $1 || e=$?; fi
mkdir -p $R/run; HEAVY_ROUND_DIR=$R/run bash $HEAVY/round4/ci.sh $2 || e=$?; exit $e
