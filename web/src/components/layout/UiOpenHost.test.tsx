/**
 * 助手的「打开」请求（T48）：默认只提示，确认换页不丢东西才自动跳转并可返回；主人点「打开」时有未保存内容先确认；
 * 同一请求只处理一次；打不开时不跳转。
 */
import { act, fireEvent, render, screen } from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Thread } from "../../api/client";
import i18n from "../../i18n";
import { confirmStore } from "../../lib/confirm";
import { toastsStore } from "../../state/toasts";
import { uiOpenStore } from "../../state/ui-open";
import { answerConfirm } from "../../test/confirm";
import { Toasts } from "../ui/Toasts";
import { UiOpenHost } from "./UiOpenHost";

const MAIN = "T-0193a1b2-0000-7000-8000-0000000000a1";
const T = (k: string, o: Record<string, unknown> = {}) =>
	i18n.t(k as "common.copy", o);
const HREF: Record<string, string> = {
	"oryn://item/42": "/items/42",
	"oryn://project/prj_1": "/projects/prj_1",
	"oryn://artifact/art_1?v=2": "/artifacts/art_1",
};

let resolves: string[];
/** 某个引用的解析挂起到测试放行 */
let gates: Map<string, Promise<void>>;
let status: number;

function Where() {
	const l = useLocation();
	return <output data-testid="where">{l.pathname + l.search}</output>;
}
const where = () => screen.getByTestId("where").textContent;
const wait = (ms = 0) => act(() => vi.advanceTimersByTimeAsync(ms));
const open = async (ref: string, id: string) => {
	act(() => uiOpenStore.getState().onUiOpen({ type: "ui_open", ref, id }));
	await wait(10);
};
/** 让某个引用的解析挂起，返回放行函数 */
const hold = (ref: string): (() => void) => {
	let release = () => {};
	gates.set(
		ref,
		new Promise((resolve) => {
			release = resolve;
		}),
	);
	return release;
};
const button = (key: string) =>
	screen.queryByRole("button", { name: T(`uiOpen.${key}`) });

beforeEach(() => {
	vi.useFakeTimers();
	resolves = [];
	gates = new Map();
	status = 200;
	vi.stubGlobal("fetch", async (req: Request) => {
		if (req.url.endsWith("/api/v1/assistant/main"))
			return Response.json({ thread: { id: MAIN, title: "" } as Thread });
		if (!req.url.endsWith(`/api/v1/threads/${MAIN}/refs/resolve`))
			throw new Error(`多余的请求 ${req.url}`);
		const { refs } = (await req.json()) as { refs: string[] };
		resolves.push(...refs);
		await Promise.all(refs.map((ref) => gates.get(ref)));
		if (status !== 200)
			return Response.json({ code: "internal", message: "x" }, { status });
		return Response.json({
			refs: refs.map((ref) =>
				HREF[ref]
					? { ref, kind: "item", status: "ok", title: "报告", href: HREF[ref] }
					: { ref, kind: "item", status: "unavailable" },
			),
		});
	});
});
/** 在 `at` 页面上挂好宿主；`page` 是页面内容。 */
function mount(at = "/t/T-1?tab=files", page?: ReactNode) {
	render(
		<MemoryRouter initialEntries={[at]}>
			<UiOpenHost />
			{page}
			<Where />
			<Toasts />
		</MemoryRouter>,
	);
}
afterEach(() => {
	uiOpenStore.getState().reset();
	toastsStore.setState({ toasts: [] });
	vi.useRealTimers();
	vi.unstubAllGlobals();
});

