import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	cleanup,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import {
	getComposerDraft,
	patchComposerDraft,
	resetComposerDrafts,
} from "../../state/composer-drafts";
import {
	connectionStore,
	getThreadStore,
	resetThreadStores,
} from "../../state/stores";
import { toastsStore } from "../../state/toasts";
import { Composer } from "./Composer";

const { cmd, returnWaiting } = vi.hoisted(() => ({
	cmd: vi.fn(),
	returnWaiting: vi.fn(),
}));
vi.mock("../../realtime/socket", () => ({
	realtime: {
		cmd: (_: string, frame: { type: string }) => {
			cmd(frame.type);
			return new Promise(() => undefined);
		},
		returnWaiting,
		uiResponse: () => true,
		subscribe: () => () => undefined,
		focus: () => undefined,
		onBrowserRelayState: () => () => undefined,
		onBrowserRelayClients: () => () => undefined,
	},
	OmpCommandError: class extends Error {},
}));

const A = "T-0193a1b2-0000-7000-8000-0000000000e1";
const msg = (key: string, dispatched = false) => ({
	key,
	text: `正文 ${key}`,
	dispatched,
});
const wait = (...keys: string[]) =>
	act(() => {
		getThreadStore(A)
			.getState()
			.patchLocal({ waiting: keys.map((k) => msg(k, k.startsWith("auto"))) });
	});
const turn = (id: string | null) => {
	const current = id === null ? null : { id, text: id, verifiable: true };
	return { turn: { current, since: 0, prior: current } };
};
const mount = () => {
	getThreadStore(A).getState().patchLocal(turn(null));
	return render(
		<QueryClientProvider client={new QueryClient()}>
			<MemoryRouter>
				<Composer threadId={A} />
			</MemoryRouter>
		</QueryClientProvider>,
	);
};
const stop = () =>
	screen.findByRole("button", { name: i18n.t("waiting.stop") });
const toasts = () =>
	toastsStore
		.getState()
		.toasts.map((x) => x.text)
		.join("\n");

beforeEach(() => {
	resetThreadStores();
	resetComposerDrafts();
	toastsStore.setState({ toasts: [] });
	cmd.mockReset();
	returnWaiting.mockReset();
});
afterEach(cleanup);

it("没有回合在跑、有消息排着：停止只取回点击时看到的那些，不发中止；落库前不说已取回，连点只发一次", async () => {
	let answer: (v: unknown) => void = () => undefined;
	returnWaiting.mockReturnValue(
		new Promise((r) => {
			answer = r;
		}),
	);
	mount();
	wait("a", "b", "auto-c");
	const button = await stop();
	expect(screen.getByTestId("waiting-bar")).toHaveTextContent("正文 a");
	fireEvent.click(button);
	fireEvent.click(button);
	wait("a", "b", "auto-c", "d");
	expect(returnWaiting).toHaveBeenCalledTimes(1);
	expect(returnWaiting).toHaveBeenCalledWith(A, ["a", "b", "auto-c"]);
	expect(button).toHaveAttribute("aria-busy", "true");
	expect(screen.getByTestId("waiting-bar")).toHaveTextContent(
		i18n.t("waiting.returning"),
	);
	expect(toasts()).toBe("");
	await act(async () =>
		answer({
			results: [
				{ key: "a", status: "returned" },
				{ key: "b", status: "handed_over" },
				{ key: "auto-c", status: "returned" },
			],
		}),
	);
	expect(toasts()).toContain(i18n.t("waiting.returned", { count: 1 }));
	expect(toasts()).toContain(i18n.t("waiting.cancelled", { count: 1 }));
	expect(toasts()).toContain(i18n.t("waiting.handedOver", { count: 1 }));
	expect(cmd).not.toHaveBeenCalledWith("abort");
});

it("取回失败如实说，排着的仍列着", async () => {
	returnWaiting.mockRejectedValue(new Error("disk full"));
	mount();
	wait("a");
	fireEvent.click(await stop());
	await waitFor(() => expect(toasts()).toContain("disk full"));
	expect(screen.getByTestId("waiting-bar")).toHaveTextContent("正文 a");
});

it("有回合在跑：停止按钮停回合，排着的单独列出、可以取回；Esc Esc 在没有回合时取回", async () => {
	returnWaiting.mockResolvedValue({ results: [] });
	mount();
	wait("a");
	act(() => {
		getThreadStore(A)
			.getState()
			.patchLocal({ running: true, ...turn("T1") });
	});
	await screen.findByTestId("waiting-bar");
	expect(
		screen.queryByRole("button", { name: i18n.t("waiting.stop") }),
	).toBeNull();
	fireEvent.click(
		screen.getByRole("button", { name: i18n.t("composer.abort") }),
	);
	expect(cmd).toHaveBeenCalledWith("abort");
	expect(returnWaiting).not.toHaveBeenCalled();
	act(() => {
		getThreadStore(A)
			.getState()
			.patchLocal({ running: false, ...turn(null) });
	});
	await stop();
	const box = screen.getByRole("textbox", { name: i18n.t("composer.label") });
	fireEvent.keyDown(box, { key: "Escape" });
	fireEvent.keyDown(box, { key: "Escape" });
	expect(returnWaiting).toHaveBeenCalledWith(A, ["a"]);
});

