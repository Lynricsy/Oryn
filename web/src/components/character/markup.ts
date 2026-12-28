/**
 * 角色的 SVG 骨架。每帧要更新的节点带 `data-k`；同一个键可以有好几个节点（同一个头画在不同层）。
 * 颜色写成 CSS 变量，深浅色由 `character.css` 切换，不用重画。
 */
import { num } from "./curve";
import type { Gradient, Layer, Paint, Part, Rig } from "./format";
import { STAGE } from "./format";

/** 道具与小符号的颜色。 */
const PROP_COLORS: Readonly<Record<string, Paint>> = {
	metal: ["#c9d3de", "#6b7a89"],
	metal2: ["#e3e9ef", "#8b9aa8"],
	dark: ["#4b5a6b", "#26313b"],
	glow: ["#38c6cf", "#58dbe2"],
	paper: ["#fffdf7", "#f1ede2"],
	paper2: ["#e9e3d4", "#cfc8b8"],
	cover: ["#2a8f9b", "#3aa3af"],
	cover2: ["#1d727d", "#24808b"],
	brass: "#d9a953",
	brass2: ["#b98836", "#a97b30"],
	cup: ["#fdfefe", "#eef3f6"],
	cup2: ["#d7e2e8", "#b8c6cf"],
	tea: "#c98d4f",
	line: ["#8fa1b3", "#5d6e7e"],
	zzz: ["#6f93b4", "#a9c6e0"],
	sweat: ["#7cc3ea", "#8fd0f2"],
	mouth: "#8e3d4c",
	tongue: "#ef8e97",
};
const ink = (name: keyof typeof PROP_COLORS) => `var(--p-${name})`;

/** 彩纸：飞出去的方向与颜色。 */
export const CONFETTI: readonly (readonly [number, number, string])[] = [
	[-84, -118, "#f2b35d"],
	[-58, -140, "#6cc3cc"],
	[-30, -122, "#ef8e97"],
	[26, -142, "#8f9be0"],
	[54, -120, "#7fc79a"],
	[86, -128, "#f2b35d"],
	[-104, -84, "#8f9be0"],
	[106, -88, "#ef8e97"],
	[-12, -152, "#7fc79a"],
	[72, -98, "#6cc3cc"],
];

/** 两种主题的值二选一：`--ch-light` / `--ch-dark` 里没生效的那个会把自己的一半变成空。 */
const paint = (v: Paint) =>
	typeof v === "string"
		? v
		: v[0] === v[1]
			? v[0]
			: `var(--ch-light,${v[0]}) var(--ch-dark,${v[1]})`;

/** 写在 `<svg style>` 上的颜色变量；`props` 为真时带上道具的颜色。 */
export function colorVars(rig: Rig, props: boolean): string {
	const list = Object.entries(rig.pack.colors).map(
		([k, v]) => `--k-${k}:${paint(v)}`,
	);
	if (props)
		for (const [k, v] of Object.entries(PROP_COLORS))
			list.push(`--p-${k}:${paint(v)}`);
	else
		for (const k of ["mouth", "tongue"])
			list.push(`--p-${k}:${paint(PROP_COLORS[k] ?? "")}`);
	return list.join(";");
}

