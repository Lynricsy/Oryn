# 一片：跑 ROUNDS 遍 RUN，逐遍记结果，同时采样机器状况。被取消或超时时没有 done，不算跑完。
set -uo pipefail
mkdir -p "$OUT/tmp"
[ "$(git rev-parse HEAD)" = "$REF" ] || { echo "检出的是 $(git rev-parse HEAD)，不是要测的 $REF"; exit 1; }
{
	echo "被测提交 $(git rev-parse HEAD)"
	echo "被测 tree $(git rev-parse 'HEAD^{tree}')"
	echo "测试脚本提交 $(git -C "$HEAVY" rev-parse HEAD)"
	echo "控制面与守护进程：由被测提交现场构建，$(go version)"
	echo "网页：$([ -f internal/webui/dist/index.html ] && sha256sum internal/webui/dist/index.html || echo 没有构建)"
	echo "omp：$(build/core/x64/omp --version) $(jq -r .tag core/source.json) $(sha256sum build/core/x64/omp | cut -d' ' -f1)"
	echo "机器：$(nproc) 核，内核 $(uname -r)"; free -m; df -h /
} >"$OUT/machine.txt" 2>&1
cat "$OUT/machine.txt"
(
	echo -e "时刻\t负载\t可用内存MB\t写盘停顿avg10\tCPU停顿avg10\t4KB落盘ms"
	while :; do
		b=$(date +%s%N); dd if=/dev/zero of="$OUT/tmp/.probe" bs=4k count=1 conv=fsync 2>/dev/null; e=$(date +%s%N)
		echo -e "$(date -u +%T)\t$(cut -d' ' -f1 /proc/loadavg)\t$(awk '/MemAvailable/{print int($2/1024)}' /proc/meminfo)\t$(awk '/some/{print $2}' /proc/pressure/io)\t$(awk '/some/{print $2}' /proc/pressure/cpu)\t$(((e - b) / 1000000))"
		sleep 5
	done
) >"$OUT/samples.tsv" &
sampler=$!
export HEAVY_ROUND_DIR
bad=0
echo -e "遍\t退出码\t秒\t开始" >"$OUT/rounds.tsv"
for i in $(seq "$ROUNDS"); do
	HEAVY_ROUND_DIR="$OUT/round-$i"
	mkdir -p "$HEAVY_ROUND_DIR"
	t=$(date -u +%T) s=$SECONDS
	bash -o pipefail -c "$RUN" 2>&1 | tee "$HEAVY_ROUND_DIR/log.txt" | grep -avE '已应用数据库迁移|blob 引用|^[0-9/]+ [0-9:]+ (INFO|DEBUG)' | cut -c1-400
	c=${PIPESTATUS[0]}
	left=$(pgrep -fc 'oryn-e2e-|core/x64/omp' || true)
	echo -e "$i\t$c\t$((SECONDS - s))\t$t" | tee -a "$OUT/rounds.tsv"
	((c == 0)) || bad=$((bad + 1))
	if ((left > 0)); then
		echo "第 $i 遍后残留 $left 个进程" | tee -a "$OUT/left.txt"
		pgrep -fa 'oryn-e2e-|core/x64/omp' | cut -c1-200 | tee -a "$OUT/left.txt"
	fi
done
kill $sampler; rm -rf "$OUT/tmp"
{
	echo "### $ROUNDS 遍，失败 $bad 遍"
	echo '```'; cat "$OUT/rounds.tsv"; echo '```'
	echo "被测提交 $REF，脚本提交 $(git -C "$HEAVY" rev-parse HEAD)"
	echo "机器：$(nproc) 核，落盘最慢 $(tail -n +2 "$OUT/samples.tsv" | cut -f6 | sort -n | tail -1) ms，负载最高 $(tail -n +2 "$OUT/samples.tsv" | cut -f2 | sort -n | tail -1)"
	[ -f "$OUT/left.txt" ] && { echo "残留进程："; echo '```'; cat "$OUT/left.txt"; echo '```'; }
} | tee -a "$GITHUB_STEP_SUMMARY" >"$OUT/done"
cat "$OUT/done"
if [ -n "$EXPECT_FAIL" ]; then
	# 反例：每一遍都必须失败，而且是因为要抓的那个原因
	((bad == ROUNDS)) && [ "$(grep -laE -- "$EXPECT_FAIL" "$OUT"/round-*/log.txt | wc -l)" = "$ROUNDS" ] && { echo "反例如期失败"; exit 0; }
	echo "反例没有如期失败"; exit 1
fi
((bad == 0))
