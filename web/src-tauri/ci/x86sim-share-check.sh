#!/usr/bin/env bash
# x86Sim 上的 iOS 分享扩展端到端（M52 S3.5；开发机手动跑，不进 CI）。
#
# 先用 `web/src-tauri/ci/x86sim.sh install <run-id>` 装好含分享扩展的 ios-sim-build（解开在服务器的 /home/x86sim/oryn-build，
# 里面有 Oryn.app 与 mock Web UI dist-e2e）。本脚本在同一台主机上以 x86sim 用户起桩服务 ci/ios-share-stub.mjs
# （监听 127.0.0.1:<端口>，模拟器用宿主网络），让主 App 走真实的配对流程连到它，再驱动照片 / Safari 的系统分享面板与扩展界面：
#
#   probe-sheet   照片里选一张图点分享，分享面板里出现 Oryn（探针 1）
#   thread-note   分享图片给已有线程并写一句话：桩收到扩展的一次上传与一次带同一附件 id 的投递；扩展刷新落点时带着
#                 主 App 写进钥匙串的令牌（探针 3：钥匙串组互通）
#   save          不写话「存入 Oryn」：扩展不发上传与投递，组容器里出现 intake/<id>/manifest.json（探针 2 的写入侧）；
#                 再打开 Oryn，主 App 交出这份待处理分享、页面出现落点选择页（探针 2 的读取侧）
#   new-thread    分享给「新线程」并写一句话：桩收到 POST /api/v1/threads，带上传得到的附件 id
#   safari-url    Safari 分享网址并写一句话：投递的正文里带网址
#   fail-500      桩对投递回 500：扩展重试一次（同一个 key）后转成待处理，提示可能已经收到，清单里记 maybeSentAt
#   fail-upload   桩对上传回 500：确定没有投递，提示暂时发不出去，清单里没有 maybeSentAt
#   unsure-new    桩对新建线程回 500：不重发；再打开 Oryn，落点选择页说明可能已经收到
#   unauth-401    桩对落点刷新回 401：扩展只提示先打开 Oryn 完成连接
#
# 用法：x86sim-share-check.sh [<输出目录>] [<步骤>…]   缺省跑 pair 与全部步骤；输出目录里有每步的截图、快照与桩日志 stub.jsonl，
#       summary.md 逐步记 ✅ / ❌。
# 环境变量：X86SIM_HOST（缺省 ZenithServerUS）、X86SIM_DEVICE（缺省 device-a64-iphone18pm）、X86SIM_STUB_PORT（缺省 47391）。
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
HOST="${X86SIM_HOST:-ZenithServerUS}"
PORT="${X86SIM_STUB_PORT:-47391}"
REMOTE_DIR="/home/x86sim/oryn-build"
BUNDLE="com.lynricsy.oryn"
GROUP="group.com.lynricsy.oryn"
SERVER="http://127.0.0.1:$PORT"
THREAD_TITLE="x86Sim 分享测试"
THREAD_ID="T-0193a1b2-0000-7000-8000-00000000a001"

