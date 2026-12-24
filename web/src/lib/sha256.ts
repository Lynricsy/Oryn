/**
 * SHA-256（十六进制）。`crypto.subtle` 只在安全上下文里有；用 http 访问自己部署的控制面时没有它，按标准（FIPS 180-4）自己算：
 * 打码要靠图片内容认出排着的原图，不能因为访问方式就认不出。
 */
export async function sha256Hex(data: ArrayBuffer): Promise<string> {
	const hash = globalThis.crypto?.subtle
		? new Uint8Array(await crypto.subtle.digest("SHA-256", data))
		: sha256(new Uint8Array(data));
	return [...hash].map((b) => b.toString(16).padStart(2, "0")).join("");
}

const primes = (n: number): number[] => {
	const out: number[] = [];
	for (let i = 2; out.length < n; i++)
		if (out.every((p) => i % p !== 0)) out.push(i);
	return out;
};
const frac = (x: number): number => ((x - Math.floor(x)) * 2 ** 32) | 0;

export function sha256(data: Uint8Array): Uint8Array {
	const k = Int32Array.from(primes(64), (p) => frac(Math.cbrt(p)));
	const h = Int32Array.from(primes(8), (p) => frac(Math.sqrt(p)));
	const padded = new Uint8Array(((data.length + 8) >> 6) * 64 + 64);
	padded.set(data);
	padded[data.length] = 0x80;
	const view = new DataView(padded.buffer);
	view.setUint32(padded.length - 8, Math.floor(data.length / 2 ** 29));
	view.setUint32(padded.length - 4, data.length << 3);
	const w = new Int32Array(64);
	const at = (a: Int32Array, i: number): number => a[i] as number;
	const rot = (x: number, n: number): number => (x >>> n) | (x << (32 - n));
	for (let off = 0; off < padded.length; off += 64) {
		for (let i = 0; i < 64; i++) {
			if (i < 16) {
				w[i] = view.getInt32(off + i * 4);
				continue;
			}
			const a = at(w, i - 15);
			const b = at(w, i - 2);
			w[i] =
				(at(w, i - 16) +
					(rot(a, 7) ^ rot(a, 18) ^ (a >>> 3)) +
					at(w, i - 7) +
					(rot(b, 17) ^ rot(b, 19) ^ (b >>> 10))) |
				0;
		}
		let [a, b, c, d, e, f, g, x] = h as unknown as [
			number,
			number,
			number,
			number,
			number,
			number,
			number,
			number,
		];
		for (let i = 0; i < 64; i++) {
			const t1 =
				(x +
					(rot(e, 6) ^ rot(e, 11) ^ rot(e, 25)) +
					((e & f) ^ (~e & g)) +
					at(k, i) +
					at(w, i)) |
				0;
			const t2 =
				((rot(a, 2) ^ rot(a, 13) ^ rot(a, 22)) +
					((a & b) ^ (a & c) ^ (b & c))) |
				0;
			[x, g, f, e, d, c, b, a] = [
				g,
				f,
				e,
				(d + t1) | 0,
				c,
				b,
				a,
				(t1 + t2) | 0,
			];
		}
		[a, b, c, d, e, f, g, x].forEach((v, i) => {
			h[i] = (at(h, i) + v) | 0;
		});
	}
	const out = new DataView(new ArrayBuffer(32));
	h.forEach((v, i) => {
		out.setInt32(i * 4, v);
	});
	return new Uint8Array(out.buffer);
}
