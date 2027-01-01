#!/usr/bin/env bash
# 按 PR 改动的文件决定 ci.yml / mobile.yml / desktop.yml 里各项检查要不要跑，结果写进 $GITHUB_OUTPUT。
#
# 用法：ci-scope.sh <ci|mobile|desktop> [-- <改动的文件…>]
# - pull_request：比较检出的合并提交与它的第一父提交（PR 的目标分支，checkout 须 fetch-depth: 2），得到改动的文件。
# - 其他事件（推送 main、发版 tag 经 workflow_call、手动触发）：一律全跑。
# - 改了本脚本、该工作流自身或它直接运行的脚本：全跑。
# - `--` 之后给出文件时直接用它们（本地核对规则用），不看事件。
#
# 原则：只跳过「改动不可能影响结果」的检查，拿不准的一律算相关。各组路径的依据写在数组旁边；
# 新增被某项检查读取的目录时，要同步更新这里。
set -euo pipefail

wf=${1:?用法：ci-scope.sh <ci|mobile|desktop> [-- <文件…>]}
shift
case $wf in ci | mobile | desktop) ;; *) echo "::error::未知工作流 $wf" >&2; exit 2 ;; esac

out=${GITHUB_OUTPUT:-/dev/stdout}
summary=${GITHUB_STEP_SUMMARY:-/dev/null}

full=false
reason=""
files=()
if [[ ${1:-} == -- ]]; then
	shift
	files=("$@")
elif [[ ${GITHUB_EVENT_NAME:-} != pull_request ]]; then
	full=true
	reason="${GITHUB_EVENT_NAME:-本地} 事件"
elif ! git rev-parse -q --verify 'HEAD^2' > /dev/null; then
	# pull_request 检出的应是合并提交；不是时无从比较
	full=true
	reason="HEAD 不是合并提交"
else
	# --no-renames：改名同时算上旧路径与新路径
	mapfile -t files < <(git diff --name-only --no-renames 'HEAD^1' HEAD)
fi

# 改了就全跑：本脚本与调用它的工作流
self=(.github/scripts/ci-scope.sh ".github/workflows/$wf.yml")
# ci.yml 的 go-test 直接运行的脚本，改坏了只有跑一遍才知道
[[ $wf == ci ]] && self+=(.github/scripts/go-test-shard.sh .github/scripts/warm-chromium.sh)

# ---- ci.yml 的 go job（make check-gen、go vet、go test）----
# 改了也不影响 Go 的路径；其余一律算相关（Go 测试读 images/、deploy/、schema/ 等目录下的文件）
go_skip=('docs/*' README.md CLA.md '.github/*' 'web/*')
# web/ 里 Go 用到的：Go 测试读 Office 样本；check-gen 比对生成的 TS 类型，用 web 依赖里的 openapi-typescript 生成
go_web=('web/sandbox/viewers/testdata/*' 'web/src/api/*' web/package.json web/bun.lock)

# ---- ci.yml 的 web job（biome、tsc、vitest、vite build）----
# web/ 下除 Tauri 工程（biome 与 tsconfig 都不含 src-tauri）；web 的测试读 schema/testdata 里与 Go 共用的向量，
# 以及 oryn-mobile 插件与原生共用的桥接夹具（host / native-header / native-rail / native-tab-bar 的测试）
web_paths=('web/*' 'schema/testdata/*')
web_skip=('web/src-tauri/*')
web_tauri=('web/src-tauri/plugins/oryn-mobile/fixtures/*')

