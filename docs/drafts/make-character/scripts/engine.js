// 角色播放器：角色包只描述长相，动作、表情、手臂和道具都在这里。
// 同一份代码既能在浏览器里逐帧更新，也能在命令行里画出某个动作的静止画面。

export const STAGE = { w: 340, h: 216, table: 206 };

/** 必须有的五种状态。 */
export const STATES = ["idle", "run", "wait", "err", "done"];
/** 可以没有的动作 → 没有时退回哪个。null = 直接不播。 */
export const FALLBACK = {
	think: "run", read: "run", edit: "run", shell: "run", web: "run", call: "run",
	stretch: null, sip: null, yawn: null, sleep: "idle", poke: null,
	run: "idle", wait: "idle", err: "idle", done: "idle",
};
export const LABEL = {
	idle: "空闲", run: "在做", wait: "等你", err: "出错", done: "做完", think: "思考", read: "读", edit: "改",
	shell: "跑命令", web: "上网", call: "派同伴", stretch: "伸懒腰", sip: "喝茶", yawn: "打哈欠", sleep: "睡着", poke: "被点",
};
/** 只播一遍就回到底下那个状态的动作（毫秒）。 */
export const ONCE = { done: 2600, stretch: 3400, sip: 5200, yawn: 3000, poke: 900 };
/** 减少动态效果时停在哪一刻（毫秒）。 */
const HOLD = { idle: 0, run: 0, think: 600, read: 0, edit: 0, shell: 900, web: 500, call: 300, wait: 380, err: 700, done: 420, stretch: 1500, sip: 2300, yawn: 1300, sleep: 1600, poke: 160 };

const sin = Math.sin, PI = Math.PI;
const clamp = (v, a = 0, b = 1) => Math.min(b, Math.max(a, v));
const mix = (a, b, k) => a + (b - a) * k;
const ease = (k) => (k = clamp(k), k * k * (3 - 2 * k));
/** 一遍式动作的包络：a 内进、b 后出。 */
const env = (t, a, b, end) => ease(t / a) * (1 - ease((t - b) / (end - b)));
/** 轨道取值：数组按 0..1 均分关键帧，平滑过渡。 */
const track = (a, k) => {
	if (typeof a === "number") return a;
	const p = clamp(k) * (a.length - 1), i = Math.min(a.length - 2, Math.floor(p));
	return a.length < 2 ? (a[0] ?? 0) : mix(a[i], a[i + 1], ease(p - i));
};
const n = (v) => (Math.round(v * 100) / 100).toString();

function rest(c) {
	const [l, r] = c.hands;
	return {
		by: 0, sq: 1, lean: 0, jump: 0, hx: 0, hy: 0, hr: 0,
		eo: 1, eoL: 0, hap: 0, wide: 0, lx: 0, ly: 0, mo: 0, mw: 1, mc: 1, br: 0, ba: 0, bh: 0, blush: 0,
		Lx: l[0], Ly: l[1], Rx: r[0], Ry: r[1], lr: 0, rr: 0, lf: 1, rf: 1, bl: 1, bR: 1,
		ear: 0, tail: 0, book: 0, lap: 0, term: 0, scope: 0, plane: 0, cup: 0, zzz: 0, conf: 0, sweat: 0, tear: 0, wave: 0, tip: 0,
		page: 0, fly: 0, steam: 0, t: 0, earSide: 0,
	};
}

/** 0..1 的定值随机数：同一个角色同一格总得到同一个值，不同角色不同。 */
const rnd = (seed, i) => { const v = sin(seed * 91.7 + i * 127.1 + 11.3) * 43758.5453; return v - Math.floor(v); };
/** 时间切成长短不一的格子，返回第几格、格内过了多久、这格多长。 */
const slot = (seed, t, base, spread) => {
	let i = Math.floor(t / base);
	const start = (j) => j * base + rnd(seed, j) * spread;
	if (t < start(i)) i--;
	return { i, at: t - start(i), len: start(i + 1) - start(i) };
};
/** 一直都在的轻微动作：呼吸、起伏、眨眼、耳朵、尾巴、视线。各走各的节奏，和当前动作无关。 */
function life(c, lt) {
	const s = lt / 1000 + c.seed * 17, k = c.seed, o = {};
	// 呼吸：快慢和深浅都在慢慢变
	const breath = sin(s * 1.62 + 0.9 * sin(s * 0.137 + k)); o.by = (0.95 + 0.25 * sin(s * 0.21 + k * 2)) * (breath + 1);
	o.sq = 1 + breath * 0.0035;
	o.lean = 0.42 * sin(s * 0.41 + k) + 0.28 * sin(s * 0.173 + k * 3);
	o.hr = 0.85 * sin(s * 0.37 + k * 1.7) + 0.55 * sin(s * 0.223 + k * 5); o.hx = 0.7 * sin(s * 0.29 + k * 2.3);
	o.tail = 3.2 * sin(s * 1.13 + 0.8 * sin(s * 0.19)) + 1.6 * sin(s * 0.47 + k);
	// 眨眼：约 2.4 到 6 秒一次，偶尔连眨两下
	const b = slot(k + 1, lt, 4000, 2400), shut = (x) => (x > 0 && x < 170 ? sin((x / 170) * PI) : 0);
	o.shut = Math.max(shut(b.at), rnd(k + 2, b.i) < 0.22 ? shut(b.at - 250) : 0);
	// 耳朵：约 5 到 11 秒抖一下，左右分开
	const e = slot(k + 3, lt, 7800, 4200), q = e.at < 420 ? -sin((e.at / 420) * PI * 2) * 6 * (0.6 + 0.6 * rnd(k + 4, e.i)) : 0;
	o.ear = q; o.earSide = rnd(k + 5, e.i) < 0.4 ? 0 : rnd(k + 5, e.i) < 0.7 ? 1 : 2;
	// 视线：大半时间看着前面，隔几秒慢慢移开一会儿再回来
	const g = slot(k + 6, lt, 3600, 2200), aim = (i) => (rnd(k + 7, i) < 0.48 ? [0, 0] : [(rnd(k + 8, i) - 0.5) * 3.6, (rnd(k + 9, i) - 0.6) * 2.2]);
	const [ax, ay] = aim(g.i - 1), [bx, by] = aim(g.i), m = ease(g.at / 420), slow = ease(g.at / 1300);
	o.lx = mix(ax, bx, m); o.ly = mix(ay, by, m); o.hr += mix(ax, bx, slow) * 0.42; o.hx += mix(ax, bx, slow) * 0.4;
	return o;
}

