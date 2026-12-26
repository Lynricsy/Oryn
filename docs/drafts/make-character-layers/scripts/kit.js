// 矢量画笔：发束、收锋墨线、毛簇、荷叶边。输入稀疏的点，输出圆顺的路径。
const r = (v) => (Math.round(v * 100) / 100).toString();
export const P = (s) => (typeof s === "string" ? s.trim().split(/\s+/).map((q) => { const c = q.endsWith("!"), [x, y] = q.replace("!", "").split(",").map(Number); return { x, y, c }; }) : s);
/** 过所有点的圆顺曲线；带 ! 的点是尖角。 */
export function curve(s, closed = false) {
	const p = P(s), n = p.length, at = (i) => (closed ? p[(i + n) % n] : p[Math.max(0, Math.min(n - 1, i))]);
	let d = `M${r(p[0].x)} ${r(p[0].y)}`;
	for (let i = 0; i < (closed ? n : n - 1); i++) {
		const a = at(i - 1), b = at(i), c = at(i + 1), e = at(i + 2), L = Math.hypot(c.x - b.x, c.y - b.y);
		const tan = (u, v, w) => { const dx = w.x - u.x, dy = w.y - u.y, m = Math.hypot(dx, dy) || 1, q = Math.min(L, m / 2) / 3 / (m / 2) / 2 * 1.05; return [dx * q, dy * q]; };
		const [t1x, t1y] = b.c ? [(c.x - b.x) / 3, (c.y - b.y) / 3] : tan(a, b, c), [t2x, t2y] = c.c ? [(c.x - b.x) / 3, (c.y - b.y) / 3] : tan(b, c, e);
		d += `C${r(b.x + t1x)} ${r(b.y + t1y)} ${r(c.x - t2x)} ${r(c.y - t2y)} ${r(c.x)} ${r(c.y)}`;
	}
	return closed ? d + "Z" : d;
}
/** 曲线上均匀取 n 个点（带切线）。 */
export function walk(s, n) {
	const p = P(s), out = [], L = [0];
	const pt = (i, t) => { const g = (j) => p[Math.max(0, Math.min(p.length - 1, j))], a = g(i - 1), b = g(i), c = g(i + 1), e = g(i + 2), f = (k) => 0.5 * (2 * b[k] + (c[k] - a[k]) * t + (2 * a[k] - 5 * b[k] + 4 * c[k] - e[k]) * t * t + (3 * b[k] - a[k] - 3 * c[k] + e[k]) * t ** 3); return { x: f("x"), y: f("y") }; };
	const fine = []; for (let i = 0; i < p.length - 1; i++) for (let k = 0; k < 16; k++) fine.push(pt(i, k / 16)); fine.push(p.at(-1));
	for (let i = 1; i < fine.length; i++) L.push(L[i - 1] + Math.hypot(fine[i].x - fine[i - 1].x, fine[i].y - fine[i - 1].y));
	for (let i = 0, j = 0; i < n; i++) { const w = (L.at(-1) * i) / (n - 1); while (j < L.length - 2 && L[j + 1] < w) j++; const k = (w - L[j]) / (L[j + 1] - L[j] || 1), a = fine[j], b = fine[j + 1], m = Math.hypot(b.x - a.x, b.y - a.y) || 1; out.push({ x: a.x + (b.x - a.x) * k, y: a.y + (b.y - a.y) * k, nx: -(b.y - a.y) / m, ny: (b.x - a.x) / m, u: i / (n - 1) }); }
	out.len = L.at(-1); return out;
}
const lerpA = (a, u) => { const q = u * (a.length - 1), i = Math.min(a.length - 2, Math.floor(q)), k = q - i, s = k * k * (3 - 2 * k); return a[i] + (a[i + 1] - a[i]) * s; };
const band = (w, f0, f1, wd, from = 0, to = 1) => { const q = w.filter((o) => o.u >= from - 1e-6 && o.u <= to + 1e-6), A = q.map((o) => ({ x: o.x + o.nx * lerpA(wd, o.u) * f0(o.u), y: o.y + o.ny * lerpA(wd, o.u) * f0(o.u) })), B = q.map((o) => ({ x: o.x + o.nx * lerpA(wd, o.u) * f1(o.u), y: o.y + o.ny * lerpA(wd, o.u) * f1(o.u) })).reverse(); A[0].c = A.at(-1).c = B[0].c = B.at(-1).c = true; return curve([...A, ...B], true); };
/** 收锋的墨线：中间粗两头细。 */
export const ink = (s, w, c, { o = 1, a = 0.15, b = 0 } = {}) => { const q = walk(s, Math.max(5, Math.min(14, P(s).length * 2))), f = (u) => (a + (1 - a) * Math.sin(Math.min(1, u * 1.6 + 0.12) * Math.PI * 0.5)) * (b + (1 - b) * Math.sin(Math.min(1, (1 - u) * 1.8) * Math.PI * 0.5)); return `<path d="${band(q, (u) => f(u) / 2, (u) => -f(u) / 2, [w, w])}" fill="${c}"${o < 1 ? ` opacity="${o}"` : ""}/>`; };
/** 一束头发 / 毛：脊线 + 粗细。暗边、亮丝都收尖；gloss:[y0,y1] 让高光只落在这一段高度，连起来就是一圈发光。 */
export function lock(s, w, { fill, shade, light, line, lw = 0.6, sh = 1, so = 0.5, lo = 0.85, hi, gloss, n = 8, only = 0, deep } = {}) {
	const q = walk(s, n), W = w.map((v) => v / 2), m = walk(s, 40), tp = (a, b) => (u) => Math.sin(clamp01((u - a) / (b - a)) * Math.PI) ** 0.55;
	let o = `<path d="${band(q, () => 1, () => -1, W)}" fill="${fill}"/>`;
	if (shade) { const t = tp(-0.25, 1.02); o += `<path d="${band(q, () => sh, (u) => sh * (1 - 0.62 * t(u)), W)}" fill="${shade}" opacity="${so}"/>`; }
	if (deep) o += `<path d="${band(m.filter((_, i) => i % 5 === 0 || i === 39), () => -sh * 0.98, (u) => -sh * (0.98 - 0.3 * Math.sin(u * Math.PI)), W)}" fill="${deep}" opacity=".35"/>`;
	let R = hi; if (gloss) { const v = m.filter((p) => p.y >= gloss[0] && p.y <= gloss[1]); if (v.length > 2) R = [v[0].u, v.at(-1).u]; }
	if (light && R && R[1] - R[0] > 0.03) { const v = walk(s, 60).filter((p) => p.u >= R[0] - 0.02 && p.u <= R[1] + 0.02), t = tp(R[0] - 0.02, R[1] + 0.02), k = Math.max(5, Math.min(7, v.length)), pick = Array.from({ length: k }, (_, i) => v[Math.round((i * (v.length - 1)) / (k - 1))]); o += `<path d="${band(pick, (u) => -sh * 0.8 * t(u) + sh * 0.08, (u) => sh * 0.42 * t(u) + sh * 0.08, W, 0, 1)}" fill="${light}" opacity="${lo}"/>`; }
	if (line) for (const k of only ? [only] : [1, -1]) o += ink(q.filter((v) => v.u > 0.04).map((v) => ({ x: v.x + v.nx * lerpA(W, v.u) * k, y: v.y + v.ny * lerpA(W, v.u) * k })), lw, line, { a: 0.1 });
	return o;
}
const clamp01 = (v) => Math.min(1, Math.max(0, v));
const jit = (i) => { const v = Math.sin(i * 127.1 + 311.7) * 43758.5453; return v - Math.floor(v); };
/** 蓬松的毛：沿脊线从尖到根一排排铺毛簇，靠根的盖住靠尖的；color(u, v) 决定这一簇的颜色。 */
export function fur(s, w, { rows = 12, cols = 5, len = 0.24, fat = 1.35, color, shade, light, line, lw = 0.5 }) {
	const q = walk(s, 61), W = w.map((v) => v / 2), at = (u, v) => { const o = q[Math.max(0, Math.min(60, Math.round(u * 60)))], h = lerpA(W, clamp01(u)); return { x: o.x + o.nx * h * v, y: o.y + o.ny * h * v }; };
	let out = "";
	for (let r = rows - 1, k = 0; r >= 0; r--) for (let c = 0; c < cols; c++, k++) {
		const j = jit(k), odd = r % 2 ? 0.5 : 0, v = clamp01((c + odd * 0.9 + 0.05) / (cols - 0.45)) * 2 - 1, u = Math.max(0, (r + (j - 0.5) * 0.5) / rows * 0.93 - 0.03), L = len * (0.8 + 0.45 * jit(k + 50)), edge = Math.abs(v) > 0.72, e = Math.min(1, u + L), ww = Math.max(2.2, lerpA(W, Math.min(1, u + L * 0.35)) * 2 / cols * fat * (0.9 + 0.3 * jit(k + 9)));
		const sp = [at(u, v * 0.86), at(u + L * 0.34, v * 0.98), at(u + L * 0.7, v * (edge ? 1.02 : 1)), at(e, v * (edge ? 1.1 : 0.94) + (jit(k + 3) - 0.5) * 0.12)], [f, sd] = color(u + L * 0.5, v, j);
		out += lock(sp, [ww * 0.7, ww, ww * 0.62, 0], { fill: f, shade: sd ?? shade, light: j > 0.45 ? light : null, hi: [0.2, 0.62], lo: 0.45, line, lw: edge ? lw * 1.5 : lw * 0.8, only: edge ? 0 : v > 0 ? 1 : -1, sh: v > 0 ? 1 : -1, so: 0.4, n: 6 });
	}
	return out;
}
export const shape = (s, fill, x = "") => `<path d="${curve(s, true)}" fill="${fill}"${x ? " " + x : ""}/>`;
export const flip = (s, c = 171) => P(s).map((q) => ({ ...q, x: 2 * c - q.x }));
/** 荷叶边：沿着一条边排起伏的褶，向外鼓 d。 */
export function ruffle(s, d, k, { fill, shade, line, lw = 0.5 }) {
	const q = walk(s, k * 4 + 1), out = [], sh = [], ln = [];
	q.forEach((o, i) => { const m = i % 4, h = d * [0.72, 1.02, 1.08, 0.98][m]; out.push({ x: o.x + o.nx * h, y: o.y + o.ny * h, c: m === 0 }); });
	for (let i = 0; i < q.length; i += 4) { const a = q[i], b = out[i]; ln.push(ink([{ x: b.x, y: b.y }, { x: (a.x * 1.2 + b.x) / 2.2, y: (a.y * 1.2 + b.y) / 2.2 }, { x: a.x + a.nx * d * 0.1, y: a.y + a.ny * d * 0.1 }], lw * 1.1, line)); const c = q[Math.min(i + 1, q.length - 1)], e = out[Math.min(i + 1, out.length - 1)]; if (i < q.length - 1) sh.push(curve([{ ...a, c: true }, { ...b, c: true }, { x: (b.x + e.x) / 2, y: (b.y + e.y) / 2, c: true }, { x: (c.x * 2 + a.x) / 3, y: (c.y * 2 + a.y) / 3, c: true }], true)); }
	return `<path d="${curve([...q.map((o, i) => ({ x: o.x, y: o.y, c: i === 0 || i === q.length - 1 })), ...out.reverse()], true)}" fill="${fill}"/><path d="${sh.join("")}" fill="${shade}" opacity=".6"/>${ink(out, lw, line, { a: 0.8, b: 0.8 })}${ln.join("")}`;
}
export const lin = (id, x1, y1, x2, y2, st) => `<linearGradient id="${id}" gradientUnits="userSpaceOnUse" x1="${x1}" y1="${y1}" x2="${x2}" y2="${y2}">${st.map(([o, c, a]) => `<stop offset="${o}" stop-color="${c}"${a === undefined ? "" : ` stop-opacity="${a}"`}/>`).join("")}</linearGradient>`;
export const rad = (id, x, y, R, st) => `<radialGradient id="${id}" gradientUnits="userSpaceOnUse" cx="${x}" cy="${y}" r="${R}">${st.map(([o, c, a]) => `<stop offset="${o}" stop-color="${c}"${a === undefined ? "" : ` stop-opacity="${a}"`}/>`).join("")}</radialGradient>`;
