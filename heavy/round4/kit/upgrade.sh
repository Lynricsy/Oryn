#!/bin/bash
# upgrade.sh <视口> <遍数> <场景>：每遍起一套全新的 v0.3.4（控制面、供应端、守护进程、omp 19.8.6），由 upgrade.ts 中途换成 /tmp/rv/bin 的控制面
cd /tmp/rv/kit; bad=0; for i in $(seq "$2"); do N=u$(date +%s); ./up.sh $N 7850 oldcp || { echo "旧栈起不来"; tail -20 /var/tmp/oryn-rv-$N/logs/orynd.log; bad=1; ./down.sh $N; continue; }
  ONEPASS=1 RV=$N timeout 600 bun upgrade.ts "$1" "$3" < /dev/null; c=$?; [ $c = 0 ] || bad=1; ./down.sh $N; rm -rf /var/tmp/oryn-rv-$N/orbs; done; exit $bad
