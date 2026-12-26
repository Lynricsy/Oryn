// 在浏览器里看它动：bun scripts/preview.js 角色.json [端口]，加 --shot 目录 时用无头浏览器各截一张浅色、深色图后退出
import { mkdirSync } from "node:fs";
const args = process.argv.slice(2), at = args.indexOf("--shot"), dir = at >= 0 ? args.splice(at, 2)[1] : null, [src, port = "4790"] = args;
if (!src) { console.log("用法：bun scripts/preview.js 角色.json [端口] [--shot 目录]"); process.exit(2); }
const page = `<!doctype html><meta charset="utf-8"><title>角色预览</title><style>body{margin:0;font:14px system-ui;background:#fafdfe;color:#234}body[data-t=dark]{background:#11171c;color:#cde}main{width:680px;margin:0 auto;padding:16px}.s{position:relative;height:432px;border-bottom:8px solid #cfd9e0}[data-t=dark] .s{border-color:#35424d}.s>div{position:absolute;inset:0}nav{display:flex;flex-wrap:wrap;gap:6px;padding:14px 0}.a{display:flex;gap:14px;align-items:end}.a span{border-radius:50%;background:#e0eded;overflow:hidden}[data-t=dark] .a span{background:#27414a}</style><main><div class="s"><div id="h"></div></div><nav id="n"></nav><div class="a" id="a"></div></main><script type="module">
import { play, avatar, LABEL } from "/engine.js";
const pack = await (await fetch("/pack.json")).json(), q = new URLSearchParams(location.search), theme = q.get("theme") ?? "light"; document.body.dataset.t = theme;
const actor = play(h, pack, { theme }); if (q.get("act")) actor.set(q.get("act")); h.onclick = () => actor.poke();
const ONCE = ["done", "stretch", "sip", "yawn", "poke"];
for (const [k, t] of Object.entries(LABEL)) { const b = document.createElement("button"); b.textContent = t; b.onclick = () => (ONCE.includes(k) ? actor.once(k) : actor.set(k)); n.append(b); }
const b = document.createElement("button"); b.textContent = "换深浅"; b.onclick = () => { location.search = "?theme=" + (theme === "dark" ? "light" : "dark"); }; n.append(b);
a.innerHTML = [64, 36, 24].map((s) => "<span>" + avatar(pack, { theme, size: s }) + "</span>").join("");
</script>`;
const server = Bun.serve({ hostname: "127.0.0.1", port: Number(port), fetch(r) { const p = new URL(r.url).pathname; return p === "/engine.js" ? new Response(Bun.file(import.meta.dir + "/engine.js")) : p === "/pack.json" ? new Response(Bun.file(src)) : new Response(page, { headers: { "content-type": "text/html" } }); } });
if (!dir) console.log(server.url.href);
else {
	mkdirSync(dir, { recursive: true });
	for (const t of ["light", "dark"]) { const p = Bun.spawn(["chromium", "--headless=new", "--no-sandbox", "--hide-scrollbars", "--window-size=720,640", "--virtual-time-budget=2500", `--screenshot=${dir}/${t}.png`, `${server.url.href}?theme=${t}`], { stdout: "ignore", stderr: "ignore" }); await p.exited; console.log(`${dir}/${t}.png`); }
	server.stop(true);
}
