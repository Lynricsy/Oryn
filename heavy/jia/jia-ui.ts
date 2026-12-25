// 页面复测：中英文 × 桌面与 390×844 触屏。用法：bun scripts/jia-ui.ts <清单> <输出目录>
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
	const s = m.sets[i];
	p.setDefaultTimeout(20_000);
	await d.api("PUT", "/api/v1/settings/language", { language: lang });
	// biome-ignore lint/suspicious/noExplicitAny: 复测脚本
	const L: any = lang === "en" ? en : zh;
	const B = L.memoryPage.browse;
	const X = L.memoryPage.owner.exclusions;
	const press = (x: ReturnType<typeof p.locator>) => (options.hasTouch ? x.tap() : x.click());
	const cell = async (name: string, fn: () => Promise<unknown>) => {
		let r = "通过", why = "";
		try { await fn(); } catch (e) { r = "缺陷"; why = (e as Error).message.replace(/^.*cookie:.*$/gim, "").slice(0, 500); bad++; }
		await p.screenshot({ path: `${out}/${label}-${name}.png` }).catch(() => {});
		writeFileSync(`${out}/${label}-${name}.txt`, await p.locator("body").innerText().catch(() => ""));
		appendFileSync(`${out}/ui.jsonl`, `${JSON.stringify({ 格子: `${label} ${name}`, 结果: r, 说明: why })}\n`);
		console.log(r, label, name, why);
	};
	const fits = async () => {
		const w = await p.evaluate(() => [document.documentElement.scrollWidth, innerWidth]);
		if (w[0]! > w[1]! + 1) throw new Error(`横向溢出 ${w}`);
	};
	/** 弹窗的标题与正文一字不差，按钮都在视口里。 */
	const dialog = async (title: string, body: string) => {
		const ok = p.getByTestId("confirm-ok");
		await ok.waitFor();
		await p.waitForTimeout(400);
		const box = p.getByRole("dialog").last();
		const text = (await box.innerText()).replace(/\s+/g, " ");
		for (const x of [title, body]) if (!text.includes(x.replace(/\s+/g, " "))) throw new Error(`弹窗里没有「${x.slice(0, 30)}」，实际：${text.slice(0, 200)}`);
		for (const b of [ok, p.getByTestId("confirm-cancel")]) {
			await b.scrollIntoViewIfNeeded();
			const r = await b.boundingBox();
			const v = p.viewportSize()!;
			if (!r || r.y < 0 || r.y + r.height > v.height + 1 || r.x < 0 || r.x + r.width > v.width + 1) throw new Error(`按钮不在视口里 ${JSON.stringify(r)}`);
		}
		await p.screenshot({ path: `${out}/${label}-弹窗-${title.slice(0, 12).replace(/\W+/g, "_")}-${Date.now()}.png` });
		appendFileSync(`${out}/dialogs.txt`, `【${label}】${await box.innerText()}\n\n`);
		await fits();
	};
	const menu = async (id: string) => {
		await d.goto(`/t/${id}`);
		if (options.hasTouch) {
			await p.getByTestId("thread-title").tap();
			const box = p.getByTestId("title-menu");
			await box.waitFor();
			await p.waitForTimeout(400);
			await p.screenshot({ path: `${out}/${label}-标题菜单.png` });
			const text = await box.innerText();
			if (!text.includes(B.forget)) throw new Error(`手机标题菜单里没有「${B.forget}」：${text.replace(/\s+/g, " ").slice(0, 260)}`);
			await box.getByText(B.forget, { exact: true }).tap();
		} else {
			await press(p.getByRole("button", { name: L.thread.moreActions, exact: true }).first());
			await press(p.getByText(B.forget, { exact: true }).last());
		}
		await dialog(B.forgetTitle, B.forgetBody);
	};
	await cell("线程菜单忘掉，先取消", async () => {
		await menu(s.Menu);
		await press(p.getByTestId("confirm-cancel"));
		await p.getByTestId("confirm-ok").waitFor({ state: "detached" });
	});
	await cell("线程菜单忘掉，确认", async () => {
		await menu(s.Menu);
		await press(p.getByTestId("confirm-ok"));
		await p.getByText(B.forgotten.replace("{{n}}", "1"), { exact: false }).first().waitFor();
	});
	await cell("归档且没有记忆的线程也能忘掉", async () => {
		await menu(s.Empty);
		await press(p.getByTestId("confirm-ok"));
		await p.getByText(B.forgotten.replace("{{n}}", "0"), { exact: false }).first().waitFor();
	});
	await cell("记忆页忘掉", async () => {
		await d.goto("/settings/agent-memory");
		const row = p.locator("[data-document]").filter({ hasText: `JPAGE${i}X` }).first();
		await row.waitFor();
		await press(row.getByRole("button", { name: B.forget }));
		await press(row.getByRole("button", { name: B.forgetConfirm }));
		await p.locator("[data-document]").filter({ hasText: `JPAGE${i}X` }).first().waitFor({ state: "detached" });
		if (!(await p.locator("body").innerText()).includes(B.forgetNote)) throw new Error("没有说明忘掉的后果");
		await fits();
	});
	await cell("排除项两种分开列、只取消忘掉", async () => {
		await d.goto("/settings/assistant");
		const both = p.locator(`[data-exclusion="forgotten:${s.Both}"]`), own = p.locator(`[data-exclusion="thread:${s.Both}"]`);
		await both.waitFor();
		await own.waitFor();
		// 属性在名字上，整行是含「取消排除」按钮的最近一层
		const line = (x: typeof both) => x.locator(`xpath=ancestor::*[.//button][1]`);
		if (!(await line(both).innerText()).includes(X.kind.forgotten) || !(await line(own).innerText()).includes(X.kind.thread)) throw new Error("两种没有分开写明");
		await both.scrollIntoViewIfNeeded();
		await p.screenshot({ path: `${out}/${label}-排除项.png` });
		const text = await p.locator("body").innerText();
		if (!text.includes(X.hint)) throw new Error("没有说明");
		await press(line(both).getByRole("button").last());
		await dialog(X.restoreTitle, X.restoreBody);
		await press(p.getByTestId("confirm-ok"));
		await both.waitFor({ state: "detached" });
		await own.waitFor();
		await fits();
	});
	await cell("没有漏翻译", async () => {
		const text = await p.locator("body").innerText();
		if (/memoryPage\./.test(text)) throw new Error("有没翻译的键");
		if (lang === "en") for (const x of [B, X]) if (/[\u4e00-\u9fff]/.test(JSON.stringify(x))) throw new Error("英文文案里有中文");
	});
	await cell("没有页面异常", async () => { if (d.problems.length) throw new Error(d.problems.join("；")); });
	await d.context.close();
}
await browser.close();
await fetch(m.done).catch(() => {});
process.exit(bad ? 1 : 0);