out="${1:-x86sim-share}"
shift || true
mkdir -p "$out"
out=$(cd "$out" && pwd)
summary="$out/summary.md"
steps=("$@")
((${#steps[@]})) || steps=(pair probe-sheet thread-note save new-thread safari-url fail-500 fail-upload unsure-new unauth-401)

sim() { bash "$here/x86sim.sh" sim "$@"; }
as_x86() { ssh "$HOST" "su - x86sim -c $(printf '%q' "$*")"; }

ok() { echo "- ✅ $1" | tee -a "$summary"; }
bad() {
	echo "- ❌ $1" | tee -a "$summary"
	failed=1
}
failed=0

# MARK: 桩服务

stub_start() {
	scp -q "$here/ios-share-stub.mjs" "$HOST:$REMOTE_DIR/ios-share-stub.mjs"
	ssh "$HOST" "chown x86sim: $REMOTE_DIR/ios-share-stub.mjs"
	stub_stop
	as_x86 "cd $REMOTE_DIR && rm -f stub.jsonl && (setsid node ios-share-stub.mjs $PORT stub.jsonl dist-e2e >stub.out 2>&1 < /dev/null & echo \$! > stub.pid)"
	for _ in $(seq 1 30); do
		if as_x86 "curl -sf $SERVER/healthz" >/dev/null 2>&1; then return 0; fi
		sleep 1
	done
	echo "桩服务没起来：" >&2
	as_x86 "cat $REMOTE_DIR/stub.out" >&2
	exit 1
}

stub_stop() { as_x86 "test -f $REMOTE_DIR/stub.pid && kill \$(cat $REMOTE_DIR/stub.pid) 2>/dev/null; rm -f $REMOTE_DIR/stub.pid" || true; }
stub_mode() { as_x86 "curl -sf -XPOST -H content-type:application/json -d '$1' $SERVER/__stub/mode" >/dev/null; }
stub_reset() { stub_mode '{"messages":202,"uploads":201,"targets":200,"threads":201}'; }
stub_lines() { as_x86 "wc -l < $REMOTE_DIR/stub.jsonl"; }
# 从第 $1 行之后的桩日志（JSON 数组）
stub_since() { as_x86 "tail -n +$(($1 + 1)) $REMOTE_DIR/stub.jsonl" | jq -s .; }

# MARK: 设备

# 截屏偶尔拿不到帧（x86Sim 的 fb2png 报 ring 不存在），截不到不算失败
shot() { bash "$here/x86sim.sh" shot "$out/$1.png" >/dev/null 2>&1 || echo "（截屏失败：$1）" >&2; }
snap() { sim snapshot --compact >"$out/$1.json" 2>/dev/null || true; }
group_dir() { sim get_app_container "$BUNDLE" "$GROUP" 2>/dev/null | tail -1; }
pending_ids() {
	local dir
	dir=$(group_dir)
	[[ -n "$dir" ]] || return 0
	ssh "$HOST" "ls $(printf '%q' "$dir/intake") 2>/dev/null" || true
}

# 分享面板里 Oryn 图标下的字（[ocr] 元素的 @ref）；面板在远程视图服务里，按名字找会点到状态栏的「◀︎ Oryn」。
sheet_oryn_ref() { sim snapshot --ocr 2>/dev/null | sed -n 's/^\(@e[0-9]*\) text "Oryn" \[ocr\].*/\1/p' | head -1; }

# 打开分享面板里的 Oryn：App 行里找 Oryn，不在第一屏时从「More」里找。
open_oryn_in_sheet() {
	local ref
	ref=$(sheet_oryn_ref)
	if [[ -z "$ref" ]]; then
		sim tap "More" >/dev/null 2>&1 || true
		sleep 2
		ref=$(sheet_oryn_ref)
	fi
	[[ -n "$ref" ]] || return 1
	sim tap "$ref" >/dev/null
	sim wait-for "Send to" --timeout 30 >/dev/null 2>&1 || sim wait-for "发到" --timeout 5 >/dev/null
}

# 照片里打开一张，点分享（工具栏收起时先点一下照片唤出）。
share_photo() {
	sim app com.apple.mobileslideshow >/dev/null
	sleep 3
	sim find "button:Share" >/dev/null 2>&1 || sim tap "image:Photo" >/dev/null 2>&1 || true
	sleep 1
	sim tap "button:Share" >/dev/null
	sleep 3
}

# 扩展里选落点、写话、按主按钮。
extension_submit() {
	local target="$1" note="$2" button="$3"
	[[ -n "$target" ]] && sim tap "$target" >/dev/null
	[[ -n "$note" ]] && sim type "$note" --into "Add a message (optional)" >/dev/null
	sim tap "button:$button" >/dev/null
}

# MARK: 步骤

# 等桩收到一次带令牌的 app-session（主 App 换会话进入应用）；$1 = 从第几行日志之后算，$2 = 最多等几秒。
wait_session() {
	local since="$1" n=0
	until stub_since "$since" | jq -e 'any(.[]; .path == "/api/v1/auth/app-session" and .auth == "ok")' >/dev/null; do
		((n += 2)) && ((n < $2)) || return 1
		sleep 2
	done
}

step_pair() {
	local since
	since=$(stub_lines)
	sim launch --terminate-running-process "$BUNDLE" >/dev/null
	if ! wait_session "$since" 20; then
		# 没配对过（或令牌对不上）：深链预填服务器 →「在 Oryn 中打开」→ 连接页的确认卡片「Connect」，桩第一次轮询即批准
		sim open "oryn://pair?server=$(jq -rn --arg s "$SERVER" '$s|@uri')" >/dev/null
		sleep 2
		sim tap "button:Open" >/dev/null 2>&1 || sim tap "button:打开" >/dev/null 2>&1 || true
		sleep 3
		sim tap "button:Connect" >/dev/null 2>&1 || sim tap "button:连接" >/dev/null 2>&1 || true
		if ! wait_session "$since" 120; then
			snap pair
			shot pair
			bad "配对：桩没收到带令牌的 app-session（见 pair.png）"
			return
		fi
	fi
	sleep 8
	sim tap "button:Allow" >/dev/null 2>&1 || true
	shot pair
	ok "配对：主 App 经真实配对流程连到桩（app-session 带设备令牌）"
}

step_probe_sheet() {
	local img="$out/probe.png"
	convert -size 320x240 xc:'#2B5CE6' -fill white -pointsize 40 -annotate +40+130 'Oryn x86Sim' "$img"
	scp -q "$img" "$HOST:/tmp/oryn-share-probe.png"
	ssh "$HOST" "chown x86sim: /tmp/oryn-share-probe.png"
	sim addmedia /tmp/oryn-share-probe.png >/dev/null
	share_photo
	# 系统分享面板在远程视图服务里，不进 App 的无障碍树；按像素读字（[ocr] 行），状态栏的「◀︎ Oryn」不算
	sim snapshot --ocr >"$out/probe-sheet.txt" 2>&1 || true
	shot probe-sheet
	if grep -qE '"Oryn" \[ocr\]' "$out/probe-sheet.txt"; then
		ok "探针 1：照片的分享面板里出现 Oryn"
	else
		bad "探针 1：照片的分享面板里没有 Oryn（见 probe-sheet.png）"
	fi
}

step_thread_note() {
	local since
	since=$(stub_lines)
	share_photo
	open_oryn_in_sheet
	snap thread-note-ext
	shot thread-note-ext
	extension_submit "$THREAD_TITLE" "看看这张图" "Send"
	sleep 8
	shot thread-note-done
	local log
	log=$(stub_since "$since")
	echo "$log" >"$out/thread-note.json"
	if echo "$log" | jq -e 'any(.[]; .path == "/api/v1/intake/targets" and .auth == "ok" and (.ua | startswith("OrynMobile") | not))' >/dev/null; then
		ok "探针 3：扩展用主 App 写进钥匙串的设备令牌刷新了落点"
	else
		bad "探针 3：扩展没有带令牌刷新落点（thread-note.json）"
	fi
	local att
	att=$(echo "$log" | jq -r '[.[] | select(.path == "/api/v1/attachments" and .status == 201)] | if length == 1 then .[0].uploaded else "" end')
	if [[ -n "$att" ]] && echo "$log" | jq -e --arg a "$att" --arg t "$THREAD_ID" '
		[.[] | select(.path == "/api/v1/threads/\($t)/messages")] | length == 1 and
		.[0].status == 202 and .[0].body.attachments == [$a] and (.[0].body.message | startswith("看看这张图"))' >/dev/null; then
		ok "已有线程 + 写话：一次上传（$att）与一次带同一附件 id 的投递"
	else
		bad "已有线程 + 写话：桩收到的请求不对（thread-note.json）"
	fi
	[[ -z "$(pending_ids)" ]] && ok "发出之后组容器里没有留下待处理分享" || bad "发出之后 intake/ 里还有：$(pending_ids)"
}

step_save() {
	local since before
	since=$(stub_lines)
	before=$(pending_ids)
	share_photo
	open_oryn_in_sheet
	extension_submit "$THREAD_TITLE" "" "Save to Oryn"
	sleep 4
	shot save-done
	local log id
	log=$(stub_since "$since")
	echo "$log" >"$out/save.json"
	if echo "$log" | jq -e 'any(.[]; .path == "/api/v1/attachments" or (.path | endswith("/messages"))) | not' >/dev/null; then
		ok "不写话：扩展没有上传也没有投递"
	else
		bad "不写话：扩展发了上传或投递（save.json）"
	fi
	id=$(comm -13 <(echo "$before" | sort) <(pending_ids | sort) | head -1)
	if [[ -n "$id" ]]; then
		ssh "$HOST" "cat $(printf '%q' "$(group_dir)/intake/$id/manifest.json")" >"$out/save-manifest.json"
		if jq -e --arg t "$THREAD_ID" '.target.threadId == $t and (.files | length) == 1' "$out/save-manifest.json" >/dev/null; then
			ok "探针 2（写入）：扩展把分享写进组容器 intake/$id/manifest.json，落点与文件齐全"
		else
			bad "探针 2（写入）：清单内容不对（save-manifest.json）"
		fi
	else
		bad "探针 2（写入）：组容器的 intake/ 里没有新目录（扩展拿不到组容器？）"
		return
	fi
	sim launch --terminate-running-process "$BUNDLE" >/dev/null
	sleep 15
	snap save-replay
	shot save-replay
	if sim find "Share to Oryn" >/dev/null 2>&1 || sim find "分享到 Oryn" >/dev/null 2>&1; then
		ok "探针 2（读取）：再打开 Oryn，主 App 交出了组容器里的待处理分享，页面出现落点选择页"
	else
		bad "探针 2（读取）：打开 Oryn 后没有出现落点选择页（save-replay.png）"
	fi
}

step_new_thread() {
	local since
	since=$(stub_lines)
	share_photo
	open_oryn_in_sheet
	extension_submit "New thread" "新开一条看看" "Send"
	sleep 8
	shot new-thread-done
	local log
	log=$(stub_since "$since")
	echo "$log" >"$out/new-thread.json"
	if echo "$log" | jq -e '
		([.[] | select(.path == "/api/v1/attachments" and .status == 201) | .uploaded]) as $ids |
		[.[] | select(.path == "/api/v1/threads" and .method == "POST")] | length == 1 and .[0].status == 201 and
		.[0].body.executor.kind == "new_orb" and .[0].body.attachments == $ids and (.[0].body.prompt | startswith("新开一条看看"))' >/dev/null; then
		ok "新线程 + 写话：桩收到 POST /api/v1/threads（new_orb，带上传得到的附件 id）"
	else
		bad "新线程 + 写话：桩没收到正确的 POST threads（new-thread.json）"
	fi
}

step_safari_url() {
	local since url="$SERVER/x86sim-share-page"
	since=$(stub_lines)
	sim open "$url" >/dev/null
	sleep 6
	sim tap "button:Share" >/dev/null
	sleep 2
	open_oryn_in_sheet
	extension_submit "$THREAD_TITLE" "总结这个网页" "Send"
	sleep 8
	shot safari-url-done
	local log
	log=$(stub_since "$since")
	echo "$log" >"$out/safari-url.json"
	if echo "$log" | jq -e --arg u "$url" --arg t "$THREAD_ID" '
		[.[] | select(.path == "/api/v1/threads/\($t)/messages")] | length == 1 and
		(.[0].body.message | startswith("总结这个网页") and contains($u))' >/dev/null; then
		ok "Safari 分享网址：投递的正文是写的话，网址另起一段"
	else
		bad "Safari 分享网址：正文里没有网址（safari-url.json）"
	fi
}

step_fail_500() {
	local since before
	since=$(stub_lines)
	before=$(pending_ids)
	stub_mode '{"messages":500}'
	share_photo
	open_oryn_in_sheet
	extension_submit "$THREAD_TITLE" "这次会失败" "Send"
	sleep 3
	shot fail-500-done
	sleep 7
	stub_reset
	local log id
	log=$(stub_since "$since")
	echo "$log" >"$out/fail-500.json"
	if echo "$log" | jq -e --arg t "$THREAD_ID" '
		[.[] | select(.path == "/api/v1/threads/\($t)/messages")] | length == 2 and (.[0].body.key == .[1].body.key)' >/dev/null; then
		ok "投递回 500：扩展用同一个 key 重试了一次"
	else
		bad "投递回 500：重试次数或 key 不对（fail-500.json）"
	fi
	id=$(comm -13 <(echo "$before" | sort) <(pending_ids | sort) | head -1)
	if [[ -n "$id" ]] && ssh "$HOST" "cat $(printf '%q' "$(group_dir)/intake/$id/manifest.json")" | jq -e '.note == "这次会失败" and .maybeSentAt > 0' >/dev/null; then
		ok "投递回 500：转成待处理分享（清单里留着写的话，记了可能已发出）"
	else
		bad "投递回 500：组容器里没有带着话、记了可能已发出的待处理分享"
	fi
}

step_fail_upload() {
	local before id
	before=$(pending_ids)
	stub_mode '{"uploads":500}'
	share_photo
	open_oryn_in_sheet
	extension_submit "$THREAD_TITLE" "上传会失败" "Send"
	sleep 2
	shot fail-upload-done
	sleep 6
	stub_reset
	id=$(comm -13 <(echo "$before" | sort) <(pending_ids | sort) | head -1)
	if [[ -n "$id" ]] && ssh "$HOST" "cat $(printf '%q' "$(group_dir)/intake/$id/manifest.json")" | jq -e '.note == "上传会失败" and has("maybeSentAt") == false' >/dev/null; then
		ok "上传回 500：转成待处理分享，没有记可能已发出"
	else
		bad "上传回 500：组容器里没有对应的待处理分享，或误记了可能已发出"
	fi
}

step_unsure_new() {
	local since before id
	# 只留这一份待处理分享：主 App 一次只交出一份
	ssh "$HOST" "rm -rf $(printf '%q' "$(group_dir)/intake")"
	since=$(stub_lines)
	before=$(pending_ids)
	stub_mode '{"threads":500}'
	share_photo
	open_oryn_in_sheet
	extension_submit "New thread" "这条说不准" "Send"
	sleep 3
	shot unsure-new-ext
	sleep 7
	stub_reset
	id=$(comm -13 <(echo "$before" | sort) <(pending_ids | sort) | head -1)
	if [[ -n "$id" ]] && stub_since "$since" | jq -e '[.[] | select(.path == "/api/v1/threads" and .method == "POST")] | length == 1' >/dev/null; then
		ok "新建线程回 500：只请求一次，转成待处理分享"
	else
		bad "新建线程回 500：重发了，或没有留下待处理分享"
	fi
	sim launch --terminate-running-process "$BUNDLE" >/dev/null
	sleep 15
	snap unsure-new-app
	shot unsure-new-app
	if grep -qE "may have arrived|可能已经收到" "$out/unsure-new-app.json"; then
		ok "再打开 Oryn：落点选择页说明可能已经收到"
	else
		bad "再打开 Oryn：没有说明可能已经收到（unsure-new-app.png）"
	fi
}

step_unauth_401() {
	stub_mode '{"targets":401}'
	share_photo
	open_oryn_in_sheet || true
	sleep 5
	snap unauth-401
	shot unauth-401
	stub_reset
	if sim find "Open Oryn and connect to your server first." >/dev/null 2>&1 || sim find "请先打开 Oryn 完成连接" >/dev/null 2>&1; then
		ok "落点刷新回 401：扩展只提示先打开 Oryn 完成连接"
	else
		bad "落点刷新回 401：没有出现重新连接的提示（unauth-401.png）"
	fi
	sim tap "button:Close" >/dev/null 2>&1 || sim tap "button:关闭" >/dev/null 2>&1 || true
}

{
	echo "### x86Sim：iOS 分享扩展端到端"
	echo ""
	echo "主机 $HOST，设备 ${X86SIM_DEVICE:-device-a64-iphone18pm}，桩 $SERVER；步骤：${steps[*]}"
	echo ""
} >"$summary"

trap stub_stop EXIT
stub_start
for s in "${steps[@]}"; do
	echo "== $s"
	"step_${s//-/_}" || bad "$s：脚本出错"
done
as_x86 "cat $REMOTE_DIR/stub.jsonl" >"$out/stub.jsonl"
((failed == 0)) && echo "- ✅ 全部通过" >>"$summary"
cat "$summary"
exit "$failed"
