#!/usr/bin/env bash
# 独立复核 #467。当前目录是被测提交的干净检出。
#   new      新环境真实 omp：标记与重启、别的记忆后端、助手 Bot Space；反例：不标记必须失败；最后是页面
#   old      同一条标记与重启用例，环境里是 0.3.4 的 orbd 与 omp 19.8.6
#   regress  整套端到端用例，每套控制面都存着「记忆开启」；反例：放开暂停必须收到请求
set -uo pipefail
K=$HEAVY/memtest2 S=internal/server O=$HEAVY_ROUND_DIR bad=0
export ORYN_REQUIRE_SANDBOX=1 ORYN_REQUIRE_GIT=1
one() { # 名称 pass 正则 [环境…]
	local name=$1 want=$2 re=$3; shift 3
	env "$@" go test -count=1 -v -timeout 20m -run "$re" ./$S >"$O/$name.log" 2>&1; local c=$?
	grep -aE '^\s*--- |zz_rc_|Error:|Messages:|没碰到|作废|panic:' "$O/$name.log" | cut -c1-330
	((c == 0)) && echo "== $name 通过" || { echo "== $name 不通过"; bad=1; }
}
restart_files() { cp "$K/zz_rc_restart_test.go.txt" $S/zz_rc_restart_test.go; }
# 计数放到假服务最前面（原来先鉴权后计数，不带密钥的会漏）
tap() {
	cp "$K/zz_rc_tap_test.go.txt" $S/zz_rc_tap_test.go
	sed -i 's/httptest\.NewServer(http\.HandlerFunc(f\.serve))/rcTap(http.HandlerFunc(f.serve))/; s/u\.srv = httptest\.NewServer(/u.srv = rcTap(/' $S/e2e_m16_test.go
	[[ $(grep -c 'rcTap(' $S/e2e_m16_test.go) == 2 ]] || { echo "作废：假服务没有换成先计数的"; exit 1; }
	one tap pass '^TestRCTap$' A=1
}
tap
case $1 in
count) # 受计数影响的几条，加上反例
	export ORYN_REAL_OMP=$PWD/build/core/x64/omp; restart_files
	one restart pass '^TestRCRestart$' A=1; one coord pass '^TestRCCoordinators$' A=1; one mark pass '^TestRCMark$' A=1 ;;
new)
	export ORYN_REAL_OMP=$PWD/build/core/x64/omp
	restart_files; cp "$K/zz_rc_ui_test.go.txt" $S/zz_rc_ui_test.go; cp "$K/rc-ui.ts" web/scripts/
	one restart pass '^TestRCRestart$' A=1
	one coord pass '^TestRCCoordinators$' A=1
	one ownbackend pass '^TestRCOwnBackend$' A=1
	one background pass '^TestRCBackground$' A=1
	mkdir -p "$O/ui"; export RC_UI=$O/ui/manifest.json
	go test -count=1 -v -timeout 20m -run '^TestRCUi$' ./$S >"$O/ui-server.log" 2>&1 & srv=$!
	for _ in $(seq 300); do [[ -f $RC_UI ]] && break; kill -0 $srv 2>/dev/null || break; sleep 1; done
	if [[ -f $RC_UI ]]; then (cd web && timeout 600 bun scripts/rc-ui.ts "$RC_UI" "$O/ui") || bad=1; else echo "作废：页面服务没起来"; bad=1; fi
	rm -f "$RC_UI" # 里面有会话令牌
	wait $srv || { echo "== 页面服务端检查不通过"; bad=1; }; grep -aE '^\s*--- |zz_rc_|Error:|Messages:' "$O/ui-server.log" | cut -c1-330
	sed -i 's/	if s.cfg.Memory.Suspended(context.Background()) {/	if false {/' internal/threads/memory.go; git diff --quiet internal/threads/memory.go && { echo "反例没改到代码"; bad=1; }
	c=0; go test -count=1 -v -timeout 20m -run '^TestRCRestart$' ./$S >"$O/mutant.log" 2>&1 || c=$?
	((c != 0)) && grep -qa '升级后没有标上' "$O/mutant.log" && echo "== 反例（不标记）如期失败" || { echo "== 反例不成立"; bad=1; }
	git checkout -q internal/threads/memory.go ;;
