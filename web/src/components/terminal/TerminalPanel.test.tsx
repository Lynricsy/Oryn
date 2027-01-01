/** 终端面板：机器没在跑时给哪句话、哪个按钮。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it, vi } from "vitest";
import type { Orb } from "../../api/client";
import i18n from "../../i18n";
import { getThreadStore, indexStore } from "../../state/stores";
import { terminalHub } from "../../state/terminals";
import TerminalPanel from "./TerminalPanel";

vi.mock("./TerminalView", () => ({ TerminalView: () => null }));

afterEach(() => {
	cleanup();
	vi.restoreAllMocks();
});

let seq = 0;
function mount(patch: Partial<Orb>): HTMLElement {
	const id = `T-term-${++seq}`;
	const orb = { id: `orb-term-${seq}`, stateChangedAt: 1, ...patch } as Orb;
	getThreadStore(id).getState().patchLocal({ orb });
	indexStore.getState().upsertOrb(orb);
	terminalHub.store(id).setState({ offline: true });
	render(
		<QueryClientProvider client={new QueryClient()}>
			<MemoryRouter>
				<TerminalPanel threadId={id} />
			</MemoryRouter>
		</QueryClientProvider>,
	);
	return screen.getByTestId("terminal-offline");
}
const wake = () => ({ name: i18n.t("terminal.wake") });

it("机器停着给「唤醒」；没启动起来给原因和「重试」，不叫「唤醒」", () => {
	const off = mount({ state: "stopped" });
	expect(within(off).getByRole("button", wake())).toBeInTheDocument();
	cleanup();
	const failed = mount({ state: "failed", failureReason: "disk full" });
	expect(failed).toHaveTextContent("disk full");
	expect(
		within(failed).getByRole("button", { name: i18n.t("env.retry") }),
	).toBeInTheDocument();
	expect(within(failed).queryByRole("button", wake())).toBeNull();
});

it("box 停着时唤醒一定被拒：只给去 Boxes 页的入口", () => {
	vi.stubGlobal("fetch", async () => new Response(null, { status: 503 }));
	const off = mount({ state: "stopped", box: true });
	expect(within(off).queryByRole("button", wake())).toBeNull();
	expect(within(off).getByTestId("box-start-link")).toHaveAttribute(
		"href",
		"/boxes",
	);
});