/** 某个动作在 t 毫秒时的姿势。c 是整理过的角色（见 load）；lt 是一直往前走的时间，切换动作时不归零。 */
export function poseOf(c, action, t, look = { x: 0, y: 0, on: 0 }, lt = t) {
	const p = rest(c), s = t / 1000, [mx, my] = c.mouthAt, [ex, ey] = c.eyes[1];
	p.t = t;
	const L = life(c, lt), own0 = 1 - clamp(look.on ?? 0);
	p.eo = 1 - 0.94 * L.shut; p.lx = look.x * 2.8 + L.lx * own0; p.ly = look.y * 2.4 + L.ly * own0; p.hr = look.x * 1.6; p.hx = look.x * 1.5;
	switch (action) {
		case "run": case "edit": {
			const fast = action === "edit" ? 1 : 0.6, beat = s * 9.5 * fast, pause = action === "edit" && t % 4200 > 3300 ? 0 : 1;
			Object.assign(p, { lap: 1, hy: 4 + sin(beat / 2) * 0.5, Lx: 141, Rx: 199, lf: 1, rf: 1, tail: sin(s * 2.4) * 5 });
			p.Ly = 190 - Math.max(0, sin(beat)) * 6 * pause; p.Ry = 190 - Math.max(0, sin(beat + PI)) * 6 * pause;
			p.Lx += sin(s * 2.1) * 4 * pause; p.Rx += sin(s * 1.7) * 4 * pause;
			p.ly = pause ? 2.6 : -1.5; p.lx = sin(s * 1.3) * 1.8; p.hr = 0; p.mc = 0.55;
			if (!pause) { p.hr = 4; p.br = 0.9; p.bh = 1.5; }
			break;
		}
		case "read": {
			const cyc = (t % 3600) / 3600, turn = clamp((cyc - 0.72) / 0.24);
			Object.assign(p, { book: 1, hy: 5, hr: mix(-3, 3, ease(cyc / 0.72)) * (1 - turn), ly: 3, lx: (((cyc / 0.72) * 3) % 1) * 5 - 2.5, page: turn, mc: 0.45 });
			if (turn) p.lx = mix(2.5, -2.5, turn);
			Object.assign(p, { Lx: 118, Ly: 186, Rx: 222, Ry: 186 - sin(turn * PI) * 12, lf: 0.35, rf: 0.35, lr: 24, rr: -24 });
			p.Rx -= sin(turn * PI) * 34;
			break;
		}
		case "shell": {
			const nod = t % 5200;
			Object.assign(p, { term: 1, hy: 9, hx: -3, hr: -4 + sin(s * 0.7), ly: 2.8, lx: sin(s * 3.1) * 2.6, eo: Math.min(p.eo, 0.86), mc: 0.1, br: 0.7, ba: -0.35, bh: -1 });
			Object.assign(p, { Lx: mx - 27, Ly: my + 28 + sin(s * 1.65), lf: 0.15, lr: 18, Rx: 214, Ry: 203 - (nod % 700 < 110 ? 5 : 0), rf: 1 });
			if (nod > 4300) { p.wide = 0.35; p.br = 0.9; p.ba = 0; p.bh = 2; p.mc = 1; p.hy = 5; }
			break;
		}
		case "web": {
			const sw = sin(s * 1.15);
			Object.assign(p, { scope: 1, hr: -2 + sw * 3.5, hx: sw * 3 - 3, eoL: 1, mc: 1, mo: 0.16 + 0.1 * sin(s * 2.3), tail: sin(s * 3) * 6, lean: sw * 1.2 });
			const g = headAt(p, c, ex + 36, ey + 2);
			Object.assign(p, { Rx: g[0], Ry: g[1] + 9, rf: 0, rr: -14, bR: 1.7 });
			break;
		}
		case "call": {
			// 抬手把纸飞机扔出去，目送一会儿，再拿一架
			const cyc = (t % 3400) / 3400, back = ease(cyc / 0.2) * (1 - ease((cyc - 0.2) / 0.08)), thr = ease((cyc - 0.2) / 0.1) * (1 - ease((cyc - 0.55) / 0.3));
			p.fly = clamp((cyc - 0.27) / 0.5); p.plane = cyc < 0.92 ? 1 : 1 - (cyc - 0.92) / 0.08;
			Object.assign(p, { Rx: 236 + back * 8 + thr * 30, Ry: 158 - back * 24 - thr * 2, rf: 0, rr: -12 + thr * 30, lean: -back * 2.4 + thr * 2.4 });
			p.lx = 1 + thr * 2.4; p.ly = -1.6; p.hr = -back * 5 - 1 + thr * 2; p.hx = -2; p.mo = 0.2 + thr * 0.55; p.mc = 1; p.br = 0.8; p.bh = 1.5 + thr * 2;
			break;
		}
		case "think": {
			Object.assign(p, { hr: -5 + sin(s * 0.9) * 2, hx: -3, lx: 2.4 + sin(s * 0.9) * 0.6, ly: -3, mc: 0.05, mw: 0.7, br: 0.85, ba: 0.15, bh: 1.6 });
			const h = headAt(p, c, mx + 19, my + 24);
			Object.assign(p, { Rx: h[0], Ry: h[1] - (Math.floor(s / 0.5) % 4 === 0 ? sin(((s % 0.5) / 0.5) * PI) * 4 : 0), rf: 0.1, rr: -26 });
			break;
		}
		case "wait": {
			const w = sin(s * 6.4), on = t % 4600 < 2700 ? 1 : 0.15;
			Object.assign(p, { hr: -4 + sin(s * 1.8) * 1.8, hx: -2, br: 0.9, bh: 2, ba: 0.25, mo: 0.5, mc: 1, wave: on });
			Object.assign(p, { Rx: 262 + w * 7 * on, Ry: 122 + Math.abs(w) * 2, rf: 0, rr: 8 + w * 15 * on, tail: sin(s * 3.2) * 7 });
			break;
		}
		case "err": {
			const sh = t < 700 ? sin(t / 38) * (1 - t / 700) * 2.6 : 0;
			Object.assign(p, { hy: 8, hx: sh, hr: -2 + sin(s * 0.9), ear: 24, mc: -1, br: 1, ba: 1, ly: 2.6, lx: sin(s * 0.8) * 1.6, eo: Math.min(p.eo, 0.82), sweat: 1, sq: 0.985, tail: -8 });
			const a = headAt(p, c, c.cx - 74, ey - 22), b = headAt(p, c, c.cx + 74, ey - 22);
			Object.assign(p, { Lx: a[0], Ly: a[1], Rx: b[0], Ry: b[1], lf: 0, rf: 0, lr: 34, rr: -34, bl: 2.6, bR: 2.6 });
			break;
		}
		case "done": {
			const e = env(t, 200, 2100, 2600), hop = t < 2100 ? Math.abs(sin((t / 520) * PI)) : 0, w = sin(s * 12);
			Object.assign(p, { hap: ease(t / 160) * (1 - ease((t - 2300) / 260)), eo: 1, mo: 0.9 * e, mc: 1, conf: clamp(t / 2300), jump: -hop * 11 * e, sq: 1 + (hop - 0.5) * 0.035 * e, hr: w * 2.4 * e, ear: -8 * hop * e, tail: w * 9 * e });
			p.Lx = mix(p.Lx, 84 + w * 5, e); p.Ly = mix(p.Ly, 116, e); p.Rx = mix(p.Rx, 256 + w * 5, e); p.Ry = mix(p.Ry, 116, e);
			p.lf = 1 - e; p.rf = 1 - e; p.lr = -16 * e; p.rr = 16 * e; p.bl = p.bR = 1.4;
			break;
		}
		case "stretch": {
			const e = env(t, 900, 2300, 3400), q = sin(s * 26) * 0.7 * clamp((t - 1000) / 300) * (t < 2300 ? 1 : 0);
			Object.assign(p, { sq: 1 + 0.055 * e, hy: -4 * e, hr: -5 * e, hap: e > 0.45 ? 1 : 0, mc: mix(1, 0.4, e), mw: 1 - 0.25 * e, ear: 10 * e, tail: 12 * e });
			p.Lx = mix(p.Lx, 60 + q, e); p.Ly = mix(p.Ly, 74, e); p.Rx = mix(p.Rx, 280 + q, e); p.Ry = mix(p.Ry, 60, e);
			p.lf = p.rf = 1 - e; p.lr = -34 * e; p.rr = 34 * e; p.bl = p.bR = 0.7;
			break;
		}
		case "sip": {
			const up = ease(t / 700) * (1 - ease((t - 4500) / 650)), dr = ease((t - 1500) / 500) * (1 - ease((t - 3100) / 500));
			Object.assign(p, { cup: up, steam: up * (1 - dr), tip: dr, hr: -4 * dr, hy: 1 - 3 * dr, hap: dr > 0.6 ? 1 : 0, mc: 1, mo: 0 });
			if (t > 3500 && t < 4500) p.blush = 1;
			const h = headAt(p, c, mx + 4, my + 13), y0 = 184;
			p.Rx = mix(p.Rx, mix(214, h[0] + 25, dr), up); p.Ry = mix(p.Ry, mix(y0, h[1] + 8, dr), up);
			p.rf = 1 - up; p.rr = -20 * up; p.lx = 0.6; p.ly = up * (1 - dr) * 2.4;
			break;
		}
		case "yawn": {
			const e = env(t, 800, 1900, 2700);
			Object.assign(p, { mo: e * 1.7, mw: 1 + 0.35 * e, hap: 0, eo: mix(p.eo, 0.06, e), hr: -5 * e, hy: -3 * e, br: 0.7 * e, bh: 3 * e, ba: 0.4 * e, tear: e, ear: 12 * e, mc: 1 });
			const h = headAt(p, c, mx + 26, my + 22);
			p.Rx = mix(p.Rx, h[0], e); p.Ry = mix(p.Ry, h[1] + sin(s * 8) * 1.5, e); p.rf = 1 - e; p.rr = -24 * e;
			break;
		}
		case "sleep": {
			const b = sin(s * 1.05);
			Object.assign(p, { hy: 27 + b * 1.7, hr: -9, hx: -4, by: b * 1.2 + 1.2, sq: 1 + b * 0.011, eo: 0.05, mc: 0.5, mw: 0.75, mo: 0, zzz: 1, ear: 9 + (t % 6300 < 300 ? sin(((t % 6300) / 300) * PI) * -9 : 0), tail: b * 2, lx: 0, ly: 0 });
			Object.assign(p, { Lx: 122, Rx: 214, lr: 6, rr: -6 });
			break;
		}
		case "poke": {
			const k = clamp(t / 900), j = sin(k * PI * 3) * (1 - k);
			Object.assign(p, { sq: 1 - 0.07 * j, hy: 5 * j, wide: k < 0.42 ? 1 : 0, hap: k >= 0.42 && k < 0.95 ? 1 : 0, mo: 0.55 * (1 - ease((k - 0.75) / 0.25)), mc: 1, blush: 1 - k, ear: -14 * (1 - k), hr: sin(k * 16) * 4 * (1 - k), eo: 1 });
			break;
		}
	}
	// 叠上轻微动作：睡着时呼吸更深更慢、不眨眼不张望；动作幅度大时自动让一让
	const calm = action === "sleep" ? 0.35 : ONCE[action] ? 0.6 : 1;
	if (action !== "sleep") { p.by += L.by; p.sq *= L.sq; if (action !== "poke" && action !== "done") p.eo = Math.min(p.eo, 1 - 0.94 * L.shut); }
	p.lean += L.lean * calm; p.hr += L.hr * calm; p.hx += L.hx * calm; p.tail += L.tail * calm;
	if (Math.abs(p.ear) < 0.5) { p.ear = L.ear; p.earSide = L.earSide; } else p.ear += L.ear * 0.5;
	// 角色自己的动作：只动它自己的部件，或给姿势加一点偏移
	p.own = {};
	const own = c.pack.moves?.[action] ?? (FALLBACK[action] === "run" ? c.pack.moves?.run : undefined);
	if (own) {
		const ms = clamp(own.ms ?? 1200, 200, 8000), k = ONCE[action] ? clamp(t / ONCE[action]) : 1;
		for (const [id, tr] of Object.entries(own)) {
			if (id === "ms" || typeof tr !== "object") continue;
			const ph = (t % ms) / ms, fade = ONCE[action] ? 1 - ease((k - 0.88) / 0.12) : 1;
			if (id === "head") { p.hx += track(tr.x ?? 0, ph) * fade; p.hy += track(tr.y ?? 0, ph) * fade; p.hr += track(tr.r ?? 0, ph) * fade; continue; }
			p.own[id] = { x: track(tr.x ?? 0, ph) * fade, y: track(tr.y ?? 0, ph) * fade, r: track(tr.r ?? 0, ph) * fade, s: mix(1, track(tr.s ?? 1, ph), fade), o: track(tr.o ?? 1, ph) };
		}
	}
	p.only = action;
	return p;
}

