/**
 * 可重放的合成事件回归测试（T58）的框架。
 *
 * `replay(steps, { clock, path })` 挂上真实的线程页与快答浮层，用假 WebSocket 接住真实的 `realtime`，再按时刻逐条送出
 * 手写的 WS 帧：帧走 `RealtimeClient.handle` → 批量落地 → reducer → 组件的完整路径，不直接改 store。
 * 帧文件（`frames/*.json`）全部手写，不含真实转录与凭据。每步是以下之一：
 * - `recv`：服务端发来一条消息；
 * - `drop`：服务端断开（之后客户端按自己的退避重连，新连接自动接受）；
 * - `pause`：停在这里，测试做完操作与断言后用 `until` 继续。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, fireEvent, render } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useNavigate } from "react-router";
import { vi } from "vitest";
import {
	closeQuickAnswer,
	QuickAnswerHost,
} from "../../components/attention/QuickAnswerOverlay";
import { answeredStore } from "../../components/attention/waiting-queue";
import { ThreadPage } from "../../pages/ThreadPage";
import { realtime } from "../../realtime/socket";
import { resetComposerDrafts } from "../../state/composer-drafts";
import { notificationsStore } from "../../state/notifications";
import {
	connectionStore,
	indexStore,
	resetThreadStores,
} from "../../state/stores";
import type { ReplayClock } from "./clock";
import { installLayout, type LayoutModel } from "./layout";

type Json = Record<string, unknown>;

export interface ReplayStep {
	/** 从回放开始起的毫秒数，不得递减 */
	at: number;
	recv?: Json;
	drop?: boolean;
	pause?: string;
}

let sockets: ReplaySocket[] = [];

class ReplaySocket {
	static readonly CONNECTING = 0;
	static readonly OPEN = 1;
	static readonly CLOSING = 2;
	static readonly CLOSED = 3;
	readyState = ReplaySocket.CONNECTING;
	sent: Json[] = [];
	onopen: (() => void) | null = null;
	onmessage: ((ev: { data: string }) => void) | null = null;
	onclose: (() => void) | null = null;
	constructor() {
		sockets.push(this);
		setTimeout(() => {
			if (this.readyState !== ReplaySocket.CONNECTING) return;
			this.readyState = ReplaySocket.OPEN;
			this.onopen?.();
		}, 0);
	}
	send(data: string) {
		this.sent.push(JSON.parse(data) as Json);
	}
	close() {
		this.readyState = ReplaySocket.CLOSED;
	}
	recv(msg: Json) {
		this.onmessage?.({ data: JSON.stringify(msg) });
	}
	drop() {
		this.readyState = ReplaySocket.CLOSED;
		this.onclose?.();
	}
}

export interface Replay {
	/** 继续回放到名为 `label` 的 `pause`。 */
	until(label: string): Promise<void>;
	/** 放完剩下的帧。 */
	finish(): Promise<void>;
	/** 客户端至今发出的某类 WS 消息（跨重连，按发送顺序）。 */
	sent(type: string): Json[];
	/** 客户端把正文交给 agent 的命令（发送、引导、排队都带 `message`）。 */
	prompts(): string[];
	/** 答题接口（`POST /notifications/{id}/answer`）的调用，按通知 id。 */
	answers: string[];
	/** 不经点按的跳转（快捷键、命令面板）：焦点留在原处。 */
	go(path: string): Promise<void>;
}

let layout: LayoutModel | null = null;

let navigate: (to: string) => void = () => {};
function Nav() {
	navigate = useNavigate();
	return null;
}

