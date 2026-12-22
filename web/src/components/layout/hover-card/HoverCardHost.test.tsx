/** 侧栏悬停卡片：停留才出、换行即换、点击与滚动即收、触屏不出；各字段取自实时索引。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { Thread } from "../../../api/client";
import { indexStore } from "../../../state/stores";
import {
	CLOSE_DELAY,
	HoverCardHost,
	OPEN_DELAY,
	SWITCH_DELAY,
} from "./HoverCardHost";
import { hoverCard } from "./target";

const NOW = 1_800_000_000_000;
const th = (id: string, p: Partial<Thread> = {}): Thread => ({
	id,
	title: id,
	titleSource: "auto",
	state: "idle",
	stateChangedAt: NOW,
	pinned: false,
	labels: [],
	unread: false,
	createdAt: NOW,
	updatedAt: NOW,
	...p,
});

beforeEach(() => {
	vi.useFakeTimers();
	vi.stubGlobal("innerWidth", 1280);
	vi.stubGlobal(
		"fetch",
		vi.fn(() => new Promise(() => {})),
	);
	indexStore.setState({
		loaded: true,
		threads: {
			a: th("a", {
				title: "🔌 SOCK: 重构重连",
				state: "working",
				activity: "读取 socket.ts",
			}),
			b: th("b", { title: "另一条" }),
		},
	});
	render(
		<QueryClientProvider client={new QueryClient()}>
			<HoverCardHost data-testid="host">
				<a href="/a" {...hoverCard("thread", "a")}>
					行 a
				</a>
				<a href="/b" {...hoverCard("thread", "b")}>
					行 b
				</a>
				<p>空白</p>
			</HoverCardHost>
		</QueryClientProvider>,
	);
});
afterEach(() => {
	vi.useRealTimers();
	vi.unstubAllGlobals();
	indexStore.setState({ threads: {}, loaded: false });
});

const over = (el: HTMLElement, pointerType = "mouse") =>
	fireEvent.pointerOver(el, { pointerType });
const wait = (ms: number) => act(() => vi.advanceTimersByTime(ms));
const card = () => screen.queryByTestId("hover-card");

it("停留够久才出，掠过不出；内容随索引更新", () => {
	over(screen.getByText("行 a"));
	wait(OPEN_DELAY - 1);
	expect(card()).toBeNull();
	wait(1);
	expect(card()).toHaveTextContent("重构重连");
	expect(card()).toHaveTextContent("读取 socket.ts");
	expect(screen.getByText("行 a")).toHaveAttribute(
		"aria-describedby",
		card()?.id,
	);
	act(() =>
		indexStore.setState((s) => ({
			threads: { ...s.threads, a: th("a", { title: "改了名" }) },
		})),
	);
	expect(card()).toHaveTextContent("改了名");
	expect(card()).not.toHaveTextContent("读取 socket.ts");
});

it("计时中移开不出", () => {
	over(screen.getByText("行 a"));
	wait(OPEN_DELAY - 50);
	over(screen.getByText("空白"));
	wait(1000);
	expect(card()).toBeNull();
});

it("开着时换行只等一小下；移进卡片不关，离开后关", () => {
	over(screen.getByText("行 a"));
	wait(OPEN_DELAY);
	over(screen.getByText("行 b"));
	wait(SWITCH_DELAY);
	expect(card()).toHaveTextContent("另一条");
	expect(screen.getByText("行 a")).not.toHaveAttribute("aria-describedby");
	over(screen.getByText("空白"));
	wait(CLOSE_DELAY - 10);
	over(card() as HTMLElement);
	wait(1000);
	expect(card()).not.toBeNull();
	fireEvent.pointerLeave(screen.getByTestId("host"), { pointerType: "mouse" });
	wait(CLOSE_DELAY);
	expect(card()).toBeNull();
});

it("按下即收，指针没离开这一行之前不再弹", () => {
	const row = screen.getByText("行 a");
	over(row);
	wait(OPEN_DELAY);
	fireEvent.pointerDown(row, { pointerType: "mouse" });
	expect(card()).toBeNull();
	over(row);
	wait(1000);
	expect(card()).toBeNull();
	over(screen.getByText("空白"));
	over(row);
	wait(OPEN_DELAY);
	expect(card()).not.toBeNull();
});

it("自己空闲、子孙出错：卡片写明出错的条数", () => {
	act(() =>
		indexStore.setState({
			threads: {
				a: th("a"),
				kid: th("kid", { parentThreadId: "a" }),
				grandkid: th("grandkid", { parentThreadId: "kid", state: "error" }),
				other: th("other", { state: "error" }),
			},
		}),
	);
	over(screen.getByText("行 a"));
	wait(OPEN_DELAY);
	expect(card()).toHaveTextContent("空闲");
	expect(card()).toHaveTextContent("出错 1");
});

it.each([
	["在侧栏外按 Esc", () => fireEvent.keyDown(document.body, { key: "Escape" })],
	["窗口失焦", () => fireEvent.blur(window)],
])("计时中%s：不再弹出", (_, cancel) => {
	over(screen.getByText("行 a"));
	wait(OPEN_DELAY - 50);
	cancel();
	wait(1000);
	expect(card()).toBeNull();
});

it("计时中滚动：停下后重新计时再出（聚焦屏外的行会带来滚动）", () => {
	const row = screen.getByText("行 a");
	over(row);
	wait(OPEN_DELAY - 50);
	fireEvent.scroll(row);
	wait(OPEN_DELAY - 50);
	expect(card()).toBeNull();
	wait(50);
	expect(card()).not.toBeNull();
});

it("滚动卡片自己不收", () => {
	over(screen.getByText("行 a"));
	wait(OPEN_DELAY);
	fireEvent.scroll(card()?.firstElementChild as Element);
	expect(card()).not.toBeNull();
});

it("滚动与 Escape 收起", () => {
	const row = screen.getByText("行 a");
	over(row);
	wait(OPEN_DELAY);
	fireEvent.scroll(row);
	expect(card()).toBeNull();
	over(screen.getByText("行 b"));
	wait(OPEN_DELAY);
	expect(card()).not.toBeNull();
	fireEvent.keyDown(window, { key: "Escape" });
	expect(card()).toBeNull();
});

it("触屏与 compact 宽度不出", () => {
	over(screen.getByText("行 a"), "touch");
	wait(1000);
	expect(card()).toBeNull();
	vi.stubGlobal("innerWidth", 390);
	over(screen.getByText("行 b"));
	wait(1000);
	expect(card()).toBeNull();
});
