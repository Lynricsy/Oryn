// 分层角色播放器：部件（矢量或位图）先画成贴图，再按网格弯曲、跟随。角色包只有数据，没有脚本。
const PI = Math.PI, sin = Math.sin, cos = Math.cos, D2R = PI / 180;
const clamp = (v, a = 0, b = 1) => Math.min(b, Math.max(a, v)), mix = (a, b, k) => a + (b - a) * k, ease = (k) => ((k = clamp(k)), k * k * (3 - 2 * k));
const back = (k) => ((k = clamp(k)), 1 + 2.2 * (k - 1) ** 3 + 1.2 * (k - 1) ** 2);
const env = (t, a, b, end) => ease(t / a) * (1 - ease((t - b) / (end - b)));
const rnd = (s, i) => { const v = sin(s * 91.7 + i * 127.1 + 11.3) * 43758.5453; return v - Math.floor(v); };
const slot = (s, t, base, sp) => { let i = Math.floor(t / base); const st = (j) => j * base + rnd(s, j) * sp; if (t < st(i)) i--; return { i, at: t - st(i), len: st(i + 1) - st(i) }; };
export const VIEW = { x: 0, y: -30, w: 340, h: 246, desk: 206 };
export const ONCE = { done: 3000, stretch: 3600, sip: 5600, poke: 1100, look: 2600 };
export const LABEL = { idle: "空闲", run: "在做", wait: "等你", err: "出错", done: "做完", think: "思考", stretch: "伸懒腰", sip: "喝茶", sleep: "睡着", poke: "被点" };
const HOLD = { idle: 400, run: 1500, wait: 1330, err: 1600, done: 700, think: 1600, stretch: 1700, sip: 2700, sleep: 4000, poke: 260 };

