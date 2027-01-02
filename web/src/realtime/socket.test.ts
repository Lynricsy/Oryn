/**
 * RealtimeClient 与 WS 契约 §4 的回归测试：假 WebSocket + 假票据接口，逐条驱动服务端消息。
 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Entry, Thread } from "../api/client";
import { host } from "../lib/host";
import { makeOrb } from "../mock/fixtures";
import { notificationsStore } from "../state/notifications";
import { sideAskBusy } from "../state/side-ask";
import {
	connectionStore,
	getThreadStore,
	indexStore,
	peekThreadStore,
	resetThreadStores,
} from "../state/stores";
import { terminalHub } from "../state/terminals";
import { uiOpenStore } from "../state/ui-open";
import {
	CONNECT_TIMEOUT_MS,
	MOBILE_SUSPEND_MS,
	type OmpCommandError,
	RealtimeClient,
	STABLE_CONNECTION_MS,
	TICKET_TIMEOUT_MS,
} from "./socket";

const TID = "T-0193a1b2-0000-7000-8000-0000000000c1";

type Json = Record<string, unknown>;

class FakeWS {
	static readonly CONNECTING = 0;
	static readonly OPEN = 1;
	static readonly CLOSING = 2;
	static readonly CLOSED = 3;
	static instances: FakeWS[] = [];
	readyState = FakeWS.CONNECTING;
	sent: Json[] = [];
	onopen: (() => void) | null = null;
	onmessage: ((ev: { data: string }) => void) | null = null;
	onclose: (() => void) | null = null;
	readonly url: string;
	constructor(url: string) {
		this.url = url;
		FakeWS.instances.push(this);
	}
	send(data: string) {
		this.sent.push(JSON.parse(data) as Json);
	}
	/** 浏览器语义：close 事件异步到达 */
	close() {
		this.readyState = FakeWS.CLOSED;
		setTimeout(() => this.onclose?.(), 0);
	}
	accept() {
		this.readyState = FakeWS.OPEN;
		this.onopen?.();
	}
	recv(msg: Json) {
		this.onmessage?.({ data: JSON.stringify(msg) });
	}
	/** 服务端断开 */
	drop() {
		this.readyState = FakeWS.CLOSED;
		this.onclose?.();
	}
	subs(): Json[] {
		return this.sent.filter((m) => m.type === "sub");
	}
	cmds(type: string): Json[] {
		return this.sent.filter(
			(m) => m.type === "cmd" && (m.frame as Json).type === type,
		);
	}
}

const thread: Thread = {
	id: TID,
	title: "t",
	titleSource: "auto",
	state: "idle",
	stateChangedAt: 1,
	pinned: false,
	labels: [],
	unread: false,
	createdAt: 1,
	updatedAt: 1,
};

function entry(seq: number): Entry {
	return {
		seq,
		file: "s.jsonl",
		entryId: `e${seq}`,
		type: "message",
		payload: { type: "message", id: `e${seq}` },
	};
}

function snapshot(p: Json = {}, agent: Json = {}): Json {
	return {
		type: "thread.snapshot",
		threadId: TID,
		thread,
		agent: {
			status: "starting",
			pendingUi: [],
			subagents: [],
			live: [],
			...agent,
		},
		lastSeq: 0,
		transcriptRev: 1,
		fullReplay: false,
		...p,
	};
}

async function connected(client: RealtimeClient): Promise<FakeWS> {
	const before = FakeWS.instances.length;
	client.connect();
	await vi.waitFor(() => expect(FakeWS.instances.length).toBe(before + 1));
	const ws = FakeWS.instances[before] as FakeWS;
	ws.accept();
	return ws;
}

