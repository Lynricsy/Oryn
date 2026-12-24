#!/usr/bin/env bash
# 打码复审。当前目录是被测提交的干净检出。
#   run.sh pre <桌面|触屏> <类型,类型> <遍数> <情形,情形>…   输入框里打码后发送；可接多组「遍数 情形」
#   run.sh misc                                              没发出的图、两台各遮一处、画着时被读走
#   run.sh env                                               搬环境、fork、换 provider，再跑 TestWithheldCopyFollowsDisk 所在整包
#   run.sh mutant-page | mutant-env                          反例：去掉保护，每格都必须因模型收到没遮的原图而失败
# RV_TRIAL=1：每格 1 遍，只看能不能跑起来。每遍的结果在 rounds-<提交>.jsonl，失败的现场在 scene/。
set -uo pipefail
export RV_REC=$HEAVY_ROUND_DIR
B=$HOME/orb-backup/rv-redact W=$HOME/rv-wt
mkdir -p "$HOME/orb-backup" "$HOME/rv-natives" "$W"; ln -sfn "$HEAVY/mask" "$B"
mountpoint -q "$W" || sudo mount --bind "$PWD" "$W" # 脚本按固定路径找被测树；链接会让 overlay 里的路径对不上
[ -x /usr/bin/chromium ] || { c=$(ls -d "$HOME"/.cache/ms-playwright/chromium-*/chrome-linux*/chrome 2>/dev/null | head -1); [ -z "$c" ] || sudo ln -s "$c" /usr/bin/chromium; }
cd "$W" || exit 1
SHA=$(git rev-parse --short=8 HEAD); REC=$RV_REC/rounds-$SHA.jsonl; WANT=$RV_REC/want.tsv; : >"$WANT"; touch "$REC"
# again <套> <格子> <遍数> <命令…>：没结论的（作废、未判定）补跑，最多再两次；有失败的格子补到 10 遍
settle() { python3 "$HEAVY/mask/check.py" "$REC" "$WANT" "$1"; }
pre() { # 设备 类型 遍数 情形
	local at="$1/$2/$4" n=${RV_TRIAL:-$3}
	case $2/$4 in 普通线程/文件库引用回来 | Bot主线/文件库引用回来) return ;; esac # 这两种没有对话文件库
	 printf 'presend\t%s\t%s\n' "$at" "$n" >>"$WANT"
}
presend() { QUI_HOW="^($3)$" "$B/presend.sh" "$W" "P-$1-$2" "$4" "$1" "$2"; }
case $1 in
pre)
	dev=$2 kinds=$3; shift 3
	for k in ${kinds//,/ }; do
		set -- "$@"; args=("$@")
		for ((i = 0; i < ${#args[@]}; i += 2)); do
			n=${args[i]} hows=${args[i + 1]}
			for h in ${hows//,/ }; do pre "$dev" "$k" "$n" "$h"; done
			presend "$dev" "$k" "${hows//,/|}" "${RV_TRIAL:-$n}"
		done
	done
	for _ in 1 2; do # 补没有结论的
		settle pending | while IFS=$'\t' read -r _ at n; do IFS=/ read -r d k h <<<"$at"; presend "$d" "$k" "$h" "$n" </dev/null; done
	done
	[ -n "${RV_TRIAL:-}" ] || settle failed | while IFS=$'\t' read -r _ at _; do IFS=/ read -r d k h <<<"$at"; presend "$d" "$k" "$h" 10 </dev/null; done
	;;
misc)
	one() { # 套 设备 类型 情形 遍数
		case $1 in
		presend) presend "$2" "$3" "$4" "$5" ;;
		block) "$B/ui_block.sh" "$5" "$2" "$3" 两台各遮一处 ;;
		entry*) RV_SCOPE=读走 "$B/ui_entry.sh" "$5" "$2" "$3" 排队条 ;;
		esac </dev/null
	}
	for d in 桌面 触屏; do for k in 普通线程 助手; do
		pre $d $k 3 上传失败的留着; pre $d $k 3 没传完就刷新
		printf 'block\t%s\t%s\nentry读走\t%s\t%s\n' "$d/$k/两台各遮一处" "${RV_TRIAL:-3}" "$d/$k/排队条" "${RV_TRIAL:-5}" >>"$WANT"
	done; done
	for _ in 1 2 3; do # 已有结论的遍会跳过；没有待补的就不再起
		settle pending | cut -f1,2 | while IFS=$'\t' read -r s at; do
			IFS=/ read -r d k h <<<"$at"
			n=3; [[ $s == entry* ]] && n=5
			one "$s" "$d" "$k" "$h" "${RV_TRIAL:-$n}"
		done
	done
	[ -n "${RV_TRIAL:-}" ] || settle failed | while IFS=$'\t' read -r s at _; do IFS=/ read -r d k h <<<"$at"; one "$s" "$d" "$k" "$h" 10; done
	;;
env)
	w() { printf 'go\t%s\t%s\n' "$1" "${RV_TRIAL:-$2}" >>"$WANT"; }
	for h in 换环境 保存后恢复; do w "TestRvEnvQueueRealOmp/$h" 5; w "TestRvEnvRepoRealOmp/$h" 3; done
	w TestRvForkRedactInSourceRealOmp 3
	for h in 搬之前打码 搬之后打码; do w "TestRvProviderMaskRealOmp/$h" 3; done
	for _ in 1 2; do
		RV_N=${RV_TRIAL:-5} "$B/stage_env.sh" '^TestRvEnvQueueRealOmp$' Q
		RV_N=${RV_TRIAL:-3} "$B/stage_env.sh" '^TestRvEnvRepoRealOmp$/^(换环境|保存后恢复)$' R
		RV_N=${RV_TRIAL:-3} "$B/stage_env.sh" '^(TestRvForkRedactInSourceRealOmp|TestRvProviderMaskRealOmp)$' M
		[ -n "$(settle pending)" ] || break
	done
	[ -n "${RV_TRIAL:-}" ] || settle failed | while IFS=$'\t' read -r _ at _; do # 失败的格子补到 10 遍，原来的失败照样计入
		t=${at%%/*}; re="^$t\$"; [ "$t" = "$at" ] || re="$re/^${at#*/}\$"
		RV_N=10 RV_FORK_N=10 "$B/stage_env.sh" "$re" "F-${at//\//-}" </dev/null
	done
	echo "== threads 整包，带现场的 TestWithheldCopyFollowsDisk"
	echo "{\"Replace\":{\"$W/internal/threads/withheld_env_test.go\":\"$B/resize383/withheld_env_test.go.txt\"}}" >/tmp/threads.json
	go test -overlay /tmp/threads.json ./internal/threads/ -count=1 -v -timeout 25m >"$RV_REC/threads.log" 2>&1; c=$?
	grep -E '^ *--- FAIL|Error Trace|Error:|RV 现场|^(ok|FAIL|panic)' "$RV_REC/threads.log" | cut -c1-300 | head -60
	grep -qE '^--- PASS: TestWithheldCopyFollowsDisk' "$RV_REC/threads.log" && [ $c = 0 ] || { echo "threads 整包没过"; bad=1; }
	;;