/* ── 一直都在的轻微动作 ── */
function life(k, lt) {
	const s = lt / 1000 + k * 17, o = {}, br = sin(s * 1.62 + 0.9 * sin(s * 0.137 + k));
	o.by = (0.62 + 0.16 * sin(s * 0.21 + k * 2)) * (br + 1); o.lean = 0.45 * sin(s * 0.41 + k) + 0.3 * sin(s * 0.173 + k * 3);
	o.hr = 1.1 * sin(s * 0.37 + k * 1.7) + 0.7 * sin(s * 0.223 + k * 5); o.yaw = 0; o.pitch = 0;
	o.tail = 5 * sin(s * 0.93 + 0.8 * sin(s * 0.19)) + 2.4 * sin(s * 0.41 + k); o.wind = 0.7 * sin(s * 0.83 + k) + 0.5 * sin(s * 1.31 + 2 * k);
	const b = slot(k + 1, lt, 4000, 2400), sh = (x) => (x > 0 && x < 190 ? sin((x / 190) * PI) ** 0.7 : 0);
	o.shut = Math.max(sh(b.at), rnd(k + 2, b.i) < 0.22 ? sh(b.at - 260) : 0);
	const e = slot(k + 3, lt, 6800, 3800), q = e.at < 460 ? sin((e.at / 460) * PI * 2) * 5.5 * (1 - e.at / 460) : 0, side = rnd(k + 5, e.i);
	o.earL = side < 0.65 ? q : 0; o.earR = side > 0.35 ? q : 0;
	const g = slot(k + 6, lt, 3600, 2200), aim = (i) => (rnd(k + 7, i) < 0.45 ? [0, 0] : [(rnd(k + 8, i) - 0.5) * 2, (rnd(k + 9, i) - 0.55) * 1.5]);
	const [ax, ay] = aim(g.i - 1), [bx, by] = aim(g.i), m = ease(g.at / 240), slow = ease((g.at - 90) / 900);
	o.lx = mix(ax, bx, m); o.ly = mix(ay, by, m); o.yaw = mix(ax, bx, slow) * 0.55; o.pitch = mix(ay, by, slow) * 0.4;
	return o;
}
/* ── 某个动作在 t 毫秒时想要的姿势 ── */
const base = () => ({ hx: 0, hy: 0, hr: 0, yaw: 0, pitch: 0, lean: 0, by: 0, jump: 0, sq: 0, eyeL: 1, eyeR: 1, wide: 0, lx: 0, ly: 0, blush: 0, browY: 0, browA: 0, earL: 0, earR: 0, tail: 0, tailLift: 0, wind: 0, LX: 0, LY: 0, LR: 0, RX: 0, RY: 0, RR: 0, lap: 0, cup: 0, tip: 0, steam: 0, zzz: 0, conf: -1, sweat: 0, tears: 0, glow: 0, wave: 0, dots: 0, puff: 0, L: "rest", R: "rest", eye: "open", mouth: "rest" });
export function want(a, t, lt, k) {
	const p = base(), L = life(k, lt), s = t / 1000, calm = a === "sleep" ? 0.35 : ONCE[a] ? 0.55 : 1;
	Object.assign(p, { by: L.by, lean: L.lean * calm, hr: L.hr * calm, yaw: L.yaw * calm, pitch: L.pitch * calm, tail: L.tail, wind: L.wind, lx: L.lx, ly: L.ly, earL: L.earL, earR: L.earR });
	let blink = 1 - L.shut;
	switch (a) {
		case "run": {
			const beat = s * 11, look = t % 5200 > 4300 ? 1 : 0, on = 1 - look;
			Object.assign(p, { lap: 1, glow: 0, L: "rest", R: "rest", LX: 15, RX: -15, LY: -9 - Math.max(0, sin(beat)) * 4.5 * on, RY: -9 - Math.max(0, sin(beat + PI)) * 4.5 * on, hy: 4 + sin(beat / 2) * 0.35 * on, pitch: look ? -0.5 : 0.85, yaw: sin(s * 1.1) * 0.35 * on + look * 0.5, ly: look ? -0.9 : 1.05, lx: sin(s * 1.9) * 0.7 * on + look * 0.7, hr: look ? 4 : sin(s * 0.8) * 1.2, tail: sin(s * 2.1) * 8, browY: look ? 2.5 : 0, mouth: look ? "o" : "rest", earL: p.earL - 3, earR: p.earR - 3 });
			break;
		}
		case "wait": {
			const on = t % 4400 < 2500 ? 1 : 0.18, w = sin(s * 9.2), inn = back(t / 420);
			Object.assign(p, { R: "wave", RR: (w * 13 * on + 2) * inn, RY: (1 - inn) * 8 - Math.abs(w) * on, hr: -5 + sin(s * 2.1) * 1.6, yaw: 0.45, pitch: -0.35, lx: 0, ly: -0.15, browY: 2.6, mouth: on > 0.5 ? "open" : "rest", tail: sin(s * 4.2) * 8 * (0.45 + on * 0.55), wave: on > 0.5 ? 1 : 0, lean: -1.2, earL: p.earL - 5, earR: p.earR - 5 });
			break;
		}
		case "err": {
			const sh = t < 800 ? sin(t / 34) * (1 - t / 800) * 2.4 : 0, peek = t % 5000 > 3400 && t % 5000 < 4600 ? 1 : 0;
			Object.assign(p, { L: "cover", R: "cover", hx: sh, hy: 7 + sin(s * 1.3) * 0.6, hr: -3 + sin(s * 0.8) * 1.4, pitch: 0.7, yaw: peek ? 0.35 : -0.3, lx: peek ? 0.7 : -0.6, ly: peek ? -0.6 : 0.8, browY: 2.4, browA: 1.5, earL: 34, earR: 34, tail: sin(s * 1.2) * 3, tailLift: -26, sweat: 1, tears: 1, mouth: "sad", LY: 8 + sin(s * 1.6) * 0.8, RY: 8 + sin(s * 1.6 + 0.4) * 0.8, sq: -0.012 });
			blink = Math.min(blink, 0.93);
			break;
		}
		case "done": {
			const e = env(t, 260, 2500, 3000), ph = (t - 180) / 560, hop = t > 180 && t < 2420 ? Math.abs(sin(ph * PI)) : 0, land = t > 180 && t < 2500 ? Math.max(0, 1 - Math.abs((ph % 1) - 0.02) * 9) : 0, ant = t < 180 ? sin((t / 180) * PI) : 0, w = sin(s * 11);
			Object.assign(p, { L: e > 0.4 ? "wave" : "rest", R: e > 0.4 ? "wave" : "rest", LR: (w * 7 + 4) * e, RR: (w * 7 - 4) * e, LY: -5 * e, RY: -5 * e, jump: -hop * 11 * e, sq: -0.05 * ant - 0.04 * land * e + 0.022 * hop * e, hr: sin(s * 5.6) * 4.5 * e, pitch: -0.5 * e, eye: e > 0.35 ? "happy" : "open", mouth: e > 0.2 ? "open" : "rest", conf: t, tail: sin(s * 11) * 12 * e, tailLift: 9 * e, blush: 0.8 * e, earL: -9 * hop, earR: -9 * hop });
			break;
		}
		case "think": {
			const tap = Math.floor(s / 0.42) % 7 < 2 ? sin(((s % 0.42) / 0.42) * PI) : 0;
			Object.assign(p, { R: "think", RY: -tap * 1.6, hr: -6 + sin(s * 0.9) * 1.6, yaw: -0.65, pitch: -0.55, lx: -0.8 + sin(s * 0.7) * 0.25, ly: -1, browY: 2.2, browA: -0.25, mouth: "o", dots: 1, tail: sin(s * 1.3) * 7, earL: p.earL + 2, earR: p.earR - 7 });
			break;
		}
		case "stretch": {
			const e = env(t, 900, 2350, 3500), q = sin(s * 27) * 0.7 * clamp((t - 1000) / 300) * (t < 2300 ? 1 : 0), ant = t < 420 ? sin((t / 420) * PI) : 0;
			Object.assign(p, { L: e > 0.35 ? "wave" : "rest", R: e > 0.35 ? "wave" : "rest", LY: -15 * e + ant * 2, RY: -19 * e + ant * 2, LR: -15 * e + q, RR: 15 * e + q, sq: 0.045 * e - 0.02 * ant, hy: -3 * e + ant * 2.5, hr: -7 * e, pitch: -0.7 * e, eye: e > 0.4 ? "closed" : "open", mouth: e > 0.35 ? "o" : "rest", earL: 15 * e + q * 2, earR: 15 * e + q * 2, tail: q * 2, tailLift: 13 * e });
			break;
		}
		case "sip": {
			const up = env(t, 520, 4900, 5500), dr = ease((t - 1500) / 520) * (1 - ease((t - 3300) / 520)), sigh = t > 3900 && t < 4900 ? 1 : 0;
			Object.assign(p, { L: up > 0.3 ? "hold" : "rest", R: up > 0.3 ? "hold" : "rest", cup: up, tip: dr, steam: up * (1 - dr), LY: -22 * dr, RY: -22 * dr, LX: 1.5 * dr, RX: -1.5 * dr, hr: sigh ? 5 : 0, pitch: mix(0.55, -0.6, dr) * up, hy: 1.5 * up - 2 * dr, ly: 0.8 * up * (1 - dr), eye: dr > 0.55 || sigh ? "happy" : "open", blush: ease((t - 3300) / 500) * up, mouth: sigh ? "open" : "rest", tail: sin(s * 2) * (5 + sigh * 7) });
			break;
		}
		case "sleep": {
			const b = sin(s * 1.02), tw = t % 6900;
			Object.assign(p, { hy: 25 + b * 1.5, hr: -10, hx: -4, by: b * 0.9 + 0.9, eye: "closed", mouth: "rest", zzz: 1, earL: 12, earR: 12 + (tw < 380 ? sin((tw / 380) * PI * 2) * -11 : 0), tail: b * 2.5, tailLift: -9, blush: 0.25, LX: 4, RX: -4, lx: 0, ly: 0 });
			blink = 1;
			break;
		}
		case "poke": {
			const q = clamp(t / 1100), j = sin(q * PI * 3.4) * (1 - q);
			Object.assign(p, { sq: -0.065 * j, hy: 4 * j, eye: q < 0.62 ? "wince" : "open", wide: q >= 0.62 ? 0.8 : 0, mouth: q < 0.62 ? "sad" : "open", blush: 1 - q * 0.6, earL: -16 * (1 - q), earR: -16 * (1 - q), hr: sin(q * 17) * 5 * (1 - q), tailLift: 16 * (1 - q), tail: sin(q * 30) * 9 * (1 - q), puff: 1 - q });
			break;
		}
	}
	if (a === "err") p.eye = "sad";
	p.eyeL = p.eyeR = p.eye === "open" ? blink * (1 + p.wide * 0.07) : 1;
	return p;
}

