#!/usr/bin/env bash
# run.sh all | new | old | page <desktop|touch> | mutant
set -euo pipefail
W=$PWD
# 夹具：页面用例要能改控制面配置；旧环境用例要能换 orbd
python3 - <<'P'
p='internal/server/e2e_resend_real_test.go'; s=open(p).read()
if 'opts ...func(*config.Orynd)' not in s:
    s=s.replace('func newResendRig(t *testing.T) *resendRig {','func newResendRig(t *testing.T, opts ...func(*config.Orynd)) *resendRig {').replace('StopAfterFrozen: config.Duration(24 * time.Hour)})','StopAfterFrozen: config.Duration(24 * time.Hour)}, opts...)',1); open(p,'w').write(s)
p='internal/server/e2e_test.go'; s=open(p).read()
if 'HEAVY_ORBD' not in s:
    a='	// M50：agy 经 `orynd agy-exec`'; assert s.count(a)==1
    s=s.replace(a,'''	if p := os.Getenv("HEAVY_ORBD"); p != "" {
		b, err := os.ReadFile(p)
		if err != nil || os.WriteFile(filepath.Join(dir, "orbd"), b, 0o755) != nil {
			panic("换旧 orbd 失败")
		}
	}
'''+a); open(p,'w').write(s)
P
bash "$HEAVY/lib/scene.sh"
T='go test -count=1 -v -timeout 25m'
timeline_() {
	python3 - <<'P'
p='internal/server/e2e_typesafe_real_test.go'; s=open(p).read()
if 'TS ' not in s:
    a='		how := mode\n		mu.Unlock()\n'; assert s.count(a)==1
    s=s.replace(a,a+"""		began := time.Now()
		fmt.Printf("TS %s %s 收到 %s 含任务=%v\\n", began.UTC().Format("15:04:05.000"), how, r.URL.Path, strings.Contains(string(body), prompt))
		defer func() { fmt.Printf("TS %s %s 结束 %s 用了 %v 对方断开=%v\\n", time.Now().UTC().Format("15:04:05.000"), how, r.URL.Path, time.Since(began), r.Context().Err()) }()
""")
    a='	s := newStack(t, m9Idle)\n'; assert s.count(a)==1
    s=s.replace(a,a+'	last := ""\n	keepScene(t, s, &scene{}, func() string { return last })\n')
    a='		var v threadView\n		start := time.Now()\n'; assert s.count(a)==1
    s=s.replace(a,a+'		last = out.Thread.ID\n		fmt.Printf("TS %s %s 建线程 %s\\n", start.UTC().Format("15:04:05.000"), how, last)\n')
    a='		mu.Lock()\n		assert.NotZero(t, judged, how)\n'; assert s.count(a)==1
    s=s.replace(a,'		fmt.Printf("TS %s %s 空闲\\n", time.Now().UTC().Format("15:04:05.000"), how)\n'+a)
    open(p,'w').write(s)
P
	gofmt -l internal/server
}
measure_() { # 每次接上 agent 等了多久（毫秒）
	python3 - <<'P'
p='internal/threads/catchup.go'; s=open(p).read()
def r(a,b):
    global s
    assert s.count(a)==1,a; s=s.replace(a,b)
r('	round, id := t.catchUp, s.newCmdID()\n','	round, id, began := t.catchUp, s.newCmdID(), time.Now()\n')
r('			case t.catchingUp:\n','			case t.catchingUp:\n				slog.Info("CATCHUP", "us", time.Since(began).Microseconds(), "ready", t.agentReady())\n')
open(p,'w').write(s)
P
}
magick_() { # Ubuntu 只有第 6 版，命令叫 convert
	command -v magick && return
	command -v convert || { sudo apt-get update -q; sudo apt-get install -yq imagemagick; }
	printf '#!/bin/sh\nexec convert "$@"\n' | sudo tee /usr/local/bin/magick >/dev/null; sudo chmod +x /usr/local/bin/magick
}
case $1 in
all) magick_; r=0; scripts/real-omp-tests.sh || r=$?; cp build/real-omp-tests.log "$HEAVY_ROUND_DIR/"; exit $r ;;
gateway) # 只跑模型服务转发那条，带请求时间线与现场
	timeline_; $T -run '^TestE2ETypesafeGatewayRealOmp$' ./internal/server ;;
gateway-suite) # 按整套原来的次序跑到它为止，看前面用例留下的状态有没有影响
	timeline_; magick_; r=0; scripts/real-omp-tests.sh || r=$?; cp build/real-omp-tests.log "$HEAVY_ROUND_DIR/"; exit $r ;;
rest) magick_; $T -run '^TestE2E(TypesafeGateway|WithheldTiming)RealOmp$' ./internal/server ;;
new) measure_; r=0; $T -run '^TestE2E(Order|Backlog)' ./internal/server || r=$?; git checkout -q internal/threads; exit $r ;;
backlog) $T -run '^TestE2E(BacklogRealOmp|OrderStopRealOmp)$' ./internal/server ;;
pausestop) $T -run '^TestE2EOrderRealOmp$/^停机' ./internal/server ;;
restart-ask) # 等作答时重启、回合中途崩溃
	$T -run '^TestE2EOrder(RestartDuringAsk|AskThenRestart|ShareDuringAsk|Crash)RealOmp$' ./internal/server ;;