# ---- 客户端（Tauri 壳）----
# 连接页、宿主桥、构建入口和依赖。普通远程页面与设备端打包输入分开判断。
launcher=(
	'web/src/launcher/*'
	web/launcher.html
	web/tray.html
	'web/src/tray/*'
	web/src/lib/float-surface.ts
	web/public/webview-check.js
	web/public/theme-init.js
	web/scripts/boot-start.js
	web/src/lib/boot-splash.ts
	web/src/lib/host.ts
	web/src/lib/host-chrome.ts
	web/src/lib/window-chrome.ts
	web/src/lib/device-corners.ts
	web/src/lib/pair-qr.ts
	web/vite.config.ts
	web/vite.csp.ts
	web/vite.phosphor.ts
	web/vite.target.ts
	web/vite.text-scale.ts
	web/tsconfig.json
	web/package.json
	web/bun.lock
)
# web/src-tauri/ 下只属于某一端的文件；其余（Rust 源码、oryn-mobile 插件的 Rust 部分、通用配置与图标等）算全部客户端
android_only=(
	'web/src-tauri/gen/android/*'
	'web/src-tauri/plugins/oryn-mobile/android/*'
	'web/src-tauri/ci/android-*'
)
ios_only=(
	'web/src-tauri/ios/*'
	web/src-tauri/Info.ios.plist
	'web/src-tauri/plugins/oryn-mobile/ios/*'
	'web/src-tauri/ci/ios-*'
	web/src-tauri/ci/require-ios-sdk.sh
)
# 模拟器附加项：窗口/网页容器、共享插件入口或测试基础设施变动时两项都跑。
ios_common=(
	web/src-tauri/src/{lib,webview,mobile,mobile_logic}.rs
	web/src-tauri/plugins/oryn-mobile/ios/Sources/OrynMobilePlugin.swift
	'web/src-tauri/ios/*' web/src-tauri/Info.ios.plist
	'web/src-tauri/tauri*.conf.json' web/src-tauri/Cargo.{toml,lock}
	web/src-tauri/ci/ios-sim.sh web/src-tauri/ci/ios-e2e-preview.mjs
)
ios_duo=(
	'web/src-tauri/plugins/oryn-mobile/ios/Sources/Rail*.swift'
	'web/src-tauri/plugins/oryn-mobile/ios/Sources/Header*.swift'
	web/src-tauri/plugins/oryn-mobile/ios/Sources/{SinkFollow,ScreenTurn,CornerProbe}.swift
	'web/src-tauri/ci/ios-duo*'
)
ios_download=(
	web/src-tauri/src/download.rs
	web/src-tauri/plugins/oryn-mobile/ios/Sources/ShareSheet.swift
	web/src-tauri/ci/ios-e2e-check.sh web/src-tauri/ci/ios-e2e/Tests/{DownloadE2ETests,E2ESupport}.swift
)
# *_mac.rs / *_win.rs 由 lib.rs 以 cfg(target_os = "macos" / "windows") 引入，不进 iOS / Android
desktop_only=(
	'web/src-tauri/src/*_mac.rs'
	'web/src-tauri/src/*_win.rs'
	web/src-tauri/tauri.linux.conf.json
	web/src-tauri/tauri.macos.conf.json
	web/src-tauri/tauri.windows.conf.json
	web/src-tauri/Info.macos.plist
	web/src-tauri/src/localagent.rs
	web/src-tauri/src/quick.rs
	web/src-tauri/src/floating.rs
	web/src-tauri/src/traypanel.rs
	web/src-tauri/capabilities/tray-panel.json
	'web/src-tauri/linux/*'
	'web/src-tauri/windows/*'
	web/src-tauri/capabilities/launcher-desktop.json
	web/src-tauri/ci/macos-appicon.sh
)
# 只为 Android 分享进来冒烟构建 foss：落点选择、预填和模拟数据。
android_web=(
	'web/src/components/intake/*'
	web/src/lib/intake.ts
	web/src/state/share-intake.ts
	web/src/api/intake-queries.ts
	'web/src/mock/*'
)

# matches <文件> <模式…>：bash 模式匹配，`*` 可跨 `/`
matches() {
	local f=$1 p
	shift
	for p in "$@"; do
		# shellcheck disable=SC2053 # 右侧有意不加引号，按模式匹配
		[[ $f == $p ]] && return 0
	done
	return 1
}

go=false web=false native=false android=false ios=false desktop=false mweb=false
duo=false download=false
for f in "${files[@]}"; do
	[[ -n $f ]] || continue
	if matches "$f" "${self[@]}"; then
		full=true
		reason="改了 $f"
	fi
	if ! matches "$f" "${go_skip[@]}" || matches "$f" "${go_web[@]}"; then go=true; fi
	if matches "$f" "${web_paths[@]}" && { ! matches "$f" "${web_skip[@]}" || matches "$f" "${web_tauri[@]}"; }; then web=true; fi
	if matches "$f" "${android_only[@]}"; then
		android=true
	elif matches "$f" "${ios_only[@]}"; then
		ios=true
	elif matches "$f" "${desktop_only[@]}"; then
		desktop=true
	elif matches "$f" 'web/src-tauri/*' "${launcher[@]}"; then
		native=true
	fi
	if matches "$f" "${android_web[@]}"; then mweb=true; fi
	if matches "$f" "${ios_common[@]}"; then
		duo=true download=true
	elif matches "$f" "${ios_duo[@]}"; then
		duo=true
	elif matches "$f" "${ios_download[@]}"; then
		download=true
	fi
done

if [[ $full == true ]]; then
	go=true web=true native=true duo=true download=true
fi
if [[ -z $reason ]]; then reason="PR 改动 ${#files[@]} 个文件"; fi

either() { if [[ $1 == true || $2 == true ]]; then echo true; else echo false; fi; }

declare -A res
case $wf in
	ci)
		res[go]=$go
		res[web]=$web
		# 真浏览器探针用 Go 起帧服务、打开 make web 构建的查看器：两边任一改了都要跑
		res[probe]=$(either "$go" "$web")
		res[desktop]=$(either "$native" "$desktop")
		;;
	mobile)
		if [[ $native == true || $android == true ]]; then
			res[android_dists]='["foss","gms"]'
		elif [[ $mweb == true ]]; then
			# 冒烟只装 foss 包
			res[android_dists]='["foss"]'
		else
			res[android_dists]='[]'
		fi
		res[ios]=$(either "$native" "$ios")
		res[duo]=$duo
		res[download]=$download
		;;
	desktop)
		res[build]=$(either "$native" "$desktop")
		;;
esac

{
	echo "### 检查范围（${wf}）"
	echo "依据：${reason}"
	echo
	for k in $(printf '%s\n' "${!res[@]}" | sort); do echo "- \`$k\`：${res[$k]}"; done
} >> "$summary"
for k in "${!res[@]}"; do echo "$k=${res[$k]}"; done >> "$out"