/* ── 弹簧：主要动作略带回弹，头发、尾巴、袖子晚一拍 ── */
const DRIVE = { hx: 150, hy: 150, hr: 120, yaw: 90, pitch: 90, lean: 90, sq: 420, tail: 60, tailLift: 55, LX: 220, LY: 260, LR: 240, RX: 220, RY: 260, RR: 240, browY: 260, browA: 260, earL: 320, earR: 320, lap: 120, cup: 200, glow: 40, blush: 40, tears: 60, sweat: 80, lx: 700, ly: 700 };
const ZETA = { sq: 0.42, hr: 0.62, hx: 0.6, hy: 0.62, tail: 0.5, tailLift: 0.42, earL: 0.38, earR: 0.38, LR: 0.55, RR: 0.55, lap: 0.8, blush: 1, glow: 1, yaw: 0.75, pitch: 0.75, lx: 1, ly: 1 };
const spring = (o, to, k, z, dt) => { o.v += ((to - o.x) * k - o.v * 2 * z * Math.sqrt(k)) * dt; o.x += o.v * dt; };

let GL = null;
function gl() {
	if (GL) return GL;
	const cv = document.createElement("canvas"), g = cv.getContext("webgl2", { alpha: true, premultipliedAlpha: true, antialias: false, preserveDrawingBuffer: false });
	if (!g) return null;
	const sh = (t, s) => { const o = g.createShader(t); g.shaderSource(o, s); g.compileShader(o); if (!g.getShaderParameter(o, g.COMPILE_STATUS)) throw Error(g.getShaderInfoLog(o)); return o; };
	const pr = g.createProgram();
	g.attachShader(pr, sh(g.VERTEX_SHADER, `#version 300 es
in vec2 p;in vec2 u;in vec2 c;uniform vec4 v;out vec2 U;out vec2 C;out float Y;void main(){U=u;C=c;Y=p.y;gl_Position=vec4((p.x-v.x)/v.z*2.-1.,1.-(p.y-v.y)/v.w*2.,0.,1.);}`));
	g.attachShader(pr, sh(g.FRAGMENT_SHADER, `#version 300 es
precision mediump float;in vec2 U;in vec2 C;in float Y;uniform sampler2D t;uniform sampler2D m;uniform float a;uniform float k;uniform float d;uniform vec4 tint;out vec4 o;void main(){vec4 q=texture(t,U);if(k>.5){vec2 z=step(vec2(0.),C)*step(C,vec2(1.));q*=texture(m,C).a*z.x*z.y;}q.rgb=mix(q.rgb,tint.rgb*q.a,tint.a);o=q*a*(1.-smoothstep(d-.25,d+.25,Y));}`));
	g.linkProgram(pr); g.useProgram(pr);
	const U = Object.fromEntries(["v", "t", "m", "a", "k", "d", "tint"].map((n) => [n, g.getUniformLocation(pr, n)])), A = ["p", "u", "c"].map((n) => g.getAttribLocation(pr, n));
	g.uniform1i(U.t, 0); g.uniform1i(U.m, 1); g.enable(g.BLEND); g.blendFunc(g.ONE, g.ONE_MINUS_SRC_ALPHA); g.pixelStorei(g.UNPACK_PREMULTIPLY_ALPHA_WEBGL, true);
	const vb = g.createBuffer(), ib = g.createBuffer(); g.bindBuffer(g.ARRAY_BUFFER, vb); g.bindBuffer(g.ELEMENT_ARRAY_BUFFER, ib);
	A.forEach((l, i) => { g.enableVertexAttribArray(l); g.vertexAttribPointer(l, 2, g.FLOAT, false, 24, i * 8); });
	return (GL = { cv, g, U });
}
const loadImg = (src) => new Promise((ok, no) => { const im = new Image(); im.onload = () => ok(im); im.onerror = () => no(Error("贴图打不开")); im.src = src; });

