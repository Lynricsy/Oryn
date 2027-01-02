/**
 * 把一条对话换成很长的一段，补发分批到、更早的一页扣着不给：`chat-open`（打开、往上翻）与 `new-version`（刷新回原处）共用。
 */
import type { Page } from "@playwright/test";

export const LAST = 2400;

interface Probe {
	/** 逐帧看到的「视口内最大消息编号」，相邻去重 */
	seen: number[];
	/** 已请求更早的一页（应答扣着，`release` 之后才给） */
	asked: boolean;
	/** 一共请求了几页 */
	asks: number;
	release(): void;
}
export type Win = typeof globalThis & { __probe: Probe };

/** 把线程换成 `LAST` 条的长对话，补发的每一批隔 120ms 到达（真实网络上各批分开到）；同时逐帧记录看到了哪条。 */
export async function seed(page: Page, id: string) {
	await page.addInitScript(
		({ id, last }) => {
			interface Socket {
				deliver(msg: { type: string; threadId?: string }): void;
			}
			interface Mock {
				entries: Map<string, object[]>;
				onClient(socket: Socket, msg: object): void;
				handleFetch(req: Request): Promise<Response | null>;
			}
			localStorage.setItem("oryn.debug", "1");
			let release = () => {};
			const gate = new Promise<void>((resolve) => {
				release = resolve;
			});
			const probe: Probe = { seen: [], asked: false, asks: 0, release };
			(globalThis as Win).__probe = probe;
			let mock: Mock | undefined;
			const slowed = new WeakSet<Socket>();
			Object.defineProperty(globalThis, "__orynMock", {
				configurable: true,
				get: () => mock,
				set(m: Mock) {
					mock = m;
					m.entries.set(
						id,
						Array.from({ length: last }, (_, i) => {
							const seq = i + 1;
							const role = seq % 2 ? "user" : "assistant";
							const text = `#${seq}# ${"内容 ".repeat((seq % 7) * 12 + 4)}`;
							return {
								seq,
								file: "s.jsonl",
								entryId: `e${seq}`,
								...(i ? { parentId: `e${i}` } : {}),
								type: "message",
								ts: 1_700_000_000_000 + seq * 1000,
								payload: {
									type: "message",
									id: `e${seq}`,
									parentId: i ? `e${i}` : null,
									message: {
										role,
										content: [{ type: "text", text }],
										timestamp: 1_700_000_000_000 + seq * 1000,
									},
								},
							};
						}),
					);
					// 「更早一页」的应答扣到用例放行：先量好阅读位置，再看并入之后动没动
					const handleFetch = m.handleFetch.bind(m);
					m.handleFetch = async (req) => {
						if (/\/entries\?.*before=/.test(req.url)) {
							probe.asked = true;
							probe.asks += 1;
							await gate;
						}
						return handleFetch(req);
					};
					const onClient = m.onClient.bind(m);
					m.onClient = (socket, msg) => {
						if (!slowed.has(socket)) {
							slowed.add(socket);
							const deliver = socket.deliver.bind(socket);
							let at = 0;
							socket.deliver = (out) => {
								const now = performance.now();
								at = Math.max(at, now);
								if (out.type === "entries" && out.threadId === id) at += 120;
								if (at > now) setTimeout(() => deliver(out), at - now);
								else deliver(out);
							};
						}
						onClient(socket, msg);
					};
				},
			});
			const tick = () => {
				let max = 0;
				for (const row of document.querySelectorAll(
					'[data-testid="transcript"] [data-index]',
				)) {
					const r = row.getBoundingClientRect();
					if (!r.height || r.bottom < 0 || r.top > innerHeight) continue;
					for (const m of (row.textContent ?? "").matchAll(/#(\d+)#/g))
						max = Math.max(max, Number(m[1]));
				}
				if (max && probe.seen.at(-1) !== max) probe.seen.push(max);
				requestAnimationFrame(tick);
			};
			requestAnimationFrame(tick);
		},
		{ id, last: LAST },
	);
}

export const seen = (page: Page) =>
	page.evaluate(() => (globalThis as Win).__probe.seen);
export const box = (page: Page) => page.getByTestId("transcript");
export const fromBottom = (page: Page) =>
	box(page).evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight);
