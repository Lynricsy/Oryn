/**
 * agent 换 orb 配置：确认卡发出批准 / 拒绝、在途与成功后不能重复提交、已处理时提示并刷新、`swap` 才说明会中断；
 * 信息面板的「现在恢复」与没能恢复的原因；磁盘压力说明换配置没有用。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	renderHook,
	screen,
	waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Orb, Schemas, Thread } from "../../api/client";
import { qk, useRealtimeOrbResizeSync } from "../../api/queries";
import i18n from "../../i18n";
import { makeOrb, providers } from "../../mock/fixtures";
import {
	acceptOrbPush,
	getThreadStore,
	indexStore,
	resetThreadStores,
	useIndex,
} from "../../state/stores";
import { toastsStore } from "../../state/toasts";
import {
	OrbResizeCard,
	PressureNotice,
	ResizeNotice,
	TerminalAwakeNotice,
} from "./OrbResize";

const T = "T-0193a1b2-0000-7000-8000-0000000006a1";
const SIBLING = "T-0193a1b2-0000-7000-8000-0000000006a2";
const ORB = "orb-01jcz8m3w4x5y6z7a8b9c0rsz1";
const RESIZE = "rsz_01JD50RESIZE00000000000001";

function resize(
	extra: Partial<Schemas["OrbResize"]> = {},
): Schemas["OrbResize"] {
	return {
		id: RESIZE,
		orbId: ORB,
		threadId: T,
		fromType: "medium",
		toType: "large",
		reason: "<b>编译</b>时内存不够",
		state: "pending",
		mode: "live",
		createdAt: 0,
		...extra,
	};
}

function orbOf(extra: Partial<Orb> = {}): Orb {
	return { ...makeOrb(ORB, [T, SIBLING]), ...extra };
}

/** orb 只放进索引（同推送），线程只带 `orbId`。 */
function seed(orb: Partial<Orb>) {
	indexStore.getState().upsertOrb(orbOf(orb));
	for (const id of [T, SIBLING])
		getThreadStore(id)
			.getState()
			.apply([
				{
					type: "thread",
					thread: { id, title: "", orbId: ORB } as unknown as Thread,
				},
			]);
}

function reply(body: unknown, status = 200): Response {
	return new Response(JSON.stringify(body), {
		status,
		headers: { "Content-Type": "application/json" },
	});
}

function client(): QueryClient {
	const qc = new QueryClient({
		defaultOptions: { queries: { retry: false, staleTime: Infinity } },
	});
	qc.setQueryData(qk.providers, { providers });
	qc.setQueryData(qk.providersOverview, { providers: [] });
	qc.setQueryData(qk.orbMetrics(ORB), { orbId: ORB, step: 30, samples: [] });
	return qc;
}

function mountCard(threadId = T): QueryClient {
	const qc = client();
	render(
		<QueryClientProvider client={qc}>
			<OrbResizeCard threadId={threadId} held={false} />
		</QueryClientProvider>,
	);
	return qc;
}

function PanelNotice() {
	const orb = useIndex((s) => s.orbs[ORB]);
	return orb ? <ResizeNotice orb={orb} /> : null;
}

function mountNotice() {
	render(
		<QueryClientProvider client={client()}>
			<PanelNotice />
		</QueryClientProvider>,
	);
}

beforeEach(() => {
	i18n.changeLanguage("zh-CN");
});

afterEach(() => {
	resetThreadStores();
	indexStore.setState({ orbs: {} });
	toastsStore.setState({ toasts: [] });
	vi.restoreAllMocks();
});