/** 读角色包，画好贴图。scale 是每个画布单位多少像素。 */
export async function prepare(pack, scale = 3) {
	const { g } = gl(), tex = {}; let bytes = 0;
	await Promise.all(Object.entries(pack.parts).map(async ([id, p]) => {
		const [x, y, w, h] = p.box, W = Math.max(2, Math.ceil(w * scale)), H = Math.max(2, Math.ceil(h * scale));
		const src = p.img ?? `data:image/svg+xml;charset=utf-8,${encodeURIComponent(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="${x} ${y} ${w} ${h}" width="${W}" height="${H}">${p.svg}</svg>`)}`;
		const im = await loadImg(src), c = document.createElement("canvas"); c.width = W; c.height = H; c.getContext("2d").drawImage(im, 0, 0, W, H);
		const t = g.createTexture(); g.bindTexture(g.TEXTURE_2D, t); g.texImage2D(g.TEXTURE_2D, 0, g.RGBA, g.RGBA, g.UNSIGNED_BYTE, c); g.generateMipmap(g.TEXTURE_2D);
		g.texParameteri(g.TEXTURE_2D, g.TEXTURE_MIN_FILTER, g.LINEAR_MIPMAP_LINEAR); g.texParameteri(g.TEXTURE_2D, g.TEXTURE_WRAP_S, g.CLAMP_TO_EDGE); g.texParameteri(g.TEXTURE_2D, g.TEXTURE_WRAP_T, g.CLAMP_TO_EDGE);
		bytes += W * H * 5.33; const [nx, ny] = p.mesh ?? (p.bend || p.sheet ? [5, 9] : [1, 1]);
		const idx = []; for (let j = 0; j < ny; j++) for (let i = 0; i < nx; i++) { const q = j * (nx + 1) + i; idx.push(q, q + 1, q + nx + 1, q + 1, q + nx + 2, q + nx + 1); }
		tex[id] = { t, nx, ny, idx: new Uint16Array(idx), v: new Float32Array((nx + 1) * (ny + 1) * 6) };
	}));
	const sm = pack.small && (await loadImg(pack.small.img ?? `data:image/svg+xml;charset=utf-8,${encodeURIComponent(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" width="256" height="256">${pack.small.svg}</svg>`)}`));
	return { pack, tex, bytes, scale, small: sm };
}

export class Sim {
	constructor(pack, seed = 1) { this.pack = pack; this.seed = seed; this.s = {}; this.b = {}; this.t = 0; this.a = "idle"; this.at = 0; this.look = [0, 0, 0]; this.arm = { L: { now: "rest", k: 1 }, R: { now: "rest", k: 1 } }; this.eyeA = "open"; this.mouthA = "rest"; this.mk = 1; this.warm(); }
	warm() { const s = this.s; for (const [k, v] of Object.entries(want("idle", 0, 0, this.seed))) if (typeof v === "number") s[k] = { x: v, v: 0 }; for (let i = 0; i < 90; i++) this.step(1 / 60); this.at = this.t; }
	go(a) { this.a = a; this.at = this.t; }
	step(dt) {
		this.t += dt; const lt = this.t * 1000, w = (this.w = want(this.a, (this.t - this.at) * 1000, lt, this.seed)), s = this.s;
		const [mx, my, on] = this.look; if (on) { w.lx = mix(w.lx, mx, on); w.ly = mix(w.ly, my, on); w.yaw = mix(w.yaw, mx * 0.9, on); w.pitch = mix(w.pitch, my * 0.8, on); }
		const pr = { hr: s.hr.x + s.lean.x, hx: s.hx.x + s.yaw.x * 3, y: s.jump.x + s.hy.x };
		for (const k in s) { const K = DRIVE[k]; if (K) spring(s[k], w[k], K, ZETA[k] ?? 0.72, dt); else { s[k].x = w[k]; } }
		const vr = (s.hr.x + s.lean.x - pr.hr) / dt, vx = (s.hx.x + s.yaw.x * 3 - pr.hx) / dt, vy = (s.jump.x + s.hy.x - pr.y) / dt;
		// 每个会弯的部件两节弹簧：根部先动，尖端晚一拍
		for (const [id, p] of Object.entries(this.pack.parts)) {
			const f = p.bend ?? p.sheet; if (!f) continue;
			const b = (this.b[id] ??= { a: { x: 0, v: 0 }, c: { x: 0, v: 0 }, h: 0 }), soft = f.soft ?? 1, ph = (p.box[0] * 0.037 + p.box[1] * 0.021) % 6;
			const lag = p.on === "head" ? -vr * 0.075 - vx * 0.11 : -s.lean.v * 0.2, idle = (f.idle ?? 1) * (sin(this.t * 1.17 + ph) * 0.9 + sin(this.t * 0.61 + ph * 2.1) * 0.8 + s.wind.x * 0.5), bounce = (f.side ?? 0) * vy * 0.05;
			let to = (lag + bounce) * soft + idle, k = f.k ?? 70;
			if (f.ch) to += s[f.ch].x * (f.gain ?? 1);
			if (f.lift) to += s.tailLift.x * f.lift;
			spring(b.a, to, k, f.z ?? 0.34, dt); spring(b.c, b.a.x * 1.25, k * 0.42, 0.3, dt);
		}
		for (const S of ["L", "R"]) { const m = this.arm[S], to = w[S]; if (m.now !== to) { m.was = m.now; m.now = to; m.k = 0; } m.k = Math.min(1, m.k + dt / 0.2); }
		this.eyeA = w.eye; if (this.mouthA !== w.mouth) { this.mouthA = w.mouth; this.mk = 0; } this.mk = Math.min(1, this.mk + dt / 0.14);
	}
	run(ms) { for (let q = Math.round(ms / 1000 * 120); q > 0; q--) this.step(1 / 120); return this; }
}

const rot = (x, y, px, py, a) => { const c = cos(a), s = sin(a), dx = x - px, dy = y - py; return [px + dx * c - dy * s, py + dx * s + dy * c]; };
/** 画一帧到 ctx（2D 画布）。 */
export function draw(ctx, ready, sim, { desk = VIEW.desk, view = [VIEW.x, VIEW.y, VIEW.w, VIEW.h], eyeScale = 1 } = {}) {
	const { g, cv, U } = gl(), { pack, tex } = ready, S = sim.s, v = (k) => S[k].x, W = ctx.canvas.width, H = ctx.canvas.height, R = pack.rig, T = sim.t;
	if (cv.width < W || cv.height < H) { cv.width = Math.max(cv.width, W); cv.height = Math.max(cv.height, H); }
	g.viewport(0, cv.height - H, W, H); g.clearColor(0, 0, 0, 0); g.clear(g.COLOR_BUFFER_BIT); g.uniform4f(U.v, ...view);
	const [nx, ny] = R.neck, [fx, fy] = R.face, hrot = (v("hr") + v("lean")) * D2R, yaw = v("yaw"), pit = v("pitch"), sq = v("sq"), by = v("by"), jump = v("jump");
	const body = (x, y, pin = 1) => { const u = clamp((desk - y) / 60) * pin; y -= by * u; x += v("lean") * u * 0.9; return [170 + (x - 170) * (1 - sq * 0.8), desk + (y - desk) * (1 + sq) + jump]; };
	const head = (x, y, d) => {
		x += yaw * (d * 3.1 + 1.2) ; y += pit * (d * 2.5 + 1) ; x = fx + (x - fx) * (1 - Math.abs(yaw) * 0.018);
		[x, y] = rot(x + v("hx") + v("lean") * 1.2, y + v("hy"), nx, ny, hrot); return body(x, y);
	};
	const quad = (id, map, o = {}) => {
		const p = pack.parts[id], q = tex[id]; if (!q || (o.a ?? 1) < 0.01) return;
		const [bx, byy, bw, bh] = p.box; let n = 0;
		for (let j = 0; j <= q.ny; j++) for (let i = 0; i <= q.nx; i++) {
			const u = i / q.nx, w = j / q.ny, [x, y] = map(bx + u * bw, byy + w * bh);
			q.v[n++] = x; q.v[n++] = y; q.v[n++] = u; q.v[n++] = w;
			if (o.clip) { const [cx, cy, cw, ch] = pack.parts[o.clip].box, [ox, oy, k, yb] = o.co; q.v[n++] = (bx + u * bw + ox - cx) / cw; q.v[n++] = (yb + (byy + w * bh + oy - yb) / k - cy) / ch; } else { q.v[n++] = 0; q.v[n++] = 0; }
		}
		g.activeTexture(g.TEXTURE0); g.bindTexture(g.TEXTURE_2D, q.t); g.uniform1f(U.k, o.clip ? 1 : 0); if (o.clip) { g.activeTexture(g.TEXTURE1); g.bindTexture(g.TEXTURE_2D, tex[o.clip].t); }
		g.uniform1f(U.a, o.a ?? 1); g.uniform1f(U.d, o.free ? 999 : desk + 0.3); g.uniform4f(U.tint, ...(o.tint ?? [0, 0, 0, 0]));
		g.bufferData(g.ARRAY_BUFFER, q.v, g.DYNAMIC_DRAW); g.bufferData(g.ELEMENT_ARRAY_BUFFER, q.idx, g.DYNAMIC_DRAW); g.drawElements(g.TRIANGLES, q.idx.length, g.UNSIGNED_SHORT, 0);
	};
	// 弯曲：离转轴越远转得越多，尖端再多转一点
	const flex = (id) => {
		const p = pack.parts[id], f = p.bend, h = p.sheet, b = sim.b[id]; if (!b) return (x, y) => [x, y];
		if (f) { const [ax, ay] = f.from, [ex, ey] = f.to, L2 = (ex - ax) ** 2 + (ey - ay) ** 2, sg = f.sign ?? 1; return (x, y) => { const u = clamp(((x - ax) * (ex - ax) + (y - ay) * (ey - ay)) / L2, 0, 1.25), a = (b.a.x * u ** (f.pow ?? 0.8) + (b.c.x - b.a.x) * u * u * 1.3) * sg; return rot(x, y, ax, ay, a * D2R); }; }
		const [y0, y1] = h.y, L = y1 - y0; return (x, y) => { const u = clamp((y - y0) / L, 0, 1.2), wob = sin(T * 1.05 - u * 2.1 + x * 0.045) * (h.wave ?? 0.7) * u; return [x - (b.a.x * u ** 1.4 + (b.c.x - b.a.x) * u * u * 1.4) * D2R * L + wob, y]; };
	};
	const arm = (Sd, front) => {
		const m = sim.arm[Sd], duo = (n) => pack.parts["arms:" + n];
		const both = (n, a) => { const p = duo(n), id = "arms:" + n, [px, py] = p.pivot, ty = p.tip[1], F = flex(id); if (!!p.front !== front || Sd === "R") return; quad(id, (x, y) => { [x, y] = F(x, y); const u = ease((py - y) / (py - ty) * 1.15); return body(x, y + ((v("LY") + v("RY")) / 2) * (p.rise ?? 1) * u + (1 - a) * 34 * u, 1); }); };
		const ox = v(Sd + "X"), oy = v(Sd + "Y"), or = v(Sd + "R");
		if (duo(m.now) || (m.k < 1 && duo(m.was))) { const kk = ease(m.k), solo = (n, turn, a) => (duo(n) ? both(n, a) : one(n, turn, a)); if (m.k < 1 && m.was) { if (m.k < 0.45) solo(m.was, 0, 1 - kk); else solo(m.now, 0, kk); } else solo(m.now, 0, 1); return; }
		function one(pose, turn, a) {
			const id = `arm${Sd}:${pose}`, p = pack.parts[id], hid = `hand${Sd}:${pose}`; if (!p || !!p.front !== front) return;
			const [sx, sy] = p.pivot, [wx, wy] = p.tip ?? p.pivot, L2 = Math.hypot(wx - sx, wy - sy) ** 2 || 1, F = flex(id);
			for (const q of pack.parts[hid] ? [id, hid] : [id]) quad(q, (x, y) => { [x, y] = F(x, y); const u = clamp(((x - sx) * (wx - sx) + (y - sy) * (wy - sy)) / L2), k = ease(u * 1.3); [x, y] = rot(x, y, sx, sy, (or * (0.35 + 0.65 * k) + turn) * D2R); const r = pose === "rest", pin = r && q !== hid ? clamp((desk - y) / 20) : 1; x += ox * k * (r && q !== hid ? 0.4 + 0.6 * pin : 1); y += oy * k * pin; return body(x, y, r ? 1 - k * 0.92 : 1); }, { a, free: q === hid });
		}
		const ang = (n) => pack.parts[`arm${Sd}:${n}`]?.angle ?? 0;
		if (m.k < 1 && m.was) { const d = ang(m.now) - ang(m.was), k = ease(m.k); if (m.k < 0.45) one(m.was, d * k * 0.5, 1); else one(m.now, -d * (1 - k) * 0.5, 1); } else one(m.now, 0, 1);
	};
	const eye = (i) => {
		const E = R.eyes[i], yb = E.base, k = Math.max(0.05, v(i ? "eyeR" : "eyeL")), mode = sim.eyeA === "sad" && !pack.parts[`eye${i}:sad`] ? "open" : sim.eyeA, d = R.eyeDepth ?? 1.1, H = (x, y) => head(E.x + (x - E.x) * eyeScale, yb - 8 + (y - yb + 8) * eyeScale, d), n = i;
		if (mode !== "open" || k < 0.2) { const id = `eye${n}:${mode === "open" ? "closed" : mode}`; quad(pack.parts[id] ? id : `eye${n}:closed`, H); return; }
		const sc = (x, y) => H(x, yb + (y - yb) * k), ox = v("lx") * (R.look?.[0] ?? 2.3), oy = v("ly") * (R.look?.[1] ?? 1.7);
		quad(`eye${n}:white`, sc); quad(`eye${n}:iris`, (x, y) => H(x + ox, y + oy), { clip: `eye${n}:white`, co: [ox, oy, k, yb] }); if (pack.parts[`eye${n}:shine`]) quad(`eye${n}:shine`, (x, y) => H(x + ox * 0.75, y + oy * 0.75), { clip: `eye${n}:white`, co: [ox * 0.75, oy * 0.75, k, yb] });
		const la = v("browA") * (i ? 1 : -1) * 6 * D2R; quad(`eye${n}:lash`, (x, y) => { [x, y] = rot(x, y, E.x, yb - 9, la); return H(x, yb + (y - yb) * mix(0.25, 1, k)); });
	};
	const free = { free: true };
	function petals(half) { const cf = v("conf"); if (cf >= 0 && cf < 2900 && pack.petals) for (let i = half; i < 30; i += 2) { const t0 = (i % 11) * 24, u = clamp((cf - t0 - 160) / 2500); if (u <= 0 || u >= 1) continue; const id = pack.petals[i % pack.petals.length], a = -PI / 2 + (rnd(3, i) - 0.5) * 2.7, r = (70 + rnd(5, i) * 75) * (1 - (1 - u) ** 3), cx = 170 + cos(a) * r * 1.35 + sin(u * 7 + i) * 6, cy = 96 + sin(a) * r * 0.95 + 95 * u * u, z = (0.75 + rnd(7, i) * 0.55), th = u * (4 + rnd(9, i) * 7) * (i % 2 ? 1 : -1), fl = cos(u * 11 + i * 2); quad(id, (x, y) => { const [bx, bby, bw, bh] = pack.parts[id].box, dx = (x - bx - bw / 2) * z * fl, dy = (y - bby - bh / 2) * z; return [cx + dx * cos(th) - dy * sin(th), cy + dx * sin(th) + dy * cos(th)]; }, { a: 1 - ease((u - 0.7) / 0.3), ...free }); } }
	petals(0);
	for (const id of pack.order) {
		if (id === "@armsBack") { arm("L", false); arm("R", false); continue; }
		if (id === "@armsFront") { arm("L", true); arm("R", true); continue; }
		if (id === "@eyes") { eye(0); eye(1); continue; }
		if (id === "@brows") { for (const i of [0, 1]) { const [cx, cy] = R.brows[i], a = v("browA") * (i ? 1 : -1) * 11 * D2R; quad(pack.parts[`brow${i}:${sim.eyeA}`] ? `brow${i}:${sim.eyeA}` : `brow${i}`, (x, y) => { [x, y] = rot(x, y, cx, cy, a); return head(x, y - v("browY"), R.eyeDepth ?? 1.1); }); } continue; }
		if (id === "@mouth") { const m = `mouth:${sim.mouthA}`, [cx, cy] = R.mouth, k = 0.55 + 0.45 * back(sim.mk); const mp = pack.parts[m] ?? pack.parts["mouth:rest"], [ax, ay] = mp.at ?? [cx, cy], [qx, qy] = mp.at ? [171, 116.4] : [cx, cy]; quad(pack.parts[m] ? m : "mouth:rest", (x, y) => head(ax - cx + cx + (x - qx) * (0.8 + 0.2 * k), ay + (y - qy) * k, R.eyeDepth ?? 1.1) ?? head(cx + (x - cx) * (0.8 + 0.2 * k), cy + (y - cy) * k, R.eyeDepth ?? 1.1)); continue; }
		if (id === "@props") { props(); continue; }
		const p = pack.parts[id]; if (!p) continue;
		const F = flex(id), a = p.show ? clamp(v(p.show)) : 1;
		if (p.on === "world") quad(id, F, { a, free: true }); else if (p.on === "head") quad(id, (x, y) => { [x, y] = F(x, y); return head(x, y, p.depth ?? 0); }, { a });
		else quad(id, (x, y) => { [x, y] = F(x, y); return body(x, y); }, { a });
	}
	function props() {
		const P = pack.parts;
		if (P["prop:cup"] && v("cup") > 0.02) { const k = clamp(v("cup") * 2), dy = v("RY"), q = (x, y) => { [x, y] = rot(x, y, 171, 158, -v("tip") * 0); return body(x, y + dy + (1 - ease(v("cup"))) * 30); }; quad("prop:cup", q, { a: k }); if (P["prop:steam"]) for (const i of [0, 1, 2]) { const u = (T * 0.42 + i / 3) % 1; quad("prop:steam", (x, y) => q(x + (i - 1) * 4 + sin(u * 6 + i) * 2, y - u * 15), { a: v("steam") * sin(u * PI) * 0.55 }); } }
	}
	if (tex["prop:sweat"]) { const u = (T * 0.55) % 1; quad("prop:sweat", (x, y) => head((R.sweat ?? -1) < 0 ? 340 - x + (R.sweatX ?? 0) : x, y + 6 + u * 7, 1), { a: v("sweat") * (1 - u ** 3) * ease(u * 6) }); }
	if (tex["prop:wave"] && v("wave") > 0.1) quad("prop:wave", (x, y) => [x, y], { a: 0.45 + 0.4 * sin(T * 18.4), ...free });
	if (tex["prop:z"]) for (const i of [0, 1, 2]) { const k = (T * 0.3 + i / 3) % 1, z = 0.45 + k * 0.75, [cx, cy] = [R.z?.[0] ?? 232, R.z?.[1] ?? 88], B = P(cx, cy, k); quad("prop:z", (x, y) => [B[0] + (x - R.zc[0]) * z, B[1] + (y - R.zc[1]) * z], { a: v("zzz") * sin(k * PI), ...free }); }
	function P(cx, cy, k) { return [cx + k * 34 + sin(k * 7) * 4, cy - k * 58]; }
	if (tex["prop:dot"] && v("dots")) for (const i of [0, 1, 2]) { const u = (T * 1.1 - i * 0.18) % 1, h = u > 0 && u < 0.4 ? sin((u / 0.4) * PI) * 3 : 0; quad("prop:dot", (x, y) => [x + R.dots[0] + i * 8, y + R.dots[1] - h], { a: 0.85, ...free }); }
	petals(1);
	ctx.clearRect(0, 0, W, H); ctx.drawImage(cv, 0, 0, W, H, 0, 0, W, H);
}

/** 小头像：取头和肩；不大于 32 像素时眼睛放大、整体加一圈细边。 */
export function avatar(ready, size, o = {}) { const { theme = "light", dpr = 1, mood = "idle" } = o; return makeAvatar(ready, size, { theme, dpr, mood }); }
function makeAvatar(ready, size, { theme = "light", dpr = 1, mood = "idle" } = {}) {
	const px = Math.round(size * dpr), k = Math.max(1, Math.ceil(192 / px)), big = document.createElement("canvas"); big.width = big.height = px * k;
	const sim = new Sim(ready.pack, 1); for (const n of ["hr", "yaw", "pitch", "lean", "lx", "ly", "by", "hx", "tail"]) sim.s[n].x = 0; for (const b of Object.values(sim.b)) b.a.x = b.c.x = 0; sim.s.eyeL.x = sim.s.eyeR.x = 1; if (mood === "done") { sim.eyeA = "happy"; sim.mouthA = "open"; } if (mood === "err") { sim.eyeA = "sad"; sim.mouthA = "sad"; }
	if (size <= 32 && ready.small) big.getContext("2d").drawImage(ready.small, 0, 0, px * k, px * k); else draw(big.getContext("2d"), ready, sim, { view: ready.pack.rig.avatar ?? [92, -3, 158, 158], eyeScale: size <= 32 ? 1.28 : 1 });
	const o = document.createElement("canvas"); o.width = o.height = px; const x = o.getContext("2d"); x.imageSmoothingQuality = "high"; x.beginPath(); x.arc(px / 2, px / 2, px / 2, 0, 7); x.clip();
	if (size <= 40) { const e = document.createElement("canvas"); e.width = e.height = px * k; const y = e.getContext("2d"), r = 0.7 * dpr * k; for (let i = 0; i < 12; i++) y.drawImage(big, cos(i * PI / 6) * r, sin(i * PI / 6) * r); y.globalCompositeOperation = "source-in"; y.fillStyle = theme === "dark" ? "rgb(230 241 243/.34)" : "rgb(60 40 30/.55)"; y.fillRect(0, 0, px * k, px * k); x.drawImage(e, 0, 0, px, px); }
	x.drawImage(big, 0, 0, px, px); return o;
}

/* ── 页面里播放 ── */
const live = new Set(); let raf = 0; export const stats = { frames: 0, ms: 0 };
const loop = (now) => { raf = 0; let any = false; for (const a of live) { if (!a.shown || a.paused || a.reduce) continue; any = true; if (now - a.last >= a.gap - 2) { const t0 = performance.now(); a.tick(now); stats.ms += performance.now() - t0; stats.frames++; } } if (any && !document.hidden) raf = requestAnimationFrame(loop); };
const wake = () => { raf ||= requestAnimationFrame(loop); };
if (typeof document !== "undefined") document.addEventListener("visibilitychange", () => { if (!document.hidden) wake(); });
export class Actor {
	constructor(host, ready, { reduce = false, seed = Math.random() * 7, idle = true } = {}) {
		Object.assign(this, { host, ready, reduce, idle, shown: true, last: 0, gap: 33, base: "idle", next: performance.now() + 9000 + Math.random() * 8000, rest: performance.now() });
		this.cv = document.createElement("canvas"); this.cv.style.cssText = "display:block;width:100%;height:100%"; host.replaceChildren(this.cv); this.ctx = this.cv.getContext("2d"); this.sim = new Sim(ready.pack, seed); this.fit();
		this.io = new IntersectionObserver((e) => { this.shown = e.at(-1).isIntersecting; wake(); }); this.io.observe(host); live.add(this); this.paint(); wake();
	}
	fit() { const w = this.host.clientWidth || 320, d = Math.min(3, devicePixelRatio || 1), W = Math.round(w * d); if (this.cv.width !== W) { this.cv.width = W; this.cv.height = Math.round(W * VIEW.h / VIEW.w); } }
	set(a) { this.base = a; this.rest = performance.now(); this.go(a); } once(a) { this.go(a); }
	go(a) { this.action = a; if (this.reduce) { this.paint(); return; } this.sim.go(a); this.t0 = performance.now(); wake(); }
	poke() { if (this.base === "sleep" || this.action === "sleep") this.base = "idle"; this.once("poke"); }
	aim(x, y) { this.to = [clamp(x, -1, 1), clamp(y, -1, 1)]; this.aimed = performance.now(); }
	paint() { if (this.reduce) { this.sim = new Sim(this.ready.pack, 1); this.sim.go(this.base); this.sim.run(HOLD[this.base] ?? 400); } draw(this.ctx, this.ready, this.sim); }
	tick(now) {
		const dt = Math.min(0.1, (now - (this.last || now - 16)) / 1000); this.last = now; const a = this.action ?? "idle", el = now - (this.t0 ?? now);
		if (ONCE[a] && el > ONCE[a]) { if (this.base === a) this.base = "idle"; this.go(this.base); }
		if (this.idle && this.base === "idle" && (a === "idle" || !a)) { if (now - this.rest > (this.sleepAfter ?? 90000)) this.go("sleep"); else if (now > this.next) { const l = ["stretch", "sip"].filter((x) => x !== this.lastBig); this.lastBig = l[Math.floor(Math.random() * l.length)]; this.once(this.lastBig); this.next = now + 20000 + Math.random() * 22000; } }
		const lk = this.sim.look, on = now - (this.aimed ?? -1e9) < 2400 ? 1 : 0, q = 1 - 0.994 ** (dt * 1000); lk[2] += (on - lk[2]) * q; if (this.to) { lk[0] += (this.to[0] - lk[0]) * q; lk[1] += (this.to[1] - lk[1]) * q; }
		for (let n = Math.max(1, Math.round(dt * 120)), i = 0; i < n; i++) this.sim.step(dt / n);
		this.paint();
	}
	destroy() { live.delete(this); this.io.disconnect(); this.host.replaceChildren(); }
}
export const holdAt = (a) => HOLD[a] ?? 400;
