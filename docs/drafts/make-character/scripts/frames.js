// 把一个角色的动作按时间切成一格一格：bun scripts/frames.js 角色.json 输出.png [动作,动作…] [每行几格] [light|dark]
import { LABEL, still } from "./engine.js";
import { png } from "./sheet.js";

const [src, out, list, per = "8", theme = "light"] = process.argv.slice(2);
if (!src || !out) { console.log("用法：bun scripts/frames.js 角色.json 输出.png [动作,动作…] [每行几格] [light|dark]"); process.exit(2); }
const pack = await Bun.file(src).json(), acts = list ? list.split(",") : Object.keys(LABEL), n = Number(per), W = 220, H = Math.round(W * 246 / 340), bg = theme === "dark" ? "#1a242c" : "#eaf5f8", ink = theme === "dark" ? "#cde" : "#234";
const inner = (s) => s.replace(/^<svg[^>]*>/, "").replace(/<\/svg>$/, "");
let b = "";
acts.forEach((a, r) => {
	const y = r * (H + 26) + 8;
	b += `<text x="8" y="${y + 13}" font-size="13" font-family="Noto Sans CJK SC" fill="${ink}">${LABEL[a] ?? a}</text>`;
	for (let i = 0; i < n; i++) b += `<svg x="${i * W}" y="${y + 18}" width="${W}" height="${H}" viewBox="0 -30 340 246">${inner(still(pack, a, { t: i * 420, theme }))}</svg>`;
});
await png(`<svg xmlns="http://www.w3.org/2000/svg" width="${n * W}" height="${acts.length * (H + 26) + 8}"><rect width="100%" height="100%" fill="${bg}"/>${b}</svg>`, out, 1);