describe("UiOpenHost", () => {
	it("安全页面上直接跳转，提示里可返回原来的页面（含查询串）", async () => {
		mount();
		await open("oryn://item/42", "u1");
		expect(where()).toBe("/items/42");
		expect(
			screen.getByText(T("uiOpen.opened", { title: "报告" })),
		).toBeTruthy();
		fireEvent.click(button("back") as HTMLElement);
		expect(where()).toBe("/t/T-1?tab=files");
	});

	it("artifact 引用带上指定的版本", async () => {
		mount("/artifacts");
		await open("oryn://artifact/art_1?v=2", "u1");
		expect(where()).toBe("/artifacts/art_1?v=2");
	});

	it.each([
		"/",
		"/projects/new",
		"/projects/prj_2/settings/github",
		"/settings/git",
		"/settings/gate",
		"/settings/bots/b1",
		"/artifacts/art_9",
		"/space/s1",
		"/some-new-page",
	])("%s 不在安全页面之列：只提示，点「打开」才去", async (at) => {
		mount(at);
		await open("oryn://item/42", "u1");
		expect(where()).toBe(at);
		fireEvent.click(button("open") as HTMLElement);
		await wait();
		expect(confirmStore.getState().pending).toBeNull();
		expect(where()).toBe("/items/42");
	});

	it.each<[string, ReactNode]>([
		["对话框", <div key="p" role="dialog" />],
		["提醒框", <div key="p" role="alertdialog" />],
		["菜单", <div key="p" role="menu" tabIndex={-1} />],
		["浮层", <div key="p" popover="manual" />],
		["还没传完的附件", <div key="p" data-unsaved="" />],
	])("线程页上开着%s：只提示", async (_, page) => {
		mount("/t/T-1", page);
		await open("oryn://item/42", "u1");
		expect(where()).toBe("/t/T-1");
		expect(button("open")).toBeTruthy();
	});

	it("焦点停在输入框里再久也不跳转", async () => {
		mount("/t/T-1", <textarea aria-label="输入" />);
		const input = screen.getByRole("textbox");
		input.focus();
		fireEvent.input(input, { target: { value: "写到一半" } });
		await wait(60_000);
		await open("oryn://item/42", "u1");
		expect(where()).toBe("/t/T-1");
	});

	it("焦点在 iframe 里、或离开了用过的 iframe：都不跳转", async () => {
		mount("/t/T-1", <iframe title="页面" />);
		const frame = screen.getByTitle("页面");
		// jsdom 里 iframe 要有 tabindex 才能聚焦
		frame.tabIndex = 0;
		frame.focus();
		fireEvent(window, new Event("blur"));
		await open("oryn://item/42", "u1");
		expect(where()).toBe("/t/T-1");
		frame.blur();
		await open("oryn://item/42", "u2");
		expect(where()).toBe("/t/T-1");
	});

	it.each<[string, ReactNode, (el: HTMLElement) => void]>([
		[
			"文本",
			<input key="p" data-testid="field" />,
			(el) => fireEvent.input(el, { target: { value: "写到一半" } }),
		],
		[
			"单选",
			<input key="p" data-testid="field" type="radio" />,
			(el) => fireEvent.click(el),
		],
	])(
		"填了%s又把焦点移开：不自动跳；点「打开」先确认，取消就留在原页",
		async (_, page, fill) => {
			mount("/t/T-1", page);
			fill(screen.getByTestId("field"));
			await open("oryn://item/42", "u1");
			expect(where()).toBe("/t/T-1");
			fireEvent.click(button("open") as HTMLElement);
			vi.useRealTimers();
			expect((await answerConfirm(false)).title).toBe(T("uiOpen.leaveTitle"));
			expect(where()).toBe("/t/T-1");

			vi.useFakeTimers();
			await open("oryn://item/42", "u2");
			fireEvent.click(button("open") as HTMLElement);
			vi.useRealTimers();
			await answerConfirm(true);
			expect(where()).toBe("/items/42");
		},
	);

	it("提交后清空的输入框、换页也保留的输入框草稿不妨碍跳转", async () => {
		mount(
			"/t/T-1",
			<>
				<input aria-label="待办" />
				<textarea aria-label="消息" data-draft-kept="" />
			</>,
		);
		const todo = screen.getByLabelText("待办");
		fireEvent.input(todo, { target: { value: "一条" } });
		fireEvent.input(todo, { target: { value: "" } });
		fireEvent.input(screen.getByLabelText("消息"), {
			target: { value: "草稿" },
		});
		await open("oryn://item/42", "u1");
		expect(where()).toBe("/items/42");
	});

	it("开着模态对话框时点「打开」先确认：侧栏这时也点不到", async () => {
		mount("/settings/agent", <div role="dialog" aria-modal="true" />);
		await open("oryn://item/42", "u1");
		fireEvent.click(button("open") as HTMLElement);
		vi.useRealTimers();
		await answerConfirm(false);
		expect(where()).toBe("/settings/agent");
	});

	it("解析期间开始打字也不跳转", async () => {
		mount("/t/T-1", <textarea aria-label="输入" />);
		const release = hold("oryn://item/42");
		await open("oryn://item/42", "u1");
		const input = screen.getByRole("textbox");
		input.focus();
		fireEvent.input(input, { target: { value: "你" } });
		release();
		await wait(10);
		expect(where()).toBe("/t/T-1");
		expect(button("open")).toBeTruthy();
	});

	it("同一请求只处理一次", async () => {
		mount();
		await open("oryn://item/42", "u1");
		fireEvent.click(button("back") as HTMLElement);
		await open("oryn://item/42", "u1");
		expect(where()).toBe("/t/T-1?tab=files");
		expect(resolves).toEqual(["oryn://item/42"]);
	});

	it("解析期间来了新请求，迟到的旧请求不再跳转", async () => {
		mount();
		const release = hold("oryn://item/42");
		await open("oryn://item/42", "u1");
		await open("oryn://project/prj_1", "u2");
		release();
		await wait(10);
		expect(where()).toBe("/projects/prj_1");
	});

	it("连着来两个请求：两条提示都在，打开前一个后，后一个仍可打开", async () => {
		mount("/settings/agent");
		await open("oryn://item/42", "u1");
		await open("oryn://project/prj_1", "u2");
		const [first] = screen.getAllByRole("button", { name: T("uiOpen.open") });
		expect(
			screen.getAllByRole("button", { name: T("uiOpen.open") }),
		).toHaveLength(2);
		fireEvent.click(first as HTMLElement);
		expect(where()).toBe("/items/42");
		fireEvent.click(button("open") as HTMLElement);
		expect(where()).toBe("/projects/prj_1");
	});

	it("无法识别、无权访问、解析失败时只提示，不跳转", async () => {
		mount();
		const refs = ["https://example.org", "oryn://secret/key"];
		for (const ref of refs) await open(ref, ref);
		expect(screen.getAllByText(T("uiOpen.unsupported"))).toHaveLength(2);
		expect(resolves).toEqual([]);
		await open("oryn://item/7", "u1");
		expect(screen.getByText(T("uiOpen.unavailable"))).toBeTruthy();
		status = 500;
		await open("oryn://item/42", "u2");
		expect(screen.getByText(T("uiOpen.failed"))).toBeTruthy();
		expect(where()).toBe("/t/T-1?tab=files");
	});
});
