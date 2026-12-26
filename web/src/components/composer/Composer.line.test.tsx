/** 手机上收成一行的输入框（`line`）：按钮怎样换位、附带内容怎样显示。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import {
	patchComposerDraft,
	resetComposerDrafts,
} from "../../state/composer-drafts";
import type * as StopRunModule from "../../state/stop-run";
import { getThreadStore, resetThreadStores } from "../../state/stores";
import { Composer } from "./Composer";

const { cmd, stopRun } = vi.hoisted(() => ({
	cmd: vi.fn(),
	stopRun: vi.fn(async () => undefined),
}));
vi.mock("../../state/stop-run", async (orig) => ({
	...(await orig<typeof StopRunModule>()),
	stopRun,
}));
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

const onOpen = vi.fn();
function mount() {
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	return render(
		<QueryClientProvider client={client}>
			<MemoryRouter>
				<Composer threadId={A} line onOpen={onOpen} />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

const box = () =>
	screen.getByRole("textbox", { name: i18n.t("composer.label") });
const button = (key: "composer.abort" | "composer.steer" | "composer.send") =>
	screen.queryByRole("button", { name: i18n.t(key) });
const frame = (type: string) =>
	act(() =>
		getThreadStore(A)
			.getState()
			.apply([{ type: "frame", frame: { type } }]),
	);

describe("手机：没在写时的一行", () => {
	beforeEach(() => {
		cmd.mockReset();
		cmd.mockResolvedValue({});
		onOpen.mockReset();
		resetThreadStores();
		resetComposerDrafts();
		getThreadStore(A).setState({ agentStatus: "ready" });
	});

	it("工作中没有要发的：发送的位置是停止；写了字，停止、发送与发法都在", () => {
		mount();
		expect(button("composer.send")).toBeInTheDocument();
		frame("agent_start");
		expect(button("composer.abort")).toBeInTheDocument();
		expect(button("composer.steer")).toBeNull();
		fireEvent.change(box(), { target: { value: "补一句" } });
		expect(button("composer.abort")).toBeInTheDocument();
		expect(button("composer.steer")).toBeInTheDocument();
		expect(
			screen.getByRole("button", { name: i18n.t("composer.sendAs") }),
		).toBeInTheDocument();
	});

	it("发出去后停止换到了发送的位置：连点的第二下不停掉这一轮，过一会儿照常能停", async () => {
		const now = vi.spyOn(performance, "now");
		now.mockReturnValue(10_000);
		mount();
		frame("agent_start");
		fireEvent.change(box(), { target: { value: "补一句" } });
		await act(async () => {
			fireEvent.click(button("composer.steer") as HTMLElement);
		});
		now.mockReturnValue(10_200);
		fireEvent.click(button("composer.abort") as HTMLElement);
		expect(stopRun).not.toHaveBeenCalled();
		now.mockReturnValue(12_000);
		fireEvent.click(button("composer.abort") as HTMLElement);
		now.mockRestore();
		expect(stopRun).toHaveBeenCalledOnce();
	});

	it("带着引用时显示一个数，点它展开并把光标放进输入框", () => {
		mount();
		act(() => patchComposerDraft(A, { quote: { text: "引用的话" } }));
		fireEvent.click(screen.getByTestId("composer-carried"));
		expect(onOpen).toHaveBeenCalledOnce();
		expect(document.activeElement).toBe(box());
	});

	it("有草稿但暂时发不出去：停止与发送各占各的位置；没被接受的发送不挡停止", async () => {
		mount();
		frame("agent_start");
		act(() => patchComposerDraft(A, { quote: { text: "引用的话" } }));
		expect(button("composer.abort")).toBeInTheDocument();
		expect(button("composer.steer")).toBeInTheDocument();
		await act(async () => {
			fireEvent.click(button("composer.steer") as HTMLElement);
			fireEvent.click(button("composer.abort") as HTMLElement);
		});
		expect(stopRun).toHaveBeenCalledOnce();
	});
});
