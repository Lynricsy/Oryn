/**
 * 给自带角色拍静态小头像（128×128 WebP），放进 `internal/identity/characters/`：推送通知、iOS 原生页头这些画不了矢量的
 * 地方用它。角色的长相改了、或加了角色之后运行：`bun scripts/character-stills.ts`（要本机有 Chromium）。
 */
import { mkdir } from "node:fs/promises";
import { chromium } from "playwright-core";
import { avatarSvg } from "../src/components/character/avatar";
import { BUILTIN_IDS, characterOf } from "../src/components/character/builtin";

const SIZE = 128;
/** 浅色主题的 `--accent-soft`：通知里没有主题，底色画死。 */
const BACKGROUND = "#e0eded";
const OUT = `${import.meta.dir}/../../internal/identity/characters`;

const css = await Bun.file(
	`${import.meta.dir}/../src/components/character/character.css`,
).text();
await mkdir(OUT, { recursive: true });
const browser = await chromium.launch({
	executablePath: Bun.which("chromium") ?? undefined,
});
const page = await browser.newPage({ viewport: { width: SIZE, height: SIZE } });
for (const id of BUILTIN_IDS) {
	const pack = characterOf(id);
	if (!pack) continue;
	// 通知里实际只显示二三十像素，按小尺寸的画法画（带细边）
	await page.setContent(
		`<style>${css}body{margin:0;width:${SIZE}px;height:${SIZE}px;background:${BACKGROUND}}</style>${avatarSvg(pack, 40, "idle", "a")}`,
	);
	const webp = await page.evaluate(
		async (png) => {
			const img = new Image();
			img.src = png;
			await img.decode();
			const canvas = document.createElement("canvas");
			canvas.width = canvas.height = img.width;
			canvas.getContext("2d")?.drawImage(img, 0, 0);
			return canvas.toDataURL("image/webp", 0.9).split(",")[1] ?? "";
		},
		`data:image/png;base64,${(await page.screenshot()).toString("base64")}`,
	);
	await Bun.write(`${OUT}/${id}.webp`, Buffer.from(webp, "base64"));
}
await browser.close();