/** 静止画面取的时刻。 */
export const holdAt = (action) => HOLD[action] ?? 0;

/** 两个姿势之间过渡；角色自己的部件也一起过渡。 */
export function blend(a, b, k) {
	k = ease(k);
	const o = { ...b };
	for (const key of Object.keys(b)) if (typeof b[key] === "number" && key !== "t") o[key] = mix(a[key] ?? 0, b[key], k);
	o.own = {};
	for (const id of new Set([...Object.keys(a.own ?? {}), ...Object.keys(b.own ?? {})])) {
		const z = { x: 0, y: 0, r: 0, s: 1, o: 1 }, u = a.own?.[id] ?? z, v = b.own?.[id] ?? z;
		o.own[id] = Object.fromEntries(Object.keys(z).map((q) => [q, mix(u[q], v[q], k)]));
	}
	o.was = a.only; o.k = k;
	return o;
}

/** 头上一点经过低头、歪头之后落在哪。 */
function headAt(p, c, x, y) {
	if (c.one) { const a = ((p.hr * 0.55 + p.lean) * PI) / 180, dx = x - 170, dy = (y - 206) * (1 - p.hy * 0.0055); return [170 + dx * Math.cos(a) - dy * sin(a) + p.hx * 0.5, 206 + dx * sin(a) + dy * Math.cos(a) + p.jump]; }
	const [px, py] = c.neck, a = ((p.hr + p.lean) * PI) / 180, dx = x - px, dy = y - py;
	return [px + dx * Math.cos(a) - dy * sin(a) + p.hx, py + dx * sin(a) + dy * Math.cos(a) + p.hy + p.by + p.jump];
}

const PROP = {
	light: { metal: "#c9d3de", metal2: "#e3e9ef", dark: "#4b5a6b", glow: "#38c6cf", paper: "#fffdf7", paper2: "#e9e3d4", cover: "#2a8f9b", cover2: "#1d727d", brass: "#d9a953", brass2: "#b98836", cup: "#fdfefe", cup2: "#d7e2e8", tea: "#c98d4f", line: "#8fa1b3", zzz: "#6f93b4", sweat: "#7cc3ea", mouth: "#8e3d4c", tongue: "#ef8e97" },
	dark: { metal: "#6b7a89", metal2: "#8b9aa8", dark: "#26313b", glow: "#58dbe2", paper: "#f1ede2", paper2: "#cfc8b8", cover: "#3aa3af", cover2: "#24808b", brass: "#d9a953", brass2: "#a97b30", cup: "#eef3f6", cup2: "#b8c6cf", tea: "#c98d4f", line: "#5d6e7e", zzz: "#a9c6e0", sweat: "#8fd0f2", mouth: "#8e3d4c", tongue: "#ef8e97" },
};
const CONF = [[-84, -118, "#f2b35d"], [-58, -140, "#6cc3cc"], [-30, -122, "#ef8e97"], [26, -142, "#8f9be0"], [54, -120, "#7fc79a"], [86, -128, "#f2b35d"], [-104, -84, "#8f9be0"], [106, -88, "#ef8e97"], [-12, -152, "#7fc79a"], [72, -98, "#6cc3cc"]];

/** 整理角色包：补默认值、算出常用锚点。包应先通过 check.js 的检查。 */
export function load(pack, seed = 0) {
	const f = pack.face ?? {}, eyes = f.eyes ?? [[138, 101], [202, 101]];
	const cx = (eyes[0][0] + eyes[1][0]) / 2;
	return {
		pack, seed, eyes, cx, eye: { size: 1, style: "gloss", iris: ["#4a5568", "#9fb0c4"], ink: "#26303f", ...f.eye },
		mouthAt: f.mouth ?? [cx, eyes[0][1] + 25], mouth: f.mouthStyle ?? "smile", ink: f.ink ?? "#5a6478", brow: f.brow ?? eyes[0][1] - 17 * (f.eye?.size ?? 1), browInk: f.browInk ?? "#6b7890",
		one: !!pack.onePiece, neck: pack.neck ?? [cx, 150], hands: pack.arms?.rest ?? [[138, 205], [202, 205]], arms: pack.arms ?? null,
		avatar: { box: [76, -6, 188], hide: [], ...pack.avatar },
	};
}

const colorIn = (pack, theme, vars) => (s) => String(s).replace(/\$([a-z][\w-]*)/gi, (m, k) => {
	const v = pack.colors?.[k]; if (!v) return m;
	return vars ? `var(--k-${k})` : Array.isArray(v) ? v[theme === "dark" ? 1 : 0] ?? v[0] : v;
});
/** 供浏览器换主题：把配色写成一组变量。 */
export const themeVars = (pack, theme) => Object.entries(pack.colors ?? {}).map(([k, v]) => `--k-${k}:${Array.isArray(v) ? v[theme === "dark" ? 1 : 0] ?? v[0] : v}`).join(";");

