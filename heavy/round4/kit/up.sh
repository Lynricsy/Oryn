#!/bin/bash
# up.sh <名字> <端口> [new|old|oldcp]：起一套隔离栈（真实 orynd + process 驱动的 orbd + 真实 omp；模型端是 llm.ts）
#   new   = 全用 /tmp/rv/bin（候选）
#   old   = 控制面、供应端、助手用候选；orb 里是 v0.3.4 的 orbd（含当时的扩展）+ omp 19.8.6
#   oldcp = 全用 v0.3.4，只用来做反例
# orbd 连控制面要经过 linkproxy.ts（端口 +500），断线、卡住都在那里做；页面与供应端直连
set -e
N=$1; PORT=$2; MODE=${3:-new}; T=/var/tmp/oryn-rv-$N; K=/tmp/rv/kit; B=${RVB:-/tmp/rv/bin}; OB=$B
[ "$MODE" = old ] && OB=/tmp/rv/bin-old; [ "$MODE" = oldcp ] && B=/tmp/rv/bin-old && OB=/tmp/rv/bin-old
V=$($OB/omp --version | sed 's#omp/##'); mkdir -p $T/{bin,render,logs,coord,ctl,home} /tmp/rv/natives-$V /tmp/rv/{logs,shots}
rm -f $T/ctl/*; echo "$MODE $B $OB $(cat $B/COMMIT 2>/dev/null || echo v0.3.4)" > $T/mode
cat > $T/bin/agent <<A
#!/bin/sh
# ctl/fail 存在 = 启动即退出；ctl/delay = 启动前睡几秒；ctl/starts 记录每次启动
echo "\$(date +%s%3N) \$*" >> $T/ctl/starts
[ "\$1" = --version ] && exec $OB/omp "\$@"
[ -f $T/ctl/fail ] && { echo "模拟启动失败" >&2; exit 1; }
[ -f $T/ctl/delay ] && sleep \$(cat $T/ctl/delay)
export OMP_NO_WEBP=1 PI_NATIVES_DIR=/tmp/rv/natives-$V
# 排查用：ctl/tee 存在时把写给 agent 的每一行连同时刻记到 ctl/stdin-<进程号>（这时进程号是外壳的，不能拿来停顿或杀 agent）
[ -f $T/ctl/tee ] && { bun $K/tee.ts $T/ctl/stdin-\$\$ | $OB/omp "\$@"; exit \$?; }
# hold.ts 用：ctl/shim 存在时经 valve.ts 转发，可以按住状态应答
[ -f $T/ctl/shim ] && exec $(command -v bun) $K/valve.ts $T/ctl $OB/omp "\$@"
# 进程驱动里每台环境的家目录路径不同（真实容器都是 /home/user/workspace），换环境后会话记的旧目录对不上，Core 会拒绝打开；换成等长的新路径
d=; w=; p=; for a in "\$@"; do [ "\$p" = --session-dir ] && d=\$a; [ "\$p" = --cwd ] && w=\$a; p=\$a; done
o=\$(printf %s "\$w" | grep -oE 'orbs/orb-[0-9a-z]+/')
[ -n "\$o" ] && for s in "\$d"/*.jsonl; do [ -f "\$s" ] && ! head -3 "\$s" | grep -qF "\$o" && sed -i -E "s#orbs/orb-[0-9a-z]+/home#\${o}home#g" "\$s"; done
exec $OB/omp "\$@"
A
chmod +x $T/bin/agent
cat > $T/orynd.yaml <<Y
listen: ["127.0.0.1:$PORT"]
public_url: "http://localhost:$PORT"
portal_domain: ""
data_dir: "$T/data"
log_level: "debug"
idle: { agent_idle: "30m", user_idle: "30m", stop_after_frozen: "24h", wake_on_focus: true }
orb_defaults: { provider: "local", type: "" }
coordinator: { model: "fakec/fake-model", omp_path: "$B/omp", dir: "$T/coord", egress_port: $((PORT+301)), verify_omp: false }
artifacts: { render: { chromium: "/usr/bin/chromium", dir: "$T/render" } }
Y
[ -f /tmp/rv/ghfake ] && [ $MODE != oldcp ] && echo 'github: { api_url: "http://127.0.0.1:7630", web_url: "http://127.0.0.1:7630" }' >> $T/orynd.yaml # 仓库自带的假 GitHub，账号是合成的
printf 'url: "http://localhost:%s"\ntoken_file: "%s/provider.token"\norb_url: "http://localhost:%s"\ndriver: process\n' $PORT $T $((PORT+500)) > $T/provider.yaml
CLEAN="env -i PATH=/usr/local/bin:/usr/bin:/bin HOME=$T/home LANG=C.UTF-8 OMP_NO_WEBP=1"
if [ -f $T/orynd.pid ] && kill -0 $(cat $T/orynd.pid) 2>/dev/null; then echo "已经在跑，先 down.sh $N"; exit 1; fi
setsid nohup bun $K/linkproxy.ts $((PORT+500)) $PORT >>$T/logs/proxy.log 2>&1 < /dev/null & echo $! > $T/proxy.pid
setsid nohup $CLEAN $B/orynd --config $T/orynd.yaml >>$T/logs/orynd.log 2>&1 < /dev/null & echo $! > $T/orynd.pid
for i in $(seq 120); do curl -sf http://localhost:$PORT/healthz >/dev/null && break; sleep .5; done
if [ ! -f $T/auth.json ]; then
  TOK=$($CLEAN $B/orynd --config $T/orynd.yaml admin create-device --name rv --kind cli | tail -1)
  SES=$($CLEAN $B/orynd --config $T/orynd.yaml admin create-web-session --user-agent rv | tail -1)
  sqlite3 -cmd '.timeout 5000' $T/data/oryn.db "INSERT OR IGNORE INTO owner (id, display_name, user_handle, created_at) VALUES (1,'rv',randomblob(16),strftime('%s','now')*1000)"
  (umask 077; echo "{\"port\":$PORT,\"dir\":\"$T\",\"token\":\"$TOK\",\"session\":\"$SES\"}" > $T/auth.json)
  env ORYN_API_URL=http://localhost:$PORT ORYN_API_TOKEN=$TOK $B/oryn provider create local | tail -1 > $T/provider.token
  FRESH=1
fi
setsid nohup $CLEAN ORYN_ORBD_BIN=$OB/orbd ORYN_AGENT_BIN=$T/bin/agent ORYN_PROCESS_ROOT=$T/orbs ORYN_EGRESS_ADDR=127.0.0.1:0 ORYN_SSH_ADDR=127.0.0.1:0 ${PROV:-$B}/oryn provider run --config $T/provider.yaml >>$T/logs/provider.log 2>&1 < /dev/null & echo $! > $T/provider.pid
sleep 2; [ -n "$FRESH" ] && (cd $K && RV=$N bun setup.ts)
echo "UP $N $(cat $T/mode)"
