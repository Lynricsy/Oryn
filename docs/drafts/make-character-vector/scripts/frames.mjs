// 用固定采样时刻重放矢量管理员的五个状态。只用于随附的可信样片。
import { readFile } from "node:fs/promises";
import { createRequire } from "node:module";

const web = createRequire(
	new URL("../../../../web/package.json", import.meta.url),
);
const { chromium } = web("playwright-core");
const [output = "frames.png", theme = "light"] = process.argv.slice(2);
if (!["light", "dark"].includes(theme))
	throw new Error("用法：node scripts/frames.mjs 输出.png [light|dark]");
const svg = await readFile(
	new URL("../vector/librarian.svg", import.meta.url),
	"utf8",
);
const player = await readFile(new URL("./player.js", import.meta.url), "utf8");
const browser = await chromium.launch({
	executablePath: process.env.CHROMIUM || "/usr/sbin/chromium",
});
try {
	const page = await browser.newPage({
		viewport: { width: 1440, height: 1200 },
	});
	await page.setContent(
		`<style>body{margin:0;display:grid;grid-template-columns:repeat(6,240px);background:${theme === "light" ? "#f6f6f7" : "#202631"}}</style>`,
	);
	await page.addScriptTag({
		content: `${player}\nglobalThis.Keeper = Keeper;`,
	});
	await page.evaluate((source) => {
		const modes = ["idle", "run", "wait", "err", "done"];
		const drawing = new DOMParser().parseFromString(
			source,
			"image/svg+xml",
		).documentElement;
		for (const [row, mode] of modes.entries()) {
			const times =
				row === 0
					? [0, 0.41, 0.52, 0.62, 1.76, 2.3]
					: [0.08, 0.25, 0.43, 0.62, 1, 1.65];
			for (const t of times) {
				// 每一格有自己的渐变 ID 作用域，不改原图。
				const scope = document.body
					.appendChild(document.createElement("div"))
					.attachShadow({ mode: "open" });
				const frame = scope.appendChild(document.importNode(drawing, true));
				frame.style.cssText = "display:block;width:240px;height:240px";
				new globalThis.Keeper(frame).draw(mode, modes[Math.max(0, row - 1)], t);
			}
		}
	}, svg);
	await page.screenshot({ path: output });
} finally {
	await browser.close();
}
