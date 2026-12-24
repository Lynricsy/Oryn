#!/usr/bin/env bash
# 判定一遍的结果：judge.sh <results.jsonl> <格数> [negative]
# 正向：每格都必须「通过」，少一格也算不通过。反例（放开那道关）：第 1 格必须失败，而且失败原因是真的有外发；没碰到、作废都不算反例成立。
set -euo pipefail
f=$1 want=$2 mode=${3:-}
[[ -s $f ]] || { echo "作废：没有结果"; exit 3; }
jq -r '"\(.["结果"])\t\(.["格子"])\t\(.["秒"])s"' "$f"
if [[ $mode == negative ]]; then
	jq -se 'map(select(.["格子"] | startswith("1 "))) | length == 1 and .[0]["结果"] == "失败" and any(.[0]["说明"][]; startswith("失败：外发"))' "$f" >/dev/null &&
		{ echo "反例成立：放开之后确实报失败"; exit 0; }
	echo "反例不成立：脚本抓不到外发，正向结果不可信"; exit 1
fi
jq -se --argjson n "$want" 'length == $n and all(.[]; .["结果"] == "通过")' "$f" >/dev/null && { echo "全部通过（$want 格）"; exit 0; }
echo "不通过："; jq -r 'select(.["结果"] != "通过") | "- \(.["格子"])：\(.["结果"])\n  \(.["说明"] | map(select(test("^(失败|没碰到)"))) | join("\n  "))"' "$f"
echo "共 $(wc -l <"$f") 格，应有 $want 格"; exit 1