const spark = (x, y, r) => `M${x} ${y - r}Q${x + r * 0.16} ${y - r * 0.16} ${x + r} ${y}Q${x + r * 0.16} ${y + r * 0.16} ${x} ${y + r}Q${x - r * 0.16} ${y + r * 0.16} ${x - r} ${y}Q${x - r * 0.16} ${y - r * 0.16} ${x} ${y - r}Z`;

function partMarkup(p, col) {
	const inner = p.img ? `<image href="${p.img}" x="${p.box[0]}" y="${p.box[1]}" width="${p.box[2]}" height="${p.box[3]}" preserveAspectRatio="none"/>` : col(p.svg ?? "");
	return `<g data-k="p:${p.id}">${inner}</g>`;
}
const eyeMarkup = (c, i, col) => {
	const [x, y] = c.eyes[i], z = c.eye.size, e = c.eye, ir = e.iris.map(col), ink = col(e.ink), s = e.style;
	const open = s === "led"
		? `<g data-k="look${i}"><rect x="${n(x - 7.5 * z)}" y="${n(y - 10 * z)}" width="${n(15 * z)}" height="${n(20 * z)}" rx="${n(7 * z)}" fill="${ir[0]}"/><rect x="${n(x - 4 * z)}" y="${n(y - 6.5 * z)}" width="${n(4 * z)}" height="${n(6 * z)}" rx="${n(2 * z)}" fill="#fff" opacity=".75"/></g>`
		: s === "dot"
			? `<g data-k="look${i}"><ellipse cx="${x}" cy="${y}" rx="${n(6 * z)}" ry="${n(8 * z)}" fill="${ink}"/><circle cx="${n(x - 2 * z)}" cy="${n(y - 3 * z)}" r="${n(2.1 * z)}" fill="#fff"/></g>`
			: `<ellipse cx="${x}" cy="${y}" rx="${n(9.2 * z)}" ry="${n(12 * z)}" fill="${ink}"/><g data-k="look${i}"><ellipse cx="${x}" cy="${n(y + 3.4 * z)}" rx="${n(6.8 * z)}" ry="${n(7.8 * z)}" fill="${ir[0]}"/><ellipse cx="${x}" cy="${n(y + 6.4 * z)}" rx="${n(4.6 * z)}" ry="${n(4 * z)}" fill="${ir[1] ?? ir[0]}"/><ellipse cx="${x}" cy="${n(y + 0.6)}" rx="${n(3.4 * z)}" ry="${n(4.6 * z)}" fill="#1b2432"/></g><circle cx="${n(x - 3 * z)}" cy="${n(y - 5 * z)}" r="${n(3.1 * z)}" fill="#fff"/><circle cx="${n(x + 3.6 * z)}" cy="${n(y + 4.6 * z)}" r="${n(1.5 * z)}" fill="#fff" opacity=".85"/>`;
	const arc = s === "led" ? ir[0] : ink;
	return `<g data-k="eye${i}">${open}</g><path data-k="arc${i}" fill="none" stroke="${arc}" stroke-width="${n(3.5 * Math.max(0.85, z))}" stroke-linecap="round"/>`;
};
const handMarkup = (c, side, col) => {
	const a = c.arms; if (!a) return "";
	const line = col(a.line ?? "#8fa1b3"), w = a.width ?? 24;
	const h = a.hand ?? "paw";
	const lines = h === "paw" ? `<path d="M-6 0V7M0 1V8M6 0V7" stroke="${line}" stroke-width="1.8" stroke-linecap="round" fill="none"/>`
		: h === "human" ? `<path d="M-4.5 1V6.500M1 2V7.500M6.500 1V6" stroke="${line}" stroke-width="1.5" stroke-linecap="round" fill="none"/>`
			: h === "claw" ? `<path d="M-8 -4Q0 6 8 -4" stroke="${line}" stroke-width="2.4" stroke-linecap="round" fill="none"/>` : "";
	return {
		arm: `<g data-k="armg${side}"><path data-k="armo${side}" fill="none" stroke="${line}" stroke-width="${w + 3.2}"/><path data-k="arm${side}" fill="none" stroke="${col(a.color)}" stroke-width="${w}" stroke-linecap="round"/></g>`,
		hand: `<g data-k="hand${side}"><ellipse data-k="palm${side}" fill="${col(a.palm ?? a.color)}"/>${lines}</g>`,
	};
};

