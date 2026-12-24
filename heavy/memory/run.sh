#!/usr/bin/env bash
# 记忆全关的验证。当前目录是被测提交的干净检出。
#   restart                  钉住的 omp：标记、手动重启旧 agent 的整条链；接着跑反例（不标记，必须失败）
#   restart-old              同上，环境里是 0.3.4 的 orbd 与 omp 19.8.6
#   off | negative | agent   复核线程的 recheck-off/run.sh（真实 Hindsight 1.3.2 + 假下游），判断标准不改
set -euo pipefail
mode=$1
case $mode in
off | negative | agent)
	export PATH="/usr/lib/postgresql/16/bin:$HOME/.local/bin:$PATH"
	if ! command -v initdb >/dev/null || [ ! -f /usr/share/postgresql/16/extension/vector.control ]; then
		sudo apt-get update -qq
		sudo apt-get install -y -qq postgresql-16 postgresql-16-pgvector >/dev/null
	fi
	command -v uv >/dev/null || curl -LsSf https://astral.sh/uv/install.sh | sh
	initdb --version; uv --version
	mkdir -p scripts; cp -r "$HEAVY/memory/recheck-off" scripts/
	RC_OUT="$HEAVY_ROUND_DIR" bash scripts/recheck-off/run.sh "$mode" ;;
restart)
	T='go test -count=1 -v -timeout 25m -run ^TestMemoryPausedRestartOldAgentRealOmp$'
	export ORYN_REAL_OMP="$PWD/build/core/x64/omp"
	$T ./internal/server
	echo "== 反例：不标记"
	sed -i 's/	if s.cfg.Memory.Suspended(context.Background()) {/	if false {/' internal/threads/memory.go
	! git diff --quiet internal/threads/memory.go
	r=0; $T ./internal/server >"$HEAVY_ROUND_DIR/mutant.log" 2>&1 || r=$?
	git checkout -q internal/threads/memory.go
	((r != 0)) && grep -q '升级后列出旧 agent' "$HEAVY_ROUND_DIR/mutant.log" || { echo "反例没有如期失败"; exit 1; }
	echo "反例如期失败" ;;
restart-old)
	python3 - <<'P'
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
	W=$PWD O=/tmp/old034
	if [ ! -x $O/orbd-old ]; then
		mkdir -p $O; git archive v0.3.4 | tar x -C $O
		(cd $O; mkdir -p internal/webui/dist; touch internal/webui/dist/index.html; go build -o orbd-old ./cmd/orbd; scripts/fetch-core.sh)
	fi
	jq --arg h "$(sha256sum $O/build/core/x64/omp | cut -d' ' -f1)" '.sha256["linux-x64"]=$h' core/source.json >$O/source.json
	jq -n --arg a "$W/core/source.json" --arg b $O/source.json '{Replace:{($a):$b}}' >$O/ov.json
	$O/build/core/x64/omp --version
	HEAVY_ORBD=$O/orbd-old ORYN_REAL_OMP=$O/build/core/x64/omp go test -count=1 -v -timeout 25m -overlay $O/ov.json -run '^TestMemoryPausedRestartOldAgentRealOmp$' ./internal/server ;;
*) echo "不认识 $mode"; exit 2 ;;
esac
