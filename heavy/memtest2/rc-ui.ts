// 页面复核：中英文 × 桌面与触屏，真实控制面。每格断言一项，截图与整页文字都留下。用法：bun scripts/rc-ui.ts <清单> <输出目录>
import { appendFileSync, readFileSync, writeFileSync } from "node:fs";
import { chromium } from "playwright-core";
import en from "../src/i18n/locales/en.json";
import zh from "../src/i18n/locales/zh-CN.json";
import { DESKTOP, Device, PHONE } from "./web-csp/device.ts";

const [manifest, out] = process.argv.slice(2) as [string, string];
const m = JSON.parse(readFileSync(manifest, "utf8"));
const browser = await chromium.launch();
let bad = 0;
const combos = [["中文桌面", "zh-CN", DESKTOP], ["中文触屏", "zh-CN", PHONE], ["英文桌面", "en", DESKTOP], ["英文触屏", "en", PHONE]] as const;
for (const [i, [label, lang, options]] of combos.entries()) {
	const d = await Device.open(browser, m, options);
	const p = d.page;
	p.setDefaultTimeout(15_000);
	await d.api("PUT", "/api/v1/settings/language", { language: lang }); // 界面语言是全局设置
	// biome-ignore lint/suspicious/noExplicitAny: 复核脚本
	const L: any = lang === "en" ? en : zh;
	const M = L.memoryPage;
	const press = (x: ReturnType<typeof p.locator>) => (options.hasTouch ? x.tap() : x.click());
	const cell = async (name: string, fn: () => Promise<unknown>) => {
		let r = "通过", why = "";
		try { await fn(); } catch (e) { r = "失败"; why = (e as Error).message.replace(/^.*cookie:.*$/gim, "").slice(0, 400); bad++; }
		await p.screenshot({ path: `${out}/${label}-${name}.png`, fullPage: true }).catch(() => {});
		writeFileSync(`${out}/${label}-${name}.txt`, await p.locator("body").innerText().catch(() => ""));
		appendFileSync(`${out}/ui.jsonl`, `${JSON.stringify({ 格子: `${label} ${name}`, 结果: r, 说明: why })}\n`);
		console.log(r, label, name, why);
	};
	const see = (s: string) => p.getByText(s, { exact: false }).first().waitFor();
	const fits = async () => {
		const w = await p.evaluate(() => [document.documentElement.scrollWidth, innerWidth]);
		if (w[0]! > w[1]! + 1) throw new Error(`横向溢出 ${w}`);
	};
	const row = (id: string) => p.locator(`[data-document="${id}"]`);
	await cell("暂停说明", async () => {
		await d.goto("/settings/agent-memory");
		for (const k of ["title", "body", "agents", "switch", "browse"]) await see(M.paused[k]);
		const body = await p.locator("main").first().innerText();
		if (/memoryPage\.|agentPages\./.test(body)) throw new Error("有没翻译的键");
		await fits();
	});
	await cell("英文界面没有中文", async () => {
		if (lang !== "en") return;
		await see(M.paused.title);
		const left = (await p.locator("body").innerText()).split("\n").filter((x) => /[\u4e00-\u9fff]/.test(x) && !x.startsWith("Memory output language:"));
		if (left.length) throw new Error(`仍有中文：${[...new Set(left)].slice(0, 8).join(" ｜ ")}`);
	});
	await cell("开关打不开", async () => {
		const sw = p.getByRole("switch").first();
		await sw.waitFor();
		if (await sw.isEnabled()) throw new Error("启用记忆的开关还能点");
		if ((await sw.getAttribute("aria-checked")) !== "true") throw new Error("没有按主人存的值显示");
	});
	await cell("忘掉线程", async () => {
		await press(row(`doc-a${i}`).getByRole("button", { name: M.browse.forget }));
		await press(row(`doc-a${i}`).getByRole("button", { name: M.browse.forgetConfirm }));
		await see(M.paused.forgotten.replace("{{n}}", "2"));
		await row(`doc-b${i}`).waitFor({ state: "detached" });
	});
	await cell("删单条", async () => {
		await press(row(`doc-one${i}`).getByRole("button", { name: L.common.delete }));
		await press(row(`doc-one${i}`).getByRole("button", { name: M.browse.deleteConfirm }));
		await row(`doc-one${i}`).waitFor({ state: "detached" });
		await see(M.paused.browse);
	});
	await cell("新增全局记忆", async () => {
		await press(p.getByRole("button", { name: M.global.add, exact: true }).first());
		await p.getByLabel(M.global.newLabel).fill("RCNEW 不能丢");
		await press(p.getByRole("button", { name: L.common.create, exact: true }).last());
		await see(lang === "en" ? "Nothing was saved or deleted." : "这次没有保存，也没有删除");
		if ((await p.getByLabel(M.global.newLabel).inputValue()) !== "RCNEW 不能丢") throw new Error("输入的字没了");
		await press(p.getByRole("button", { name: L.common.cancel, exact: true }).last());
	});
	await cell("批准候选", async () => {
		await press(p.getByRole("button", { name: M.candidates.approve, exact: true }).first());
		await see(lang === "en" ? "Nothing was saved or deleted." : "这次没有保存，也没有删除");
		for (let k = 0; k < 4; k++) await see(`RCCAND${k}`);
	});
	await cell("删全局记忆", async () => {
		await see(M.paused.noContent);
		await press(row(`glob${i}`).getByRole("button", { name: L.common.delete }));
		await press(row(`glob${i}`).getByRole("button", { name: M.browse.deleteConfirm }));
		await row(`glob${i}`).waitFor({ state: "detached" });
	});
	await cell("删除项目的提示", async () => {
		await d.goto(`/projects/${m.project}/settings/overview`);
		await see(L.projectSettings.deleteHint);
		await fits();
	});
	await cell("待删除的说明", async () => {
		await d.goto("/settings/agent-memory");
		await see(M.paused.title);
		await p.getByText("doc-a", { exact: false }).first().waitFor();
		await see(M.status.pendingPausedHint);
		const text = await p.locator("body").innerText();
		for (const bad of [M.status.pendingHint, M.status.pendingDeletes]) if (text.includes(bad)) throw new Error(`登记下来的写成了「${bad}」`);
		await fits();
	});
	await cell("助手记忆的说明", async () => {
		await d.goto("/settings/assistant");
		await see(M.paused.owner);
		await fits();
	});
	await cell("没有重启提示", async () => {
		await d.goto("/settings/agent-memory");
		await see(M.paused.agents);
		await p.waitForTimeout(1500);
		const text = await p.locator("body").innerText();
		for (const x of [L.agentPages.apply.restartHint, L.agentPages.apply.restartTitle_one.replace("{{count}}", "1")]) if (text.includes(x)) throw new Error(`出现了「${x.slice(0, 20)}」`);
		const n = await p.getByRole("button", { name: L.agentPages.apply.restart, exact: true }).count();
		if (n) throw new Error(`有 ${n} 个「重启这些会话」按钮`);
	});
	await cell("没有页面异常", async () => { if (d.problems.length) throw new Error(d.problems.join("；")); });
	await d.context.close();
}
await browser.close();
await fetch(m.done).catch(() => {});
process.exit(bad ? 1 : 0);
