#!/usr/bin/env bash
# 按正式发布的参数编一个 Go 程序。make build、发布流程、orb 镜像与端到端用例都用它，参数只写在这里。
# 用法：[GOOS=… GOARCH=…] scripts/go-build.sh <版本> <输出文件> <包>
#
# nodynamic：gen2brain/webp 缺省用 purego 加载系统的 libwebp。带上 purego，CGO_ENABLED=0 也会编成动态链接，
# 而且 Go 运行时把它当成开了 cgo，不准在全部线程上降权：协调宿主一启动就崩溃，助手、Bot、Space 都用不了。
# Linux 产物因此必须是静态链接，不是就失败。
set -euo pipefail

version=$1 out=$2 pkg=$3
go=${GO:-go}

# -race=false：测试时从 GOFLAGS 带进来的 -race 要用 cgo，和 CGO_ENABLED=0 冲突
CGO_ENABLED=0 "$go" build -trimpath -race=false -tags nodynamic \
	-ldflags "-s -w -X github.com/Lynricsy/Oryn/internal/version.Version=${version}" -o "$out" "$pkg"

# 只在 Linux 上查：macOS 没有 readelf
if [[ "$("$go" env GOOS)" == linux && "$(uname -s)" == Linux ]]; then
	headers="$(LC_ALL=C readelf --program-headers --wide "$out")"
	if grep -q INTERP <<<"$headers"; then
		echo "$pkg 编成了动态链接，协调宿主会启动不了：多半是新依赖带进了 purego 或 cgo，用 go list -deps $pkg 查" >&2
		exit 1
	fi
fi