old | oldmark)
	D=/tmp/old034; mkdir -p $D; git archive v0.3.4 | tar x -C $D
	(cd $D && mkdir -p internal/webui/dist && touch internal/webui/dist/index.html && go build -o orbd-old ./cmd/orbd && scripts/fetch-core.sh) || exit 1
	$D/build/core/x64/omp --version
	python3 - <<'P'
p='internal/server/e2e_test.go'; s=open(p).read()
a='	// M50：agy 经 `orynd agy-exec`'; assert s.count(a)==1
s=s.replace(a,'''	if p := os.Getenv("HEAVY_ORBD"); p != "" {
		b, err := os.ReadFile(p)
		if err != nil {
			panic(err)
		}
		_ = os.Remove(filepath.Join(dir, "orbd"))
		if err := os.WriteFile(filepath.Join(dir, "orbd"), b, 0o755); err != nil {
			panic(err)
		}
	}
'''+a); open(p,'w').write(s)
P
	restart_files
	[[ $1 == oldmark ]] && { for x in Restart Mark; do one $x-old pass "^TestRC$x\$" ORYN_REAL_OMP=$D/build/core/x64/omp HEAVY_ORBD=$D/orbd-old; done; echo "bad=$bad"; exit $bad; }
	one mark-old pass '^TestRCMark$' ORYN_REAL_OMP=$D/build/core/x64/omp HEAVY_ORBD=$D/orbd-old
	one restart-old pass '^TestRCRestart$' ORYN_REAL_OMP=$D/build/core/x64/omp HEAVY_ORBD=$D/orbd-old
	one background-old pass '^TestRCBackground$' ORYN_REAL_OMP=$D/build/core/x64/omp HEAVY_ORBD=$D/orbd-old
	one ownbackend-old pass '^TestRCOwnBackend$' ORYN_REAL_OMP=$D/build/core/x64/omp HEAVY_ORBD=$D/orbd-old ;;
mark) # 只看误标的改动：TestRCMark 与原来三条，新旧环境
	export ORYN_REAL_OMP=$PWD/build/core/x64/omp; restart_files
	one mark pass '^TestRCMark$' A=1; one ownbackend pass '^TestRCOwnBackend$' A=1; one restart pass '^TestRCRestart$' A=1; one background pass '^TestRCBackground$' A=1
	sed -i 's/ || t.bareStart || / || /' internal/threads/memory.go; git diff --quiet internal/threads/memory.go && { echo "反例没改到代码"; bad=1; }
	go test -count=1 -v -timeout 10m -run '^TestRCMark$/自配Hindsight' ./$S >"$O/mutant.log" 2>&1; grep -qa '新启动的 agent 被标成需重启' "$O/mutant.log" && echo "== 反例（不看启动记录）如期失败" || { echo "== 反例不成立"; bad=1; }
	git checkout -q internal/threads/memory.go ;;
newmark)
	export ORYN_REAL_OMP=$PWD/build/core/x64/omp; restart_files; one mark pass '^TestRCMark$' A=1 ;;
ui) # 只看页面
	export ORYN_REAL_OMP=$PWD/build/core/x64/omp; restart_files; cp "$K/zz_rc_ui_test.go.txt" $S/zz_rc_ui_test.go; cp "$K/rc-ui.ts" web/scripts/
	mkdir -p "$O/ui"; export RC_UI=$O/ui/manifest.json
	go test -count=1 -v -timeout 20m -run '^TestRCUi$' ./$S >"$O/ui-server.log" 2>&1 & srv=$!
	for _ in $(seq 300); do [[ -f $RC_UI ]] && break; kill -0 $srv 2>/dev/null || break; sleep 1; done
	if [[ -f $RC_UI ]]; then (cd web && timeout 600 bun scripts/rc-ui.ts "$RC_UI" "$O/ui") || bad=1; else echo "作废：页面服务没起来"; bad=1; fi
	rm -f "$RC_UI" # 里面有会话令牌
	wait $srv || { echo "== 页面服务端检查不通过"; bad=1; }; grep -aE '^\s*--- |zz_rc_|Error:|Messages:' "$O/ui-server.log" | cut -c1-330
	;;
coord)
	export ORYN_REAL_OMP=$PWD/build/core/x64/omp; restart_files
	for i in 1 2; do one coord-$i pass '^TestRCCoordinators$' A=1; done ;;
