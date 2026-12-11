#!/usr/bin/env bash
# 分享扩展（ShareExtension，M52）的版本号与发版签名（tauri ios init 之后、tauri ios build 之前跑；同 ci/ios-nse.sh，各用各的 Signing.xcconfig）。
# - 扩展的 CFBundleShortVersionString 设为 <版本>；CFBundleVersion 有构建号时为 <版本>.<构建号>，否则为 <版本>。
#   App Store 要求扩展与主包的两个版本号相同；扩展的 Info.plist 由 XcodeGen 在 init 时生成到 gen/apple/ShareExtension/Info.plist。
# - 设了 IOS_SHARE_MOBILE_PROVISION（com.lynricsy.oryn.share 的 App Store Connect 描述文件，base64）时另做三件事：
#   1. 解码描述文件，确认 application-identifier 是 <Team ID>.com.lynricsy.oryn.share、能力里有 App Group group.com.lynricsy.oryn
#      与钥匙串共享（否则签名导出时才失败，原因更难看懂），装到 ~/Library/MobileDevice/Provisioning Profiles/ 与
#      ~/Library/Developer/Xcode/UserData/Provisioning Profiles/；
#   2. 把 web/src-tauri/ios/ShareExtension/Signing.xcconfig 写成手动签名：身份 Apple Distribution、团队 XDPWT9ABRD、该描述文件的 UUID；
#   3. 在 gen/apple/ExportOptions.plist 的 provisioningProfiles 下加 com.lynricsy.oryn.share → UUID。
# 只在 macOS 上运行（security cms）。secret 只经环境变量进来，不打印、不落到工作目录以外的持久位置。
# 用法（在 web/ 下）：[IOS_SHARE_MOBILE_PROVISION=…] bash src-tauri/ci/ios-share.sh <版本> [构建号]
set -euo pipefail

if (($# < 1 || $# > 2)); then
  echo "用法：$0 <版本> [构建号]" >&2
  exit 2
fi
version=$1
build=${2:-}
here=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
apple_dir="$here/gen/apple"
plist="$apple_dir/ShareExtension/Info.plist"
xcconfig="$here/ios/ShareExtension/Signing.xcconfig"
export_options="$apple_dir/ExportOptions.plist"
share_id=com.lynricsy.oryn.share
group=group.com.lynricsy.oryn
team=XDPWT9ABRD

[[ -f "$plist" ]] || {
  echo "::error::没有 ${plist}：自定义 XcodeGen 模板（tauri.conf.json 的 bundle.iOS.template）没有生效，或还没 tauri ios init"
  exit 1
}

bundle_version=$version${build:+.$build}
python3 - "$plist" "$version" "$bundle_version" <<'PY'
import plistlib
import sys

path, short, full = sys.argv[1:4]
with open(path, "rb") as f:
    info = plistlib.load(f)
info["CFBundleShortVersionString"] = short
info["CFBundleVersion"] = full
with open(path, "wb") as f:
    plistlib.dump(info, f, fmt=plistlib.FMT_XML)
PY
echo "分享扩展版本：${version}（${bundle_version}）"

if [[ -z "${IOS_SHARE_MOBILE_PROVISION:-}" ]]; then
  echo "没有 IOS_SHARE_MOBILE_PROVISION：分享扩展沿用 Signing.xcconfig 的缺省（自动签名 / 不签名）"
  exit 0
fi

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
printf '%s' "$IOS_SHARE_MOBILE_PROVISION" | base64 --decode >"$work/share.mobileprovision"
security cms -D -i "$work/share.mobileprovision" >"$work/share.plist"
uuid=$(python3 - "$work/share.plist" "$team" "$share_id" "$group" <<'PY'
import plistlib
import sys

path, team, bundle_id, group = sys.argv[1:5]
with open(path, "rb") as f:
    profile = plistlib.load(f)
ent = profile.get("Entitlements", {})
app_id = ent.get("application-identifier", "")
if app_id != f"{team}.{bundle_id}":
    print(f"::error::IOS_SHARE_MOBILE_PROVISION 的 application-identifier 是「{app_id}」，应为 {team}.{bundle_id}", file=sys.stderr)
    sys.exit(1)
groups = ent.get("com.apple.security.application-groups") or []
if group not in groups:
    print(f"::error::IOS_SHARE_MOBILE_PROVISION 没有 App Group {group}（App ID 要勾选 App Groups 并选中它，再重新生成描述文件）：{groups}", file=sys.stderr)
    sys.exit(1)
keychain = ent.get("keychain-access-groups") or []
if not any(g in (f"{team}.*", f"{team}.com.lynricsy.oryn") for g in keychain):
    print(f"::error::IOS_SHARE_MOBILE_PROVISION 的 keychain-access-groups 不含 {team}.com.lynricsy.oryn：{keychain}", file=sys.stderr)
    sys.exit(1)
print(profile["UUID"])
PY
)

for dir in "$HOME/Library/MobileDevice/Provisioning Profiles" "$HOME/Library/Developer/Xcode/UserData/Provisioning Profiles"; do
  mkdir -p "$dir"
  cp "$work/share.mobileprovision" "$dir/$uuid.mobileprovision"
done

cat >"$xcconfig" <<EOF
// 由 ci/ios-share.sh 生成（发版构建的手动签名）；不要提交。
CODE_SIGN_STYLE = Manual
CODE_SIGN_IDENTITY = Apple Distribution
CODE_SIGN_IDENTITY[sdk=iphoneos*] = Apple Distribution
DEVELOPMENT_TEAM = $team
PROVISIONING_PROFILE_SPECIFIER = $uuid
PROVISIONING_PROFILE_SPECIFIER[sdk=iphoneos*] = $uuid
EOF

python3 - "$export_options" "$share_id" "$uuid" <<'PY'
import os
import plistlib
import sys

path, bundle_id, uuid = sys.argv[1:4]
options = {}
if os.path.exists(path):
    with open(path, "rb") as f:
        options = plistlib.load(f)
profiles = options.get("provisioningProfiles") or {}
profiles[bundle_id] = uuid
options["provisioningProfiles"] = profiles
with open(path, "wb") as f:
    plistlib.dump(options, f, fmt=plistlib.FMT_XML)
PY
echo "分享扩展签名：手动（Apple Distribution，描述文件 ${uuid}），已写入 Signing.xcconfig 与 ExportOptions.plist"
