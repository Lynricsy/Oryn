/**
 * 长提示的放大编辑层（T54）：与输入坞共用同一份草稿与光标——放大时带上正文与选区，层里的编辑收起后留在输入坞，
 * 外部插入（`insertIntoComposer`）也出现在层里；Enter 照常发送并回到输入坞；Esc 收起，但输入法组字中的 Esc 不收起。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import {
	getComposerDraft,
	insertIntoComposer,
	resetComposerDrafts,
} from "../../state/composer-drafts";
import { getThreadStore, resetThreadStores } from "../../state/stores";
import { Composer } from "./Composer";

const { cmd } = vi.hoisted(() => ({ cmd: vi.fn() }));
vi.mock("../../realtime/socket", () => ({
	realtime: {
		cmd: (tid: string, frame: { type: string }, ...rest: unknown[]) =>
			[
				"get_vibe_mode",
				"get_loop_mode",
				"get_settings",
				"get_model_roles",
			].includes(frame.type)
				? new Promise(() => undefined)
				: cmd(tid, frame, ...rest),
		uiResponse: () => true,
		subscribe: () => () => undefined,
		focus: () => undefined,
		onBrowserRelayState: () => () => undefined,
		onBrowserRelayClients: () => () => undefined,
	},
	OmpCommandError: class extends Error {},
}));

const A = "T-0193a1b2-0000-7000-8000-0000000000f9";

function mount() {
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	return render(
		<QueryClientProvider client={client}>
			<MemoryRouter>
				<Composer threadId={A} />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

const layer = () => screen.queryByTestId("composer-expanded");

/** 当前可见的那个输入框：放大时在层里，否则在输入坞里（同一时刻只有一个）。 */
function box(): HTMLTextAreaElement {
	return screen.getByRole("textbox", {
		name: i18n.t("composer.label"),
	}) as HTMLTextAreaElement;
}

function expand() {
	fireEvent.click(
		screen.getByRole("button", { name: i18n.t("composerExpand.open") }),
	);
}

function framesOf(t: string): Record<string, unknown>[] {
	return cmd.mock.calls
		.map((c) => c[1] as Record<string, unknown>)
		.filter((f) => f.type === t);
}

describe("放大编辑层（T54）", () => {
	beforeEach(() => {
		cmd.mockReset();
		cmd.mockResolvedValue({});
		resetThreadStores();
		resetComposerDrafts();
		getThreadStore(A).setState({ agentStatus: "ready" });
	});

	it("与输入坞双向同步：正文、光标带进层里，层里的编辑与外部插入收起后都在", () => {
		mount();
		fireEvent.change(box(), { target: { value: "第一行\n第二行" } });
		box().setSelectionRange(2, 5);
		expand();
		const inLayer = within(layer() as HTMLElement).getByRole("textbox", {
			name: i18n.t("composer.label"),
		}) as HTMLTextAreaElement;
		expect(inLayer.value).toBe("第一行\n第二行");
		expect([inLayer.selectionStart, inLayer.selectionEnd]).toEqual([2, 5]);
		expect(document.activeElement).toBe(inLayer);
		// 输入坞里不再有第二个输入框
		expect(
			screen.getAllByRole("textbox", { name: i18n.t("composer.label") }),
		).toHaveLength(1);

		fireEvent.change(inLayer, { target: { value: "第一行\n第二行\n第三行" } });
		inLayer.setSelectionRange(4, 4);
		act(() => insertIntoComposer(A, "引用的一段"));
		expect(inLayer.value).toContain("引用的一段");

		fireEvent.click(
			within(layer() as HTMLElement).getByRole("button", {
				name: i18n.t("composerExpand.collapse"),
			}),
		);
		expect(layer()).toBeNull();
		expect(box()).not.toBe(inLayer);
		expect(box().value).toBe(getComposerDraft(A).text);
		expect(box().value.startsWith("第一行\n第二行\n第三行")).toBe(true);
		expect(box().value).toContain("引用的一段");
	});

	it("组字中的 Esc 不收起；组字结束后的 Esc 收起，光标回到输入坞原处", () => {
		mount();
		fireEvent.change(box(), { target: { value: "你好世界" } });
		box().setSelectionRange(2, 2);
		expand();
		const inLayer = box();
		fireEvent.compositionStart(inLayer);
		fireEvent.keyDown(inLayer, { key: "Escape", isComposing: true });
		expect(layer()).not.toBeNull();
		fireEvent.compositionEnd(inLayer);
		fireEvent.keyDown(inLayer, { key: "Escape" });
		expect(layer()).toBeNull();
		expect(box().value).toBe("你好世界");
		expect([box().selectionStart, box().selectionEnd]).toEqual([2, 2]);
	});

	it("层里 Enter 照常发送（Shift+Enter 不发送），发出后回到输入坞", async () => {
		mount();
		expand();
		fireEvent.change(box(), { target: { value: "一段很长的提示" } });
		fireEvent.keyDown(box(), { key: "Enter", shiftKey: true });
		expect(framesOf("prompt")).toHaveLength(0);
		expect(layer()).not.toBeNull();
		await act(async () => {
			fireEvent.keyDown(box(), { key: "Enter" });
		});
		expect(framesOf("prompt")).toMatchObject([{ message: "一段很长的提示" }]);
		expect(layer()).toBeNull();
	});
});
