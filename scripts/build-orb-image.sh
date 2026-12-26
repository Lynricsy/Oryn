#!/usr/bin/env bash
# 构建 orb 镜像 oryn-orb:dev。
#
# 用法：scripts/build-orb-image.sh [x64|arm64]   （默认宿主架构）
# 环境变量：IMAGE（默认 oryn-orb:dev）、VERSION（默认 git describe）
#
# 前置：build/core/<arch>/omp 已就位（scripts/fetch-core.sh <arch>）。
# 构建上下文是 build/orb-context/<arch>/，只含三个二进制、冒烟脚本、桌面应用清单相关的三个文件
# （desktop-apps.json、desktop-icons.sh、libreoffice-oryn.xcd）、密钥环启动脚本、user 的 bashrc 与等宽字体的 fontconfig 配置，
# 以及设计画布引擎源 design-engine/（M29，不含 node_modules 与 dist），不发送仓库或 node_modules。
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$repo_root"

host_arch() {
	case "$(uname -m)" in
	x86_64 | amd64) echo x64 ;;
	aarch64 | arm64) echo arm64 ;;
	*) echo "不支持的宿主架构 $(uname -m)" >&2; exit 1 ;;
	esac
}

arch="${1:-$(host_arch)}"
case "$arch" in
x64) goarch=amd64 ;;
arm64) goarch=arm64 ;;
*) echo "用法：$0 [x64|arm64]" >&2; exit 2 ;;
esac

image="${IMAGE:-oryn-orb:dev}"
version="${VERSION:-$(git describe --tags --match 'v[0-9]*' --always --dirty 2>/dev/null || echo dev)}"
omp="build/core/${arch}/omp"
ctx="build/orb-context/${arch}"

if [[ ! -x "$omp" ]]; then
	echo "缺少 $omp，先运行 scripts/fetch-core.sh ${arch}" >&2
	exit 1
fi

rm -rf "$ctx"
mkdir -p "$ctx"
for b in orbd oryn; do
	CGO_ENABLED=0 GOOS=linux GOARCH="$goarch" go build -trimpath \
		-ldflags "-s -w -X github.com/Lynricsy/Oryn/internal/version.Version=${version}" \
		-o "${ctx}/${b}" "./cmd/${b}"
done
cp "$omp" "${ctx}/omp"

cp images/orb/smoke-test.sh images/orb/desktop-apps.json images/orb/desktop-icons.sh images/orb/libreoffice-oryn.xcd \
	images/orb/bashrc images/orb/oryn-monospace.conf images/orb/chromium-policy.json images/orb/keyring-daemon.sh "$ctx/"

# 设计画布引擎（M29）：版本取 internal/designengine 的 Version 常量，镜像里按同一算法复算核对
design_engine_version="$(sed -n 's/^const Version = "\([0-9a-f]\{12\}\)"$/\1/p' internal/designengine/designengine.go)"
if [[ ! "$design_engine_version" =~ ^[0-9a-f]{12}$ ]]; then
	echo "取不到 internal/designengine/designengine.go 的 const Version" >&2
	exit 1
fi
rsync -a --exclude node_modules --exclude dist internal/designengine/engine/ "$ctx/design-engine/"

# 有 GH_TOKEN（CI 的 github.token）时作为 BuildKit 密钥传给 Dockerfile 里的 GitHub API 调用，避开匿名限流；本机不设也能构建。
secret=()
if [[ -n "${GH_TOKEN:-}" ]]; then secret=(--secret id=gh_token,env=GH_TOKEN); fi
docker build \
	"${secret[@]}" \
	--pull --no-cache \
	--platform "linux/${goarch}" \
	--build-arg "TARGETARCH=${goarch}" \
	--build-arg "DESIGN_ENGINE_VERSION=${design_engine_version}" \
	--label "org.opencontainers.image.source=https://github.com/Lynricsy/Oryn" \
	--label "org.opencontainers.image.version=${version}" \
	-f images/orb/Dockerfile \
	-t "$image" \
	"$ctx"

# 在默认非 root 用户下验证工具、权限和 shell 契约；禁止网络，避免首用下载掩盖漏装。
docker run --rm --platform "linux/${goarch}" --network none --entrypoint bash "$image" /usr/local/lib/oryn/smoke-test.sh
# 这个镜像会公开发布：不得内置微软官方 VS Code（许可不允许再分发；官方版只在本机派生镜像里装，见 Dockerfile.vscode）
docker run --rm --platform "linux/${goarch}" --network none --entrypoint bash "$image" \
	-c 'test ! -e /opt/vscode && [[ "$(readlink -f "$(command -v code)")" == /opt/vscodium/* ]]'

docker image ls "$image"