let uid = 0;
/** 角色的骨架标记。data-k 是每帧要更新的节点。 */
export function markup(c, { theme = "light", vars = false, head = false, small = false } = {}) {
	const col = colorIn(c.pack, theme, vars), P = PROP[theme], parts = c.pack.parts ?? [];
	const hide = new Set(head ? c.avatar.hide : []);
	const at = (on, over = false) => parts.filter((p) => (p.on ?? "head") === on && !!p.over === over && !hide.has(p.id)).map((p) => partMarkup(p, col)).join("");
	const gid = ++uid, [mx, my] = c.mouthAt, [sx, sy] = c.eyes[1], browX = c.eyes.map((e) => e[0]);
	const face = `${eyeMarkup(c, 0, col)}${eyeMarkup(c, 1, col)}<g data-k="brow" fill="none" stroke="${col(c.browInk)}" stroke-width="2.6" stroke-linecap="round"><path data-k="browL"/><path data-k="browR"/></g>`
		+ (c.mouth === "none" ? "" : `<path data-k="mouth" fill="none" stroke="${col(c.ink)}" stroke-width="2.3" stroke-linecap="round" stroke-linejoin="round"/><g data-k="maw"><path data-k="mawo" fill="${P.mouth}"/><path data-k="mawt" fill="${P.tongue}"/></g>`);
	const headG = `<g data-k="head">${at("head")}${face}${at("head", true)}${head ? "" : `
		<g data-k="scope"><g transform="translate(${sx} ${sy}) rotate(-9)"><rect x="-6" y="-9" width="13" height="18" rx="4" fill="${P.brass2}"/><rect x="5" y="-10.500" width="30" height="21" rx="4" fill="${P.cover}"/><rect x="33" y="-13" width="32" height="26" rx="4.500" fill="${P.cover2}"/><rect x="31" y="-13.500" width="6" height="27" rx="2.500" fill="${P.brass}"/><rect x="62" y="-14.500" width="7" height="29" rx="3" fill="${P.brass}"/><path d="M9 -6H29M40 -8.500H58" stroke="#fff" stroke-width="2.400" stroke-linecap="round" opacity=".35"/></g></g>
		<g data-k="sweat"><path d="M${sx + 44} ${sy - 46}q8 11 0 16q-8 -5 0 -16Z" fill="${P.sweat}"/></g>
		<g data-k="tear"><circle cx="${n(browX[0] - 12)}" cy="${n(sy + 9)}" r="2.800" fill="${P.sweat}"/></g>`}</g>`;
	if (head) return `<g data-k="behind">${at("behind")}</g>${at("bust")}${headG}`;
	const L = handMarkup(c, "L", col), R = handMarkup(c, "R", col);
	const A = c.arms ? L.arm + R.arm : "", H = c.arms ? [L.hand, R.hand] : ["", ""];
	return `<g data-k="conf">${CONF.map((q, i) => (i % 3 === 0 ? `<circle data-k="c${i}" r="3.600" fill="${q[2]}"/>` : `<rect data-k="c${i}" x="-3.500" y="-5" width="7" height="10" rx="2" fill="${q[2]}"/>`)).join("")}</g><g data-k="root">
		<g data-k="back">${at("back")}</g><g data-k="behind">${at("behind")}</g>
		<g data-k="body">${at("body")}</g>
		${headG}
		<g data-k="term"><path d="M112 146H228A8 8 0 0 1 236 154V200A6 6 0 0 1 230 206H110A6 6 0 0 1 104 200V154A8 8 0 0 1 112 146Z" fill="${P.dark}"/><path d="M112 146H228A8 8 0 0 1 236 154V157H104V154A8 8 0 0 1 112 146Z" fill="${P.line}" opacity=".55"/><path d="M155 171L166 179L155 187" fill="none" stroke="${P.glow}" stroke-width="4.200" stroke-linecap="round" stroke-linejoin="round"/><rect data-k="cursor" x="171" y="184" width="16" height="4.200" rx="2" fill="${P.glow}"/></g>
		<radialGradient id="g${gid}"><stop offset="0" stop-color="${P.glow}"/><stop offset="1" stop-color="${P.glow}" stop-opacity="0"/></radialGradient><ellipse data-k="glow" cx="170" cy="142" rx="86" ry="52" fill="url(#g${gid})"/>
		<g data-k="lap"><path d="M122 162H218C222 162 224 164 224 168V206H116V168C116 164 118 162 122 162Z" fill="${P.metal}"/><path d="M122 162H218C222 162 224 164 224 168V170H116V168C116 164 118 162 122 162Z" fill="${P.metal2}"/><path d="${spark(170, 186, 9)}" fill="#fff"/></g>
		<g data-k="book"><path d="M170 158C150 150 124 151 112 156V203C126 198 152 198 170 206C188 198 214 198 228 203V156C216 151 190 150 170 158Z" fill="${P.cover}"/><path d="M170 158V206" stroke="${P.cover2}" stroke-width="6"/><path d="M170 156C152 147 128 147 115 151L112 156C126 151 152 151 170 159C188 151 214 151 228 156L225 151C212 147 188 147 170 156Z" fill="${P.paper}"/><path d="${spark(199, 178, 8)}" fill="${P.paper}" opacity=".9"/><path data-k="page" fill="${P.paper}" stroke="${P.paper2}" stroke-width="1.200"/></g>
		<g data-k="only:back">${at("prop")}</g>
		${A}
		<g data-k="cup"><g data-k="steam" fill="none" stroke="${P.line}" stroke-width="2.600" stroke-linecap="round"><path data-k="st0"/><path data-k="st1"/></g><path d="M-12 -11H12V2A10 10 0 0 1 2 12H-2A10 10 0 0 1 -12 2Z" fill="${P.cup}" stroke="${P.cup2}" stroke-width="1.400"/><path d="M-12 -4H12V0H-12Z" fill="${P.cover}"/><ellipse cx="0" cy="-11" rx="12" ry="2.800" fill="${P.tea}"/></g>
		${H[0]}${H[1]}
		<g data-k="plane"><path d="M-17 -9L19 0L-17 10L-10 1Z" fill="${P.paper}" stroke="${P.line}" stroke-width="1.400" stroke-linejoin="round"/><path d="M-10 1L19 0L-12 5Z" fill="${P.paper2}"/></g>
		<path data-k="trail" fill="none" stroke="${P.line}" stroke-width="2.200" stroke-linecap="round" stroke-dasharray="1 8"/>
		<g data-k="only:front">${at("prop", true)}</g>
	</g>
	<g data-k="wave" fill="none" stroke="${P.line}" stroke-width="2.600" stroke-linecap="round"><path d="M283 101Q291 108 293 118M291 91Q302 101 305 116"/></g>
	<g data-k="zzz" fill="none" stroke="${P.zzz}" stroke-width="3" stroke-linecap="round" stroke-linejoin="round">${[0, 1, 2].map((i) => `<path data-k="z${i}" d="M-5 -6H5L-5 6H5"/>`).join("")}</g>`;
}

