const { chromium } = require(process.cwd() + "/web/node_modules/playwright-core");
const [mf, dev, tag] = process.argv.slice(2); const TOUCH = dev === "touch";
const until = async (w: string, f: () => Promise<boolean>, ms = 60000) => { const t = Date.now(); while (!(await f().catch(() => false))) { if (Date.now() - t > ms) throw new Error("等不到 " + w); await Bun.sleep(30); } };
await until("服务", () => Bun.file(mf).exists(), 90000);
const m = await Bun.file(mf).json();
const ctl = async (p: string) => (await fetch(m.ctl + p)).json();
const browser = await chromium.launch({ args: ["--no-sandbox"],  });
let n = 0;
// s：打字发送；i：带图；h：手机分享
for (const [how, mix, delay, up] of [["空闲", "s s s s s", 1200, 0], ["空闲", "s i s s", 1200, 1500], ["stop", "s s i s s", 0, 1500], ["stop", "i s s s", 0, 1500], ["freeze", "s h s i s", 0, 0], ["空闲", "s h s h s", 600, 0]] as const) {
	n++; const label = `${tag} ${dev} ${how} [${mix}] 推送延迟=${delay} 上传延迟=${up}`;
	const ctx = await browser.newContext({ locale: "zh-CN", ...(TOUCH ? { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true } : { viewport: { width: 1280, height: 800 } }) });
	await ctx.addCookies([{ name: "__Host-oryn_session", value: m.session, url: m.url.replace("http:", "https:"), secure: true, httpOnly: true, sameSite: "Lax" }]);
	const page = await ctx.newPage();
	let lag = 0; const frames: string[] = [];
	await page.routeWebSocket(/.*/, (ws: any) => {
		const srv = ws.connectToServer();
		ws.onMessage((d: any) => { try { const f = JSON.parse(String(d)); if (f.type === "cmd" && f.frame?.message) frames.push(f.frame.type); } catch {} srv.send(d); });
		srv.onMessage((d: any) => { if (lag) setTimeout(() => ws.send(d), lag); else ws.send(d); });
	});
	if (up) await page.route((u: URL) => u.pathname.includes("attachments"), async (r: any) => { if (r.request().method() !== "GET") await Bun.sleep(up); await r.continue(); });
	const shot = () => page.screenshot({ path: `${process.env.HEAVY_ROUND_DIR}/${tag}-${dev}-${n}.png` }).catch(() => {});
	try {
		const id = await ctl("/new");
		await page.goto(`${m.url}/t/${id}`); const box = () => page.locator("textarea").first(); await box().waitFor();
		await Bun.sleep(600);
		if (how !== "空闲") { await ctl("/park?mode=" + how); await Bun.sleep(800); }
		lag = delay;
		const want: string[] = []; const hold = `pg${dev}${n}`;
		for (const [i, k] of mix.split(" ").entries()) {
			const s = `PG-${i + 1}`; want.push(s); const text = i === 0 ? `RUN-${hold} ${s}` : s;
			if (k === "h") { await ctl("/share?m=" + s); continue; }
			await box().fill(text);
			if (k === "i") await page.locator('input[type="file"]').first().setInputFiles({ name: "a.png", mimeType: "image/png", buffer: await Bun.file("/tmp/hv/a.png").bytes().then((b) => Buffer.from(b)) });
			const b = page.getByRole("button", { name: /^(发送|引导)$/ }).first(); await b.waitFor(); await until("可点", () => b.isEnabled(), 15000);
			TOUCH ? await b.tap() : await b.click();
			await until("输入框清空", async () => (await box().inputValue()) === "", 20000);
		}
		await Bun.sleep(1500); await ctl("/open?m=" + hold); lag = 0;
		let st: any; await until("都有去向", async () => { st = await ctl("/state"); return st.ran.length + st.copies.length >= want.length; }, 40000).catch(() => {});
		await Bun.sleep(2500); st = await ctl("/state");
		// 从上往下滚一遍，收集用户气泡里的编号（长对话是虚拟列表）
		const scan = () => page.evaluate(() => { const comp = document.querySelector("textarea")!.getBoundingClientRect().y - 90; const out: [number, string][] = []; const w = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT); for (let x = w.nextNode(); x; x = w.nextNode()) { const h = /PG-\d/.exec(x.textContent ?? ""); const r = h && x.parentElement!.getBoundingClientRect(); if (h && r && r.y > 40 && r.y < comp && r.height && r.x > (innerWidth > 800 ? 305 : 0) && r.x < (innerWidth > 800 ? 843 : 9999)) out.push([r.y, h[0]]); } return out.sort((a, b) => a[0] - b[0]).map((v) => v[1]); });
		const seen: string[] = []; await page.mouse.move(TOUCH ? 195 : 570, 350);
		for (let k = 0; k < 14; k++) { await page.mouse.wheel(0, -500); await Bun.sleep(60); }
		for (let k = 0; k < 40; k++) { for (const v of await scan()) if (!seen.includes(v)) seen.push(v); await page.mouse.wheel(0, 150); await Bun.sleep(70); }
		const dup = (await scan()).length - new Set(await scan()).size;
		const ok = JSON.stringify(st.ran) === JSON.stringify(want) && !st.copies.length && (await box().inputValue()) === "" && JSON.stringify(seen) === JSON.stringify(want) && !dup;
		console.log(`${ok ? "OK" : "BAD"} ${label} 页面发=${frames.join(",")} 执行=${st.ran.join(",")} 还回=${st.copies.length} 页面自上而下=${seen.join(",")} 重复=${dup} 记录=${st.rows.join(",")}`);
		if (!ok || n === 3) await shot();
	} catch (e) { console.log(`ERR ${label} 页面发=${frames.join(",")} ${String(e).slice(0, 240)}`); await shot(); }
	await ctx.close();
}
await ctl("/done").catch(() => {}); await browser.close();