/** 角色包里的写法换成能用的：`$名字` → 颜色变量，`url(#名字)` → 这个实例自己的渐变。 */
const resolver = (id: string) => (svg: string) =>
	svg
		.replace(/\$([a-z][\w-]*)/gi, "var(--k-$1)")
		.replace(/url\(#([\w-]+)\)/g, `url(#${id}-$1)`);
type Resolve = ReturnType<typeof resolver>;

function gradients(
	id: string,
	all: Readonly<Record<string, Gradient>> | undefined,
	use: Resolve,
): string {
	const list = Object.entries(all ?? {}).map(([name, g]) => {
		const stops = g.stops
			.map(
				([at, color, o = 1]) =>
					`<stop offset="${at}" stop-color="${use(color)}" stop-opacity="${o}"/>`,
			)
			.join("");
		const key = `id="${id}-${name}" gradientUnits="userSpaceOnUse"`;
		return g.type === "linear"
			? `<linearGradient ${key} x1="${g.from[0]}" y1="${g.from[1]}" x2="${g.to[0]}" y2="${g.to[1]}">${stops}</linearGradient>`
			: `<radialGradient ${key} cx="${g.at[0]}" cy="${g.at[1]}" r="${g.r}">${stops}</radialGradient>`;
	});
	return list.length ? `<defs>${list.join("")}</defs>` : "";
}

const HOME: Record<Part["on"], Layer> = {
	body: "body",
	head: "head",
	stage: "prop",
};

/** 一层里的部件：先套跟随的身体部位，再套一串上级部件，最里面是它自己。 */
function layerOf(rig: Rig, hide: ReadonlySet<string>, use: Resolve) {
	const { parts } = rig.pack;
	const byId = new Map(parts.map((p) => [p.id, p]));
	const draw = (part: Part) => {
		let out = `<g data-k="p:${part.id}">${use(part.svg)}</g>`;
		const seen = new Set([part.id]);
		for (
			let up = part.parent ? byId.get(part.parent) : undefined;
			up && !seen.has(up.id);
			up = up.parent ? byId.get(up.parent) : undefined
		) {
			seen.add(up.id);
			out = `<g data-k="p:${up.id}">${out}</g>`;
		}
		return out;
	};
	return (layer: Layer) => {
		let out = "";
		let open = "";
		for (const part of parts) {
			if ((part.layer ?? HOME[part.on]) !== layer || hide.has(part.id))
				continue;
			// 身后的部件贴着台面，不跟着呼吸上下
			const on = part.on === "body" && layer === "back" ? "seat" : part.on;
			if (on !== open) {
				out += `${open ? "</g>" : ""}<g data-k="${on}">`;
				open = on;
			}
			out += draw(part);
		}
		return open ? `${out}</g>` : out;
	};
}

function eye(rig: Rig, i: 0 | 1, use: Resolve): string {
	const [x, y] = rig.eyes[i];
	const { size: z, style } = rig.eye;
	const dark = use(rig.eye.ink);
	const iris = use(rig.eye.iris[0]);
	const iris2 = use(rig.eye.iris[1] ?? rig.eye.iris[0]);
	const oval = (dy: number, rx: number, ry: number, fill: string) =>
		`<ellipse cx="${x}" cy="${num(y + dy * z)}" rx="${num(rx * z)}" ry="${num(ry * z)}" fill="${fill}"/>`;
	const dot = (dx: number, dy: number, r: number, more = "") =>
		`<circle cx="${num(x + dx * z)}" cy="${num(y + dy * z)}" r="${num(r * z)}" fill="#fff"${more}/>`;
	const open = {
		gloss: () =>
			`${oval(0, 9.2, 12, dark)}<g data-k="look">${oval(3.4, 6.8, 7.8, iris)}${oval(6.4, 4.6, 4, iris2)}${oval(0.6, 3.4, 4.6, "#1b2432")}</g>${dot(-3, -5, 3.1)}${dot(3.6, 4.6, 1.5, ' opacity=".85"')}`,
		dot: () => `<g data-k="look">${oval(0, 6, 8, dark)}${dot(-2, -3, 2.1)}</g>`,
		led: () =>
			`<g data-k="look"><rect x="${num(x - 7.5 * z)}" y="${num(y - 10 * z)}" width="${num(15 * z)}" height="${num(20 * z)}" rx="${num(7 * z)}" fill="${iris}"/><rect x="${num(x - 4 * z)}" y="${num(y - 6.5 * z)}" width="${num(4 * z)}" height="${num(6 * z)}" rx="${num(2 * z)}" fill="#fff" opacity=".75"/></g>`,
	}[style]();
	return `<g data-k="eye${i}">${open}</g><path data-k="arc${i}" fill="none" stroke="${style === "led" ? iris : dark}" stroke-width="${num(3.5 * Math.max(0.85, z))}" stroke-linecap="round"/>`;
}

function face(rig: Rig, use: Resolve): string {
	const mouth =
		rig.mouthStyle === "none"
			? ""
			: `<path data-k="mouth" fill="none" stroke="${use(rig.ink)}" stroke-width="2.3" stroke-linecap="round" stroke-linejoin="round"/><g data-k="maw"><path data-k="mawIn" fill="${ink("mouth")}"/><path data-k="tongue" fill="${ink("tongue")}"/></g>`;
	return `${eye(rig, 0, use)}${eye(rig, 1, use)}<g data-k="brow" fill="none" stroke="${use(rig.browInk)}" stroke-width="2.6" stroke-linecap="round"><path data-k="browL"/><path data-k="browR"/></g>${mouth}`;
}

const FINGERS = {
	paw: (line: string) =>
		`<path d="M-6 0V7M0 1V8M6 0V7" stroke="${line}" stroke-width="1.8" stroke-linecap="round" fill="none"/>`,
	human: (line: string) =>
		`<path d="M-4.5 1V6.5M1 2V7.5M6.5 1V6" stroke="${line}" stroke-width="1.5" stroke-linecap="round" fill="none"/>`,
	claw: (line: string) =>
		`<path d="M-8 -4Q0 6 8 -4" stroke="${line}" stroke-width="2.4" stroke-linecap="round" fill="none"/>`,
	mitten: () => "",
};
function limbs(rig: Rig, use: Resolve) {
	const a = rig.pack.arms;
	if (!a) return { arms: "", hands: "" };
	const line = use(a.line ?? "#8fa1b3");
	const width = a.width ?? 24;
	const arm = (s: string) =>
		`<path data-k="armEdge${s}" fill="none" stroke="${line}" stroke-width="${num(width + 3.2)}"/><path data-k="arm${s}" fill="none" stroke="${use(a.color)}" stroke-width="${width}" stroke-linecap="round"/>`;
	const hand = (s: string) =>
		`<g data-k="hand${s}"><ellipse data-k="palm${s}" fill="${use(a.palm ?? a.color)}"/>${FINGERS[a.hand ?? "paw"](line)}</g>`;
	return { arms: arm("L") + arm("R"), hands: hand("L") + hand("R") };
}

/** 四角星。 */
const spark = (x: number, y: number, r: number) => {
	const q = r * 0.16;
	return `M${x} ${y - r}Q${num(x + q)} ${num(y - q)} ${x + r} ${y}Q${num(x + q)} ${num(y + q)} ${x} ${y + r}Q${num(x - q)} ${num(y + q)} ${x - r} ${y}Q${num(x - q)} ${num(y - q)} ${x} ${y - r}Z`;
};

const TERMINAL = `<g data-k="term"><path d="M112 146H228A8 8 0 0 1 236 154V200A6 6 0 0 1 230 206H110A6 6 0 0 1 104 200V154A8 8 0 0 1 112 146Z" fill="${ink("dark")}"/><path d="M112 146H228A8 8 0 0 1 236 154V157H104V154A8 8 0 0 1 112 146Z" fill="${ink("line")}" opacity=".55"/><path d="M155 171L166 179L155 187" fill="none" stroke="${ink("glow")}" stroke-width="4.2" stroke-linecap="round" stroke-linejoin="round"/><rect data-k="cursor" x="171" y="184" width="16" height="4.2" rx="2" fill="${ink("glow")}"/></g>`;
const LAPTOP = `<g data-k="lap"><path d="M122 162H218C222 162 224 164 224 168V206H116V168C116 164 118 162 122 162Z" fill="${ink("metal")}"/><path d="M122 162H218C222 162 224 164 224 168V170H116V168C116 164 118 162 122 162Z" fill="${ink("metal2")}"/><path d="${spark(170, 186, 9)}" fill="#fff"/></g>`;
const BOOK = `<g data-k="book"><path d="M170 158C150 150 124 151 112 156V203C126 198 152 198 170 206C188 198 214 198 228 203V156C216 151 190 150 170 158Z" fill="${ink("cover")}"/><path d="M170 158V206" stroke="${ink("cover2")}" stroke-width="6"/><path d="M170 156C152 147 128 147 115 151L112 156C126 151 152 151 170 159C188 151 214 151 228 156L225 151C212 147 188 147 170 156Z" fill="${ink("paper")}"/><path d="${spark(199, 178, 8)}" fill="${ink("paper")}" opacity=".9"/><path data-k="page" fill="${ink("paper")}" stroke="${ink("paper2")}" stroke-width="1.2"/></g>`;
const CUP = `<g data-k="cup"><g data-k="steam" fill="none" stroke="${ink("line")}" stroke-width="2.6" stroke-linecap="round"><path data-k="steam0"/><path data-k="steam1"/></g><path d="M-12 -11H12V2A10 10 0 0 1 2 12H-2A10 10 0 0 1 -12 2Z" fill="${ink("cup")}" stroke="${ink("cup2")}" stroke-width="1.4"/><path d="M-12 -4H12V0H-12Z" fill="${ink("cover")}"/><ellipse cx="0" cy="-11" rx="12" ry="2.8" fill="${ink("tea")}"/></g>`;
const PLANE = `<g data-k="plane"><path d="M-17 -9L19 0L-17 10L-10 1Z" fill="${ink("paper")}" stroke="${ink("line")}" stroke-width="1.4" stroke-linejoin="round"/><path d="M-10 1L19 0L-12 5Z" fill="${ink("paper2")}"/></g><path data-k="trail" fill="none" stroke="${ink("line")}" stroke-width="2.2" stroke-linecap="round" stroke-dasharray="1 8"/>`;
const SIGNS = `<g data-k="wave" fill="none" stroke="${ink("line")}" stroke-width="2.6" stroke-linecap="round"><path d="M283 101Q291 108 293 118M291 91Q302 101 305 116"/></g><g data-k="zzz" fill="none" stroke="${ink("zzz")}" stroke-width="3" stroke-linecap="round" stroke-linejoin="round">${[0, 1, 2].map((i) => `<path data-k="z${i}" d="M-5 -6H5L-5 6H5"/>`).join("")}</g>`;
const PAPER = `<g data-k="conf">${CONFETTI.map(([, , c], i) => (i % 3 === 0 ? `<circle data-k="c${i}" r="3.6" fill="${c}"/>` : `<rect data-k="c${i}" x="-3.5" y="-5" width="7" height="10" rx="2" fill="${c}"/>`)).join("")}</g>`;

/** 望远镜、汗、眼泪：跟着头走。 */
function headProps(rig: Rig): string {
	const [x, y] = rig.eyes[1];
	return `<g data-k="head"><g data-k="scope"><g transform="translate(${x} ${y}) rotate(-9)"><rect x="-6" y="-9" width="13" height="18" rx="4" fill="${ink("brass2")}"/><rect x="5" y="-10.5" width="30" height="21" rx="4" fill="${ink("cover")}"/><rect x="33" y="-13" width="32" height="26" rx="4.5" fill="${ink("cover2")}"/><rect x="31" y="-13.5" width="6" height="27" rx="2.5" fill="${ink("brass")}"/><rect x="62" y="-14.5" width="7" height="29" rx="3" fill="${ink("brass")}"/><path d="M9 -6H29M40 -8.5H58" stroke="#fff" stroke-width="2.4" stroke-linecap="round" opacity=".35"/></g></g><g data-k="sweat"><path d="M${x + 44} ${y - 46}q8 11 0 16q-8 -5 0 -16Z" fill="${ink("sweat")}"/></g><g data-k="tear"><circle cx="${num(rig.eyes[0][0] - 12)}" cy="${num(y + 9)}" r="2.8" fill="${ink("sweat")}"/></g></g>`;
}

/** 台面上的整个角色。`id` 每个实例不同，免得渐变串到别人身上。 */
export function stageMarkup(rig: Rig, id: string): string {
	const use = resolver(id);
	const layer = layerOf(rig, new Set(), use);
	const { arms, hands } = limbs(rig, use);
	const glow = `<radialGradient id="${id}--glow"><stop offset="0" stop-color="${ink("glow")}"/><stop offset="1" stop-color="${ink("glow")}" stop-opacity="0"/></radialGradient><ellipse data-k="glow" cx="${STAGE.width / 2}" cy="142" rx="86" ry="52" fill="url(#${id}--glow)"/>`;
	return `${gradients(id, rig.pack.gradients, use)}${PAPER}<g data-k="root">${layer("back")}${layer("behind")}${layer("body")}${layer("head")}<g data-k="head">${face(rig, use)}</g>${layer("front")}${headProps(rig)}${TERMINAL}${glow}${LAPTOP}${BOOK}${layer("prop")}${arms}${CUP}${hands}${PLANE}${layer("hold")}</g>${SIGNS}`;
}

/** 小头像：只画跟着头走的部件，后面垫上肩膀；大衣、尾巴这些不画。 */
export function headMarkup(rig: Rig, id: string) {
	const use = resolver(id);
	const { parts, avatar, gradients: all } = rig.pack;
	const hide = new Set(avatar?.hide);
	for (const part of parts) if (part.on !== "head") hide.add(part.id);
	const layer = layerOf(rig, hide, use);
	return {
		defs: gradients(id, all, use),
		art: `${layer("back")}${layer("behind")}${use(avatar?.bust ?? "")}${layer("body")}${layer("head")}${face(rig, use)}${layer("front")}${layer("prop")}${layer("hold")}`,
	};
}
