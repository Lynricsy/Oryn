// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	cleanup,
	fireEvent,
	render,
	screen,
} from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import "../../i18n";
import { ApiError, type Thread } from "../../api/client";
import * as api from "../../api/recovery";
import { confirmStore, settleConfirm } from "../../lib/confirm";
import type { Recovery } from "../../lib/recovery";
import * as stop from "../../state/stop-run";
import { indexStore } from "../../state/stores";
import { toastsStore } from "../../state/toasts";
import { RecoveryCard } from "./RecoveryCard";

const ID = "T-recovery";
const waiting: Recovery = {
	id: "rec_1",
	entryId: "e1",
	revision: 3,
	phase: "waiting",
	reason: "quota",
	provider: "anthropic",
	model: "claude-opus-5-5",
	since: Date.now(),
	resumeAt: Date.now() + 3_600_000,
	attempt: 0,
	maxAttempts: 3,
	wakeAttempts: 0,
	actions: ["stop_waiting", "change_role"],
};
const stopped: Recovery = {
	...waiting,
	revision: 4,
	phase: "stopped",
	reason: "owner_stopped",
	actions: ["change_role", "retry"],
};
const card = (r: Recovery) => (
	<QueryClientProvider client={client}>
		<MemoryRouter>
			<RecoveryCard threadId={ID} recovery={r} />
		</MemoryRouter>
	</QueryClientProvider>
);
let client: QueryClient;
const press = async (name: string) => {
	fireEvent.click(screen.getByRole("button", { name }));
	await act(async () => {});
};
const toast = () => toastsStore.getState().toasts.at(-1);

beforeEach(() => {
	client = new QueryClient();
	indexStore.setState({
		threads: { [ID]: { id: ID, state: "error" } as Thread },
	});
	toastsStore.setState({ toasts: [] });
});
afterEach(() => {
	cleanup();
	vi.restoreAllMocks();
	vi.useRealTimers();
});

it("按钮刚换成别的时不接点击，过一会儿才接", async () => {
	vi.useFakeTimers({ toFake: ["performance"] });
	const retry = vi.spyOn(api, "retryNow").mockResolvedValue();
	const view = render(card(waiting));
	view.rerender(card(stopped));
	await press("手动重试");
	vi.advanceTimersByTime(440);
	await press("手动重试");
	expect(retry).not.toHaveBeenCalled();
	vi.advanceTimersByTime(20);
	await press("手动重试");
	expect(retry).toHaveBeenCalledExactlyOnceWith(ID, stopped);
});

it("请求还在路上时再点不重复发", async () => {
	let resolve = () => {};
	const promise = new Promise<void>((done) => {
		resolve = done;
	});
	const send = vi.spyOn(api, "stopWaiting").mockReturnValue(promise);
	render(card(waiting));
	await press("停止等待");
	await press("停止等待");
	expect(send).toHaveBeenCalledTimes(1);
	await act(async () => resolve());
});

it("已经发给模型：说没停，并能就地停这一轮", async () => {
	vi.spyOn(api, "stopWaiting").mockRejectedValue(
		new ApiError(409, "recovery_sent", "recovery_sent"),
	);
	const abort = vi.spyOn(stop, "stopRun").mockResolvedValue(undefined);
	render(card(waiting));
	await press("停止等待");
	expect(toast()?.text).toBe("已经在跑下一轮，没有停");
	toast()?.action?.run();
	expect(abort).toHaveBeenCalledWith(ID, { type: "abort" });
});

it("只是版本变了：说没停成，不给「停这一轮」", async () => {
	vi.spyOn(api, "stopWaiting").mockRejectedValue(
		new ApiError(409, "recovery_changed", "recovery_changed"),
	);
	render(card(waiting));
	await press("停止等待");
	expect(toast()?.text).toBe("状态刚变了，没停成");
	expect(toast()?.action).toBeUndefined();
});

it("可能重复执行的重试先问一句，取消就不发", async () => {
	const retry = vi.spyOn(api, "retryNow").mockResolvedValue();
	render(
		card({
			...stopped,
			reason: "unsafe_retry",
			actions: ["view_previous", "retry"],
		}),
	);
	await press("手动重试");
	expect(confirmStore.getState().pending?.danger).toBe(true);
	await act(async () => settleConfirm(false));
	expect(retry).not.toHaveBeenCalled();
	await press("手动重试");
	await act(async () => settleConfirm(true));
	expect(retry).toHaveBeenCalledTimes(1);
});

it("等待时间往下走时只改那几个字，卡的其余部分不重画", async () => {
	vi.useFakeTimers();
	const r = { ...waiting, since: Date.now(), resumeAt: Date.now() + 150_000 };
	render(card(r));
	const region = screen.getByRole("region");
	expect(region.textContent).toContain("还要等 3 分钟");
	const changed = new Set<Node>();
	const seen = new MutationObserver((list) => {
		for (const m of list) changed.add(m.target);
	});
	seen.observe(region, {
		subtree: true,
		childList: true,
		characterData: true,
		attributes: true,
	});
	await act(async () => vi.advanceTimersByTime(40_000));
	expect(region.textContent).toContain("还要等 2 分钟");
	for (const m of seen.takeRecords()) changed.add(m.target);
	seen.disconnect();
	const outside = [...changed].filter((node) => {
		const el = node instanceof Element ? node : node.parentElement;
		return !el?.closest(".rc-ring, .tabular-nums");
	});
	expect(outside).toEqual([]);
});
