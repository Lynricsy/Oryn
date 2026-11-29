#!/usr/bin/env bash
# CLA 换版：把仓库规则集 require-cla 的必需检查切到指定修订上 CLA.md 对应的状态 context（cla/<SHA-256 前 12 位>）。
# 签署机器人按默认分支当前 CLA.md 的摘要写状态，旧文本的绿灯 context 不同，切换后满足不了必需检查。
#
# 用法：scripts/cla-rollover.sh [修订]   # 缺省 HEAD，摘要取自该修订里已提交的 CLA.md
# 换版顺序：提交 CLA.md 改动 → 运行本脚本 → 推送 main。先切规则集再推送，推送前后都不存在旧绿灯放行的窗口；
# 推送后 cla 工作流会按新文本重查全部开放 PR。规则集不存在时按同样配置新建。
# 依赖：git、gh（已登录且对仓库有管理员权限）、jq、sha256sum。
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$repo_root"

for c in git gh jq sha256sum; do
	command -v "$c" >/dev/null || { echo "缺少命令 $c" >&2; exit 1; }
done

rev="${1:-HEAD}"
digest="$(git show "${rev}:CLA.md" | sha256sum | cut -d' ' -f1)"
context="cla/${digest:0:12}"
repo="$(gh repo view --json nameWithOwner --jq .nameWithOwner)"
ruleset_name="require-cla"
# GitHub Actions 应用的 id：只认工作流写出的状态
actions_app_id=15368

body="$(jq -n --arg name "$ruleset_name" --arg context "$context" --argjson app "$actions_app_id" '{
	name: $name,
	target: "branch",
	enforcement: "active",
	conditions: { ref_name: { include: ["~DEFAULT_BRANCH"], exclude: [] } },
	bypass_actors: [ { actor_id: 5, actor_type: "RepositoryRole", bypass_mode: "always" } ],
	rules: [ {
		type: "required_status_checks",
		parameters: {
			strict_required_status_checks_policy: false,
			do_not_enforce_on_create: false,
			required_status_checks: [ { context: $context, integration_id: $app } ]
		}
	} ]
}')"

id="$(gh api "repos/${repo}/rulesets" --jq ".[] | select(.name == \"${ruleset_name}\") | .id")"
if [ -n "$id" ]; then
	gh api -X PUT "repos/${repo}/rulesets/${id}" --input - <<<"$body" >/dev/null
else
	id="$(gh api -X POST "repos/${repo}/rulesets" --input - <<<"$body" --jq .id)"
fi

actual="$(gh api "repos/${repo}/rulesets/${id}" --jq '.rules[] | select(.type == "required_status_checks") | .parameters.required_status_checks[].context')"
[ "$actual" = "$context" ] || { echo "规则集 ${id} 的必需检查是 ${actual}，不是 ${context}" >&2; exit 1; }
echo "规则集 ${ruleset_name}（${id}）的必需检查已切到 ${context}（${rev}:CLA.md sha256:${digest}）"
