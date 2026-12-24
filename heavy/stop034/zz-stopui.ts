import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { chromium, type Page } from "playwright-core";
const [base = "", act = "stop", dev = "desktop", out = "/tmp"] = process.argv.slice(2);
const say = (...a: unknown[]) => console.log("P", act, dev, ...a);
const touch = dev === "touch";
const b = await chromium.launch({ args: ["--no-sandbox"] });
const REVIEW = "REVIEW: 独立复审 Oryn 发版前改动";
const phase = async (name: string, f: (p: Page, m: Record<string, string>) => Promise<void>) => {
	const file = `${base}.${name}`;
	for (let i = 0; !existsSync(file); i++) { if (i > 6000) return; await Bun.sleep(100); }
	await Bun.sleep(200);
	const m = JSON.parse(readFileSync(file, "utf8"));
	const c = await b.newContext({ locale: "zh-CN", viewport: touch ? { width: 390, height: 844 } : { width: 1400, height: 900 }, hasTouch: touch, isMobile: touch });
	await c.addCookies([{ name: "__Host-oryn_session", value: m.session, url: m.url.replace("http:", "https:"), secure: true, httpOnly: true, sameSite: "Lax" }]);
	const p = await c.newPage();
	const wrote: string[] = [];
	p.on("request", (r) => { if (r.method() !== "GET") wrote.push(`${r.method()} ${new URL(r.url()).pathname} ${r.postData() ?? ""}`); });
	try { await f(p, m); } catch (e) { say(name, "脚本出错", String(e).slice(0, 500)); await p.screenshot({ path: `${out}/${act}-${dev}-${name}-error.png` }).catch(() => {}); }
	say(name, "页面发出的写请求", JSON.stringify(wrote));
	await c.close(); writeFileSync(`${file}.done`, "");
};
const row = (p: Page) => p.locator("li").filter({ hasText: REVIEW });
const show = async (p: Page, n: string) => {
	const r = row(p).first();
	await r.scrollIntoViewIfNeeded();
	const btns = await r.locator("button,a").evaluateAll((e) => e.map((x) => x.getAttribute("aria-label") || x.getAttribute("title") || ""));
	const dot = await r.locator("[aria-label]").evaluateAll((e) => e.map((x) => x.getAttribute("aria-label")));
	say(n, "行数", await row(p).count(), "| 文字", JSON.stringify(await r.innerText()), "| 按钮", JSON.stringify(btns), "| 标签", JSON.stringify(dot));
	await p.screenshot({ path: `${out}/${act}-${dev}-${n}.png` });
};
const enter = async (p: Page, m: Record<string, string>) => {
	await p.goto(`${m.url}/`);
	await p.waitForTimeout(3000);
	await p.screenshot({ path: `${out}/${act}-${dev}-0-首页.png` });
	const names = await p.locator("button,a").evaluateAll((e) => e.filter((x) => (x as HTMLElement).offsetParent).map((x) => x.getAttribute("aria-label") || (x as HTMLElement).innerText.trim()).filter(Boolean).slice(0, 40));
	say("首页可点的", JSON.stringify(names));
	const more = p.getByRole("button", { name: "更多", exact: true }).or(p.getByRole("tab", { name: "更多", exact: true })).or(p.getByRole("link", { name: "更多", exact: true })).first();
	try {
		await more.click({ timeout: 8000 });
		await p.waitForTimeout(800);
		await p.screenshot({ path: `${out}/${act}-${dev}-1-更多.png` });
		await p.getByText("Provider 总览", { exact: true }).first().click({ timeout: 8000 });
		await p.waitForURL(/\/providers/, { timeout: 8000 });
		say("从「更多」进入", p.url());
	} catch (e) { say("没能从「更多」进入，改用地址", String(e).slice(0, 200)); await p.goto(`${m.url}/providers`); }
	await row(p).first().waitFor({ timeout: 20_000 });
};
await phase("act", async (p, m) => {
	await enter(p, m);
	say("小节标题", JSON.stringify((await p.locator("body").innerText()).match(/Orb 明细[^\n]*/g)));
	await show(p, "2-停机前");
	if (act !== "stop") return;
	const btn = row(p).first().getByRole("button", { name: "停机", exact: true });
	const box = await btn.boundingBox();
	say("停机按钮大小", JSON.stringify(box));
	const t0 = Date.now();
	if (touch) await btn.tap(); else await btn.click();
	await p.waitForTimeout(700);
	say("点停机后的对话框数", await p.locator("[role=dialog],[role=alertdialog]").count());
	await show(p, "3-刚点停机");
	await p.waitForFunction((t) => [...document.querySelectorAll("li")].some((x) => x.textContent?.includes(t) && x.querySelector('[aria-label="唤醒"]')), REVIEW, { timeout: 90_000 });
	say("停好用了", Date.now() - t0, "毫秒");
	await show(p, "4-已停机");
});
await phase("list", async (p, m) => { await p.goto(`${m.url}/providers`); await row(p).first().waitFor({ timeout: 20_000 }); await show(p, "5-再打开"); });
if (act === "stop") await phase("thread", async (p, m) => { await p.goto(`${m.url}/t/${m.thread}`); await p.waitForTimeout(8000); say("线程页文字", JSON.stringify((await p.locator("body").innerText()).slice(0, 700))); await p.screenshot({ path: `${out}/${act}-${dev}-6-误开线程页.png` }); });
await b.close();
