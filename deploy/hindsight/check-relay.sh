#!/usr/bin/env bash
# 查记忆服务的模型、嵌入、重排是不是全部经 orynd 中转。0.4.0 的暂停拦在中转上，直连供应商的安装它拦不住。
# 只看配置，不启动、不连接任何服务，也不打印密钥。每一项都有结论；全部确认经中转（或只在本机计算）才以 0 退出。
#
# 用法：deploy/hindsight/check-relay.sh        查 compose 配置，已有 api 容器时连它创建时的环境一起查
#       … | deploy/hindsight/check-relay.sh -  从标准输入读 KEY=VALUE（自己维护部署方式时用）
# 依赖：docker compose、jq（用 - 时都不需要）。
set -uo pipefail
bad=0
say() { printf '%-10s %s\n' "$1" "$2"; [[ $1 == 经中转 || $1 == 本机 ]] || bad=1; }

check() {
	local -A v=()
	local k val p base prov
	while IFS= read -r line || [[ -n $line ]]; do # 末尾没有换行时最后一行也要算
		k=${line%%=*} val=${line#*=}
		[[ $line == *=* && $k =~ ^[A-Za-z_][A-Za-z0-9_]*$ && -n $val ]] && v[$k]=$val
	done
	local n=0
	for k in "${!v[@]}"; do [[ $k == HINDSIGHT_API_* ]] && n=$((n + 1)); done
	((n > 0)) || { say 无法确认 "没有读到记忆服务的配置"; return; }
	at() { local h=${v[$1]#*://}; h=${h%%/*}; echo "$1 → ${h##*@}"; } # 只给主机名，不带地址里的用户名和密码
	via() { [[ ${v[$1]:-} =~ ^https?://[^/]+/memory-relay/v1/ ]]; }
	local -A known=([HINDSIGHT_API_DATABASE_URL]=1 [HINDSIGHT_API_TENANT_API_KEY]=1)
	for p in LLM RETAIN_LLM REFLECT_LLM CONSOLIDATION_LLM MENTAL_MODEL_REFRESH_LLM; do
		p=HINDSIGHT_API_$p
		for k in PROVIDER BASE_URL API_KEY; do known[${p}_$k]=1; done
		prov=${v[${p}_PROVIDER]:-} base=${p}_BASE_URL
		if [[ $p != HINDSIGHT_API_LLM && -z $prov && -z ${v[$base]:-} ]]; then
			say "$(via HINDSIGHT_API_LLM_BASE_URL && echo 经中转 || echo 直连)" "$p：没有单独设置，沿用 HINDSIGHT_API_LLM"
		elif [[ -z ${v[$base]:-} ]]; then
			say 直连 "$base 没有设置，会用供应商的默认地址"
		elif ! via "$base"; then
			say 直连 "$base 不是 orynd 的中转地址"
		elif [[ -n $prov && $prov != openai ]]; then
			say 无法确认 "${p}_PROVIDER=$prov，不确定它是否使用 $base"
		else
			say 经中转 "$(at "$base")"
		fi
	done
	for k in EMBEDDINGS_PROVIDER EMBEDDINGS_OPENAI_BASE_URL EMBEDDINGS_OPENAI_API_KEY RERANKER_PROVIDER RERANKER_COHERE_BASE_URL RERANKER_COHERE_API_KEY; do known[HINDSIGHT_API_$k]=1; done
	one() { # 名称 供应商 经中转时的供应商 地址变量
		case $2 in
		"" | local | rrf) say 本机 "$1：${2:-没有设置，缺省 local}" ;;
		"$3")
			if via "$4"; then say 经中转 "$(at "$4")"; elif [[ -z ${v[$4]:-} ]]; then say 直连 "$4 没有设置，会用供应商的默认地址"; else say 直连 "$4 不是 orynd 的中转地址"; fi ;;
		*) say 直连 "$1 的供应商是 $2，不经中转" ;;
		esac
	}
	one 嵌入 "${v[HINDSIGHT_API_EMBEDDINGS_PROVIDER]:-}" openai HINDSIGHT_API_EMBEDDINGS_OPENAI_BASE_URL
	one 重排 "${v[HINDSIGHT_API_RERANKER_PROVIDER]:-}" cohere HINDSIGHT_API_RERANKER_COHERE_BASE_URL
	# 其余会带来外发、Oryn 从不生成的设置：说不清它发到哪，不当作通过
	for k in $(printf '%s\n' "${!v[@]}" | sort); do
		[[ -n ${known[$k]:-} ]] && continue
		if [[ $k == HINDSIGHT_API_* && $k =~ (PROVIDER|_URL|ENDPOINT|MEMBERS|API_KEY|OAUTH|WEBHOOK)($|_) || $k =~ ^(OPENAI|ANTHROPIC|GEMINI|GOOGLE|AZURE|COHERE|OPENROUTER)_ || ${k^^} =~ ^(HTTPS?|ALL)_PROXY$ ]]; then
			say 无法确认 "$k 不是 Oryn 生成的设置，请自己核对它把内容发到哪里"
		fi
	done
}

if [[ ${1:-} == - ]]; then
	check
else
	cd "$(dirname "${BASH_SOURCE[0]}")" || exit 1
	echo "== compose 配置"
	check < <(docker compose -f compose.yaml config --format json 2>/dev/null | jq -r '.services.api.environment | to_entries[] | "\(.key)=\(.value)"' 2>/dev/null)
	if ! id=$(docker compose -f compose.yaml ps -aq api 2>/dev/null); then
		say 无法确认 "查不到有没有 api 容器（连不上 Docker？）"
	elif [[ -n $id ]]; then
		echo "== 已有的 api 容器"
		check < <(docker inspect "$id" 2>/dev/null | jq -r '.[0].Config.Env[]' 2>/dev/null)
	fi
fi
if ((bad)); then echo "结论：不能确认全部经中转。处理好之前不要启动 api。"; exit 1; fi
echo "结论：全部经中转，或只在本机计算。请核对上面的主机名都是你自己的 orynd。"
