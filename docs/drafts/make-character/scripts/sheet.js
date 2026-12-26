// 把一个角色画成一张总览：大图、五种状态、各动作、小头像（含 24 像素放大）。
import { still, avatar, LABEL } from "./engine.js";
const inner = (s) => s.replace(/^<svg[^>]*>/, "").replace(/<\/svg>$/, "");
const BG = { light: "#eaf5f8", dark: "#1a242c" }, TB = { light: "#cfd9e0", dark: "#35424d" };
export function cell(svg, x, y, w, h, theme, label, vb = "0 -30 340 246") {
	return `<g transform="translate(${x} ${y})"><rect width="${w}" height="${h}" rx="10" fill="${BG[theme]}"/><rect y="${h * (236 / 246)}" width="${w}" height="${h * 0.03}" fill="${TB[theme]}"/><svg width="${w}" height="${h}" viewBox="${vb}">${inner(svg)}</svg>${label ? `<text x="9" y="17" font-size="12" font-family="Noto Sans CJK SC,sans-serif" fill="${theme === "dark" ? "#cdd9e2" : "#51626c"}">${label}</text>` : ""}</g>`;
}
export function sheet(pack, { actions = ["idle", "run", "wait", "err", "done", "think", "read", "edit", "shell", "web", "call", "stretch", "sip", "yawn", "sleep", "poke"], cols = 4, theme, w = 260 } = {}) {
	const h = Math.round((w * 246) / 340), out = [];
	actions.forEach((a, i) => { const th = theme ?? "light"; out.push(cell(still(pack, a, { theme: th }), 8 + (i % cols) * (w + 8), 8 + Math.floor(i / cols) * (h + 8), w, h, th, LABEL[a])); });
	const H = 8 + Math.ceil(actions.length / cols) * (h + 8), W = 8 + cols * (w + 8);
	return { svg: `<svg xmlns="http://www.w3.org/2000/svg" width="${W}" height="${H}" viewBox="0 0 ${W} ${H}"><rect width="${W}" height="${H}" fill="#fff"/>${out.join("")}</svg>`, W, H };
}
export async function png(svg, out, zoom = 1) {
	const p = Bun.spawn(["rsvg-convert", "-z", String(zoom), "-o", out], { stdin: new Blob([svg]), stderr: "pipe" });
	if (await p.exited) throw new Error(await new Response(p.stderr).text());
}
if (import.meta.main) {
	const [src, out, key] = process.argv.slice(2);
	const m = src.endsWith(".js") ? (await import(src)).BUILTIN[key] : await Bun.file(src).json();
	await png(sheet(m).svg, out);
}
