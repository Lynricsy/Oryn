/**
 * PWA 分享目标的测试替身（`sw.test.ts` 与 `pwa-intake.test.ts` 共用）：jsdom 的 `File` 交给 Node 的 `Response` 会变成
 * 字符串，所以 Service Worker 里的 `Response` 与 Cache Storage 都换成内存版，按原对象存取。
 */

/** 只实现 sw.js 与 `takePwaIntake` 用到的部分：body 原样保留，`blob()` / `json()` 读回。 */
export class FakeResponse {
	readonly status: number;
	readonly headers: Headers;
	readonly body: unknown;
	constructor(
		body: unknown,
		init: { status?: number; headers?: Record<string, string> } = {},
	) {
		this.body = body;
		this.status = init.status ?? 200;
		this.headers = new Headers(init.headers);
	}
	static redirect(url: string, status: number): FakeResponse {
		return new FakeResponse(null, { status, headers: { location: url } });
	}
	async blob(): Promise<Blob> {
		return this.body instanceof Blob
			? this.body
			: new Blob([String(this.body)]);
	}
	async json(): Promise<unknown> {
		return JSON.parse(String(this.body));
	}
}

/** 内存版的一个缓存。 */
export interface FakeCache {
	put(url: string, r: FakeResponse): Promise<void>;
	match(url: string): Promise<FakeResponse | undefined>;
	keys(): Promise<{ url: string }[]>;
	delete(k: { url: string }): Promise<boolean>;
}

/** 内存版 Cache Storage；`stores` 供断言直接看里面存了什么。 */
export interface FakeCaches {
	open(name: string): Promise<FakeCache>;
	stores: Map<string, Map<string, FakeResponse>>;
}

/** 每个缓存是 URL → 响应；`failPut` 让第 n 次 put 抛错（模拟配额用尽）。 */
export function fakeCaches(opts: { failPut?: number } = {}): FakeCaches {
	const stores = new Map<string, Map<string, FakeResponse>>();
	let puts = 0;
	const open = async (name: string): Promise<FakeCache> => {
		let store = stores.get(name);
		if (!store) {
			store = new Map();
			stores.set(name, store);
		}
		const s = store;
		return {
			put: async (url, r) => {
				puts += 1;
				if (opts.failPut === puts) throw new Error("QuotaExceededError");
				s.set(url, r);
			},
			match: async (url) => s.get(url),
			keys: async () => [...s.keys()].map((url) => ({ url })),
			delete: async (k) => s.delete(k.url),
		};
	};
	return { open, stores };
}