mutant-catchup) # 反例：接上就写，不等状态补齐
	sed -i 's/held := t.catchingUp /held := false \&\& t.catchingUp /' internal/threads/agent.go
	sed -i 's/^\treturn t.catchingUp$/\treturn false/' internal/threads/catchup.go
	! git diff --quiet internal/threads/agent.go; ! git diff --quiet internal/threads/catchup.go
	r=0; $T -run '^TestE2EOrderRestartDuringAskRealOmp$' ./internal/server || r=$?
	git checkout -q internal/threads; exit $r ;;
ts-late) # 上一轮的请求固定晚到：每轮换了之后再补发一次上一轮记下的请求。$2 = 1 时把用例改回按同一段文字计数
	python3 - "${2:-}" <<'P'
import sys
p='internal/server/e2e_typesafe_real_test.go'; s=open(p).read()
def r(a,b):
    global s
    assert s.count(a)==1,(s.count(a),a); s=s.replace(a,b)
r('				efforts = append(efforts, req.Effort)\n','				efforts = append(efforts, req.Effort)\n				late = body\n')
r('	hang := make(chan struct{})\n','	hang := make(chan struct{})\n	var late []byte\n')
r('		var out struct {\n','		if late != nil {\n			resp, err := http.Post(up.URL+"/c/v1/chat/completions", "application/json", strings.NewReader(string(late)))\n			require.NoError(t, err)\n			_ = resp.Body.Close()\n		}\n		var out struct {\n')
if sys.argv[1]: s=s.replace('return prompt + "（" + how + "）"','return prompt')
open(p,'w').write(s)
P
	r=0; $T -run '^TestE2ETypesafeGatewayRealOmp$' ./internal/server || r=$?
	git checkout -q internal/server; exit $r ;;
mutant) # 反例：写出时仍排在后面
	sed -i 's/h.StreamingBehavior = t.laneLocked(t.pending\[h.ID\])/h.StreamingBehavior = "followUp"/' internal/threads/agent.go
	! git diff --quiet internal/threads/agent.go
	r=0; $T -run '^TestE2EOrderRealOmp$' ./internal/server || r=$?
	git checkout -q internal/threads/agent.go; exit $r ;;
refuse) # 反例：断线后第 2 条写不出去，必须报「明确退回」
	sed -i 's/if fail == "" \&\& !t.agent.send(frame) {/if fail == "" \&\& (bytes.Contains(frame, []byte("drop2")) || !t.agent.send(frame)) {/' internal/threads/agent.go
	! git diff --quiet internal/threads/agent.go
	r=0; $T -run '^TestE2EBacklogRealOmp$' ./internal/server || r=$?
	git checkout -q internal/threads/agent.go; exit $r ;;
old) # 新控制面配 v0.3.4 的 orbd 与 omp 19.8.6
	measure_
	#配 v0.3.4 的 orbd 与 omp 19.8.6
	O=/tmp/old034
	if [ ! -x $O/orbd-old ]; then
		mkdir -p $O; git archive v0.3.4 | tar x -C $O
		(cd $O; mkdir -p internal/webui/dist; touch internal/webui/dist/index.html; go build -o orbd-old ./cmd/orbd; scripts/fetch-core.sh)
	fi
	jq --arg h "$(sha256sum $O/build/core/x64/omp | cut -d' ' -f1)" '.sha256["linux-x64"]=$h' core/source.json >$O/source.json
	jq -n --arg a "$W/core/source.json" --arg b $O/source.json '{Replace:{($a):$b}}' >$O/ov.json
	$O/build/core/x64/omp --version; sha256sum $O/orbd-old
	HEAVY_ORBD=$O/orbd-old ORYN_REAL_OMP=$O/build/core/x64/omp $T -overlay $O/ov.json -run '^TestE2E(Order|Backlog)' ./internal/server ;;
page)
	mkdir -p /tmp/hv; F=/tmp/hv/run.json; rm -f $F
	base64 -d "$HEAVY/order/a.png.b64" >/tmp/hv/a.png
	cp "$HEAVY/order/zz_opage_test.go" internal/server/
	go test -c -o /tmp/hv/page.test ./internal/server
	(cd internal/server && ZZ_PAGE=$F /tmp/hv/page.test -test.v -test.timeout 15m -test.run '^TestZZOPageRealOmp$') >"$HEAVY_ROUND_DIR/server.log" 2>&1 & P=$!
	bun "$HEAVY/order/pg.ts" $F "$2" new | tee "$HEAVY_ROUND_DIR/page.log"
	wait $P || { tail -40 "$HEAVY_ROUND_DIR/server.log"; exit 1; }
	[ "$(grep -c ^OK "$HEAVY_ROUND_DIR/page.log")" = 6 ] && ! grep -qE '^(BAD|ERR)' "$HEAVY_ROUND_DIR/page.log" ;;
esac
