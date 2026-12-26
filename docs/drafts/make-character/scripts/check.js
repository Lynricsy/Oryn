// 角色包检查：先查安全与格式，再画出来查错位，最后拼一张总览图。
// 用法：bun check.js 角色.json [--draft 草稿.png] [--out 总览.png]
import { still, avatar, load, markup, LABEL, STATES, FALLBACK } from "./engine.js";
import { cell, png } from "./sheet.js";
import { spawnSync } from "bun";

export const LIMIT = { bytes: 48 << 10, nodes: 260, parts: 24, path: 6000 };
const NUM = /^-?\d*\.?\d+$/, COLOR = /^(none|#[0-9a-f]{3}|#[0-9a-f]{6}|\$[a-z][\w-]{0,23})$/i;
const TF = /^((translate|rotate|scale)\(\s*-?\d*\.?\d+(?:[\s,]+-?\d*\.?\d+){0,2}\s*\)\s*)+$/;
const ATTR = {
	d: /^[MmLlHhVvCcSsQqTtAaZz0-9eE\s,.+-]+$/, points: /^[0-9\s,.eE+-]+$/, transform: TF, fill: COLOR, stroke: COLOR,
	"stroke-linecap": /^(round|butt|square)$/, "stroke-linejoin": /^(round|miter|bevel)$/, "fill-rule": /^(evenodd|nonzero)$/, "stroke-dasharray": /^[0-9\s,.]+$/,
};
for (const k of ["cx", "cy", "r", "rx", "ry", "x", "y", "x1", "y1", "x2", "y2", "width", "height", "stroke-width", "opacity", "fill-opacity", "stroke-opacity"]) ATTR[k] = NUM;
const TAGS = new Set(["path", "ellipse", "circle", "rect", "g", "line", "polyline", "polygon"]);

/** 只放行认得的标签和属性；其余一律报错，不做“清洗后放行”。 */
export function vet(svg, where, err) {
	let left = svg, count = 0; const stack = [];
	while ((left = left.trimStart())) {
		const m = /^<(\/?)([a-zA-Z]+)((?:\s+[a-zA-Z-]+\s*=\s*"[^"<>&]*")*)\s*(\/?)>/.exec(left);
		if (!m) { err(`${where}：第 ${svg.length - left.length} 个字符起不是允许的图形标签：${JSON.stringify(left.slice(0, 50))}`); return count; }
		left = left.slice(m[0].length);
		const [, close, tag, rest, self] = m;
		if (!TAGS.has(tag)) { err(`${where}：不允许 <${tag}>，只能用 ${[...TAGS].join("、")}`); return count; }
		if (close) { if (stack.pop() !== tag) { err(`${where}：</${tag}> 没有对应的开头`); return count; } continue; }
		count++; if (!self) stack.push(tag);
		for (const a of rest.matchAll(/([a-zA-Z-]+)\s*=\s*"([^"]*)"/g)) {
			const rule = Object.hasOwn(ATTR, a[1]) ? ATTR[a[1]] : null;
			if (!rule) err(`${where}：不允许属性 ${a[1]}`);
			else if (!rule.test(a[2]) || a[2].length > LIMIT.path) err(`${where}：${a[1]}="${a[2].slice(0, 40)}" 写法不对${COLOR === rule ? "，颜色只能写 #rrggbb、$名字 或 none" : ""}`);
		}
	}
	if (stack.length) err(`${where}：<${stack.at(-1)}> 没有闭合`);
	return count;
}

const isPt = (v) => Array.isArray(v) && v.length === 2 && v.every((x) => Number.isFinite(x) && Math.abs(x) < 1000);
const HEX = /^#([0-9a-f]{3}|[0-9a-f]{6})$/i, ID = /^[a-z][\w-]{0,23}$/i;
const ON = ["back", "behind", "body", "head", "prop", "bust"], IDLE = ["sway", "twitch", "bob", "spin"];
const ACTIONS = [...STATES, ...Object.keys(FALLBACK)];

export function validate(pack, bytes = JSON.stringify(pack).length) {
	const E = [], err = (m) => E.length < 30 && E.push(m);
	if (bytes > LIMIT.bytes) err(`文件 ${Math.round(bytes / 1024)} KB，超过 ${LIMIT.bytes >> 10} KB`);
	if (!pack || typeof pack !== "object" || Array.isArray(pack)) return ["不是一个角色包对象"];
	const known = ["v", "name", "about", "colors", "parts", "face", "arms", "neck", "onePiece", "avatar", "moves", "without"];
	for (const k of Object.keys(pack)) if (!known.includes(k)) err(`不认识的字段 ${k}`);
	if (pack.v !== 1) err("v 必须是 1");
	if (typeof pack.name !== "string" || !pack.name.trim() || pack.name.length > 24) err("name 要 1 到 24 个字");
	if (pack.about !== undefined && (typeof pack.about !== "string" || pack.about.length > 600)) err("about 最多 600 字");
	const colors = pack.colors ?? {};
	for (const [k, v] of Object.entries(colors)) if (!ID.test(k) || !(Array.isArray(v) ? v.length === 2 && v.every((x) => HEX.test(x)) : HEX.test(v))) err(`colors.${k} 要写成 "#rrggbb" 或 ["浅色","深色"]`);
	const need = (v, where) => { for (const m of String(v).matchAll(/\$([a-z][\w-]*)/gi)) if (!Object.hasOwn(colors, m[1])) err(`${where} 用了没定义的颜色 $${m[1]}`); };
	const col = (v, where) => { if (v !== undefined) { if (!COLOR.test(v)) err(`${where} 不是颜色`); need(v, where); } };
	if (!Array.isArray(pack.parts) || !pack.parts.length) return [...E, "parts 是空的"];
	if (pack.parts.length > LIMIT.parts) err(`部件 ${pack.parts.length} 个，最多 ${LIMIT.parts}`);
	const ids = new Set(); let nodes = 0;
	for (const p of pack.parts.slice(0, LIMIT.parts)) {
		const w = `parts.${p?.id}`;
		if (!ID.test(p?.id ?? "") || ids.has(p.id)) { err(`${w}：id 缺失、重复或写法不对`); continue; }
		ids.add(p.id);
		for (const k of Object.keys(p)) if (!["id", "on", "over", "pivot", "idle", "only", "svg"].includes(k)) err(`${w}：不认识的字段 ${k}`);
		if (!ON.includes(p.on)) err(`${w}.on 要是 ${ON.join("、")} 之一`);
		if (p.idle && !IDLE.includes(p.idle)) err(`${w}.idle 要是 ${IDLE.join("、")} 之一`);
		if ((p.idle || p.pivot) && !isPt(p.pivot)) err(`${w}：会动的部件要有 pivot [x, y]`);
		if (p.only && !(Array.isArray(p.only) && p.only.every((a) => ACTIONS.includes(a)))) err(`${w}.only 里有不认识的动作`);
		if (typeof p.svg !== "string") { err(`${w}.svg 缺失`); continue; }
		nodes += vet(p.svg, w, err); need(p.svg, w);
	}
	if (nodes > LIMIT.nodes) err(`图形 ${nodes} 个，最多 ${LIMIT.nodes}`);
	const only = (o, keys, w) => { if (o === undefined) return; if (!o || typeof o !== "object" || Array.isArray(o)) return err(`${w} 不是对象`); for (const k of Object.keys(o)) if (!keys.includes(k)) err(`${w} 里有不认识的字段 ${k}`); };
	only(pack.face, ["eyes", "mouth", "mouthStyle", "eye", "ink", "brow", "browInk"], "face"); only(pack.face?.eye, ["style", "size", "iris", "ink"], "face.eye"); only(pack.arms, ["from", "rest", "color", "palm", "line", "width", "hand"], "arms"); only(pack.avatar, ["box", "hide"], "avatar"); only(pack.moves, ACTIONS, "moves"); only(pack.colors, Object.keys(pack.colors ?? {}), "colors");
	if (pack.face?.brow !== undefined && !Number.isFinite(pack.face.brow)) err("face.brow 要是数字");
	if (pack.arms?.rest !== undefined && !(Array.isArray(pack.arms.rest) && pack.arms.rest.length === 2 && pack.arms.rest.every(isPt))) err("arms.rest 要写左右两只手的坐标");
	if (pack.avatar?.hide !== undefined && !(Array.isArray(pack.avatar.hide) && pack.avatar.hide.every((x) => ids.has(x)))) err("avatar.hide 里有不存在的部件");
	if (pack.onePiece !== undefined && typeof pack.onePiece !== "boolean") err("onePiece 要是 true 或 false");
	const f = pack.face ?? {}, ey = f.eye ?? {};
	if (!Array.isArray(f.eyes) || f.eyes.length !== 2 || !f.eyes.every(isPt)) err("face.eyes 要有左右两只眼的坐标");
	if (!isPt(f.mouth)) err("face.mouth 要写坐标（不画嘴也要写位置）");
	if (f.mouthStyle && !["smile", "cat", "none"].includes(f.mouthStyle)) err("face.mouthStyle 要是 smile、cat、none");
	if (ey.style && !["gloss", "dot", "led"].includes(ey.style)) err("face.eye.style 要是 gloss、dot、led");
	if (ey.size !== undefined && !(typeof ey.size === "number" && ey.size >= 0.5 && ey.size <= 1.8)) err("face.eye.size 在 0.5 到 1.8 之间");
	if (ey.iris !== undefined && !(Array.isArray(ey.iris) && ey.iris.length >= 1 && ey.iris.length <= 2)) err("face.eye.iris 要写一到两个颜色");
	else (ey.iris ?? []).forEach((v) => col(v, "face.eye.iris")); col(ey.ink, "face.eye.ink"); col(f.ink, "face.ink"); col(f.browInk, "face.browInk");
	const a = pack.arms;
	if (a) {
		if (!Array.isArray(a.from) || a.from.length !== 2 || !a.from.every(isPt)) err("arms.from 要有左右两个肩膀的坐标");
		if (!a.color) err("arms.color 缺失");
		col(a.color, "arms.color"); col(a.palm, "arms.palm"); col(a.line, "arms.line");
		if (a.hand && !["paw", "human", "mitten", "claw"].includes(a.hand)) err("arms.hand 要是 paw、human、mitten、claw");
		if (a.width !== undefined && !(typeof a.width === "number" && a.width >= 6 && a.width <= 34)) err("arms.width 在 6 到 34 之间");
	}
	if (pack.neck && !isPt(pack.neck)) err("neck 要写 [x, y]");
	const box = pack.avatar?.box;
	if (box && !(Array.isArray(box) && box.length === 3 && box.every(Number.isFinite) && box[2] >= 60 && box[2] <= 300)) err("avatar.box 要写 [左, 上, 边长]");
	const okTrack = (v) => Number.isFinite(v) || (Array.isArray(v) && v.length >= 2 && v.length <= 24 && v.every((x) => Number.isFinite(x) && Math.abs(x) <= 720));
	for (const [act, mv] of Object.entries(pack.moves ?? {})) {
		if (!ACTIONS.includes(act)) { err(`moves.${act}：没有这个动作`); continue; }
		for (const [id, tr] of Object.entries(mv ?? {})) {
			if (id === "ms") { if (!(typeof tr === "number" && tr >= 200 && tr <= 8000)) err(`moves.${act}.ms 在 200 到 8000 之间`); continue; }
			if (id !== "head" && !ids.has(id)) { err(`moves.${act}.${id}：没有这个部件`); continue; }
			for (const [k, v] of Object.entries(tr ?? {})) if (!["x", "y", "r", "s", "o"].includes(k) || !okTrack(v)) err(`moves.${act}.${id}.${k} 写法不对`);
		}
	}
	if (pack.without && !(Array.isArray(pack.without) && pack.without.every((x) => Object.hasOwn(FALLBACK, x)))) err("without 里有不认识的动作");
	return E;
}

const W = 340, H = 246, OY = 30;
function raster(svg, w = W, h = H) {
	const r = spawnSync(["bash", "-c", `rsvg-convert -w ${w} -h ${h} | magick png:- -depth 8 rgba:-`], { stdin: Buffer.from(svg) });
	if (r.exitCode || r.stdout.length !== w * h * 4) throw new Error("画不出来：" + r.stderr.toString().slice(0, 200));
	return r.stdout;
}
const wrap = (inner) => `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 -30 340 246">${inner}</svg>`;
const lum = (r, g, b) => { const f = (v) => ((v /= 255) <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4); return 0.2126 * f(r) + 0.7152 * f(g) + 0.0722 * f(b); };
const ratio = (a, b) => (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05);
const bbox = (px, th = 40) => { let x0 = 1e9, y0 = 1e9, x1 = -1, y1 = -1, area = 0; for (let i = 0; i < W * H; i++) if (px[i * 4 + 3] > th) { const x = i % W, y = (i / W | 0) - OY; area++; x0 = Math.min(x0, x); x1 = Math.max(x1, x); y0 = Math.min(y0, y); y1 = Math.max(y1, y); } return area ? { x0, y0, x1, y1, area } : null; };
function islands(px) {
	const seen = new Uint8Array(W * H), out = [];
	for (let s = 0; s < W * H; s++) {
		if (seen[s] || px[s * 4 + 3] <= 60) continue;
		const q = [s]; seen[s] = 1; let a = 0, x0 = 1e9, x1 = 0, y0 = 1e9, y1 = 0;
		while (q.length) { const i = q.pop(), x = i % W, y = i / W | 0; a++; x0 = Math.min(x0, x); x1 = Math.max(x1, x); y0 = Math.min(y0, y); y1 = Math.max(y1, y); for (const [dx, dy] of [[1, 0], [-1, 0], [0, 1], [0, -1]]) { const X = x + dx, Y = y + dy, j = Y * W + X; if (X >= 0 && Y >= 0 && X < W && Y < H && !seen[j] && px[j * 4 + 3] > 60) { seen[j] = 1; q.push(j); } } }
		if (a > 24) out.push({ a, box: [x0, y0 - OY, x1, y1 - OY] });
	}
	return out.sort((p, q) => q.a - p.a);
}

/** 画出来查错位。返回 { must: 必须改, maybe: 建议看 }。 */
export function inspect(pack, draft) {
	const must = [], maybe = [], c = load(pack), hex = (v) => { const s = v.startsWith("$") ? [].concat(pack.colors[v.slice(1)])[0] : v; const h = s.length === 4 ? s.replace(/[0-9a-f]/gi, "$&$&") : s; return [1, 3, 5].map((i) => parseInt(h.slice(i, i + 2), 16)); };
	const flat = (parts) => raster(wrap(parts.map((p) => p.svg.replace(/\$([a-z][\w-]*)/gi, (_, k) => [].concat(pack.colors[k])[0])).join("")));
	const usual = pack.parts.filter((p) => !p.only && p.on !== "bust"), by = (...on) => usual.filter((p) => on.includes(p.on));
	const head = flat(by("head")), body = flat(by("body")), all = flat([...by("back"), ...by("behind"), ...by("body"), ...by("head")]);
	const hb = bbox(head), bb = bbox(body), ab = bbox(all), pick = (px, x, y) => { const i = ((Math.round(y) + OY) * W + Math.round(x)) * 4; return px.subarray(i, i + 4); };
	if (!hb) return { must: ["头上什么都没有：至少要有一个 on 为 head 的部件"], maybe };
	const ground = pack.onePiece ? head : body, gb = pack.onePiece ? hb : bb;
	if (!gb) must.push("没有身体：至少要有一个 on 为 body 的部件，或把 onePiece 设为 true");
	else {
		let cover = 0; for (let x = 0; x < W; x++) if (pick(ground, x, 203)[3] > 60) cover++;
		if (cover < 44) must.push(`身体没坐到桌面上：y=203 处只有 ${cover} 宽，要画到 y=206，至少 44 宽`);
		if (gb.y1 > 210) must.push(`身体画到了桌面以下（y=${gb.y1}），请收在 y=206`);
	}
	if (ab.x0 < 2 || ab.x1 > 337) must.push(`左右出界：画面占 x ${ab.x0} 到 ${ab.x1}，要在 4 到 336 之间`);
	if (hb.y0 < -26) must.push(`头顶出界：最高到 y=${hb.y0}，要低于 -24`);
	const hw = hb.x1 - hb.x0;
	if (!pack.onePiece && (hw < 118 || hw > 236)) maybe.push(`头宽 ${hw}，现有角色都在 145 到 175 之间（带耳机、帽子可以更宽）`);
	if (!pack.onePiece && bb) { let o = 0; for (let i = 3; i < head.length; i += 4) if (head[i] > 60 && body[i] > 60) o++; if (o < 180) must.push(`头和身体没接上：重叠只有 ${o} 个点，身体上沿要伸进头里 10 左右`); }
	const isl = islands(all); if (isl.length > 1) for (const q of isl.slice(1, 5)) must.push(`有一块飘在外面，没和角色连上：x ${q.box[0]}..${q.box[2]}，y ${q.box[1]}..${q.box[3]}`);
	const over = by("head").filter((p) => p.over), op = over.length ? flat(over) : null;
	c.eyes.forEach(([x, y], i) => {
		const s = c.eye.size, who = i ? "右眼" : "左眼"; let miss = 0, hid = 0, sum = 0, cnt = 0;
		for (let a = 0; a < 16; a++) { const X = x + Math.cos(a * Math.PI / 8) * 11 * s, Y = y + Math.sin(a * Math.PI / 8) * 14 * s, q = pick(head, X, Y); if (q[3] < 200) miss++; else { sum += lum(q[0], q[1], q[2]); cnt++; } }
		if (op) for (let a = -4; a < 5; a++) for (let b = -5; b < 6; b++) if (pick(op, x + a * 2 * s, y + b * 2 * s)[3] > 150) hid++;
		if (miss > 2) must.push(`${who}有一部分落在头外面（${x}, ${y}）`);
		if (hid > 34) must.push(`${who}被盖在上面的部件挡住了`);
		if (cnt) { const e = lum(...hex(c.eye.style === "led" ? c.eye.iris[0] : c.eye.ink)); if (ratio(e, sum / cnt) < 2.2) must.push(`${who}和脸的颜色太接近，看不清（对比 ${ratio(e, sum / cnt).toFixed(1)}，至少 2.2）`); }
	});
	// 深色主题下再看一次眼睛：有人会把眼眶色也写成提亮的深色版
	if (c.eye.style !== "led") {
		const d = (v) => { const x = v.startsWith("$") ? pack.colors[v.slice(1)] : v; return Array.isArray(x) ? x[1] : x; }, px = raster(wrap(by("head").map((p) => p.svg.replace(/\$([a-z][\w-]*)/gi, (_, k) => d("$" + k))).join("")));
		const [x, y] = c.eyes[0], q = pick(px, x, y + 17 * c.eye.size), r = ratio(lum(...hex(d(c.eye.ink))), lum(q[0], q[1], q[2]));
		if (q[3] > 200 && r < 2.2) must.push(`深色主题下眼睛和脸太接近（对比 ${r.toFixed(1)}，至少 2.2）：face.eye.ink 两种主题都要用深色`);
	}
	if (c.mouth !== "none") { const q = pick(head, c.mouthAt[0], c.mouthAt[1] + 2); if (q[3] < 200) must.push("嘴落在头外面"); else if (ratio(lum(...hex(c.ink)), lum(q[0], q[1], q[2])) < 1.9) must.push("嘴的颜色和脸太接近，改 face.ink"); }
	const dx = Math.abs(c.eyes[0][0] + c.eyes[1][0] - 2 * c.mouthAt[0]); if (dx > 14) maybe.push("嘴没在两眼中间");
	if (c.arms) c.arms.from.forEach(([x, y], i) => { if (pick(ground, x, y)[3] < 150) must.push(`${i ? "右" : "左"}肩膀不在身体上（${x}, ${y}）`); });
	else maybe.push("没有手臂：拿东西的动作会只剩道具");
	for (const p of pack.parts) if (p.pivot && !p.only) { const b = bbox(flat([p])); if (b && (p.pivot[0] < b.x0 - 12 || p.pivot[0] > b.x1 + 12 || p.pivot[1] < b.y0 - 12 || p.pivot[1] > b.y1 + 12)) must.push(`${p.id} 的转轴离部件太远，会甩出去`); }
	const [ax, ay, aw] = c.avatar.box, hid = new Set(c.avatar.hide), hp = flat(by("behind", "head").filter((p) => !hid.has(p.id))); let inC = 0, out = 0;
	for (let i = 0; i < W * H; i++) if (hp[i * 4 + 3] > 60) { const x = i % W, y = (i / W | 0) - OY; Math.hypot(x - ax - aw / 2, y - ay - aw / 2) <= aw / 2 ? inC++ : out++; }
	if (out / (inC + out) > 0.07) must.push(`小头像切掉了 ${Math.round(out / (inC + out) * 100)}% 的头，把 avatar.box 放大或挪一下（现在 ${c.avatar.box}；头占 x ${hb.x0}..${hb.x1}，y ${hb.y0}..${hb.y1}）`);
	if (inC / (Math.PI * aw * aw / 4) < 0.42) maybe.push("小头像里头太小，avatar.box 的边长可以缩一点");
	for (const th of ["light", "dark"]) {
		const px = raster(avatar(pack, { theme: th, size: 24, round: false }), 24, 24), bg = th === "dark" ? lum(39, 65, 74) : lum(224, 237, 237); let low = 0, edge = 0;
		for (let y = 1; y < 23; y++) for (let x = 1; x < 23; x++) { const i = (y * 24 + x) * 4; if (px[i + 3] > 200 && [4, -4, 96, -96].some((d) => px[i + d + 3] < 90)) { edge++; if (ratio(lum(px[i], px[i + 1], px[i + 2]), bg) < 1.25) low++; } }
		if (edge && low / edge > 0.6) maybe.push(`24 像素时，${th === "dark" ? "深色" : "浅色"}底盘上轮廓看不清（${Math.round(low / edge * 100)}% 的边和底盘太接近）`);
	}
	if (!pack.moves?.done) maybe.push("做完时没有它自己的动作：在 moves.done 里让它特有的部件动一下");
	let like = null;
	if (draft) {
		const d = spawnSync(["magick", draft, "-resize", `${W}x${H}!`, "-depth", "8", "rgba:-"]).stdout, me = raster(still({ ...pack, moves: undefined }, "idle"));
		let i1 = 0, u = 0, dc = 0; for (let i = 0; i < W * H; i++) { const a = d[i * 4 + 3] > 100, b = me[i * 4 + 3] > 100; if (a || b) u++; if (a && b) { i1++; dc += Math.hypot(d[i * 4] - me[i * 4], d[i * 4 + 1] - me[i * 4 + 1], d[i * 4 + 2] - me[i * 4 + 2]); } }
		like = { shape: i1 / u, color: 1 - dc / Math.max(1, i1) / 441 };
		if (like.shape < 0.86) must.push(`外形和草稿差得多：重合 ${Math.round(like.shape * 100)}%，至少 86%`);
		if (like.color < 0.88) must.push(`颜色和草稿差得多：接近度 ${Math.round(like.color * 100)}%，至少 88%`);
	}
	return { must, maybe, like };
}

/** 给模型看的总览：大图、草稿对照、各状态、小头像。 */
export async function overview(pack, out, draft) {
	const cells = [], big = 372, bh = Math.round(big * H / W); let x = 8;
	if (draft) { const b64 = Buffer.from(spawnSync(["magick", draft, "-resize", "680x", "png:-"]).stdout).toString("base64"); cells.push(`<g transform="translate(8 8)"><rect width="${big}" height="${bh}" rx="10" fill="#eaf5f8"/><image href="data:image/png;base64,${b64}" width="${big}" height="${bh}"/><text x="9" y="17" font-size="12" font-family="Noto Sans CJK SC" fill="#51626c">草稿</text></g>`); x += big + 8; }
	cells.push(cell(still(pack, "idle"), x, 8, big, bh, "light", "空闲")); x += big + 8;
	if (!draft) { cells.push(cell(still(pack, "wait", { theme: "dark" }), x, 8, big, bh, "dark", "深色 等你")); x += big + 8; }
	const w = 184, h = Math.round(w * H / W), acts = ["run", "wait", "err", "done", "read", "shell", "web", "stretch", "sip", "sleep", "poke", "idle"]; const cols = Math.floor((x - 8) / (w + 8));
	acts.forEach((a, i) => cells.push(cell(still(pack, a, { theme: a === "idle" ? "dark" : "light" }), 8 + (i % cols) * (w + 8), 16 + bh + Math.floor(i / cols) * (h + 8), w, h, a === "idle" ? "dark" : "light", LABEL[a])));
	const y = 16 + bh + Math.ceil(acts.length / cols) * (h + 8) + 4; let ax = 8;
	for (const th of ["light", "dark"]) {
		cells.push(`<rect x="${ax}" y="${y}" width="360" height="108" rx="10" fill="${th === "dark" ? "#1a242c" : "#fafdfe"}" stroke="#dfe7ec"/>`);
		const small = spawnSync(["bash", "-c", `rsvg-convert | magick png:- -filter point -resize 96x96 png:-`], { stdin: Buffer.from(avatar(pack, { theme: th, size: 24 })) }).stdout.toString("base64");
		cells.push(`<g transform="translate(${ax + 10} ${y + 6})">${avatar(pack, { theme: th, size: 96 })}</g><g transform="translate(${ax + 122} ${y + 30})">${avatar(pack, { theme: th, size: 48 })}</g><g transform="translate(${ax + 188} ${y + 42})">${avatar(pack, { theme: th, size: 24 })}</g><image x="${ax + 236}" y="${y + 6}" width="96" height="96" href="data:image/png;base64,${small}"/>`); ax += 368;
	}
	const TW = Math.max(x, ax), TH = y + 116;
	await png(`<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" width="${TW}" height="${TH}" viewBox="0 0 ${TW} ${TH}"><rect width="${TW}" height="${TH}" fill="#fff"/>${cells.join("")}</svg>`, out, 1.4);
}

export async function check(file, { draft, out } = {}) {
	const text = await Bun.file(file).text(); let pack;
	try { pack = JSON.parse(text); } catch (e) { return { ok: false, must: [`不是合法的 JSON：${e.message}`], maybe: [] }; }
	const bad = validate(pack, text.length); if (bad.length) return { ok: false, must: bad, maybe: [] };
	const r = inspect(pack, draft); if (out) await overview(pack, out, draft);
	return { ok: !r.must.length, ...r };
}
if (import.meta.main) {
	const a = process.argv.slice(2), opt = (k) => { const i = a.indexOf(k); return i < 0 ? undefined : a[i + 1]; };
	const r = await check(a[0], { draft: opt("--draft"), out: opt("--out") });
	console.log(r.ok ? "通过" : "要改：\n- " + r.must.join("\n- "));
	if (r.maybe.length) console.log("看一眼：\n- " + r.maybe.join("\n- "));
	if (r.like) console.log(`和草稿的外形重合 ${Math.round(r.like.shape * 100)}%，颜色接近 ${Math.round(r.like.color * 100)}%`);
	if (opt("--out")) console.log("总览图：" + opt("--out"));
	process.exitCode = r.ok ? 0 : 1;
}
