#!/bin/bash
# restart.sh <名字> [TERM|KILL] [both|down|up]：只重启 orynd；orbd、omp、供应端与 linkproxy 不动
N=$1; S=${2:-TERM}; W=${3:-both}; T=/var/tmp/oryn-rv-$N; PORT=$(grep -oP 'localhost:\K\d+' $T/orynd.yaml | head -1); read -r _ B _ < $T/mode
if [ $W != up ]; then kill -$S $(cat $T/orynd.pid); for i in $(seq 1200); do kill -0 $(cat $T/orynd.pid) 2>/dev/null || break; sleep .05; done; kill -0 $(cat $T/orynd.pid) 2>/dev/null && { echo "orynd 60 秒没退出"; exit 1; }; fi
[ $W = down ] && exit 0
setsid nohup env -i PATH=/usr/local/bin:/usr/bin:/bin HOME=$T/home LANG=C.UTF-8 OMP_NO_WEBP=1 $B/orynd --config $T/orynd.yaml >>$T/logs/orynd.log 2>&1 < /dev/null & echo $! > $T/orynd.pid
for i in $(seq 300); do curl -sf http://localhost:$PORT/healthz >/dev/null && exit 0; sleep .1; done; echo "orynd 30 秒没起来"; exit 1