it("正常发送时一闪而过的不显示", async () => {
	mount();
	wait("a");
	await new Promise((r) => setTimeout(r, 100));
	expect(screen.queryByTestId("waiting-bar")).toBeNull();
	wait();
	await new Promise((r) => setTimeout(r, 700));
	expect(screen.queryByTestId("waiting-bar")).toBeNull();
});

it("附件还在投递时线程算工作中，但没有回合在跑：停止仍是取回", async () => {
	returnWaiting.mockResolvedValue({ results: [] });
	mount();
	wait("a");
	act(() => {
		const store = getThreadStore(A).getState();
		store.patchLocal({
			running: false,
			thread: { ...store.thread, id: A, state: "working" } as NonNullable<
				typeof store.thread
			>,
		});
	});
	fireEvent.click(await stop());
	expect(returnWaiting).toHaveBeenCalledWith(A, ["a"]);
	expect(
		screen.queryByRole("button", { name: i18n.t("composer.abort") }),
	).toBeNull();
});

it("输入框下的红字：改了内容就去掉；没有连上的那条在连接恢复后去掉，别的错误留着", async () => {
	mount();
	const fail = (error: unknown) => act(() => patchComposerDraft(A, { error }));
	const reconnect = () =>
		act(() => {
			connectionStore.setState({ status: "reconnecting" });
			connectionStore.setState({ status: "open" });
		});
	fail(new Error("附件太多"));
	fireEvent.change(screen.getByRole("textbox"), { target: { value: "改" } });
	expect(getComposerDraft(A).error).toBeNull();

	fail(new TypeError("Failed to fetch"));
	expect(screen.getByRole("alert")).not.toHaveTextContent("Failed to fetch");
	reconnect();
	expect(getComposerDraft(A).error).toBeNull();

	fail(new Error("附件太多"));
	reconnect();
	expect(getComposerDraft(A).error).not.toBeNull();

	// 离开这条线程期间恢复的，回来时也去掉
	cleanup();
	patchComposerDraft(A, { error: new TypeError("Failed to fetch") });
	mount();
	expect(getComposerDraft(A).error).toBeNull();
});

it("没有可用的模型：消息留在输入框、说明原因；接好后再按一次就发出，核对期间改过内容的不替主人发", async () => {
	let models: unknown[] = [{ selector: "local/tiny", kind: "tiny" }];
	let gate = Promise.resolve();
	vi.stubGlobal("fetch", async (input: Request) => {
		if (new URL(input.url).pathname !== "/api/v1/models/catalog")
			return Response.json({ code: "not_found", message: "" }, { status: 404 });
		await gate;
		return Response.json({ models, fetchedAt: 0, stale: false });
	});
	connectionStore.setState({ status: "open" });
	mount();
	const bar = await screen.findByTestId("composer-no-model");
	expect(bar.querySelector("a")).toHaveAttribute(
		"href",
		"/settings/provider-logins",
	);
	const box = screen.getByRole("textbox");
	const enter = () => fireEvent.keyDown(box, { key: "Enter" });
	fireEvent.change(box, { target: { value: "修个 bug" } });
	enter();
	await screen.findByText(i18n.t("setup.needModel"));
	expect(getComposerDraft(A).text).toBe("修个 bug");

	models = [{ selector: "a/b", id: "b", provider: "a", kind: "chat" }];
	let open = () => {};
	gate = new Promise((r) => {
		open = r;
	});
	enter();
	fireEvent.change(box, { target: { value: "修个 bug，还有" } });
	await act(async () => open());
	await waitFor(() =>
		expect(screen.queryByTestId("composer-no-model")).toBeNull(),
	);
	expect(cmd).not.toHaveBeenCalledWith("prompt");
	expect(getComposerDraft(A).text).toBe("修个 bug，还有");
	enter();
	await waitFor(() => expect(cmd).toHaveBeenCalledWith("prompt"));
	vi.unstubAllGlobals();
});

it("模型清单重新读取失败：不拦，照常发出一次", async () => {
	let fail = false;
	vi.stubGlobal("fetch", async (input: Request) =>
		new URL(input.url).pathname === "/api/v1/models/catalog" && !fail
			? Response.json({ models: [], fetchedAt: 0, stale: false })
			: Response.json({ code: "x", message: "" }, { status: 503 }),
	);
	connectionStore.setState({ status: "open" });
	mount();
	await screen.findByTestId("composer-no-model");
	fail = true;
	const box = screen.getByRole("textbox");
	fireEvent.change(box, { target: { value: "修个 bug" } });
	fireEvent.keyDown(box, { key: "Enter" });
	await waitFor(() =>
		expect(cmd.mock.calls.filter(([c]) => c === "prompt")).toHaveLength(1),
	);
	vi.unstubAllGlobals();
});