regress-rest) # 第一次在脚本收尾处失败的十条，加反例
	mv build/core /tmp/core.off
	cp "$K/zz_rc_regress_test.go.txt" $S/zz_rc_regress_test.go; sed -i 's/^func newStack(/func rcBaseStack(/' $S/e2e_test.go
	one rest pass '^(TestE2EConfigCopies|TestE2EM46|TestE2EOutboxResumesOnStart|TestE2EWakeClaimedThenRestart|TestE2EWithheldOutlivesConversation|TestE2EWithheldSurvivesOldDrafts|TestFullStackBacklog|TestFullStackRestartDuringStreaming|TestFullStackRestartKeepsPendingAsk|TestOpsOverrideReachesStatsAndSurvivesRestart)$' ORYN_REQUIRE_SANDBOX=1 ORYN_REQUIRE_GIT=1
	grep -aE 'RCSTACK|RCCLOSED' "$O/rest.log"
	RC_ACTIVE=1 go test -count=1 -v -timeout 10m -run '^(TestE2EM9Coordinator|TestE2EM9ProjectSchedule)$' ./$S >"$O/active.log" 2>&1
	grep -a RCSTACK "$O/active.log"; grep -aqE 'RCSTACK .*收到 [1-9]' "$O/active.log" && echo "== 反例（放开暂停）确实访问了记忆服务" || { echo "== 反例不成立"; bad=1; }
	git checkout -q $S/e2e_test.go; mv /tmp/core.off build/core ;;
regress)
	mv build/core /tmp/core.off # 真实 omp 的用例另跑，这里与 CI 一样跳过
	git lfs version >/dev/null 2>&1 || true
	cp "$K/zz_rc_regress_test.go.txt" $S/zz_rc_regress_test.go; sed -i 's/^func newStack(/func rcBaseStack(/' $S/e2e_test.go
	skip='^(TestE2EM16|TestE2EM44|TestE2EM49|TestMemoryPaused.*|TestWebCSPProbeServer)$' # 自己配记忆的，暂停下按设计不同
	go test -count=1 -json -timeout 60m -skip "$skip" ./$S >"$O/regress.json" 2>"$O/regress.err"
	jq -r 'select(.Test and (.Test|contains("/")|not) and (.Action=="pass" or .Action=="fail" or .Action=="skip"))|"\(.Action) \(.Test)"' "$O/regress.json" | sort >"$O/regress.txt"
	jq -r 'select(.Output|strings|startswith("RCSTACK"))|.Output' "$O/regress.json" | sort -u >"$O/stacks.txt"
	cut -d' ' -f1 "$O/regress.txt" | uniq -c; echo "带着「记忆开启」的控制面 $(wc -l <"$O/stacks.txt") 套"
	grep -E '^fail' "$O/regress.txt" && bad=1
	need="TestE2EM9Coordinator TestE2EM19Main TestE2EAssistantIdentity TestE2EM46 TestE2EM45 TestE2EM48 TestE2EM9ThreadScheduleWakesFrozenOrb TestE2EM9ProjectSchedule TestE2EM9AssistantScheduledArchive TestE2EAttachments TestE2EConfigCopies TestE2EHosted"
	for n in $need; do grep -qx "pass $n" "$O/regress.txt" && grep -q "^RCSTACK $n" "$O/stacks.txt" || { echo "没有实际跑通：$n $(grep " $n\$" "$O/regress.txt")"; bad=1; }; done
	jq -r 'select(.Action=="output" and (.Output|test("Error:|Messages:|zz_rc|panic:")))|"\(.Test) \(.Output)"' "$O/regress.json" | cut -c1-300 | head -60
	RC_ACTIVE=1 go test -count=1 -v -timeout 10m -run '^(TestE2EM9Coordinator|TestE2EM9ProjectSchedule)$' ./$S >"$O/active.log" 2>&1
	grep -a RCSTACK "$O/active.log"; grep -aqE 'RCSTACK .*收到 [1-9]' "$O/active.log" && echo "== 反例（放开暂停）确实访问了记忆服务" || { echo "== 反例不成立"; bad=1; }
	git checkout -q $S/e2e_test.go; mv /tmp/core.off build/core ;;
esac
rm -f $S/zz_rc_*_test.go
exit $bad
