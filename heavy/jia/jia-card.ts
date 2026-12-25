// 助手的确认卡：中英文 × 桌面与触屏都看，中文触屏上点「否」，第二张在英文桌面上点「是」。
import { appendFileSync, readFileSync } from "node:fs";
import { chromium } from "playwright-core";
import en from "../src/i18n/locales/en.json";
import zh from "../src/i18n/locales/zh-CN.json";
import { DESKTOP, Device, PHONE } from "./web-csp/device.ts";

const [manifest, out] = process.argv.slice(2) as [string, string];
const m = JSON.parse(readFileSync(manifest, "utf8"));
const browser = await chromium.launch();
let bad = 0;
const look = async (label: string, lang: "zh-CN" | "en", options: typeof PHONE) => {
	const d = await Device.open(browser, m, options);
	const p = d.page;
	p.setDefaultTimeout(30_000);
	await d.api("PUT", "/api/v1/settings/language", { language: lang });
	// biome-ignore lint/suspicious/noExplicitAny: 复测脚本
	const L: any = lang === "en" ? en : zh;
	await d.goto(`/assistant/${m.conv}`);
	const yes = p.getByRole("button", { name: L.common.yes, exact: true }).last();
	const no = p.getByRole("button", { name: L.common.no, exact: true }).last();
	await yes.waitFor();
	await p.waitForTimeout(800);
	for (const x of await p.locator("details:not([open]) > summary, button[aria-expanded=false]").all()) if (await x.isVisible()) await x.click({ timeout: 2000 }).catch(() => {});
	await p.waitForTimeout(400);
	const text = (await p.locator("body").innerText()).replace(/\s+/g, " ");
	const why: string[] = [];
	const note = L.assistant.card.value.note.deleteOwnerMemoryExclusion.replace(/\s+/g, " ");
	if (!text.includes(note)) why.push("没有写后果");
	if (!text.includes(m.title)) why.push("没有写是哪条线程");
	if (!/forgotten=true/.test(text.replace(note, ""))) why.push("除了说明文字，没有写这次取消的是哪一种");
	for (const b of [yes, no]) {
		await b.scrollIntoViewIfNeeded();
		const r = await b.boundingBox(), v = p.viewportSize()!;
		if (!r || r.x < 0 || r.x + r.width > v.width + 1 || r.y + r.height > v.height + 1) why.push("按钮不在视口里");
	}
	await p.screenshot({ path: `${out}/${label}.png` });
	appendFileSync(`${out}/cards.txt`, `【${label}】${text}\n\n`);
	if (why.length) bad++;
	console.log(why.length ? "缺陷：" : "通过", `确认卡 ${label}`, why.join("；"));
	return { d, yes, no };
};
for (const [label, lang, o] of [["中文桌面", "zh-CN", DESKTOP], ["英文触屏", "en", PHONE]] as const) await (await look(label, lang, o)).d.context.close();
const a = await look("中文触屏", "zh-CN", PHONE);
await a.no.tap();
await a.no.waitFor({ state: "detached" });
await fetch(`${m.done}/no`);
await a.d.context.close();
await fetch(`${m.done}/ready`).catch(() => {});
const b = await look("英文桌面，第二张", "en", DESKTOP);
await b.yes.click();
await b.yes.waitFor({ state: "detached" });
await fetch(`${m.done}/yes`);
await browser.close();
process.exit(bad ? 1 : 0);