export async function replay(
	steps: readonly ReplayStep[],
	{ clock, path }: { clock: ReplayClock; path: string },
): Promise<Replay> {
	sockets = [];
	const answers: string[] = [];
	layout = installLayout();
	clock.onSettle(layout.settle);
	vi.stubGlobal("WebSocket", ReplaySocket);
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = input instanceof Request ? input : new Request(input, init);
			const route = new URL(req.url).pathname.replace("/api/v1", "");
			const answer = /^\/notifications\/([^/]+)\/answer$/.exec(route);
			if (answer?.[1]) {
				answers.push(answer[1]);
				return Response.json({ threadId: "" });
			}
			if (route === "/ws-ticket")
				return Response.json({ ticket: "replay", expiresIn: 30 });
			if (route === "/assistant/attention")
				return Response.json({ waiting: [], running: {}, upcoming: [] });
			return Response.json({ code: "not_found", message: "" }, { status: 404 });
		},
	);

	render(
		<QueryClientProvider
			client={
				new QueryClient({ defaultOptions: { queries: { retry: false } } })
			}
		>
			<MemoryRouter initialEntries={[path]}>
				<Nav />
				<Routes>
					<Route path="/t/:threadId" element={<ThreadPage />} />
				</Routes>
				<QuickAnswerHost />
			</MemoryRouter>
		</QueryClientProvider>,
	);
	act(() => realtime.connect());
	for (let i = 0; connectionStore.getState().status !== "open"; i++) {
		if (i === 20) throw new Error("回放没有连上");
		await clock.advance(0);
	}

	const start = clock.now();
	let next = 0;
	const play = async (label: string | null) => {
		while (next < steps.length) {
			const step = steps[next++] as ReplayStep;
			const wait = start + step.at - clock.now();
			if (wait < 0) throw new Error(`第 ${next} 步的时刻早于当前时钟`);
			if (wait > 0) await clock.advance(wait);
			if (step.pause !== undefined) {
				await clock.advance(0);
				if (step.pause === label) return;
				throw new Error(`停在「${step.pause}」，预期「${label ?? "放完"}」`);
			}
			const ws = sockets.at(-1);
			if (ws?.readyState !== ReplaySocket.OPEN)
				throw new Error(`第 ${next} 步时没有打开的连接`);
			act(() => {
				if (step.recv) ws.recv(step.recv);
				if (step.drop) ws.drop();
			});
		}
		if (label !== null) throw new Error(`没有名为「${label}」的 pause`);
		// 最后一批帧由合批计时器落地
		await clock.advance(100);
	};
	const sent = (type: string) =>
		sockets.flatMap((s) => s.sent).filter((m) => m.type === type);
	return {
		until: play,
		finish: () => play(null),
		sent,
		prompts: () =>
			sent("cmd")
				.map((m) => (m.frame as Json).message)
				.filter((m): m is string => typeof m === "string"),
		answers,
		go: async (to) => {
			act(() => navigate(to));
			await clock.advance(0);
		},
	};
}

/** 收起一次回放：卸载、断开连接、还原全局状态。 */
export function endReplay(clock: ReplayClock) {
	act(() => closeQuickAnswer());
	answeredStore.setState(new Set(), true);
	cleanup();
	realtime.close();
	layout?.restore();
	layout = null;
	resetThreadStores();
	resetComposerDrafts();
	indexStore.getState().setAll([], 0);
	notificationsStore.setState({ items: [], unread: 0, toasts: [] });
	connectionStore.setState({ status: "idle", attempts: 0, errors: [] });
	clock.restore();
	vi.unstubAllGlobals();
}

/**
 * 在当前焦点处按一次键。jsdom 不执行按键的默认动作，这里补上与误提交有关的那一个：按键没被拦下时，
 * 回车会点击聚焦的按钮——否则「回车没有提交审批」恒成立。
 */
export function pressKey(
	key: string,
	init: { isComposing?: boolean; keyCode?: number } = {},
) {
	const el = document.activeElement ?? document.body;
	const allowed = fireEvent.keyDown(el, { key, code: key, ...init });
	if (allowed && key === "Enter" && el instanceof HTMLButtonElement)
		fireEvent.click(el);
	fireEvent.keyUp(el, { key, code: key });
}