describe("确认卡", () => {
	it.each([
		["批准", "approve", "applying"],
		["拒绝", "decline", "declined"],
	] as const)("%s：发出决定，应答后卡片收起", async (name, decision, state) => {
		seed({ resize: resize() });
		const fetch = vi
			.spyOn(globalThis, "fetch")
			.mockImplementation(async () => reply(resize({ state })));
		mountCard();
		fireEvent.click(screen.getByRole("button", { name }));
		await waitFor(() =>
			expect(screen.queryByTestId("orb-resize-card")).toBeNull(),
		);
		const req = fetch.mock.calls[0]?.[0] as Request;
		expect(req.method).toBe("POST");
		expect(new URL(req.url).pathname).toBe(
			`/api/v1/orbs/${ORB}/resize/${RESIZE}/decision`,
		);
		expect(await req.json()).toEqual({ decision });
		expect(indexStore.getState().orbs[ORB]?.resize?.state).toBe(
			state === "applying" ? "applying" : undefined,
		);
	});

	it("同一台 orb 上的其它线程也能看到；理由按纯文本显示", () => {
		seed({ resize: resize() });
		mountCard(SIBLING);
		expect(screen.getByTestId("orb-resize-reason").textContent).toBe(
			"<b>编译</b>时内存不够",
		);
	});

	it("在途时两个按钮都不能再点", async () => {
		seed({ resize: resize() });
		let resolve: (r: Response) => void = () => undefined;
		const promise = new Promise<Response>((r) => {
			resolve = r;
		});
		const fetch = vi
			.spyOn(globalThis, "fetch")
			.mockImplementation(() => promise);
		const qc = mountCard();
		const approve = screen.getByRole("button", { name: "批准" });
		const decline = screen.getByRole("button", { name: "拒绝" });
		fireEvent.click(approve);
		await waitFor(() => expect(approve).toHaveAttribute("aria-busy", "true"));
		expect(decline).toBeDisabled();
		fireEvent.click(approve);
		fireEvent.click(decline);
		expect(fetch).toHaveBeenCalledTimes(1);
		// 在途期间到了一条与申请无关的推送：应答不写入索引，卡片还在也不能再点
		indexStore.getState().upsertOrb(orbOf({ resize: resize() }));
		resolve(reply(resize({ state: "applying" })));
		await waitFor(() => expect(qc.isMutating()).toBe(0));
		expect(approve).toHaveAttribute("aria-busy", "true");
		fireEvent.click(approve);
		expect(fetch).toHaveBeenCalledTimes(1);
	});

	it("resize_not_pending：提示已处理，并重新读 orb 收起卡片", async () => {
		seed({ resize: resize() });
		vi.spyOn(globalThis, "fetch").mockImplementation(async (input) =>
			(input as Request).method === "POST"
				? reply({ code: "resize_not_pending", message: "not pending" }, 409)
				: reply(orbOf()),
		);
		mountCard();
		fireEvent.click(screen.getByRole("button", { name: "批准" }));
		await waitFor(() =>
			expect(screen.queryByTestId("orb-resize-card")).toBeNull(),
		);
		expect(toastsStore.getState().toasts.map((x) => x.text)).toEqual([
			i18n.t("orbResize.alreadyHandled"),
		]);
	});

	it("resize_orb_replaced：批准时说明环境已更换，并收起旧卡片", async () => {
		seed({ resize: resize() });
		vi.spyOn(globalThis, "fetch").mockImplementation(async (input) =>
			(input as Request).method === "POST"
				? reply({ code: "resize_orb_replaced", message: "moved" }, 409)
				: reply(orbOf()),
		);
		mountCard();
		fireEvent.click(screen.getByRole("button", { name: "批准" }));
		await waitFor(() =>
			expect(screen.queryByTestId("orb-resize-card")).toBeNull(),
		);
		expect(toastsStore.getState().toasts.map((x) => x.text)).toEqual([
			"环境已更换，请重新申请",
		]);
	});

	it("其它错误留在卡片里，可以再试", async () => {
		seed({ resize: resize() });
		vi.spyOn(globalThis, "fetch").mockImplementation(async () =>
			reply({ code: "internal", message: "provider timed out" }, 500),
		);
		mountCard();
		fireEvent.click(screen.getByRole("button", { name: "批准" }));
		expect(await screen.findByRole("alert")).toHaveTextContent(
			"provider timed out",
		);
		expect(screen.getByRole("button", { name: "批准" })).toBeEnabled();
	});

	it("批准后没能生效：给出原因", async () => {
		seed({ resize: resize() });
		vi.spyOn(globalThis, "fetch").mockImplementation(async () =>
			reply(resize({ state: "failed", error: "host out of memory" })),
		);
		mountCard();
		fireEvent.click(screen.getByRole("button", { name: "批准" }));
		await waitFor(() =>
			expect(toastsStore.getState().toasts[0]?.text).toContain(
				"host out of memory",
			),
		);
		expect(toastsStore.getState().toasts[0]?.tone).toBe("err");
	});

	it.each([
		["swap", true],
		["live", false],
	] as const)("mode = %s：会中断的说明 %s", (mode, shown) => {
		seed({ resize: resize({ mode }) });
		mountCard();
		expect(screen.queryByTestId("orb-resize-interrupts") !== null).toBe(shown);
	});
});