describe("RealtimeClient", () => {
	let client: RealtimeClient;
	beforeEach(() => {
		FakeWS.instances = [];
		resetThreadStores();
		connectionStore.setState({ status: "idle", attempts: 0, errors: [] });
		vi.stubGlobal("WebSocket", FakeWS);
		vi.stubGlobal(
			"fetch",
			vi.fn(async () => Response.json({ ticket: "tk", expiresIn: 30 })),
		);
		// 退避重连、命令副作用去抖与假 socket 的异步 close 都走假时钟
		vi.useFakeTimers({
			toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval"],
		});
		client = new RealtimeClient();
	});
	afterEach(() => {
		client.close();
		vi.useRealTimers();
		vi.unstubAllGlobals();
		vi.restoreAllMocks();
	});

	it("冷启动取票中收到意图：首连即订阅，挂载接管不重发，同页再点从最新游标补拉", async () => {
		client.connect();
		client.prepareIntent(TID, { tail: 600 });
		await vi.waitFor(() => expect(FakeWS.instances).toHaveLength(1));
		const ws = FakeWS.instances[0] as FakeWS;
		client.prepareIntent(TID, { tail: 600 });
		ws.accept();
		expect(ws.subs()).toEqual([
			{ type: "sub", threadId: TID, afterSeq: 0, tail: 600 },
		]);
		const off = client.subscribe(TID, { tail: 600 });
		ws.recv(snapshot({ lastSeq: 1 }));
		ws.recv({
			type: "entries",
			threadId: TID,
			entries: [entry(1)],
			lastSeq: 1,
		});
		client.prepareIntent(TID);
		expect(ws.subs()).toHaveLength(2);
		expect(ws.subs()[1]).toMatchObject({
			afterSeq: 1,
			transcriptRev: 1,
			tail: 600,
		});
		off();
		expect(ws.sent.at(-1)).toMatchObject({ type: "unsub", threadId: TID });
	});

	it("意图跳过重连退避，连续点击只保留最新未挂载目标，不抢焦点", async () => {
		const ws = await connected(client);
		ws.drop();
		client.prepareIntent("T-old");
		client.prepareIntent(TID);
		await vi.advanceTimersByTimeAsync(0);
		expect(FakeWS.instances).toHaveLength(2);
		const next = FakeWS.instances[1] as FakeWS;
		next.accept();
		expect(next.subs()).toEqual([{ type: "sub", threadId: TID, afterSeq: 0 }]);
		expect(next.sent.find((m) => m.type === "focus")?.threadId).toBeNull();
	});

	it("补发中途断线：重连游标只到已收到的最大 seq，不取服务端补发目标（W2）", async () => {
		const ws = await connected(client);
		client.subscribe(TID);
		ws.recv(snapshot({ lastSeq: 600 }));
		// 旧服务端语义：每批都报快照的最终 seq
		ws.recv({
			type: "entries",
			threadId: TID,
			entries: Array.from({ length: 200 }, (_, i) => entry(i + 1)),
			lastSeq: 600,
		});
		client.flush();
		expect(getThreadStore(TID).getState().entries).toHaveLength(200);
		ws.drop();
		await vi.advanceTimersByTimeAsync(500);
		await vi.waitFor(() => expect(FakeWS.instances.length).toBe(2));
		const ws2 = FakeWS.instances[1] as FakeWS;
		ws2.accept();
		expect(ws2.subs()).toEqual([
			{ type: "sub", threadId: TID, afterSeq: 200, transcriptRev: 1 },
		]);
	});

	it("建连后立刻被服务端关闭（如 1008 slow consumer）：退避照常增长，连接稳定后才归零（Issue #6）", async () => {
		const ws = await connected(client);
		ws.drop();
		await vi.advanceTimersByTimeAsync(500);
		await vi.waitFor(() => expect(FakeWS.instances.length).toBe(2));
		(FakeWS.instances[1] as FakeWS).accept();
		(FakeWS.instances[1] as FakeWS).drop();
		// 第二次短命连接：退避翻倍，不再固定 0.5 秒一轮
		await vi.advanceTimersByTimeAsync(500);
		expect(FakeWS.instances).toHaveLength(2);
		await vi.advanceTimersByTimeAsync(500);
		await vi.waitFor(() => expect(FakeWS.instances.length).toBe(3));
		const ws3 = FakeWS.instances[2] as FakeWS;
		ws3.accept();
		await vi.advanceTimersByTimeAsync(STABLE_CONNECTION_MS);
		expect(connectionStore.getState().attempts).toBe(0);
		ws3.drop();
		await vi.advanceTimersByTimeAsync(500);
		await vi.waitFor(() => expect(FakeWS.instances.length).toBe(4));
	});

	it("tail 订阅（M19）：sub 带 tail，快照的 windowStart 落地；重连续传仍带 tail，退订后清除", async () => {
		const ws = await connected(client);
		const unsub = client.subscribe(TID, { tail: 600 });
		expect(ws.subs()).toEqual([
			{ type: "sub", threadId: TID, afterSeq: 0, tail: 600 },
		]);
		ws.recv(snapshot({ lastSeq: 1000, windowStart: 400 }));
		ws.recv({
			type: "entries",
			threadId: TID,
			entries: [entry(999), entry(1000)],
			lastSeq: 1000,
		});
		client.flush();
		expect(getThreadStore(TID).getState().windowStart).toBe(400);
		client.resync(TID);
		expect(ws.subs().at(-1)).toEqual({
			type: "sub",
			threadId: TID,
			afterSeq: 1000,
			transcriptRev: 1,
			tail: 600,
		});
		unsub();
		client.subscribe(TID);
		expect(ws.subs().at(-1)).not.toHaveProperty("tail");
	});

	describe("一次补发分几批到达：攒齐后一次落地，看不到从旧到新逐段刷出来", () => {
		const page = (from: number, to: number, threadId = TID): Json => ({
			type: "entries",
			threadId,
			entries: Array.from({ length: to - from + 1 }, (_, i) => entry(from + i)),
			lastSeq: to,
		});
		/** 记下 store 每次变化后的末条 seq（相邻去重）：页面贴底时露出的就是它。 */
		function watchTail() {
			const seen: (number | undefined)[] = [];
			const off = getThreadStore(TID).subscribe((s) => {
				const last = s.entries.at(-1)?.seq;
				if (seen.at(-1) !== last) seen.push(last);
			});
			return { seen, off };
		}

		it("首次打开：期间别的线程照常落地，本线程只出现一次最新内容", async () => {
			const ws = await connected(client);
			client.subscribe(TID, { tail: 600 });
			const { seen, off } = watchTail();
			ws.recv(snapshot({ lastSeq: 5400, windowStart: 4800 }));
			for (const from of [4801, 5001]) {
				ws.recv(page(from, from + 199));
				// 别的消息触发的写入不带出半截补发
				client.flush();
			}
			expect(getThreadStore(TID).getState()).toMatchObject({
				awaitingReplay: true,
				entries: [],
			});
			ws.recv(page(5201, 5400));
			client.flush();
			off();
			expect(seen.filter((x) => x !== undefined)).toEqual([5400]);
			expect(getThreadStore(TID).getState()).toMatchObject({
				awaitingReplay: false,
				lastSeq: 5400,
				windowStart: 4800,
			});
			expect(getThreadStore(TID).getState().entries).toHaveLength(600);
			// 之后的实时条目照常逐条落地
			ws.recv(page(5401, 5401));
			client.flush();
			expect(getThreadStore(TID).getState().lastSeq).toBe(5401);
		});

		it("有缓存时续传：旧条目先留着，缺的几批一次并入", async () => {
			const ws = await connected(client);
			client.subscribe(TID, { tail: 600 });
			ws.recv(snapshot({ lastSeq: 3 }));
			ws.recv(page(1, 3));
			client.flush();
			client.resync(TID);
			const { seen, off } = watchTail();
			ws.recv(snapshot({ lastSeq: 303 }));
			ws.recv(page(4, 203));
			client.flush();
			expect(getThreadStore(TID).getState().lastSeq).toBe(3);
			ws.recv(page(204, 303));
			client.flush();
			off();
			expect(seen).toEqual([3, 303]);
		});

		it("没加载完就离开又回来：不露出半截，在途的旧批次不留缺口", async () => {
			const ws = await connected(client);
			const unsub = client.subscribe(TID, { tail: 600 });
			const { seen, off } = watchTail();
			ws.recv(snapshot({ lastSeq: 600 }));
			ws.recv(page(1, 200));
			unsub();
			client.subscribe(TID, { tail: 600 });
			expect(ws.subs().at(-1)).toMatchObject({ afterSeq: 0 });
			// 服务端处理退订之前已发出的一批，之后才是第二次订阅的应答
			ws.recv(page(201, 400));
			client.flush();
			ws.recv(snapshot({ lastSeq: 600 }));
			for (const from of [1, 201, 401]) ws.recv(page(from, from + 199));
			client.flush();
			off();
			expect(seen.filter((x) => x !== undefined)).toEqual([600]);
			expect(
				getThreadStore(TID)
					.getState()
					.entries.map((e) => e.seq),
			).toEqual(Array.from({ length: 600 }, (_, i) => i + 1));
		});

		it("离开后旧订阅的批次在途中到齐：整窗落地，重进从最新处续传", async () => {
			const ws = await connected(client);
			const unsub = client.subscribe(TID, { tail: 600 });
			ws.recv(snapshot({ lastSeq: 400 }));
			ws.recv(page(1, 200));
			unsub();
			ws.recv(page(201, 400));
			client.flush();
			client.subscribe(TID, { tail: 600 });
			expect(ws.subs().at(-1)).toMatchObject({ afterSeq: 400 });
			expect(getThreadStore(TID).getState().entries).toHaveLength(400);
		});

		it("中途断线：已到的几批保留，重连从它们之后续传", async () => {
			const ws = await connected(client);
			client.subscribe(TID, { tail: 600 });
			ws.recv(snapshot({ lastSeq: 600 }));
			ws.recv(page(1, 200));
			ws.recv(page(201, 400));
			ws.drop();
			const again = await connected(client);
			expect(again.subs().at(-1)).toMatchObject({ afterSeq: 400 });
		});

		it("中途转录被重写：已到的旧条目不会在重置之后又冒出来", async () => {
			const ws = await connected(client);
			client.subscribe(TID, { tail: 600 });
			ws.recv(snapshot({ lastSeq: 400 }));
			ws.recv(page(1, 200));
			ws.recv({ type: "transcript.reset", threadId: TID, transcriptRev: 2 });
			expect(ws.subs().at(-1)).toMatchObject({ afterSeq: 0, transcriptRev: 2 });
			expect(getThreadStore(TID).getState().entries).toEqual([]);
			ws.recv(snapshot({ lastSeq: 2, transcriptRev: 2 }));
			ws.recv(page(1, 2));
			client.flush();
			expect(getThreadStore(TID).getState().entries).toHaveLength(2);
		});
	});

	it("fullReplay 快照作废缓存条目：补发到达前暂留显示，首批补发到达时换掉", async () => {
		const ws = await connected(client);
		client.subscribe(TID);
		ws.recv(snapshot({ lastSeq: 3 }));
		ws.recv({
			type: "entries",
			threadId: TID,
			entries: [entry(1), entry(2), entry(3)],
			lastSeq: 3,
		});
		ws.recv(snapshot({ lastSeq: 5, transcriptRev: 2, fullReplay: true }));
		client.flush();
		let st = getThreadStore(TID).getState();
		expect(st.awaitingReplay).toBe(true);
		expect(st.entries.map((e) => e.seq)).toEqual([1, 2, 3]);
		expect(st.lastSeq).toBe(0);
		expect(st.transcriptRev).toBe(2);

		ws.recv({
			type: "entries",
			threadId: TID,
			entries: [entry(4), entry(5)],
			lastSeq: 5,
		});
		client.flush();
		st = getThreadStore(TID).getState();
		expect(st.awaitingReplay).toBe(false);
		expect(st.entries.map((e) => e.seq)).toEqual([4, 5]);
		expect(st.lastSeq).toBe(5);
	});

	it("transcript.reset：清空条目并立即以 afterSeq=0 + 新 rev 重新订阅", async () => {
		const ws = await connected(client);
		client.subscribe(TID);
		ws.recv(snapshot({ lastSeq: 2 }));
		ws.recv({
			type: "entries",
			threadId: TID,
			entries: [entry(1), entry(2)],
			lastSeq: 2,
		});
		client.flush();
		ws.recv({ type: "transcript.reset", threadId: TID, transcriptRev: 7 });
		const st = getThreadStore(TID).getState();
		expect(st.entries).toEqual([]);
		expect(st.transcriptRev).toBe(7);
		expect(ws.subs().at(-1)).toEqual({
			type: "sub",
			threadId: TID,
			afterSeq: 0,
			transcriptRev: 7,
		});
	});

	it("plan.resolved 清除本端的计划提案", async () => {
		const ws = await connected(client);
		client.subscribe(TID);
		ws.recv(
			snapshot(
				{},
				{
					planProposal: {
						type: "plan_proposal",
						title: "p",
						plan: "x",
						suggestedFileName: "p.md",
						options: [],
					},
				},
			),
		);
		client.flush();
		expect(getThreadStore(TID).getState().planProposal).not.toBeNull();
		ws.recv({ type: "plan.resolved", threadId: TID });
		client.flush();
		expect(getThreadStore(TID).getState().planProposal).toBeNull();
	});

	it("close() 同步清理：ping 计时器停掉、在途命令立即拒绝（W8）", async () => {
		const setI = vi.spyOn(globalThis, "setInterval");
		const clearI = vi.spyOn(globalThis, "clearInterval");
		const ws = await connected(client);
		const ping = setI.mock.results.at(-1)?.value;
		expect(ping).toBeDefined();
		const pending = client.cmd(TID, { type: "get_state" });
		client.close();
		await expect(pending).rejects.toMatchObject({ code: "disconnected" });
		expect(clearI).toHaveBeenCalledWith(ping);
		// 迟到的原生 close 事件已摘除，不会触发重连
		await vi.advanceTimersByTimeAsync(20_000);
		expect(ws.onclose).toBeNull();
		expect(FakeWS.instances).toHaveLength(1);
		expect(connectionStore.getState().status).toBe("idle");
	});

	it("断线时在途的命令：重连后在 sub 之后用同一个 id 与幂等键重发，应答照常兑现", async () => {
		const ws = await connected(client);
		client.subscribe(TID);
		const pending = client.cmd(TID, { type: "prompt", message: "hi" });
		const [first] = ws.cmds("prompt");
		expect(first?.key).toMatch(/^[0-9a-f]{32}$/);

		ws.drop();
		await vi.advanceTimersByTimeAsync(500);
		await vi.waitFor(() => expect(FakeWS.instances.length).toBe(2));
		const ws2 = FakeWS.instances[1] as FakeWS;
		ws2.accept();
		const subAt = ws2.sent.findIndex((m) => m.type === "sub");
		const cmdAt = ws2.sent.findIndex((m) => m.type === "cmd");
		expect(subAt).toBeGreaterThanOrEqual(0);
		expect(cmdAt).toBeGreaterThan(subAt);
		const resent = ws2.sent[cmdAt];
		expect(resent?.id).toBe(first?.id);
		expect(resent?.key).toBe(first?.key);
		expect(resent?.frame).toEqual(first?.frame);

		ws2.recv({
			type: "res",
			threadId: TID,
			id: first?.id,
			response: { success: true, data: { ok: 1 } },
		});
		await expect(pending).resolves.toEqual({ ok: 1 });
	});

	it("作答：连接已断而没发现时，几秒没回执就探测、重连，用同一个键重发；被别处抢先时报 ui_resolved", async () => {
		const ws = await connected(client);
		const answers = (w: FakeWS) =>
			w.sent.filter((m) => m.type === "ui.response");
		const frame = { type: "extension_ui_response", id: "u1", value: "长回答" };
		const done = client.answerUi(TID, frame, "key-0001");
		const outcome = done.then(
			() => "ok",
			(e: OmpCommandError) => e.code,
		);
		expect(answers(ws)).toEqual([
			expect.objectContaining({ threadId: TID, frame, key: "key-0001" }),
		]);
		// 半开的连接：发得出去，但什么也收不到
		await vi.advanceTimersByTimeAsync(12_000);
		await vi.waitFor(() => expect(FakeWS.instances.length).toBe(2));
		const ws2 = FakeWS.instances[1] as FakeWS;
		ws2.accept();
		expect(answers(ws2)).toEqual(answers(ws));
		const id = answers(ws2)[0]?.id;
		ws2.recv({
			type: "error",
			threadId: TID,
			id,
			code: "ui_resolved",
			message: "",
		});
		expect(await outcome).toBe("ui_resolved");
	});

	it("wasReceived：用别处发消息的键只核对不下发；没收到过的只在键还没过期时算数，断线了到点报错", async () => {
		const ws = await connected(client);
		const ask = (sentAt = Date.now()) =>
			client.wasReceived(TID, "share-0001", sentAt).then(
				(yes) => yes,
				(e: OmpCommandError) => e.code,
			);
		const answer = (m: Json) =>
			ws.recv({
				threadId: TID,
				id: ws.sent.filter((s) => s.type === "cmd").at(-1)?.id,
				...m,
			});
		const missing = { type: "error", code: "send_not_received", message: "" };
		const got = ask();
		expect(ws.sent.at(-1)).toMatchObject({ key: "share-0001", check: true });
		answer({ type: "res", response: { success: true } });
		expect(await got).toBe(true);
		const returned = ask();
		answer({ type: "error", code: "send_returned", message: "" });
		expect(await returned).toBe(true);
		const never = ask();
		answer(missing);
		expect(await never).toBe(false);
		const stale = ask(Date.now() - 24 * 3_600_000);
		answer(missing);
		expect(await stale).toBe("send_not_received");

		// 同一个键再问：重放的应答只有 error、没有 code
		const again = ask();
		answer({
			type: "res",
			response: { success: false, error: "send_not_received" },
		});
		expect(await again).toBe(false);

		const cut = ask();
		ws.drop();
		await vi.advanceTimersByTimeAsync(20_000);
		expect(await cut).toBe("timeout");
	});

	it("作答：等回执超时先用原来的键核对，不当作没送达；核对时断线就等连上再问", async () => {
		const ws = await connected(client);
		const answers = (w: FakeWS) =>
			w.sent.filter((m) => m.type === "ui.response");
		// 连接是好的，只是一直没有回执
		const alive = (w: FakeWS) => {
			const send = w.send.bind(w);
			w.send = (data: string) => {
				send(data);
				if (JSON.parse(data).type === "ping")
					queueMicrotask(() => w.recv({ type: "pong" }));
			};
		};
		alive(ws);
		const frame = { type: "extension_ui_response", id: "u1", value: "甲" };
		const submit = (key: string) =>
			client.answerUi(TID, frame, key).then(
				() => "ok",
				(e: OmpCommandError) => e.code,
			);
		const accepted = submit("key-0001");
		await vi.advanceTimersByTimeAsync(20_000);
		const [first, check, ...more] = answers(ws);
		expect(more).toEqual([]);
		expect(first).not.toHaveProperty("check");
		expect(check).toMatchObject({ frame, key: "key-0001", check: true });
		ws.recv({
			type: "res",
			threadId: TID,
			id: check?.id,
			response: { success: true },
		});
		expect(await accepted).toBe("ok");

		const late = submit("key-0002");
		await vi.advanceTimersByTimeAsync(20_000);
		ws.drop();
		await vi.waitFor(() => expect(FakeWS.instances.length).toBe(2), 5_000);
		const ws2 = FakeWS.instances[1] as FakeWS;
		ws2.accept();
		const [again, ...rest] = answers(ws2);
		expect(rest).toEqual([]);
		expect(again).toMatchObject({ key: "key-0002", check: true });
		ws2.recv({
			type: "res",
			threadId: TID,
			id: again?.id,
			response: { success: true },
		});
		expect(await late).toBe("ok");
	});

	it("断线时提交的消息：不管断多久都等着，连上后按先后各发一次；发出前可以取消", async () => {
		const ws = await connected(client);
		ws.drop();
		const outcomes: string[] = [];
		const cancels: (() => void)[] = [];
		const released: string[] = [];
		for (const message of ["一", "二", "三"])
			void client
				.cmd(TID, { type: "prompt", message }, 5_000, false, (c) => {
					if (c) cancels.push(c);
					else released.push(message);
				})
				.then(
					() => outcomes.push(message),
					(e: OmpCommandError) => outcomes.push(`${message}:${e.code}`),
				);
		await expect(
			client.cmd(TID, { type: "prompt", message: "没说可以等的" }),
		).rejects.toMatchObject({ code: "disconnected" });
		cancels[1]?.();
		await vi.waitFor(() => expect(FakeWS.instances.length).toBe(2), 5_000);
		await vi.advanceTimersByTimeAsync(6_000);
		expect(outcomes).toEqual(["二:cancelled"]);

		const ws2 = FakeWS.instances.at(-1) as FakeWS;
		ws2.accept();
		expect(ws2.cmds("prompt").map((m) => m.frame)).toEqual([
			{ type: "prompt", message: "一" },
			{ type: "prompt", message: "三" },
		]);
		// 写出去之后取消不了：服务端可能已经收下
		expect(released).toEqual(["一", "三"]);
		cancels[0]?.();
		for (const m of ws2.cmds("prompt"))
			ws2.recv({
				type: "res",
				threadId: TID,
				id: m.id,
				response: { success: true },
			});
		await vi.advanceTimersByTimeAsync(0);
		expect(outcomes).toEqual(["二:cancelled", "一", "三"]);
	});

	it("写出去过、隔了一天才连上：不自动重发，说明无法确认", async () => {
		const ws = await connected(client);
		const outcome = client.cmd(TID, { type: "prompt", message: "一" }).then(
			() => "ok",
			(e: OmpCommandError) => e.code,
		);
		ws.drop();
		await vi.waitFor(() => expect(FakeWS.instances.length).toBe(2), 5_000);
		const ws2 = FakeWS.instances[1] as FakeWS;
		const later = Date.now() + 25 * 3_600_000;
		const clock = vi.spyOn(Date, "now").mockReturnValue(later);
		ws2.accept();
		clock.mockRestore();
		expect(await outcome).toBe("send_unconfirmed");
		expect(ws2.cmds("prompt")).toEqual([]);
	});

	it("消息等应答超时：带原来的键核对；受理了算成功，没收到过才算没送达，核对不出来只说无法确认；其它命令不核对", async () => {
		const ws = await connected(client);
		const outcomes: string[] = [];
		const send = (frame: { type: string }) =>
			client.cmd(TID, frame as Parameters<typeof client.cmd>[1], 5_000).then(
				() => outcomes.push("ok"),
				(e: OmpCommandError) => outcomes.push(e.code),
			);
		const last = () => ws.sent.at(-1);
		const wait = () => vi.advanceTimersByTimeAsync(5_000);
		const prompt = { type: "prompt", message: "二" };

		void send(prompt);
		const first = last();
		await wait();
		expect(last()).toMatchObject({ key: first?.key, check: true });
		ws.recv({
			type: "res",
			threadId: TID,
			id: last()?.id,
			response: { success: true },
		});
		await vi.advanceTimersByTimeAsync(0);

		void send(prompt);
		await wait();
		ws.recv({
			type: "error",
			threadId: TID,
			id: last()?.id,
			code: "send_not_received",
			message: "",
		});
		await vi.advanceTimersByTimeAsync(0);

		void send({ type: "get_state" });
		await wait();
		expect(last()).not.toHaveProperty("check");

		void send(prompt);
		await wait();
		await vi.advanceTimersByTimeAsync(20_000);
		expect(outcomes).toEqual([
			"ok",
			"send_not_received",
			"timeout",
			"send_unconfirmed",
		]);
	});

	it("作答：断线期间会话结束，重新连上后不以新会话的身份补发旧回答", async () => {
		const ws = await connected(client);
		const frame = { type: "extension_ui_response", id: "u1", value: "旧回答" };
		const outcome = client.answerUi(TID, frame, "key-0001").then(
			() => "ok",
			(e: OmpCommandError) => e.code,
		);
		ws.drop();
		client.cancelUnsettled();
		expect(await outcome).toBe("cancelled");
		await vi.waitFor(() => expect(FakeWS.instances.length).toBe(2), 5_000);
		const ws2 = FakeWS.instances[1] as FakeWS;
		ws2.accept();
		expect(ws2.sent.filter((m) => m.type === "ui.response")).toEqual([]);
	});

	it("快照恢复已有队列时拉取可编辑条目（W11）", async () => {
		const ws = await connected(client);
		client.subscribe(TID);
		ws.recv(
			snapshot(
				{},
				{
					status: "ready",
					state: { isStreaming: false, isSettled: true },
					queue: {
						type: "queue_update",
						steering: [],
						followUp: ["later"],
					},
				},
			),
		);
		vi.advanceTimersByTime(250);
		expect(ws.cmds("get_queue")).toHaveLength(1);
	});

	it("live.reset 后主动刷新 state（W3）", async () => {
		const ws = await connected(client);
		client.subscribe(TID);
		ws.recv({ type: "live.reset", threadId: TID, processEnded: false });
		vi.advanceTimersByTime(250);
		expect(ws.cmds("get_state")).toHaveLength(1);
	});

	it("订阅时 agent 还没就绪（orb 冻结后唤醒、新线程）：agent.status ready 到达就拉 state 与命令表，不等下一个回合", async () => {
		const ws = await connected(client);
		client.subscribe(TID);
		// 快照里 agent 在启动、没有 state；唤醒期间回合不会开始，靠帧补拉永远等不到
		ws.recv(snapshot());
		vi.advanceTimersByTime(250);
		expect(ws.cmds("get_state")).toHaveLength(0);
		ws.recv({ type: "agent.status", threadId: TID, status: "ready" });
		vi.advanceTimersByTime(250);
		client.flush();
		expect(getThreadStore(TID).getState().agentStatus).toBe("ready");
		expect(ws.cmds("get_available_commands")).toHaveLength(1);
		const [cmd] = ws.cmds("get_state");
		ws.recv({
			type: "res",
			threadId: TID,
			id: cmd?.id,
			response: {
				success: true,
				data: { model: { id: "m" }, isStreaming: false, isSettled: true },
			},
		});
		await vi.advanceTimersByTimeAsync(0);
		client.flush();
		expect(getThreadStore(TID).getState().state?.model?.id).toBe("m");
		// 回合中的普通帧不额外查询
		ws.recv({ type: "frame", threadId: TID, frame: { type: "message_start" } });
		vi.advanceTimersByTime(250);
		expect(ws.cmds("get_state")).toHaveLength(1);
	});

	it("agent.status 非 ready（starting / exited）只更新状态，不发查询", async () => {
		const ws = await connected(client);
		client.subscribe(TID);
		ws.recv(snapshot({}, { status: "ready" }));
		vi.advanceTimersByTime(250);
		const before = ws.cmds("get_state").length;
		ws.recv({ type: "agent.status", threadId: TID, status: "exited" });
		vi.advanceTimersByTime(250);
		client.flush();
		expect(getThreadStore(TID).getState().agentStatus).toBe("exited");
		expect(ws.cmds("get_state")).toHaveLength(before);
	});

	it("只在当前连接有效的命令（强制停止）断线即失败，重连后不补发；换票同样", async () => {
		let ws = await connected(client);
		const forced = client.cmd(
			TID,
			{ type: "abort", orynTurn: "a", orynForce: "tk" } as { type: "abort" },
			undefined,
			true,
		);
		const ticket = client.confirmStop(TID, "a");
		const bound = client.cmd(TID, { type: "abort" });
		void bound.catch(() => undefined);
		const failed = Promise.allSettled([forced, ticket]);
		ws.close();
		await vi.advanceTimersByTimeAsync(1_000);
		expect(await failed).toMatchObject([
			{ status: "rejected", reason: { code: "disconnected" } },
			{ status: "rejected", reason: { code: "disconnected" } },
		]);
		await vi.waitFor(() => expect(FakeWS.instances.length).toBe(2));
		ws = FakeWS.instances[1] as FakeWS;
		ws.accept();
		expect(ws.sent.filter((m) => m.type === "stop.confirm")).toEqual([]);
		expect(ws.cmds("abort")).toHaveLength(1);
		expect(ws.cmds("abort")[0]?.frame).toEqual({ type: "abort" });
	});

	it("带密钥的回答（作为消息发出）断线即失败，重连后不自动补发；用同一个键重试", async () => {
		let ws = await connected(client);
		const sent = client.answerByMessage(TID, "→ @s:k", "key-0001");
		const failed = Promise.allSettled([sent]);
		ws.close();
		await vi.advanceTimersByTimeAsync(1_000);
		expect(await failed).toMatchObject([
			{ status: "rejected", reason: { code: "disconnected" } },
		]);
		await vi.waitFor(() => expect(FakeWS.instances.length).toBe(2));
		ws = FakeWS.instances[1] as FakeWS;
		ws.accept();
		expect(ws.cmds("steer")).toHaveLength(0);
		void client.answerByMessage(TID, "→ @s:k", "key-0001").catch(() => {});
		expect(ws.cmds("steer")).toMatchObject([
			{ key: "key-0001", frame: { type: "steer", message: "→ @s:k" } },
		]);
	});

	it("命令的应答到达时，同一批里先到的回合变化已经落地", async () => {
		const ws = await connected(client);
		client.subscribe(TID);
		ws.recv(snapshot());
		const seen = client
			.cmd(TID, { type: "abort" })
			.catch(() => getThreadStore(TID).getState().turn.current?.id);
		const turn = { id: "b", text: "B", verifiable: true };
		ws.recv({ type: "agent.turn", threadId: TID, turn });
		ws.recv({
			type: "error",
			id: ws.cmds("abort")[0]?.id,
			code: "turn_changed",
			message: "",
		});
		expect(await seen).toBe("b");
	});

	describe("断线期间完成的 btw：重连后向 Core 对账（WS1-02）", () => {
		const rec = (status: string, p: Json = {}): Json => ({
			id: "b1",
			leafId: null,
			question: "手动问题：这段代码做什么？",
			answer: status === "complete" ? "答案" : "",
			status,
			createdAt: 1,
			updatedAt: 1,
			...p,
		});
		const ready = (): Json =>
			snapshot({}, { status: "ready", state: { isStreaming: false } });

		/** 收到手动 btw 的 running 后断线重连，返回新连接（已落地 ready 快照、副作用已排程） */
		async function reconnectWhileRunning(ws: FakeWS): Promise<FakeWS> {
			ws.recv({
				type: "frame",
				threadId: TID,
				frame: { type: "btw_record", record: rec("running") },
			});
			client.flush();
			expect(sideAskBusy(TID)).toBe(true);
			// 浏览器 WS 断开；Core 在断线期间完成，完成的 btw_record 没有任何客户端收到
			ws.drop();
			await vi.advanceTimersByTimeAsync(500);
			await vi.waitFor(() => expect(FakeWS.instances.length).toBe(2));
			const ws2 = FakeWS.instances[1] as FakeWS;
			ws2.accept();
			// 服务端快照的 Live 不含 btw
			ws2.recv(ready());
			vi.advanceTimersByTime(250);
			return ws2;
		}

		it("重连快照后取权威 btw 历史并入：running 收敛为完成，选区 AI 动作恢复可用", async () => {
			const ws = await connected(client);
			client.subscribe(TID);
			ws.recv(ready());
			vi.advanceTimersByTime(250);
			// 本地没有未终结的 btw 时不多发查询
			expect(ws.cmds("get_btw_history")).toHaveLength(0);
			const ws2 = await reconnectWhileRunning(ws);
			const [cmd] = ws2.cmds("get_btw_history");
			expect(cmd).toBeDefined();
			ws2.recv({
				type: "res",
				threadId: TID,
				id: cmd?.id,
				response: { success: true, data: { records: [rec("complete")] } },
			});
			await vi.advanceTimersByTimeAsync(0);
			client.flush();
			expect(getThreadStore(TID).getState().btw.b1?.status).toBe("complete");
			expect(sideAskBusy(TID)).toBe(false);
		});

		it("对账请求在途时先到的更新 btw_record 不被应答回退；本地没有的记录照常并入", async () => {
			const ws = await connected(client);
			client.subscribe(TID);
			ws.recv(ready());
			const ws2 = await reconnectWhileRunning(ws);
			const [cmd] = ws2.cmds("get_btw_history");
			expect(cmd).toBeDefined();
			// 应答前到达更新的一轮：b1 已完成并开始了追问
			const newer = rec("complete", {
				updatedAt: 5,
				followUps: [
					{
						question: "追问",
						answer: "",
						status: "running",
						createdAt: 5,
						updatedAt: 5,
					},
				],
			});
			ws2.recv({
				type: "frame",
				threadId: TID,
				frame: { type: "btw_record", record: newer },
			});
			// 应答是 Core 在那之前读出的历史
			ws2.recv({
				type: "res",
				threadId: TID,
				id: cmd?.id,
				response: {
					success: true,
					data: {
						records: [
							rec("complete"),
							rec("complete", { id: "b0", createdAt: 0 }),
						],
					},
				},
			});
			await vi.advanceTimersByTimeAsync(0);
			client.flush();
			const s = getThreadStore(TID).getState();
			expect(s.btw.b1?.followUps).toHaveLength(1);
			expect(s.btw.b1?.followUps?.[0]?.status).toBe("running");
			expect(s.btw.b0?.status).toBe("complete");
			expect(s.btwOrder).toEqual(["b1", "b0"]);
		});

		it("agent 换代（agent.status ready）时同样对账未终结的 btw", async () => {
			const ws = await connected(client);
			client.subscribe(TID);
			ws.recv(ready());
			ws.recv({
				type: "frame",
				threadId: TID,
				frame: { type: "btw_record", record: rec("running") },
			});
			client.flush();
			vi.advanceTimersByTime(250);
			expect(ws.cmds("get_btw_history")).toHaveLength(0);
			ws.recv({ type: "agent.status", threadId: TID, status: "exited" });
			ws.recv({ type: "agent.status", threadId: TID, status: "ready" });
			vi.advanceTimersByTime(250);
			expect(ws.cmds("get_btw_history")).toHaveLength(1);
		});
	});

	it("schedules.changed 与每次连接建立都通知定时监听者；取消订阅后不再通知（M9 审查 W6）", async () => {
		const seen = vi.fn();
		const off = client.onSchedulesChanged(seen);
		const ws = await connected(client);
		// 连接建立：断线期间错过的推送无从补发，先整体对账一次
		expect(seen).toHaveBeenCalledTimes(1);
		ws.recv({ type: "schedules.changed", scheduleId: "sch_1" });
		expect(seen).toHaveBeenCalledTimes(2);
		// 不相干的消息不触发
		ws.recv({ type: "pong" });
		expect(seen).toHaveBeenCalledTimes(2);
		// 断线重连：新连接 open 时再通知一次
		ws.drop();
		vi.advanceTimersByTime(500);
		await vi.waitFor(() => expect(FakeWS.instances.length).toBe(2));
		(FakeWS.instances[1] as FakeWS).accept();
		expect(seen).toHaveBeenCalledTimes(3);
		off();
		(FakeWS.instances[1] as FakeWS).recv({
			type: "schedules.changed",
			scheduleId: "sch_1",
		});
		expect(seen).toHaveBeenCalledTimes(3);
	});

	it("assistant.identity.changed 与每次连接建立都通知主 Bot 身份监听者；取消订阅后不再通知（M41）", async () => {
		const seen = vi.fn();
		const off = client.onAssistantIdentityChanged(seen);
		const ws = await connected(client);
		expect(seen).toHaveBeenCalledTimes(1);
		ws.recv({ type: "assistant.identity.changed" });
		expect(seen).toHaveBeenCalledTimes(2);
		ws.recv({ type: "boxes.changed" });
		expect(seen).toHaveBeenCalledTimes(2);
		ws.drop();
		vi.advanceTimersByTime(500);
		await vi.waitFor(() => expect(FakeWS.instances.length).toBe(2));
		(FakeWS.instances[1] as FakeWS).accept();
		expect(seen).toHaveBeenCalledTimes(3);
		off();
		(FakeWS.instances[1] as FakeWS).recv({
			type: "assistant.identity.changed",
		});
		expect(seen).toHaveBeenCalledTimes(3);
	});

	it("身份变更带消息里的 botId（省略 = 主 Bot），连接建立时带 null；bots.changed 与连接建立通知 Bot 列表监听者（M44）", async () => {
		const identity = vi.fn();
		const bots = vi.fn();
		client.onAssistantIdentityChanged(identity);
		client.onBotsChanged(bots);
		const ws = await connected(client);
		expect(identity).toHaveBeenLastCalledWith(null);
		expect(bots).toHaveBeenCalledTimes(1);
		ws.recv({ type: "assistant.identity.changed", botId: "bot_a" });
		expect(identity).toHaveBeenLastCalledWith("bot_a");
		ws.recv({ type: "assistant.identity.changed" });
		expect(identity).toHaveBeenLastCalledWith(undefined);
		ws.recv({ type: "bots.changed" });
		expect(bots).toHaveBeenCalledTimes(2);
		expect(identity).toHaveBeenCalledTimes(3);
	});

	it("composer.changed 与连接建立通知常用语监听者；取消订阅后不再通知（M47）", async () => {
		const seen = vi.fn();
		const off = client.onComposerChanged(seen);
		const ws = await connected(client);
		expect(seen).toHaveBeenCalledTimes(1);
		ws.recv({ type: "composer.changed" });
		expect(seen).toHaveBeenCalledTimes(2);
		off();
		ws.recv({ type: "composer.changed" });
		expect(seen).toHaveBeenCalledTimes(2);
	});

	it("attention.changed 与连接建立通知「等你的」监听者；取消订阅后不再通知（M48）", async () => {
		const seen = vi.fn();
		const off = client.onAttentionChanged(seen);
		const ws = await connected(client);
		expect(seen).toHaveBeenCalledTimes(1);
		ws.recv({ type: "attention.changed" });
		expect(seen).toHaveBeenCalledTimes(2);
		off();
		ws.recv({ type: "attention.changed" });
		expect(seen).toHaveBeenCalledTimes(2);
	});

	it("artifacts.changed 与连接建立通知列表监听者；artifact.version 按 id 分发；watch 引用计数并在重连后重发（M14）", async () => {
		const changed = vi.fn();
		client.onArtifactsChanged(changed);
		const mine = vi.fn();
		const other = vi.fn();
		client.onArtifact("art_A", mine);
		client.onArtifact("art_B", other);
		const ws = await connected(client);
		expect(changed).toHaveBeenCalledTimes(1);
		ws.recv({ type: "artifacts.changed" });
		expect(changed).toHaveBeenCalledTimes(2);
		ws.recv({ type: "artifact.version", id: "art_A", version: 4 });
		expect(mine).toHaveBeenCalledWith({
			type: "artifact.version",
			id: "art_A",
			version: 4,
		});
		expect(other).not.toHaveBeenCalled();

		const offA = client.watchArtifact("art_A");
		const offB = client.watchArtifact("art_A");
		const watches = () =>
			ws.sent.filter(
				(m) => m.type === "artifact.watch" || m.type === "artifact.unwatch",
			);
		expect(watches()).toEqual([{ type: "artifact.watch", id: "art_A" }]);
		client.watchArtifact("art_A", "c2")();
		expect(watches().at(-1)).toEqual({
			type: "artifact.watch",
			id: "art_A",
			page: "c2",
		});
		offA();
		expect(watches().at(-1)?.type).toBe("artifact.watch");
		ws.drop();
		await vi.advanceTimersByTimeAsync(500);
		await vi.waitFor(() => expect(FakeWS.instances.length).toBe(2));
		const ws2 = FakeWS.instances[1] as FakeWS;
		ws2.accept();
		expect(ws2.sent).toContainEqual({
			type: "artifact.watch",
			id: "art_A",
			page: "c2",
		});
		expect(changed).toHaveBeenCalledTimes(3);
		offB();
		expect(ws2.sent.at(-1)).toEqual({ type: "artifact.unwatch", id: "art_A" });
	});

	it("rooms.changed 带 roomId、连接建立带 null；room.message 带 roomId 与 seq；watchRoom 引用计数并在重连后重发（M46）", async () => {
		const changed = vi.fn();
		const message = vi.fn();
		client.onRoomsChanged(changed);
		client.onRoomMessage(message);
		const ws = await connected(client);
		expect(changed).toHaveBeenLastCalledWith(null);
		ws.recv({ type: "rooms.changed", roomId: "room_A" });
		expect(changed).toHaveBeenLastCalledWith("room_A");
		ws.recv({ type: "rooms.changed" });
		expect(changed).toHaveBeenLastCalledWith(undefined);
		ws.recv({ type: "room.message", roomId: "room_A", seq: 7 });
		expect(message).toHaveBeenCalledWith("room_A", 7);

		const rooms = (sent: Record<string, unknown>[]) =>
			sent.filter((m) => m.type === "room.watch" || m.type === "room.unwatch");
		const offA = client.watchRoom("room_A");
		const offB = client.watchRoom("room_A");
		expect(rooms(ws.sent)).toEqual([{ type: "room.watch", roomId: "room_A" }]);
		offA();
		offA();
		expect(rooms(ws.sent)).toHaveLength(1);
		ws.drop();
		await vi.advanceTimersByTimeAsync(500);
		await vi.waitFor(() => expect(FakeWS.instances.length).toBe(2));
		const ws2 = FakeWS.instances[1] as FakeWS;
		ws2.accept();
		expect(rooms(ws2.sent)).toEqual([{ type: "room.watch", roomId: "room_A" }]);
		expect(changed).toHaveBeenLastCalledWith(null);
		offB();
		expect(rooms(ws2.sent).at(-1)).toEqual({
			type: "room.unwatch",
			roomId: "room_A",
		});
	});

	describe("死连接检测（M9.6 验收 R9）", () => {
		const PING = 25_000;

		it("断开时记下最后一次收到消息的时刻，不是发现断了的时刻", async () => {
			const ws = await connected(client);
			const clock = vi.spyOn(Date, "now").mockReturnValue(5_000);
			ws.recv({ type: "pong" });
			clock.mockReturnValue(200_000);
			ws.drop();
			expect(connectionStore.getState()).toMatchObject({
				status: "reconnecting",
				heardAt: 5_000,
			});
			clock.mockRestore();
			// 切回前台从头重连时状态变回「连接中」，时刻不能丢；真连上才清
			connectionStore.setState({ attempts: 0 });
			client.retryNow();
			expect(connectionStore.getState().heardAt).toBe(5_000);
		});

		it("一次 ping 之后整个心跳周期没有任何消息：放弃连接、显示重连并重建", async () => {
			const ws = await connected(client);
			vi.advanceTimersByTime(PING);
			expect(ws.sent.filter((m) => m.type === "ping")).toHaveLength(1);
			expect(connectionStore.getState().status).toBe("open");
			// 半开连接：服务端什么都不回，也不会有 close 事件
			vi.advanceTimersByTime(PING);
			expect(ws.readyState).toBe(FakeWS.CLOSED);
			expect(connectionStore.getState().status).toBe("reconnecting");
			expect(connectionStore.getState().lastError).toBe("heartbeat timeout");
			vi.advanceTimersByTime(500);
			await vi.waitFor(() => expect(FakeWS.instances.length).toBe(2));
			(FakeWS.instances[1] as FakeWS).accept();
			expect(connectionStore.getState().status).toBe("open");
		});

		it("有回音（pong 或任何消息）就不算死", async () => {
			const ws = await connected(client);
			for (let i = 0; i < 4; i++) {
				vi.advanceTimersByTime(PING);
				ws.recv(
					i % 2
						? { type: "pong" }
						: { type: "schedules.changed", scheduleId: "sch_1" },
				);
			}
			expect(ws.readyState).toBe(FakeWS.OPEN);
			expect(FakeWS.instances).toHaveLength(1);
			expect(connectionStore.getState().status).toBe("open");
		});

		it("浏览器报断网：立即放弃连接；恢复联网立即重连（不等退避）", async () => {
			const ws = await connected(client);
			window.dispatchEvent(new Event("offline"));
			expect(ws.readyState).toBe(FakeWS.CLOSED);
			expect(connectionStore.getState().status).toBe("reconnecting");
			window.dispatchEvent(new Event("online"));
			await vi.waitFor(() => expect(FakeWS.instances.length).toBe(2));
			(FakeWS.instances[1] as FakeWS).accept();
			expect(connectionStore.getState().status).toBe("open");
		});

		it("用户关闭之后，断网 / 联网事件都不再动连接", async () => {
			await connected(client);
			client.close();
			window.dispatchEvent(new Event("offline"));
			window.dispatchEvent(new Event("online"));
			vi.advanceTimersByTime(60_000);
			expect(FakeWS.instances).toHaveLength(1);
			expect(connectionStore.getState().status).toBe("idle");
		});

		it("取票据挂死：超过 TICKET_TIMEOUT_MS 主动中止并重连", async () => {
			let calls = 0;
			vi.stubGlobal(
				"fetch",
				vi.fn((_input: RequestInfo | URL, init?: RequestInit) => {
					calls++;
					if (calls === 1) {
						return new Promise<Response>((_resolve, reject) => {
							init?.signal?.addEventListener("abort", () =>
								reject(init.signal?.reason ?? new Error("aborted")),
							);
						});
					}
					return Promise.resolve(
						Response.json({ ticket: "tk2", expiresIn: 30 }),
					);
				}),
			);
			client.connect();
			expect(connectionStore.getState().status).toBe("connecting");
			await vi.advanceTimersByTimeAsync(TICKET_TIMEOUT_MS);
			expect(connectionStore.getState().status).toBe("reconnecting");
			await vi.advanceTimersByTimeAsync(500);
			await vi.waitFor(() => expect(FakeWS.instances.length).toBe(1));
			(FakeWS.instances[0] as FakeWS).accept();
			expect(connectionStore.getState().status).toBe("open");
		});

		it("WebSocket 握手卡在 CONNECTING：超过 CONNECT_TIMEOUT_MS 放弃并重连", async () => {
			client.connect();
			await vi.waitFor(() => expect(FakeWS.instances.length).toBe(1));
			const stuck = FakeWS.instances[0] as FakeWS;
			expect(stuck.readyState).toBe(FakeWS.CONNECTING);
			await vi.advanceTimersByTimeAsync(CONNECT_TIMEOUT_MS);
			expect(stuck.readyState).toBe(FakeWS.CLOSED);
			expect(connectionStore.getState().status).toBe("reconnecting");
			expect(connectionStore.getState().lastError).toBe("connect timeout");
			await vi.advanceTimersByTimeAsync(500);
			await vi.waitFor(() => expect(FakeWS.instances.length).toBe(2));
			(FakeWS.instances[1] as FakeWS).accept();
			expect(connectionStore.getState().status).toBe("open");
		});

		it("Mac 休眠未触发 visibilitychange：心跳检测到墙钟跳变，立即 4s 探活并重建（不等 50s）", async () => {
			let now = 1_000_000;
			vi.spyOn(Date, "now").mockImplementation(() => now);
			const ws = await connected(client);
			// 模拟系统休眠 10 分钟后首拍心跳触发，期间未发生任何 visibilitychange
			now += 10 * 60_000;
			vi.advanceTimersByTime(PING);
			expect(ws.sent.filter((m) => m.type === "ping")).toHaveLength(1);
			// 4 秒无回应即判定半开死连接，而非再等一整个 25 秒心跳周期
			vi.advanceTimersByTime(4_000);
			expect(ws.readyState).toBe(FakeWS.CLOSED);
			expect(connectionStore.getState().status).toBe("reconnecting");
			expect(connectionStore.getState().lastError).toBe("heartbeat timeout");
		});

		it("系统唤醒（host.onWake）可解除卡死的取票据与 CONNECTING，并对静默 OPEN 连接立即探活", async () => {
			let emitWake: (() => void) | undefined;
			vi.spyOn(host, "onWake").mockImplementation((cb) => {
				emitWake = cb;
				return () => {
					emitWake = undefined;
				};
			});
			// 场景 1：握手卡在 CONNECTING，系统唤醒直接放弃并立即重建
			client.connect();
			await vi.waitFor(() => expect(FakeWS.instances.length).toBe(1));
			const ws1 = FakeWS.instances[0] as FakeWS;
			emitWake?.();
			expect(ws1.readyState).toBe(FakeWS.CLOSED);
			await vi.waitFor(() => expect(FakeWS.instances.length).toBe(2));
			const ws2 = FakeWS.instances[1] as FakeWS;
			ws2.accept();
			expect(connectionStore.getState().status).toBe("open");

			// 场景 2：连接表面 OPEN，系统唤醒立即发 ping 探活，4 秒无回应重建并触发 onReconnected
			const reconnected = vi.fn();
			client.onReconnected(reconnected);
			emitWake?.();
			expect(ws2.sent.filter((m) => m.type === "ping")).toHaveLength(1);
			vi.advanceTimersByTime(4_000);
			expect(ws2.readyState).toBe(FakeWS.CLOSED);
			await vi.advanceTimersByTimeAsync(500);
			await vi.waitFor(() => expect(FakeWS.instances.length).toBe(3));
			(FakeWS.instances[2] as FakeWS).accept();
			expect(connectionStore.getState().status).toBe("open");
			expect(reconnected).toHaveBeenCalledTimes(1);
		});

		it("窗口重新聚焦（window focus）：卡在取票据超过 2s 时中止旧请求并立刻重连", async () => {
			let now = 2_000_000;
			vi.spyOn(Date, "now").mockImplementation(() => now);
			let calls = 0;
			let abortedFirst = false;
			vi.stubGlobal(
				"fetch",
				vi.fn((_input: RequestInfo | URL, init?: RequestInit) => {
					calls++;
					if (calls === 1) {
						return new Promise<Response>((_resolve, reject) => {
							init?.signal?.addEventListener("abort", () => {
								abortedFirst = true;
								reject(init.signal?.reason ?? new Error("aborted"));
							});
						});
					}
					return Promise.resolve(
						Response.json({ ticket: "tk-fresh", expiresIn: 30 }),
					);
				}),
			);
			client.connect();
			await vi.waitFor(() => expect(calls).toBe(1));
			now += 2_500;
			window.dispatchEvent(new Event("focus"));
			expect(abortedFirst).toBe(true);
			await vi.waitFor(() => expect(FakeWS.instances.length).toBe(1));
			(FakeWS.instances[0] as FakeWS).accept();
			expect(connectionStore.getState().status).toBe("open");
		});
	});

	it("ui.response 被拒：错误进全局提示并重订阅取回待答请求（W14）", async () => {
		const ws = await connected(client);
		client.subscribe(TID);
		const subsBefore = ws.subs().length;
		ws.recv({
			type: "error",
			code: "invalid_frame",
			message: "bad",
			threadId: TID,
		});
		expect(connectionStore.getState().errors).toMatchObject([
			{ code: "invalid_frame", threadId: TID },
		]);
		expect(ws.subs()).toHaveLength(subsBefore + 1);
		const key = connectionStore.getState().errors[0]?.key as number;
		client.dismissError(key);
		expect(connectionStore.getState().errors).toEqual([]);
	});

	it("订阅不存在的线程：记下它不存在、不弹错误；索引里有的线程照常报错", async () => {
		const ws = await connected(client);
		const gone = (threadId: string) =>
			ws.recv({
				type: "error",
				code: "not_found",
				message: "thread not found",
				threadId,
			});
		gone("T-deleted");
		expect(indexStore.getState().gone.has("T-deleted")).toBe(true);
		expect(connectionStore.getState().errors).toEqual([]);
		indexStore.setState({ threads: { [TID]: {} as Thread } });
		gone(TID);
		expect(indexStore.getState().gone.has(TID)).toBe(false);
		// 开着的时候在别处被删除
		ws.recv({ type: "index.patch", upsert: [], remove: [TID], rev: 2 });
		expect(indexStore.getState().threads[TID]).toBeUndefined();
		expect(indexStore.getState().gone.has(TID)).toBe(true);
		expect(connectionStore.getState().errors).toHaveLength(1);
	});

	it("sub_failed：不弹错误，按退避重订阅并以本地游标续传；补发追平后清零，退订后不再重试", async () => {
		const ws = await connected(client);
		const off = client.subscribe(TID);
		ws.recv(snapshot({ lastSeq: 3 }));
		ws.recv({
			type: "entries",
			threadId: TID,
			entries: [entry(1)],
			lastSeq: 1,
		});
		client.flush();
		const fail = () =>
			ws.recv({
				type: "error",
				code: "sub_failed",
				message: "db",
				threadId: TID,
			});
		fail();
		expect(connectionStore.getState().errors).toEqual([]);
		const before = ws.subs().length;
		await vi.advanceTimersByTimeAsync(499);
		expect(ws.subs()).toHaveLength(before);
		await vi.advanceTimersByTimeAsync(1);
		expect(ws.subs()).toHaveLength(before + 1);
		expect(ws.subs().at(-1)).toMatchObject({ threadId: TID, afterSeq: 1 });

		// 连续失败退避增长
		fail();
		await vi.advanceTimersByTimeAsync(999);
		expect(ws.subs()).toHaveLength(before + 1);
		await vi.advanceTimersByTimeAsync(1);
		expect(ws.subs()).toHaveLength(before + 2);

		// 补发追平快照：计数清零，下次失败又从 500ms 起
		ws.recv(snapshot({ lastSeq: 3 }));
		ws.recv({
			type: "entries",
			threadId: TID,
			entries: [entry(2), entry(3)],
			lastSeq: 3,
		});
		client.flush();
		fail();
		await vi.advanceTimersByTimeAsync(500);
		expect(ws.subs()).toHaveLength(before + 3);

		fail();
		off();
		await vi.advanceTimersByTimeAsync(5_000);
		expect(ws.subs()).toHaveLength(before + 3);
	});

	it("sub_failed 后旧订阅的实时 entries（比的是旧快照）不取消重试、不清零退避", async () => {
		const ws = await connected(client);
		client.subscribe(TID);
		ws.recv(snapshot({ lastSeq: 3 }));
		ws.recv({
			type: "entries",
			threadId: TID,
			entries: [entry(1), entry(2), entry(3)],
			lastSeq: 3,
		});
		client.flush();
		const fail = () =>
			ws.recv({
				type: "error",
				code: "sub_failed",
				message: "db",
				threadId: TID,
			});
		const live = (seq: number) =>
			ws.recv({
				type: "entries",
				threadId: TID,
				entries: [entry(seq)],
				lastSeq: seq,
			});
		const before = ws.subs().length;
		fail();
		live(4);
		await vi.advanceTimersByTimeAsync(500);
		expect(ws.subs()).toHaveLength(before + 1);

		// 新 sub 在快照前又失败：期间旧订阅的 entries 不清零，退避照常增长到 1s
		fail();
		live(5);
		await vi.advanceTimersByTimeAsync(999);
		expect(ws.subs()).toHaveLength(before + 1);
		await vi.advanceTimersByTimeAsync(1);
		expect(ws.subs()).toHaveLength(before + 2);
	});

	it("终端：四种终端帧交给 terminalHub 不进 reducer；term.watch 未订阅时只记下，重连后在 sub 之后重发", async () => {
		const onFrame = vi
			.spyOn(terminalHub, "onFrame")
			.mockImplementation(() => {});
		const onLagged = vi
			.spyOn(terminalHub, "onLagged")
			.mockImplementation(() => {});
		const onResized = vi
			.spyOn(terminalHub, "onResized")
			.mockImplementation(() => {});
		const ws = await connected(client);
		client.termWatch(TID, true);
		expect(ws.sent.filter((m) => m.type === "term.watch")).toEqual([]);
		client.subscribe(TID);
		client.termWatch(TID, true);
		expect(ws.sent.at(-1)).toEqual({
			type: "term.watch",
			threadId: TID,
			on: true,
		});
		const out = {
			type: "terminal_output",
			terminalId: "t1",
			data: "x",
			seq: 1,
		};
		ws.recv({ type: "frame", threadId: TID, frame: out });
		client.flush();
		expect(onFrame).toHaveBeenCalledWith(TID, out);
		expect(getThreadStore(TID).getState().debug).toEqual([]);
		ws.recv({ type: "term.lagged", threadId: TID });
		ws.recv({
			type: "term.resized",
			threadId: TID,
			terminalId: "t1",
			cols: 90,
			rows: 20,
		});
		expect(onLagged).toHaveBeenCalledWith(TID);
		expect(onResized).toHaveBeenCalledWith(TID, "t1", 90, 20);
		ws.drop();
		await vi.advanceTimersByTimeAsync(500);
		await vi.waitFor(() => expect(FakeWS.instances.length).toBe(2));
		const ws2 = FakeWS.instances[1] as FakeWS;
		ws2.accept();
		const types = ws2.sent.map((m) => m.type);
		expect(types.indexOf("term.watch")).toBeGreaterThan(types.indexOf("sub"));
		client.termWatch(TID, false);
		expect(ws2.sent.at(-1)).toEqual({
			type: "term.watch",
			threadId: TID,
			on: false,
		});
	});

	describe("focus 随标签页可见性（M5）", () => {
		let visibility: DocumentVisibilityState;
		beforeEach(() => {
			visibility = "visible";
			vi.spyOn(document, "hasFocus").mockReturnValue(true);
			vi.spyOn(document, "visibilityState", "get").mockImplementation(
				() => visibility,
			);
		});
		const setVisibility = (v: DocumentVisibilityState) => {
			visibility = v;
			document.dispatchEvent(new Event("visibilitychange"));
		};
		const focuses = (ws: FakeWS) =>
			ws.sent.filter((m) => m.type === "focus").map((m) => m.threadId);
		const presences = (ws: FakeWS) =>
			ws.sent.filter((m) => m.type === "presence");
		const active = { type: "presence", active: true, surface: "web" };
		const away = { ...active, active: false };

		it("presence：输入共享 15 秒节流，空闲从最后一次输入起算 60 秒，恢复不传按键", async () => {
			// 同步推进 Date.now 与定时器；心跳照常收到回应，不靠重连触发上报。
			vi.useRealTimers();
			vi.useFakeTimers();
			const ws = await connected(client);
			vi.advanceTimersByTime(15_000);
			document.body.dispatchEvent(new Event("pointerdown"));
			document.dispatchEvent(new Event("touchstart"));
			vi.advanceTimersByTime(14_999);
			ws.recv({ type: "pong" });
			document.dispatchEvent(new Event("wheel"));
			expect(presences(ws)).toEqual([active, active]);
			vi.advanceTimersByTime(1);
			expect(presences(ws)).toEqual([active, active, active]);

			vi.advanceTimersByTime(25_000);
			ws.recv({ type: "pong" });
			vi.advanceTimersByTime(34_998);
			expect(presences(ws)).toEqual([active, active, active]);
			vi.advanceTimersByTime(1);
			expect(presences(ws).at(-1)).toEqual(away);
			document.dispatchEvent(new KeyboardEvent("keydown", { key: "a" }));
			expect(presences(ws)).toEqual([active, active, active, away, active]);
		});

		it("presence：失焦立即离开，聚焦或回前台恢复，后台输入不能续期", async () => {
			const ws = await connected(client);
			document.dispatchEvent(new Event("wheel"));
			window.dispatchEvent(new Event("blur"));
			document.dispatchEvent(new Event("keydown"));
			vi.advanceTimersByTime(15_000);
			expect(presences(ws)).toEqual([active, away]);
			window.dispatchEvent(new Event("focus"));
			client.focus(TID);
			setVisibility("hidden");
			document.dispatchEvent(new Event("pointerdown"));
			setVisibility("visible");
			expect(presences(ws)).toEqual([active, away, active, away, active]);
			expect(focuses(ws)).toEqual([null, TID, null, TID]);
		});

		it("presence：首连和重连都先于 focus，休眠跨过空闲期后重连不会续期", async () => {
			const now = vi.spyOn(Date, "now").mockReturnValue(1_000_000);
			client.focus(TID);
			const ws = await connected(client);
			const focus = { type: "focus", threadId: TID };
			expect(ws.sent.slice(0, 2)).toEqual([active, focus]);
			ws.drop();
			// 休眠期间空闲定时器没有机会执行。
			now.mockReturnValue(1_060_000);
			await vi.advanceTimersByTimeAsync(500);
			await vi.waitFor(() => expect(FakeWS.instances).toHaveLength(2));
			const next = FakeWS.instances[1] as FakeWS;
			next.accept();
			expect(next.sent.slice(0, 2)).toEqual([away, focus]);
			document.dispatchEvent(new Event("touchstart"));
			expect(presences(next)).toEqual([away, active]);
		});

		it("隐藏时发 focus null，恢复可见时重发想看的线程；连接建立时按可见性发", async () => {
			const ws = await connected(client);
			client.focus(TID);
			setVisibility("hidden");
			// 重复的同值事件不重复发
			setVisibility("hidden");
			setVisibility("visible");
			expect(focuses(ws)).toEqual([null, TID, null, TID]);

			// 后台标签页断线重连：onopen 按可见性发 null；可见后才 focus
			setVisibility("hidden");
			ws.drop();
			await vi.advanceTimersByTimeAsync(500);
			await vi.waitFor(() => expect(FakeWS.instances.length).toBe(2));
			const ws2 = FakeWS.instances[1] as FakeWS;
			ws2.accept();
			expect(ws2.sent.slice(0, 2)).toEqual([
				away,
				{ type: "focus", threadId: null },
			]);
			setVisibility("visible");
			expect(focuses(ws2)).toEqual([null, TID]);
		});

		it("隐藏期间离开线程页：恢复可见时 focus null 不重发", async () => {
			const ws = await connected(client);
			client.focus(TID);
			setVisibility("hidden");
			client.focus(null);
			setVisibility("visible");
			expect(focuses(ws)).toEqual([null, TID, null]);
		});

		it("桌面壳隐藏窗口时离开并发 focus null，恢复时先报在场再重发 focus", async ({
			onTestFinished,
		}) => {
			const desktop = host.desktop;
			onTestFinished(() => {
				host.desktop = desktop;
			});
			host.desktop = {
				info: vi.fn(),
				setSettings: vi.fn(),
				checkUpdate: vi.fn(),
				installUpdate: vi.fn(),
				changeServer: vi.fn(),
				localAgent: null,
			};
			let windowVisible = true;
			let notify: (() => void) | undefined;
			vi.spyOn(host, "isForeground").mockImplementation(
				() => visibility === "visible" && windowVisible,
			);
			vi.spyOn(host, "onForegroundChange").mockImplementation((cb) => {
				notify = cb;
				return () => {
					notify = undefined;
				};
			});
			const ws = await connected(client);
			client.focus(TID);
			windowVisible = false;
			notify?.();
			windowVisible = true;
			notify?.();
			const desktopActive = { ...active, surface: "desktop" };
			expect(presences(ws)).toEqual([
				desktopActive,
				{ ...away, surface: "desktop" },
				desktopActive,
			]);
			expect(ws.sent.slice(-2)).toEqual([
				desktopActive,
				{ type: "focus", threadId: TID },
			]);
			expect(focuses(ws)).toEqual([null, TID, null, TID]);
			client.close();
			expect(notify).toBeUndefined();
		});

		describe("移动壳后台挂起（M7 4.9）", () => {
			const mobileHost = host as { mobile: unknown };
			let saved: unknown;
			const clearNotifications = vi.fn();
			beforeEach(() => {
				saved = mobileHost.mobile;
				mobileHost.mobile = { clearNotifications };
			});
			afterEach(() => {
				mobileHost.mobile = saved;
				clearNotifications.mockReset();
			});

			it("前台看着线程（打开、回到前台）就清掉它已投递的系统通知；不看线程时不清", async () => {
				await connected(client);
				client.focus(TID);
				setVisibility("hidden");
				setVisibility("visible");
				client.focus(null);
				expect(clearNotifications.mock.calls).toEqual([[TID], [TID]]);
			});

			it("隐藏 30 秒后关闭连接并置 idle、不再重连；回前台立即重连并补订阅", async () => {
				const ws = await connected(client);
				client.subscribe(TID);
				setVisibility("hidden");
				await vi.advanceTimersByTimeAsync(MOBILE_SUSPEND_MS - 1);
				expect(ws.readyState).toBe(FakeWS.OPEN);
				await vi.advanceTimersByTimeAsync(1);
				expect(ws.readyState).toBe(FakeWS.CLOSED);
				expect(connectionStore.getState().status).toBe("idle");
				// 挂起期间不重连
				await vi.advanceTimersByTimeAsync(60_000);
				expect(FakeWS.instances.length).toBe(1);

				setVisibility("visible");
				await vi.waitFor(() => expect(FakeWS.instances.length).toBe(2));
				const ws2 = FakeWS.instances[1] as FakeWS;
				ws2.accept();
				expect(connectionStore.getState().status).toBe("open");
				expect(presences(ws2)).toEqual([{ ...active, surface: "mobile" }]);
				expect(ws2.subs().map((m) => m.threadId)).toEqual([TID]);
			});

			it("挂起时通知先到：不在后台建连，回前台只订阅最后打开的目标", async () => {
				await connected(client);
				setVisibility("hidden");
				await vi.advanceTimersByTimeAsync(MOBILE_SUSPEND_MS);
				client.prepareIntent("T-older");
				client.prepareIntent(TID, { tail: 600 });
				expect(FakeWS.instances).toHaveLength(1);
				setVisibility("visible");
				await vi.advanceTimersByTimeAsync(0);
				const next = FakeWS.instances[1] as FakeWS;
				next.accept();
				expect(next.subs()).toEqual([
					{ type: "sub", threadId: TID, afterSeq: 0, tail: 600 },
				]);
			});

			it("30 秒内回到前台：计时取消、连接不断", async () => {
				const ws = await connected(client);
				setVisibility("hidden");
				await vi.advanceTimersByTimeAsync(10_000);
				setVisibility("visible");
				await vi.advanceTimersByTimeAsync(MOBILE_SUSPEND_MS);
				expect(ws.readyState).toBe(FakeWS.OPEN);
				expect(FakeWS.instances.length).toBe(1);
			});

			it("非移动宿主隐藏不挂起", async () => {
				mobileHost.mobile = null;
				const ws = await connected(client);
				setVisibility("hidden");
				// 活着的服务端会回 pong（不回就是死连接，心跳会放弃它）
				for (let t = 0; t < MOBILE_SUSPEND_MS * 2; t += 25_000) {
					await vi.advanceTimersByTimeAsync(25_000);
					ws.recv({ type: "pong" });
				}
				expect(ws.readyState).toBe(FakeWS.OPEN);
			});
		});
	});

	it("ui_open 只交付最新请求，旧消费者和重复帧不能覆盖新请求", async () => {
		const ws = await connected(client);
		const first = { type: "ui_open", id: "open1", ref: `oryn://thread/${TID}` };
		const next = { type: "ui_open", id: "open2", ref: "oryn://item/12" };
		const { consume } = uiOpenStore.getState();
		ws.recv(first);
		expect(uiOpenStore.getState().pending).toEqual(first);
		ws.recv(next);
		ws.recv(first);
		expect(consume(first.id)).toBeNull();
		expect(uiOpenStore.getState().pending).toEqual(next);
		expect(consume(next.id)).toEqual(next);
		ws.recv(next);
		expect(uiOpenStore.getState().pending).toBeNull();
		expect(consume(next.id)).toBeNull();
	});

	it("ui_open 允许再次打开同一目标，主动关闭连接时丢弃未消费请求", async () => {
		const ws = await connected(client);
		const request = { type: "ui_open", id: "open1", ref: "oryn://item/12" };
		ws.recv(request);
		expect(uiOpenStore.getState().consume(request.id)).toEqual(request);
		const again = { ...request, id: "open2" };
		ws.recv(again);
		expect(uiOpenStore.getState().pending).toEqual(again);
		client.close();
		expect(uiOpenStore.getState().pending).toBeNull();
	});

	it("notification / notifications.read 交给通知 store（M5）", async () => {
		const store = notificationsStore.getState();
		const onNotification = vi
			.spyOn(store, "onNotification")
			.mockImplementation(() => {});
		const onRead = vi.spyOn(store, "onRead").mockImplementation(() => {});
		const ws = await connected(client);
		const n = {
			id: "ntf_1",
			kind: "done",
			threadId: TID,
			title: "t",
			body: "",
			url: `/t/${TID}`,
			createdAt: 1,
			deliveries: [],
		};
		ws.recv({ type: "notification", notification: n });
		ws.recv({ type: "notifications.read", threadId: TID });
		ws.recv({ type: "notifications.read", id: "ntf_9" });
		ws.recv({ type: "notifications.read" });
		expect(onNotification).toHaveBeenCalledWith(n);
		expect(onRead.mock.calls).toEqual([
			[{ threadId: TID }],
			[{ id: "ntf_9" }],
			[undefined],
		]);
	});

	it("orb 从挂起回到 ready：重取 state 与命令列表（挂起期间的只读查询被拒、不会重放）", async () => {
		const ws = await connected(client);
		client.subscribe(TID);
		const frozen = makeOrb("orb-x", [TID], "frozen");
		ws.recv(snapshot({ orb: frozen }, { status: "ready" }));
		vi.advanceTimersByTime(250);
		const before = {
			state: ws.cmds("get_state").length,
			commands: ws.cmds("get_available_commands").length,
		};
		ws.recv({ type: "orb", orb: makeOrb("orb-x", [TID], "waking") });
		vi.advanceTimersByTime(250);
		expect(ws.cmds("get_state")).toHaveLength(before.state);
		ws.recv({ type: "orb", orb: makeOrb("orb-x", [TID], "ready") });
		vi.advanceTimersByTime(250);
		expect(ws.cmds("get_state")).toHaveLength(before.state + 1);
		expect(ws.cmds("get_available_commands")).toHaveLength(before.commands + 1);
		// 已就绪时的 orb 更新（如采样、服务状态）不重取
		ws.recv({ type: "orb", orb: makeOrb("orb-x", [TID], "ready") });
		vi.advanceTimersByTime(250);
		expect(ws.cmds("get_state")).toHaveLength(before.state + 1);
	});

	describe("非活跃线程 store 有界保留（WS1-01）", () => {
		const ids = Array.from(
			{ length: 20 },
			(_, i) => `T-0193a1b2-0000-7000-8000-${String(i).padStart(12, "0")}`,
		);
		/** 模拟依次打开线程页：订阅、收到补发、离开页面。 */
		function visit(ws: FakeWS, threadId: string, n = 400) {
			const unsub = client.subscribe(threadId);
			ws.recv({
				type: "entries",
				threadId,
				entries: Array.from({ length: n }, (_, i) => entry(i + 1)),
				lastSeq: n,
			});
			client.flush();
			unsub();
		}

		it("依次打开多条线程再离开：常驻的 store 与条目有上限，最近离开的仍续传、最早离开的从头补发", async () => {
			const ws = await connected(client);
			for (const id of ids) visit(ws, id);
			const retained = ids.filter((id) => peekThreadStore(id) !== undefined);
			const entries = retained.reduce(
				(n, id) => n + (peekThreadStore(id)?.getState().entries.length ?? 0),
				0,
			);
			expect(retained.length).toBeLessThan(ids.length);
			expect(entries).toBeLessThan(ids.length * 400);
			const last = ids.at(-1) as string;
			const first = ids[0] as string;
			expect(retained).toContain(last);
			expect(retained).not.toContain(first);
			// 缓存命中：以本地 lastSeq 续传；缓存未命中：afterSeq=0 从头补发
			client.subscribe(last);
			expect(ws.subs().at(-1)).toEqual({
				type: "sub",
				threadId: last,
				afterSeq: 400,
			});
			client.subscribe(first);
			expect(ws.subs().at(-1)).toEqual({
				type: "sub",
				threadId: first,
				afterSeq: 0,
			});
		});

		it("仍在订阅或仍有监听的线程 store 不淘汰，监听释放后才参与淘汰", async () => {
			const ws = await connected(client);
			const subscribed = "T-0193a1b2-0000-7000-8000-00000000aaaa";
			const watched = "T-0193a1b2-0000-7000-8000-00000000bbbb";
			client.subscribe(subscribed);
			const subscribedStore = getThreadStore(subscribed);
			const watchedStore = getThreadStore(watched);
			const off = watchedStore.subscribe(() => undefined);
			for (const id of ids) visit(ws, id);
			expect(peekThreadStore(subscribed)).toBe(subscribedStore);
			expect(peekThreadStore(watched)).toBe(watchedStore);
			off();
			for (const id of ids) visit(ws, id);
			expect(peekThreadStore(subscribed)).toBe(subscribedStore);
			expect(peekThreadStore(watched)).toBeUndefined();
		});

		it("store 淘汰后退订前在途的补发不会重建残缺的 store", async () => {
			const ws = await connected(client);
			const [gone, ...rest] = ids as [string, ...string[]];
			const unsub = client.subscribe(gone);
			ws.recv({
				type: "entries",
				threadId: gone,
				entries: [entry(1), entry(2)],
				lastSeq: 2,
			});
			client.flush();
			unsub();
			for (const id of rest) visit(ws, id);
			expect(peekThreadStore(gone)).toBeUndefined();
			ws.recv({
				type: "entries",
				threadId: gone,
				entries: [entry(3)],
				lastSeq: 3,
			});
			client.flush();
			expect(peekThreadStore(gone)).toBeUndefined();
			client.subscribe(gone);
			expect(ws.subs().at(-1)).toEqual({
				type: "sub",
				threadId: gone,
				afterSeq: 0,
			});
		});
	});
});
