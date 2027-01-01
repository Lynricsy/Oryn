#!/usr/bin/env bash
# 只看作业实际消费的输出，不依赖当前分支和 Actions 环境。
set -euf -o pipefail
cd "$(dirname "$0")"
unset GITHUB_OUTPUT GITHUB_STEP_SUMMARY
scope() {
	local wf=$1 expected=$2 got line
	shift 2
	got=$(bash ci-scope.sh "$wf" "$@")
	for line in $expected; do
		if ! grep -Fxq -- "$line" <<<"$got"; then
			printf '%s %s：应有 %s，实际为\n%s\n' "$wf" "$*" "$line" "$got" >&2
			exit 1
		fi
	done
}

none='android_dists=[] ios=false'
android='android_dists=["foss","gms"]'
ios='ios=true'
scope mobile "$none" -- web/src/pages/ThreadPage.tsx web/src/index.css web/src/lib/native-header.ts
scope mobile 'android_dists=["foss"] ios=false' -- web/src/state/share-intake.ts
scope mobile "$android ios=false" -- web/src-tauri/gen/android/app/build.gradle.kts
sources=web/src-tauri/plugins/oryn-mobile/ios/Sources
scope mobile "android_dists=[] $ios duo=true download=false" -- "$sources/RailOverlay.swift"
scope mobile "$ios duo=false download=true" -- web/src-tauri/src/download.rs
scope mobile "$ios duo=false download=false" -- "$sources/PushRegistrar.swift"
scope mobile "$ios duo=true download=true" -- "$sources/SinkFollow.swift" "$sources/ShareSheet.swift"
scope mobile "$ios duo=true download=true" -- web/src-tauri/src/webview.rs
for f in web/src/launcher/main.tsx web/src/lib/host.ts web/package.json web/bun.lock web/vite.config.ts web/vite.target.ts web/src-tauri/tauri.conf.json web/src-tauri/Cargo.lock .github/workflows/mobile.yml; do
	scope mobile "$android $ios" -- "$f"
done
scope ci 'go=true web=false probe=true' -- internal/api/server.go
scope ci 'go=false web=true probe=true' -- web/src/index.css
scope ci 'go=true web=true probe=true' -- internal/api/server.go web/src/index.css
scope ci 'go=false web=false probe=false' -- docs/mobile.md
GITHUB_EVENT_NAME=push scope ci 'go=true web=true probe=true desktop=true'
GITHUB_EVENT_NAME=push scope mobile "$android $ios duo=true download=true"
GITHUB_EVENT_NAME=workflow_dispatch scope mobile "$android $ios duo=true download=true"