/** 这一帧每个节点的属性。 */
export function frame(c, p, { head = false } = {}) {
	const o = {}, T = (k, v) => { o[k] = { ...(o[k] ?? {}), ...v }; }, vis = (k, v) => T(k, v > 0.02 ? { opacity: n(clamp(v)), visibility: "inherit" } : { visibility: "hidden" });
	const [nx, ny] = c.neck, z = c.eye.size, s = p.t / 1000;
	if (!head) {
		T("root", { transform: `translate(0 ${n(p.jump)})` });
		const lean = `rotate(${n(p.lean)} 170 206)`, sq = `translate(170 206) scale(${n(2 - p.sq)} ${n(p.sq)}) translate(-170 -206)`;
		T("body", { transform: `${lean} ${sq} translate(0 ${n(p.by)})` });
		T("back", { transform: `${lean} ${sq}` });
	}
	const ht = c.one ? `translate(${n(170 + p.hx * 0.5)} 206) rotate(${n(p.hr * 0.55 + p.lean)}) scale(${n((2 - p.sq) * (1 + p.hy * 0.003))} ${n(p.sq * (1 - p.hy * 0.0055) * (1 - p.by * 0.004))}) translate(-170 -206)` : null;
	T("head", { transform: head ? "" : ht ?? `translate(${n(p.hx + p.lean * 1.7)} ${n(p.hy + p.by + (1 - p.sq) * 60)}) rotate(${n(p.hr + p.lean)} ${nx} ${ny})` });
	T("behind", o.head);
	for (const q of c.pack.parts ?? []) {
		const [x, y] = q.pivot ?? [170, 150], own = p.own?.[q.id], out = [];
		let r = 0, dy = 0;
		if (!head) {
			if (q.idle === "sway") r = p.tail;
			else if (q.idle === "twitch") { const left = x < c.cx ? 1 : -1, mine = p.earSide === 0 || p.earSide === (left > 0 ? 1 : 2); r = -p.ear * left * (mine || Math.abs(p.ear) > 8 ? 1 : 0); dy = Math.max(0, p.ear - 9) * 0.3; }
			else if (q.idle === "bob") dy = sin(s * 2.2) * 1.4;
			else if (q.idle === "spin") r = (s * 40) % 360;
		}
		if (own) { out.push(`translate(${n(own.x)} ${n(own.y)})`); r += own.r; }
		if (r || dy) out.push(`translate(0 ${n(dy)}) rotate(${n(r)} ${x} ${y})`);
		if (own && own.s !== 1) out.push(`translate(${x} ${y}) scale(${n(own.s)}) translate(${-x} ${-y})`);
		T(`p:${q.id}`, { transform: out.join(" ") });
		if (q.only) { const now = q.only.includes(p.only) ? 1 : 0, was = q.only.includes(p.was) ? 1 : 0; vis(`p:${q.id}`, mix(was, now, p.k ?? 1) * (own?.o ?? 1)); }
		else if (own && own.o !== 1) T(`p:${q.id}`, { opacity: n(own.o) });
	}
	// 眼睛：睁、眯、笑成弯，三种用同一套数值过渡
	c.eyes.forEach(([x, y], i) => {
		const shut = i === 0 ? p.eoL : 0, h = clamp(Math.max(p.hap, shut ? 0.6 * shut : 0)), op = clamp((1 - h) * p.eo * (1 + p.wide * 0.16), 0, 1.2), arc = h > 0.5 || op < 0.12;
		T(`eye${i}`, { transform: `translate(${x} ${n(y + 4)}) scale(${n(1 + p.wide * 0.08)} ${n(Math.max(0.06, op))}) translate(${-x} ${-(y + 4)})`, visibility: arc ? "hidden" : "inherit" });
		if (!head || p.lx || p.ly) T(`look${i}`, { transform: `translate(${n(p.lx * z)} ${n(p.ly * z)})` });
		const up = h > 0.5 && !(shut && !p.hap) ? -1 : 0.55, w = 9 * z;
		T(`arc${i}`, { d: `M${n(x - w)} ${n(y + 3 - (up < 0 ? 0 : 1))}Q${x} ${n(y + 3 + 12 * z * up)} ${n(x + w)} ${n(y + 3 - (up < 0 ? 0 : 1))}`, visibility: arc ? "inherit" : "hidden" });
	});
	vis("brow", p.br);
	const b = c.brow - p.bh, q = p.ba * 4.5, w = 7.5 * Math.max(0.9, z), arch = p.ba >= 0 ? 3 - p.ba * 2 : 1;
	const [lx, rx] = [c.eyes[0][0], c.eyes[1][0]];
	T("browL", { d: `M${n(lx - w)} ${n(b + q)}Q${lx} ${n(b - arch)} ${n(lx + w)} ${n(b - q)}` });
	T("browR", { d: `M${n(rx - w)} ${n(b - q)}Q${rx} ${n(b - arch)} ${n(rx + w)} ${n(b + q)}` });
	if (c.mouth !== "none") {
		const [mx, my] = c.mouthAt, open = p.mo > 0.12, m = 8 * p.mw, k = p.mc;
		const line = c.mouth === "cat" && k > 0.25 ? `M${n(mx - m)} ${n(my - 1)}Q${n(mx - m / 2)} ${n(my + 4.5 * k)} ${mx} ${my}Q${n(mx + m / 2)} ${n(my + 4.5 * k)} ${n(mx + m)} ${n(my - 1)}` : `M${n(mx - m * 0.9)} ${n(my - k * 1.2 + (k < 0 ? 3 : 0))}Q${mx} ${n(my + k * 6.5)} ${n(mx + m * 0.9)} ${n(my - k * 1.2 + (k < 0 ? 3 : 0))}`;
		T("mouth", { d: line, visibility: open ? "hidden" : "inherit" });
		const h = 11 * p.mo + 1, u = (5.6 + p.mo * 2.4) * p.mw;
		T("maw", { visibility: open ? "inherit" : "hidden" });
		T("mawo", { d: `M${n(mx - u)} ${n(my - 0.5)}Q${mx} ${n(my + 1 - p.mo * 1.5)} ${n(mx + u)} ${n(my - 0.5)}Q${n(mx + u * 0.86)} ${n(my + h)} ${mx} ${n(my + h)}Q${n(mx - u * 0.86)} ${n(my + h)} ${n(mx - u)} ${n(my - 0.5)}Z` });
		T("mawt", { d: `M${n(mx - u * 0.62)} ${n(my + h * 0.74)}Q${mx} ${n(my + h * 0.36)} ${n(mx + u * 0.62)} ${n(my + h * 0.74)}Q${mx} ${n(my + h * 1.16)} ${n(mx - u * 0.62)} ${n(my + h * 0.74)}Z` });
	}
	if (head) return o;

	if (c.arms) for (const S of ["L", "R"]) {
		const i = S === "L" ? 0 : 1, d = i ? 1 : -1, a = c.arms, from = (a.from ?? [[126, 180], [214, 180]])[i];
		const x = p[`${S}x`], y = p[`${S}y`], sx = from[0], sy = from[1] + p.by * 0.6, flat = clamp(p[S === "L" ? "lf" : "rf"]);
		const bend = (S === "L" ? p.bl : p.bR), dist = Math.hypot(x - sx, y - sy), out = clamp((dist - 38) / 40);
		// 手肘往外鼓；离得近时几乎是直的
		const ex = (sx + x) / 2 + d * bend * 15 * out, ey = (sy + y) / 2 + 9 * out * Math.sign(bend || 1), path = `M${n(sx)} ${n(sy)}Q${n(ex)} ${n(ey)} ${n(x)} ${n(y)}`;
		T(`arm${S}`, { d: path }); T(`armo${S}`, { d: path, opacity: n(out * 0.85) });
		const W = (a.width ?? 24) / 24, r = p[S === "L" ? "lr" : "rr"];
		T(`hand${S}`, { transform: `translate(${n(x)} ${n(y)}) rotate(${n(r)}) scale(${n(W)}) ${flat < 0.5 ? "translate(0 -4)" : ""}` });
		T(`palm${S}`, { rx: n(mix(13.8, 17, flat)), ry: n(mix(13.4, 11.5, flat)), cy: flat < 0.5 ? "3" : "0" });
	}
	const rise = (k, v, far = 46) => { vis(k, v * 2); T(k, { transform: `translate(0 ${n((1 - ease(v)) * far)})` }); };
	rise("lap", p.lap); rise("book", p.book); rise("term", p.term, 60);
	vis("glow", p.term * (0.34 + 0.1 * sin(s * 7) * sin(s * 2.7)));
	T("cursor", { opacity: s % 1 < 0.55 ? "1" : "0" });
	if (p.page > 0.01) { const k = Math.cos(p.page * PI), x = 170 + 54 * k, lift = sin(p.page * PI) * 22; T("page", { visibility: "inherit", d: `M170 157Q${n(170 + 28 * k)} ${n(148 - lift)} ${n(x)} ${n(152 - lift)}V${n(196 - lift)}Q${n(170 + 28 * k)} ${n(194 - lift)} 170 204Z` }); } else T("page", { visibility: "hidden" });
	vis("scope", p.scope); vis("sweat", p.sweat); vis("tear", p.tear); vis("wave", p.wave > 0.6 ? 0.8 : 0);
	T("sweat", { transform: `translate(0 ${n(((s * 9) % 14) * (p.sweat > 0.9 ? 1 : 0))})` });
	vis("cup", p.cup * 2); T("cup", { transform: `translate(${n(p.Rx - 25)} ${n(p.Ry - 6)}) rotate(${n(-22 * p.tip)}) scale(1.36)` });
	vis("steam", p.steam * 0.9);
	for (const i of [0, 1]) { const u = s * 2.4 + i * 2, x = i * 8 - 4; T(`st${i}`, { d: `M${x} -18Q${n(x + 4 * sin(u))} -23 ${x} -28Q${n(x - 4 * sin(u))} -33 ${n(x + 2 * sin(u))} -38` }); }
	if (p.plane > 0.02) {
		const f = p.fly, x = f ? mix(266, 420, f) : p.Rx + 8, y = f ? 140 - 74 * sin(f * PI * 0.62) : p.Ry - 14, r = f ? -26 + 46 * f : -14;
		vis("plane", p.plane * (f > 0.7 ? 1 - (f - 0.7) / 0.3 : 1)); T("plane", { transform: `translate(${n(x)} ${n(y)}) rotate(${n(r)}) scale(${n(1 - f * 0.25)})` });
		vis("trail", f > 0.06 && f < 0.95 ? 0.7 * (1 - f) : 0); T("trail", { d: `M266 138Q${n(mix(266, 330, f))} ${n(mix(138, 78, f))} ${n(x - 20)} ${n(y + 4)}` });
	} else { vis("plane", 0); vis("trail", 0); }
	vis("zzz", p.zzz);
	if (p.zzz > 0.02) for (const i of [0, 1, 2]) { const k = (s * 0.32 + i / 3) % 1; T(`z${i}`, { transform: `translate(${n(226 + k * 40 + sin(k * 7) * 4)} ${n(92 - k * 62)}) scale(${n(0.55 + k * 0.75)})`, opacity: n(sin(k * PI)) }); }
	const cf = p.conf;
	vis("conf", cf > 0.03 && cf < 1 ? 1 : 0);
	if (cf > 0.03 && cf < 1) CONF.forEach(([dx, dy], i) => { const k = clamp(cf * 1.25 - i * 0.012), u = 1 - (1 - k) ** 3; T(`c${i}`, { transform: `translate(${n(170 + dx * u * 1.25)} ${n(112 + dy * u * 0.72 + 90 * k * k)}) rotate(${n(k * (i % 2 ? 420 : -360))})`, opacity: n(1 - ease((k - 0.62) / 0.38)) }); });
	return o;
}

const attrs = (o) => Object.entries(o).filter(([, v]) => v !== "").map(([k, v]) => `${k}="${v}"`).join(" ");
const fill = (html, f) => html.replace(/data-k="([^"]+)"/g, (_, k) => (f[k] ? attrs(f[k]) : ""));

