#!/usr/bin/env bash
# 一次性：各对话页的原生页头截图，同一会话里来回切换（不合入 main）
# shellcheck disable=SC2016,SC2329 source-path=SCRIPTDIR
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd); web=$(cd "$here/../.." && pwd); dist=$(cd "$2" && pwd)
port=47614; origin="http://localhost:$port"
# shellcheck source=ios-sim.sh
source "$here/ios-sim.sh"
sim_setup "$1" "$3" "列表页页头截图"
out=$(cd "$out" && pwd); server=""
trap 'if [[ -n $server ]]; then kill "$server" 2>/dev/null || true; fi; rm -rf "$work"' EXIT
site="$work/site"; cp -R "$dist" "$site"
cat >"$site/topbars.js" <<'JS'
(() => {
	if (window.top !== window) return;
	localStorage.setItem("oryn.debug", "1");
	localStorage.setItem("oryn.theme", JSON.stringify({ mode: "system" }));
	Object.defineProperty(Navigator.prototype, "languages", { configurable: true, get: () => ["zh-CN"] });
	Object.defineProperty(Navigator.prototype, "language", { configurable: true, get: () => "zh-CN" });
	let last = "", seq = 0;
	setInterval(async () => {
		const s = await fetch("/step.json?" + Date.now(), { cache: "no-store" }).then((r) => r.json()).catch(() => null);
		if (s && s.id !== last) {
			last = s.id;
			if (s.spawn) window.__orynMock?.runSubagents(s.spawn);
			if (s.menu) window.__TAURI__.core.invoke("host_header_menu", { menu: { open: s.menu === "close" ? null : "title" } }).catch(() => {});
			if (s.click) document.querySelectorAll(s.click).forEach((e) => { if (!e.closest("[inert]")) e.click(); });
			if (s.view) { document.querySelector("[data-testid=thread-view-menu]")?.click(); await new Promise((r) => setTimeout(r, 400)); document.querySelector(`[role^=menuitem][data-view="${s.view}"]`)?.click(); }
			if (s.path) { history.pushState({}, "", s.path); dispatchEvent(new PopStateEvent("popstate", { state: {} })); }
		}
		const slots = [...document.querySelectorAll("[data-native-slot]")].filter((e) => !e.closest("[inert]")).map((e) => ({
			slot: e.dataset.nativeSlot, top: e.getBoundingClientRect().top,
			opacity: Math.max(...[e, ...e.querySelectorAll("a,button")].map((x) => (x === e && !e.matches("a,button") && e.children.length === 1 ? 0 : +getComputedStyle(x).opacity * (x === e ? 1 : +getComputedStyle(e).opacity)))),
			label: e.getAttribute("aria-label") || e.textContent.slice(0, 40) }));
		navigator.sendBeacon("/__oryn_e2e_sink", JSON.stringify({ ts: Date.now(), nav: performance.timeOrigin, seq: ++seq, event: "topbar", info: { step: last, path: location.pathname, slots } }));
	}, 700);
})();
JS
perl -0pi -e 's#<head>#<head><script src="/topbars.js"></script>#' "$site/index.html"
wlog="$out/web.jsonl"
(cd "$web" && exec bun "$here/ios-e2e-preview.mjs" "$site" "$port" "$wlog") >"$out/preview.log" 2>&1 &
server=$!
for _ in $(seq 1 60); do curl -fsS -o /dev/null "$origin/" && break; sleep 0.5; done
sim_run 60 xcrun simctl status_bar "$udid" override --time 9:41 --batteryState discharging --batteryLevel 100
T=/t/T-0193a1b2-0000-7000-8000-00000000a001; S=/space/spc_01JD0000000000000000SPC001
fail=0
# step <名字> <步骤 json> [期望原生接管：1/0]
step() {
	local id="$scheme-$1" want=${3:-1} ok=0
	jq -nc --arg id "$id" "$2 + {id:\$id}" >"$work/step.tmp"; mv "$work/step.tmp" "$site/step.json"
	for _ in $(seq 1 60); do
		if grep -F '"event":"topbar"' "$wlog" | tail -1 | jq -e --arg id "$id" --argjson want "$want" '.info.step==$id and ($want==0 or (.info.slots|length)>0) and ($want==0 or (.info.slots|all(.opacity==0)))' >/dev/null 2>&1 &&
			grep -F '"event":"header.show"' "$log" | tail -1 | jq -e --argjson want "$want" '$want==0 or .alpha==1' >/dev/null 2>&1; then ok=1; break; fi
		sleep 1
	done
	sleep 3; shot_settled "$out/$id.png" || sim_shot "$out/$id.png" 30 || true
	grep -F '"event":"topbar"' "$wlog" | tail -1 | jq -c .info >"$out/$id.web.json" || true
	grep -F '"event":"header.set"' "$log" | tail -1 >"$out/$id.native.json" || true
	if ((ok)); then echo "- ✅ $id" >>"$summary"; else echo "- ❌ $id" | tee -a "$summary"; fail=1; fi
}
for scheme in light dark; do
	sim_run 60 xcrun simctl ui "$udid" appearance "$scheme"
	rm -f "$site/step.json"; app_stop || true; rm -f "$log"
	SIMCTL_CHILD_ORYN_DESKTOP_EVENT_LOG="$log" SIMCTL_CHILD_ORYN_E2E_URL="$origin$T" sim_run 300 xcrun simctl launch "$udid" "$bundle" >/dev/null
	step 01-home '{path:"/"}'
	step 02-thread '{path:"/t/T-0193a1b2-0000-7000-8000-00000000a001"}'
	step 03-inbox '{path:"/inbox"}'
	step 04-inbox-menu '{menu:"title"}' 0
	step 05-inbox-close '{menu:"close"}'
	step 06-projects '{path:"/projects"}'
	step 07-project '{path:"/projects/prj_01JCZ0000000000000000ORYN"}'
	step 08-project-menu '{menu:"title"}' 0
	step 09-project-close '{menu:"close"}'
	step 10-commits '{path:"/projects/prj_01JCZ0000000000000000ORYN/commits"}'
	step 11-project-new '{path:"/projects/new"}'
	step 12-stats '{path:"/stats/usage"}'
	step 13-providers '{path:"/providers"}'
	step 14-boxes '{path:"/boxes"}'
	step 15-box '{path:"/boxes/box_01JDBX00000000000WORKBENCH"}'
	step 16-artifacts '{path:"/artifacts"}'
	step 17-trash '{path:"/artifacts/trash"}'
	step 18-artifact '{path:"/artifacts/art_01JDNAWEB0000000000000000A"}'
	step 19-computer '{path:"/assistant/computer"}'
	step 20-settings '{path:"/settings"}'
	step 21-settings-look '{path:"/settings/appearance"}'
	step 22-automations '{path:"/settings/automations"}'
	step 23-thread2 '{path:"/t/T-0193a1b2-0000-7000-8000-00000000a001"}'
	step 24-p-info '{view:"info"}'
	step 25-p-changes '{view:"changes"}'
	step 26-p-files '{view:"files"}'
	step 27-p-terminal '{view:"terminal"}'
	step 28-p-artifacts '{view:"artifacts"}'
	step 29-p-portal '{view:"portal"}'
	step 30-p-desktop '{view:"desktop"}'
	step 31-p-back '{view:"agent"}'
	step 32-inbox-end '{path:"/inbox"}'
	cp "$log" "$out/events-$scheme.jsonl"
done
exit "$fail"
