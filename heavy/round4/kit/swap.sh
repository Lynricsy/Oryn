#!/bin/bash
# swap.sh <名字>：把控制面换成 /tmp/rv/bin（升级）；守护进程、供应端、omp 仍是旧的，正在跑的 agent 不动
T=/var/tmp/oryn-rv-$1; read -r _ OLD OB _ < $T/mode; echo "old /tmp/rv/bin $OB $(cat /tmp/rv/bin/COMMIT)" > $T/mode; sed -i "s#omp_path: \"$OLD/omp\"#omp_path: \"/tmp/rv/bin/omp\"#" $T/orynd.yaml
kill -TERM $(cat $T/orynd.pid); for i in $(seq 1200); do kill -0 $(cat $T/orynd.pid) 2>/dev/null || break; sleep .05; done; exec /tmp/rv/kit/restart.sh $1 TERM up