/** 台面上某个动作的静止画面，完整 SVG 文本。 */
export function still(pack, action = "idle", { theme = "light", t, bg = "", seed = 0, look } = {}) {
	const c = load(pack, seed), p = poseOf(c, action, t ?? holdAt(action), look, t ?? 0);
	if (t === undefined && action === "idle") { p.eo = 1; p.ear = 0; }
	return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 -30 340 246" width="680" height="492">${bg}${fill(markup(c, { theme }), frame(c, p))}</svg>`;
}
const EDGE = { light: ["#1c3a44", 0.5], dark: ["#e6f1f3", 0.34] };
/** 外轮廓的细边：把同一批图形描粗、涂成一个颜色垫在下面。不用滤镜，Safari 里滤镜在小尺寸会糊。w 是边宽（画布单位）。 */
function edge(html, w, [ink, o]) {
	const line = (t) => t.replace(/ (?:fill|stroke|stroke-width|stroke-linejoin|opacity|fill-opacity|stroke-opacity)="[^"]*"/g, "");
	const body = html.replace(/<(g|path|ellipse|circle|rect|line|polyline|polygon)\b([^>]*?)(\/?)>/g, (_, tag, at, end) => {
		const val = (k) => at.match(new RegExp(` ${k}="([^"]*)"`))?.[1];
		if (tag === "g") return `<g${line(at)}${val("fill") === "none" ? ' fill="none"' : ""}>`;
		if (Number(val("opacity") ?? 1) === 0) return `<${tag}${line(at)} fill="none"${end}>`;
		const own = val("stroke") && val("stroke") !== "none" ? Number(val("stroke-width") ?? 1) : 0;
		return `<${tag}${line(at)}${val("fill") === "none" ? ' fill="none"' : ""} stroke-width="${n(own + w * 2)}"${end}>`;
	});
	return `<g opacity="${o}" fill="${ink}" stroke="${ink}" stroke-linejoin="round" aria-hidden="true">${body}</g>`;
}
/** 小头像：只有头，不带动作；表情只跟着三种要紧的状态变。 */
export function avatar(pack, { theme = "light", mood = "idle", size = 64, round = true } = {}) {
	const c = load(pack), p = poseOf(c, "idle", 0);
	Object.assign(p, { eo: 1, ear: 0, hr: 0, hx: 0, lx: 0, ly: 0, by: 0 });
	if (mood === "err") Object.assign(p, { mc: -1, br: 1, ba: 1 });
	if (mood === "done") Object.assign(p, { hap: 1, mo: 0.8 });
	if (mood === "wait") Object.assign(p, { mo: 0.5, br: 0.9, bh: 2 });
	const [x, y, w] = c.avatar.box, art = fill(markup(c, { theme, head: true }), frame(c, p, { head: true }));
	// 所有角色同一条规则：头像不大于 40 像素时带一圈细边，浅色角色不会融进底色；大了轮廓本来就清楚，不描
	const line = size <= 40 ? edge(art, 0.7 * w / size, EDGE[theme]) : "";
	return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="${x} ${y} ${w} ${w}" width="${size}" height="${size}" aria-hidden="true"${round ? ' style="display:block;border-radius:50%;overflow:hidden"' : ""}>${line}${art}</svg>`;
}

/* ───────────── 浏览器里播放 ───────────── */

const live = new Set();
/** 同一页上的角色错开：一个刚做过大动作，别的等它做完再过几秒。 */
let lastBig = 0;
const myTurn = (now) => { if (now - lastBig < 9000) return false; lastBig = now; return true; };
let raf = 0, io = null;
export const stats = { frames: 0, ms: 0, running: 0 };
function loop(now) {
	raf = 0; let need = Infinity; stats.running = 0;
	for (const a of live) {
		if (!a.shown || a.still) continue;
		stats.running++;
		// 换动作时每帧画；眨眼、抖耳朵、转眼睛和干活时约 30 帧；安静呼吸时约 15 帧，一帧挪不到 0.3 像素，看不出差别
		const every = a.blendK < 1 ? 0 : a.calm ? 64 : 32, left = a.drawn + every - now;
		if (left > 3) { need = Math.min(need, left); continue; }
		const t0 = performance.now(); a.tick(now); a.drawn = now; stats.ms += performance.now() - t0; stats.frames++;
		need = Math.min(need, a.blendK < 1 ? 0 : a.calm ? 64 : 32);
	}
	if (need < Infinity) next(need);
}
let timer = 0;
/** 两帧之间真的歇着，不让浏览器每秒空跑 60 次。 */
function next(ms) { if (document.hidden) return; if (ms < 12) { raf ||= requestAnimationFrame(loop); return; } timer = setTimeout(() => { timer = 0; raf ||= requestAnimationFrame(loop); }, ms - 8); }
const wake = () => { if (document.hidden) return; clearTimeout(timer); timer = 0; raf ||= requestAnimationFrame(loop); };
if (typeof document !== "undefined") document.addEventListener("visibilitychange", wake);

/** 台面上的一个角色。host 是容器；看不见、页面在后台、或开了减少动态效果时一帧也不画。 */
export class Actor {
	constructor(host, pack, { theme = "light", reduce = false, seed = Math.random() * 7, idle = true } = {}) {
		this.host = host; this.pack = pack; this.c = load(pack, seed); this.reduce = reduce; this.look = { x: 0, y: 0, on: 0 }; this.to = { x: 0, y: 0 };
		this.base = "idle"; this.action = "idle"; this.t0 = performance.now(); this.blendK = 1; this.drawn = 0; this.shown = true; this.idleOn = idle; this.nextIdle = this.t0 + 9000 + Math.random() * 9000; this.restSince = this.t0;
		this.setTheme(theme);
		if (typeof IntersectionObserver !== "undefined") {
			io ??= new IntersectionObserver((es) => { for (const e of es) { e.target.__actor.shown = e.isIntersecting; } wake(); });
			host.__actor = this; io.observe(host);
		}
		live.add(this); wake();
	}
	get still() { return this.reduce || this.paused; }
	set pause(v) { this.paused = !!v; if (!v) wake(); }
	setTheme(theme) {
		this.theme = theme;
		this.host.innerHTML = `<svg viewBox="0 0 340 216" aria-hidden="true" style="display:block;width:100%;height:100%;overflow:visible;${themeVars(this.pack, theme)}">${markup(this.c, { theme, vars: true })}</svg>`;
		this.nodes = {}; this.prev = {};
		for (const el of this.host.querySelectorAll("[data-k]")) this.nodes[el.dataset.k] = el;
		this.paint(performance.now());
	}
	/** 有这个动作就用，没有就退回；null 表示不播。 */
	resolve(a) { const off = this.pack.without ?? []; while (a && off.includes(a)) a = FALLBACK[a]; return a; }
	/** 换成某个持续的状态或动作。 */
	set(a) { a = this.resolve(a) ?? "idle"; if (a === this.base && !ONCE[this.action]) return; this.base = a; this.restSince = performance.now(); this.go(a); }
	/** 播一遍，然后回到底下的状态。 */
	once(a) { a = this.resolve(a); if (a) this.go(a); }
	go(a) {
		const now = performance.now();
		this.from = this.pose ?? poseOf(this.c, this.action, now - this.t0, this.look, now);
		this.action = a; this.t0 = now; this.blendK = this.reduce ? 1 : 0; this.blendAt = now;
		if (this.reduce) this.paint(now); else wake();
	}
	poke() { if (this.action === "sleep") this.set("idle"); this.once("poke"); }
	aim(x, y) { this.to = { x: clamp(x, -1, 1), y: clamp(y, -1, 1) }; this.aimed = performance.now(); if (this.action === "sleep" && Math.hypot(x, y) < 0.5) this.restSince = performance.now(); }
	tick(now) {
		const dur = ONCE[this.action];
		if (dur && now - this.t0 > dur && this.base !== this.action) this.go(this.base);
		else if (dur && now - this.t0 > dur) { this.base = "idle"; this.go("idle"); }
		// 闲着：隔一阵来一个小动作，久了睡着
		if (this.idleOn && this.base === "idle" && this.action === "idle") {
			if (now - this.restSince > (this.sleepAfter ?? 90000)) this.go(this.resolve("sleep"));
			else if (now > this.nextIdle && myTurn(now)) { const l = ["stretch", "sip", "yawn"].filter((x) => x !== this.lastIdle && this.resolve(x)); this.lastIdle = l[Math.floor(Math.random() * l.length)]; if (this.lastIdle) this.once(this.lastIdle); this.nextIdle = now + 22000 + Math.random() * 26000; }
		}
		const dt = Math.min(120, now - (this.lastTick ?? now)); this.lastTick = now; const k = 1 - 0.994 ** dt;
		this.look.x += (this.to.x - this.look.x) * k; this.look.y += (this.to.y - this.look.y) * k;
		if (now - (this.aimed ?? -1e9) > 2600) this.to = { x: 0, y: 0 };
		this.look.on += ((Math.hypot(this.to.x, this.to.y) > 0.05 ? 1 : 0) - this.look.on) * 0.1;
		this.blendK = clamp((now - (this.blendAt ?? 0)) / (this.action === "poke" ? 130 : 340));
		this.paint(now);
	}
	paint(now) {
		let p = poseOf(this.c, this.action, this.reduce ? holdAt(this.action) : now - this.t0, this.look, this.reduce ? 0 : now);
		if (this.reduce) p.eo = this.action === "sleep" ? p.eo : 1;
		if (this.blendK < 1 && this.from) p = blend(this.from, p, this.blendK);
		this.pose = p;
		this.calm = (this.action === "idle" || this.action === "sleep") && p.eo > 0.995 !== (this.action === "sleep") && Math.abs(p.ear - (this.action === "sleep" ? 9 : 0)) < 0.5 && Math.abs(p.lx - (this.lastLx ?? 0)) < 0.12; this.lastLx = p.lx;
		const f = frame(this.c, p);
		for (const k in f) {
			const el = this.nodes[k]; if (!el) continue;
			const was = (this.prev[k] ??= {});
			for (const a in f[k]) if (was[a] !== f[k][a]) { was[a] = f[k][a]; f[k][a] === "" ? el.removeAttribute(a) : el.setAttribute(a, f[k][a]); }
		}
	}
	destroy() { live.delete(this); io?.unobserve(this.host); this.host.innerHTML = ""; }
}

/** 图片可以只给一张，也可以给 [浅色, 深色]。 */
const srcOf = (v, theme) => (Array.isArray(v) ? v[theme === "dark" ? 1 : 0] : v);
/** 图片角色的小头像：没给就从 idle 第一帧裁头部。 */
export function frameAvatar(pack, { theme = "light", size = 64 } = {}) {
	if (pack.avatar?.src) return `<img src="${srcOf(pack.avatar.src, theme)}" width="${size}" height="${size}" alt="" style="border-radius:50%;object-fit:cover;display:block">`;
	const f = pack.frames.idle, [x, y, w] = pack.avatar?.box ?? [76, -6, 188], k = size / w, c = theme === "dark" ? "rgb(230 241 243/.34)" : "rgb(28 58 68/.5)";
	const line = size <= 40 ? `filter:${["1px 0", "-1px 0", "0 1px", "0 -1px"].map((d) => `drop-shadow(${d.replace("1px", ".5px")} 0 ${c.replace(theme === "dark" ? ".34" : ".5", theme === "dark" ? ".2" : ".3")})`).join(" ")};` : "";
	return `<span style="display:block;${line}width:${size}px;height:${size}px;border-radius:50%;background:url(${srcOf(f.src, theme)}) ${n(-x * k)}px ${n(-(y + 30) * k)}px/${n(340 * f.n * k)}px ${n(246 * k)}px no-repeat"></span>`;
}

/** 图片角色：每个动作一条帧。没有部件可动，轻微动作只能是整个人微微起伏、倾斜，加上闪一下闭眼那帧。 */
export class FrameActor {
	constructor(host, pack, { theme = "light", seed = Math.random() * 7, reduce = false, idle = true } = {}) {
		this.host = host; this.theme = theme; this.pack = pack; this.c = { seed }; this.reduce = reduce; this.idleOn = idle; this.base = "idle"; this.action = "idle"; this.t0 = performance.now(); this.blendK = 1; this.drawn = 0; this.shown = true; this.nextIdle = this.t0 + 9000 + Math.random() * 9000; this.restSince = this.t0;
		host.innerHTML = '<div style="position:absolute;left:0;right:0;bottom:0;top:-13.9%;transform-origin:50% 95.9%"><i></i><i></i></div>';
		this.body = host.firstElementChild; this.lay = [...this.body.children]; this.top = 0;
		for (const el of this.lay) el.style.cssText = "position:absolute;inset:0;background-repeat:no-repeat";
		for (const a of Object.values(pack.frames)) new Image().src = srcOf(a.src, this.theme);
		if (typeof IntersectionObserver !== "undefined") { io ??= new IntersectionObserver((es) => { for (const e of es) e.target.__actor.shown = e.isIntersecting; wake(); }); host.__actor = this; io.observe(host); }
		this.show("idle"); live.add(this); this.tick(this.t0); wake();
	}
	get still() { return this.reduce || this.paused; }
	set pause(v) { this.paused = !!v; if (!v) wake(); }
	setTheme(theme) { this.theme = theme; this.show(this.action); }
	resolve(a) { while (a && !this.pack.frames[a]) a = FALLBACK[a]; return a; }
	show(a) {
		const f = this.pack.frames[a]; this.top ^= 1;
		const up = this.lay[this.top], dn = this.lay[this.top ^ 1];
		up.style.backgroundImage = `url(${srcOf(f.src, this.theme)})`; up.style.backgroundSize = `${f.n * 100}% 100%`; up.style.opacity = 1; dn.style.opacity = 0;
		up.style.transition = "opacity .12s"; dn.style.transition = "opacity .2s .08s"; this.f = f;
	}
	set(a) { a = this.resolve(a) ?? "idle"; if (a === this.base && !ONCE[this.action]) return; this.base = a; this.restSince = performance.now(); this.go(a); }
	once(a) { a = this.resolve(a); if (a) this.go(a); }
	go(a) { this.action = a; this.t0 = performance.now(); this.show(a); if (this.reduce) this.tick(this.t0); wake(); }
	poke() { if (this.action === "sleep") this.set("idle"); this.once("poke"); }
	aim() {}
	tick(now) {
		const f = this.f, a = this.action, L = life(this.c, now), t = now - this.t0, dur = f.n * (f.ms ?? 130);
		if (ONCE[a] && t > dur * (a === "done" ? 2 : 1)) { this.go(this.base === a ? (this.base = "idle") : this.base); return; }
		if (this.idleOn && this.base === "idle" && a === "idle") {
			if (now - this.restSince > (this.sleepAfter ?? 90000)) this.go(this.resolve("sleep"));
			else if (now > this.nextIdle && myTurn(now)) { const l = ["stretch", "sip", "yawn"].filter((x) => this.resolve(x)); if (l.length) this.once(l[Math.floor(Math.random() * l.length)]); this.nextIdle = now + 22000 + Math.random() * 26000; }
		}
		// 空闲只用第一帧，眨眼借用闭眼那帧；睡着停在趴下那几帧里
		const i = this.reduce ? (f.hold ?? 0) : a === "idle" ? (L.shut > 0.4 ? f.blink ?? 0 : 0) : a === "sleep" ? Math.min(f.n - 1, t < dur / 2 ? Math.floor(t / 130) : f.hold ?? 4) : Math.floor(t / (f.ms ?? 130)) % f.n;
		this.calm = a === "idle" && L.shut === 0;
		const lay = this.lay[this.top]; lay.style.backgroundPosition = `${f.n > 1 ? (i / (f.n - 1)) * 100 : 0}% 0`;
		this.body.style.transform = this.reduce ? "" : `rotate(${n(L.lean * 1.1)}deg) scale(${n(1 - (L.by - 1) * 0.002)}, ${(1 + (L.sq - 1) * 3).toFixed(4)})`;
	}
	destroy() { live.delete(this); io?.unobserve(this.host); this.host.innerHTML = ""; }
}
/** 按角色包的种类挑播放器。 */
export const play = (host, pack, o) => (pack.frames ? new FrameActor(host, pack, o) : new Actor(host, pack, o));
