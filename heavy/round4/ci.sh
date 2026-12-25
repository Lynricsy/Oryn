#!/bin/bash
# ci.sh <计划文件> [new|base:<完整提交号>|nostop]：在 GitHub 的机器上起一套真实栈，逐行跑「<栈> <脚本> <视口或遍数> …」
#   base:<提交号> 先换成那个提交重编（反例：没有修复的程序）。ONCE=1 每格只跑 1 遍。结果直接写进 $HEAVY_ROUND_DIR，中途被取消也留得下
#   COUNTER=1 每行都是反例：行里写 =>没碰到 的应报没碰到，其余应报失败，对不上就算失败
# 退出码：有失败 1；没失败但有效遍数不够 3；都够 0
set -uo pipefail
PLAN=$HEAVY/round4/$1; WHAT=${2:-new}; ME=$HEAVY/round4; SRC=$PWD; export RUN=gh CONT=1
sudo sysctl -qw kernel.apparmor_restrict_unprivileged_userns=0 || true
command -v rg sqlite3 bwrap >/dev/null && [ "$(command -v rg sqlite3 bwrap | wc -l)" = 3 ] || (sudo apt-get update -qq && sudo apt-get install -yqq ripgrep sqlite3 bubblewrap >/dev/null)
CH=$(find ~/.cache/ms-playwright -type f -name chrome -path '*chrom*' | head -1); [ -e /usr/bin/chromium ] || sudo ln -s "$CH" /usr/bin/chromium; /usr/bin/chromium --version
if [[ $WHAT == base:* ]]; then git checkout -q --detach "${WHAT#base:}" || exit 1; fi
# 去掉 #467 的「静止的旧 agent 先停掉」，只用来做反例
if [ "$WHAT" = nostop ]; then sed -i 's/if t.settled \&\& !t.unsynced \&\& !written {/if false \&\& t.settled \&\& !t.unsynced \&\& !written {/' internal/threads/memory.go; git diff --stat; git diff --quiet && { echo "没有改到"; exit 1; }; fi
make build >/tmp/build.log 2>&1 || { tail -30 /tmp/build.log; exit 1; }
mkdir -p /tmp/rv/{bin,logs,shots,calls} "$HEAVY_ROUND_DIR/gh" ~/orb-backup/round4/results; cp bin/* /tmp/rv/bin/; cp build/core/x64/omp /tmp/rv/bin/; git rev-parse HEAD | tee /tmp/rv/bin/COMMIT "$HEAVY_ROUND_DIR/COMMIT"
rm -rf /tmp/rv/kit; cp -r "$ME/kit" /tmp/rv/kit; ln -s "$SRC/web/node_modules" /tmp/rv/kit/node_modules; ln -sfn "$HEAVY_ROUND_DIR/gh" ~/orb-backup/round4/results/gh
if grep -qE '^[op]1 |^u upgrade' "$PLAN"; then
  curl -sfL --retry 3 -o /tmp/old.tgz https://github.com/Lynricsy/Oryn/releases/download/v0.3.4/oryn-server_0.3.4_linux-x64.tar.gz && curl -sfL --retry 3 https://github.com/Lynricsy/Oryn/releases/download/v0.3.4/oryn-server_0.3.4_SHA256SUMS | grep 'linux-x64.tar.gz' | sed 's# .*#  /tmp/old.tgz#' | sha256sum -c || exit 1
  mkdir -p /tmp/rv/old /tmp/rv/bin-old; tar -xzf /tmp/old.tgz -C /tmp/rv/old; for b in orbd omp oryn orynd; do cp "$(find /tmp/rv/old -type f -name $b | head -1)" /tmp/rv/bin-old/; done; /tmp/rv/bin-old/orbd version; /tmp/rv/bin-old/omp --version
fi
if grep -qE 'entry .* (pat|hookn|hook) ' "$PLAN"; then go build -o /tmp/rv/bin/fakegithub ./cmd/fakegithub || exit 1; touch /tmp/rv/ghfake; setsid /tmp/rv/bin/fakegithub -listen 127.0.0.1:7630 >/tmp/rv/logs/ghfake.log 2>&1 < /dev/null & fi
# 旧网页连新服务端：用旧候选的提交构建一份网页
if grep -q 'mix:oldweb' "$PLAN" && [ ! -f /tmp/rv/oldweb/index.html ]; then OLDREF=3e68d6b69fd38f32311f3e1e4ae04d0a9f59fe96; git cat-file -e $OLDREF 2>/dev/null || git fetch -q --depth 1 origin $OLDREF; rm -rf /tmp/oldsrc; git worktree add -qf --detach /tmp/oldsrc $OLDREF && (cd /tmp/oldsrc/web && bun install --frozen-lockfile && bun run build) >/tmp/oldweb.log 2>&1 && cp -r /tmp/oldsrc/web/dist /tmp/rv/oldweb || { echo "旧网页没构建成"; tail -20 /tmp/oldweb.log; }; fi
setsid bash /tmp/rv/kit/daemons.sh >/tmp/rv/logs/daemons.log 2>&1 < /dev/null & sleep 3
cd /tmp/rv/kit; UP=""; fail=0; short=0
while read -r rv s v n rest <&7; do case "$rv" in ''|\#*) continue;; esac
  # 升级场景自己起停栈（每遍一套全新的旧栈）
  if [ "$s" = upgrade ]; then [ -n "$UP" ] && ./down.sh "$UP"; UP=""; elif [ "$rv" != "$UP" ]; then [ -n "$UP" ] && ./down.sh "$UP"; UP=$rv; if [ "$rv" = o1 ]; then ./up.sh o1 7880 old; elif [ "$rv" = p1 ]; then ./up.sh p1 7910 oldcp; else ./up.sh "$rv" 7850 new; fi || { echo "起不来 $rv"; tail -30 /var/tmp/oryn-rv-$rv/logs/orynd.log; fail=1; break; }; fi
  [ -n "${ONCE:-}" ] && if [[ $v =~ ^[0-9]+$ ]]; then v=1; else n=1; fi
  echo "## $(date -u +%T) $rv $s $v $n $rest"; f=""; case "$rest" in *FAKE=*) f=${rest##*FAKE=}; rest=${rest%FAKE=*};; esac; want=失败; case "$rest" in *'=>'*) want=${rest##*=>}; want=${want// /}; rest=${rest%%=>*};; esac
  if [ "$s" = upgrade ]; then FAKE=$f ./upgrade.sh "$v" "$n" "$rest"; c=$?; else FAKE=$f RV=$rv timeout 2400 bun $s.ts $v $n $rest < /dev/null; c=$?; fi; echo "-- 退出码 $c"
  if [ -n "${COUNTER:-}" ]; then got=$(tail -1 "$HEAVY_ROUND_DIR/gh/verdict.jsonl" | jq -r '.v+"："+(.why//"")'); case $got in *失败：*) g=失败;; *) g=${got%%：*};; esac; [ "$g" = "$want" ] && echo "反例对：$s $v $f $got" || { echo "反例不对：$s $v $n $rest $f 应为$want，实为 $got"; fail=1; }; continue; fi
  case $c in 0) ;; 3) short=1;; *) fail=1;; esac
done 7< "$PLAN"
[ -n "$UP" ] && ./down.sh "$UP"; pkill -f 'bun (llm|disk).ts'
echo "==== 汇总"; jq -rs 'group_by(.cell)[]|"\(.[0].cell)\t\([.[].v]|group_by(.)|map("\(.[0]) \(length)")|join("，"))\t已知：\([.[]|to_entries[]|select(.key|startswith("已知"))|.key]|group_by(.)|map("\(.[0]) \(length)")|join("，"))"' "$HEAVY_ROUND_DIR/gh/verdict.jsonl"
jq -r 'select(.v|test("失败"))|"失败：\(.cell) 第 \(.i) 遍：\(.why)"' "$HEAVY_ROUND_DIR/gh/verdict.jsonl"
[ -z "${COUNTER:-}" ] && jq -e 'select(.v|test("失败"))' "$HEAVY_ROUND_DIR/gh/verdict.jsonl" >/dev/null && fail=1
cp /tmp/rv/logs/*.log "$HEAVY_ROUND_DIR/" 2>/dev/null; [ $fail = 1 ] && exit 1; [ $short = 1 ] && exit 3; exit 0
