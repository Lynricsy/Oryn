#!/usr/bin/env bash
# x86Sim 上自测 iOS 包（M52 S0；只在开发机手动跑，不进 CI）。
#
# ZenithServerUS（Oryn 已登记的 SSH 主机）上的 `x86sim` 用户装有 x86Sim，在 Linux 上运行苹果的 iOS 模拟器运行时。
# 服务器上没有 Rust 的 aarch64-apple-ios-sim 目标与 XcodeGen，不在那里构建：沿用 CI 产物 ios-sim-build
# （mobile.yml 的 ios-build，模拟器包 Oryn.app + mock Web UI）。
#
# 用法：
#   web/src-tauri/ci/x86sim.sh install [<run-id>|<ios-sim-build.tgz>]   取产物（缺省 = main 上最近一次成功的 mobile 运行）并装到设备
#   web/src-tauri/ci/x86sim.sh launch                                   启动 Oryn 并打印无障碍快照
#   web/src-tauri/ci/x86sim.sh shot <out.png>                            截屏到本机
#   web/src-tauri/ci/x86sim.sh sim <x86sim 子命令…>                      透传，例如 `sim snapshot --compact`、`sim openurl oryn://…`
#
# 环境变量：X86SIM_HOST（缺省 ZenithServerUS）、X86SIM_DEVICE（缺省 device-a64-iphone18pm）。
set -euo pipefail

HOST="${X86SIM_HOST:-ZenithServerUS}"
DEVICE="${X86SIM_DEVICE:-device-a64-iphone18pm}"
BUNDLE="com.lynricsy.oryn"
REMOTE_DIR="/home/x86sim/oryn-build"
REPO="Lynricsy/Oryn"

# 在服务器上以 x86sim 用户执行一条 x86sim 命令（设备用 A64_DEVICE 选择）。
sim() {
	local cmd
	cmd="$(printf '%q ' "$@")"
	ssh "$HOST" "su - x86sim -c 'export XDG_RUNTIME_DIR=/run/user/1000 A64_DEVICE=$DEVICE; ~/bin/x86sim-app x86sim $cmd'"
}

# 设备开着、SpringBoard 有应答；没开就启动并等到主屏。
ensure_device() {
	if ! sim snapshot --compact >/dev/null 2>&1; then
		sim start "$DEVICE" --wait 240 || true
		sim wait home 180
	fi
}

fetch() {
	local src="${1:-}" tmp
	tmp="$(mktemp -d)"
	if [[ -f "$src" ]]; then
		cp "$src" "$tmp/ios-sim-build.tgz"
	else
		if [[ -z "$src" ]]; then
			src="$(gh run list -R "$REPO" --workflow mobile.yml --branch main --status success -L 1 --json databaseId -q '.[0].databaseId')"
		fi
		gh run download "$src" -R "$REPO" -n ios-sim-build -D "$tmp" >&2
	fi
	echo "$tmp/ios-sim-build.tgz"
}

install() {
	local tgz
	tgz="$(fetch "${1:-}")"
	ssh "$HOST" "rm -rf $REMOTE_DIR && mkdir -p $REMOTE_DIR"
	scp -q "$tgz" "$HOST:$REMOTE_DIR/ios-sim-build.tgz"
	ssh "$HOST" "cd $REMOTE_DIR && tar -xzf ios-sim-build.tgz && chown -R x86sim: $REMOTE_DIR"
	ensure_device
	sim uninstall "$BUNDLE" >/dev/null 2>&1 || true
	sim install "$REMOTE_DIR/Oryn.app"
	echo "已安装 $BUNDLE 到 $DEVICE"
}

launch() {
	ensure_device
	sim launch --terminate-running-process "$BUNDLE"
	sleep 8
	sim snapshot --compact
}

shot() {
	local out="${1:?缺少输出路径}" remote="/tmp/x86sim-shot-$$.png"
	sim screenshot "$remote"
	scp -q "$HOST:$remote" "$out"
	ssh "$HOST" "rm -f $remote"
	echo "$out"
}

case "${1:-}" in
install) install "${2:-}" ;;
launch) launch ;;
shot) shot "${2:-}" ;;
sim)
	shift
	sim "$@"
	;;
*)
	sed -n '2,15p' "$0"
	exit 2
	;;
esac
