/** 助手的「打开」请求（T48）：空闲时跳转并可返回；打字、组字时只提示；同一请求只处理一次；打不开时不跳转。 */
import { act, fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Thread } from "../../api/client";
import i18n from "../../i18n";
import { toastsStore } from "../../state/toasts";
import { uiOpenStore } from "../../state/ui-open";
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
	render(
		<MemoryRouter initialEntries={["/t/T-1?tab=files"]}>
			<UiOpenHost />
			<textarea aria-label="输入" />
			<Where />
			<Toasts />
		</MemoryRouter>,
	);
});
afterEach(() => {
	uiOpenStore.getState().reset();
	toastsStore.setState({ toasts: [] });
	vi.useRealTimers();
	vi.unstubAllGlobals();
});

describe("UiOpenHost", () => {
	it("空闲时直接跳转，提示里可返回原来的页面（含查询串）", async () => {
		await open("oryn://item/42", "u1");
		expect(where()).toBe("/items/42");
		expect(
			screen.getByText(T("uiOpen.opened", { title: "报告" })),
		).toBeTruthy();
		fireEvent.click(button("back") as HTMLElement);
		expect(where()).toBe("/t/T-1?tab=files");
	});

	it("artifact 引用带上指定的版本", async () => {
		await open("oryn://artifact/art_1?v=2", "u1");
		expect(where()).toBe("/artifacts/art_1?v=2");
	});

	it("正在打字时不跳转，点「打开」才去；停手 5 秒后直接跳转", async () => {
		const input = screen.getByRole("textbox");
		input.focus();
		fireEvent.keyDown(input, { key: "a" });
		await open("oryn://item/42", "u1");
		expect(where()).toBe("/t/T-1?tab=files");
		fireEvent.click(button("open") as HTMLElement);
		expect(where()).toBe("/items/42");

		await wait(5_000);
		await open("oryn://project/prj_1", "u2");
		expect(where()).toBe("/projects/prj_1");
	});

	it("解析期间开始打字也不跳转", async () => {
		const release = hold("oryn://item/42");
		await open("oryn://item/42", "u1");
		const input = screen.getByRole("textbox");
		input.focus();
		fireEvent.input(input, { target: { value: "你" } });
		release();
		await wait(10);
		expect(where()).toBe("/t/T-1?tab=files");
		expect(button("open")).toBeTruthy();
	});

	it("组字期间停再久也不跳转", async () => {
		const input = screen.getByRole("textbox");
		input.focus();
		fireEvent.compositionStart(input);
		await wait(30_000);
		await open("oryn://item/42", "u1");
		expect(where()).toBe("/t/T-1?tab=files");
		fireEvent.compositionEnd(input);
		await wait(6_000);
		await open("oryn://item/42", "u2");
		expect(where()).toBe("/items/42");
	});

	it("同一请求只处理一次", async () => {
		await open("oryn://item/42", "u1");
		fireEvent.click(button("back") as HTMLElement);
		await open("oryn://item/42", "u1");
		expect(where()).toBe("/t/T-1?tab=files");
		expect(resolves).toEqual(["oryn://item/42"]);
	});

	it("解析期间来了新请求，迟到的旧请求不再跳转", async () => {
		const release = hold("oryn://item/42");
		await open("oryn://item/42", "u1");
		await open("oryn://project/prj_1", "u2");
		release();
		await wait(10);
		expect(where()).toBe("/projects/prj_1");
	});

	it("无法识别、无权访问、解析失败时只提示，不跳转", async () => {
		for (const ref of ["https://example.org", "oryn://secret/key"]) {
			await open(ref, ref);
			expect(screen.getByText(T("uiOpen.unsupported"))).toBeTruthy();
		}
		expect(resolves).toEqual([]);
		await open("oryn://item/7", "u1");
		expect(screen.getByText(T("uiOpen.unavailable"))).toBeTruthy();
		status = 500;
		await open("oryn://item/42", "u2");
		expect(screen.getByText(T("uiOpen.failed"))).toBeTruthy();
		expect(where()).toBe("/t/T-1?tab=files");
	});
});