mutant-page) # 打码那一笔不画：副本里仍露出内容，按收到的像素应当判泄露
	python3 - <<'P'
p='web/src/components/composer/image-annotate.ts'; s=open(p).read()
a='\tctx.fillStyle = REDACT_COLOR;\n\tctx.fillRect(rect.x, rect.y, rect.w, rect.h);\n'; assert s.count(a)==1
open(p,'w').write(s.replace(a,'\tctx.fillStyle = REDACT_COLOR;\n\tctx.fillRect(rect.x, rect.y, 0, 0);\n'))
P
	make web >"$RV_REC/web.log" 2>&1 || { tail -5 "$RV_REC/web.log"; echo 构建失败; exit 1; }
	for k in 普通线程 助手; do pre 桌面 $k 1 直接发; presend 桌面 $k 直接发 1; done
	;;
mutant-env) # 打码后不去删环境里的副本
	python3 - <<'P'
p='internal/threads/withheld_copies.go'; s=open(p).read()
a='			if err := s.attach.Revoke(ctx, r.OrbID, r.Dir, []string{r.Ref}); err != nil {\n'; assert s.count(a)==1
open(p,'w').write(s.replace(a,'			if err := ctx.Err(); err != nil {\n'))
P
	printf 'go\tTestRvForkRedactInSourceRealOmp\t1\ngo\tTestRvProviderMaskRealOmp/搬之后打码\t1\n' >>"$WANT"
	RV_N=1 RV_FORK_N=1 "$B/stage_env.sh" '^(TestRvForkRedactInSourceRealOmp|TestRvProviderMaskRealOmp)$/^(0|搬之后打码)$' M
	;;
*) echo "不认识 $1"; exit 2 ;;
esac
mkdir -p "$RV_REC/shots"; find "$HEAVY/mask/" -maxdepth 2 -name '*.png' -path '*shots*' -exec cp {} "$RV_REC/shots/" \; 2>/dev/null
cp "$B"/*.log "$RV_REC/" 2>/dev/null
case $1 in mutant-*) settle report; settle mutant; exit 1 ;; esac
settle report && [ -z "${bad:-}" ]