describe("信息面板", () => {
	it("现在恢复：发出请求，恢复后收起", async () => {
		seed({ resize: resize({ state: "applied" }) });
		const fetch = vi
			.spyOn(globalThis, "fetch")
			.mockImplementation(async () => reply(resize({ state: "restored" })));
		mountNotice();
		fireEvent.click(screen.getByRole("button", { name: "现在恢复" }));
		await waitFor(() =>
			expect(screen.queryByTestId("orb-resize-notice")).toBeNull(),
		);
		const req = fetch.mock.calls[0]?.[0] as Request;
		expect(new URL(req.url).pathname).toBe(
			`/api/v1/orbs/${ORB}/resize/${RESIZE}/restore`,
		);
	});

	it("resize_busy：说明服务端给的原因，仍可再试", async () => {
		seed({ resize: resize({ state: "applied" }) });
		vi.spyOn(globalThis, "fetch").mockImplementation(async () =>
			reply({ code: "resize_busy", message: "raw server text" }, 409),
		);
		mountNotice();
		fireEvent.click(screen.getByRole("button", { name: "现在恢复" }));
		const alert = await screen.findByRole("alert");
		expect(alert).toHaveTextContent(
			i18n.t("orbResize.restoreBusy", {
				type: "medium",
				reason: "raw server text",
			}),
		);
		expect(screen.getByRole("button", { name: "现在恢复" })).toBeEnabled();
	});

	it("上次没能自动恢复：显示服务端给的原因", () => {
		seed({
			resize: resize({ state: "applied", error: "memory 9.8 GB in use" }),
		});
		mountNotice();
		expect(screen.getByTestId("orb-resize-notice")).toHaveTextContent(
			"memory 9.8 GB in use",
		);
	});

	it("终端里有程序在跑时说明为什么不休眠；停着的环境不显示", () => {
		const { rerender } = render(
			<TerminalAwakeNotice orb={orbOf({ terminals: ["make", "node"] })} />,
		);
		expect(screen.getByTestId("orb-terminal-awake")).toHaveTextContent(
			/make.*node/,
		);
		rerender(
			<TerminalAwakeNotice
				orb={orbOf({ terminals: ["make"], state: "frozen" })}
			/>,
		);
		expect(screen.queryByTestId("orb-terminal-awake")).toBeNull();
	});

	it("压力提示列出紧张的资源，只有磁盘才说明换配置没有用", () => {
		const hint = i18n.t("orbResize.pressure.diskHint");
		const { rerender } = render(
			<PressureNotice orb={orbOf({ pressure: ["cpu", "tmp"] })} />,
		);
		const line = screen.getByTestId("orb-pressure");
		expect(line).toHaveTextContent("CPU");
		expect(line).toHaveTextContent("/tmp");
		expect(line).not.toHaveTextContent(hint);
		rerender(<PressureNotice orb={orbOf({ pressure: ["disk"] })} />);
		expect(line).toHaveTextContent(hint);
	});
});

describe("连上后补申请状态", () => {
	it("页面没开时提交的申请补进索引，重连后收走别处处理掉的；在途时来过推送的以推送为准", async () => {
		let list: Orb[] = [orbOf({ resize: resize() })];
		let gate: Promise<void> = Promise.resolve();
		vi.stubGlobal("fetch", async () => {
			const body = { orbs: list };
			await gate;
			return reply(body);
		});
		let reconnected = () => {};
		const fake = {
			onReconnected: (cb: () => void) => {
				reconnected = cb;
				return () => {};
			},
		};
		const now = () => indexStore.getState().orbs[ORB]?.resize?.state;
		indexStore.getState().setAll([], 1);
		renderHook(() => useRealtimeOrbResizeSync(fake));
		await waitFor(() => expect(now()).toBe("pending"));

		list = [orbOf()];
		reconnected();
		await waitFor(() => expect(now()).toBeUndefined());

		let release = () => {};
		gate = new Promise((r) => {
			release = r;
		});
		reconnected();
		await act(async () => {
			acceptOrbPush(orbOf({ resize: resize({ state: "applying" }) }));
			release();
			await new Promise((r) => setTimeout(r, 20));
		});
		expect(now()).toBe("applying");
	});
});
