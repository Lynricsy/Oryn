/**
 * 对话里的桌面实时预览卡：只在 agent 操作中、orb ready、桌面就绪时出现；缩略图是只看、适应、低画质的连接，
 * 收起（paused）或页面在后台时断开，意外断开 3 秒后重连；点卡片打开桌面面板。
 */
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Orb, Schemas, Thread } from "../../api/client";
import i18n from "../../i18n";
import { getThreadStore, indexStore } from "../../state/stores";
import { uiStore } from "../../state/ui";
import { DesktopLiveCard } from "./DesktopLiveCard";
import type { DesktopHandlers } from "./session";

interface Dialed {
	orbId: string;
	screen: string;
	quality: number | undefined;
	h: DesktopHandlers;
	setViewOnly: ReturnType<typeof vi.fn>;
	setScale: ReturnType<typeof vi.fn>;
	close: ReturnType<typeof vi.fn>;
}
const dialed: Dialed[] = [];

vi.mock("./session", () => ({
	openDesktopSession: (
		_target: HTMLElement,
		orbId: string,
		h: DesktopHandlers,
		screen: string,
		quality?: number,
	) => {
		const s = {
			orbId,
			screen,
			quality,
			h,
			setViewOnly: vi.fn(),
			setScale: vi.fn(),
			holdRemoteSize: vi.fn(),
			setFocusOnClick: vi.fn(),
			paste: vi.fn(),
			sendKey: vi.fn(),
			focus: vi.fn(),
			close: vi.fn(),
		};
		dialed.push(s);
		return s;
	},
}));

const AGENT: Schemas["OrbDesktop"] = {
	displayReady: true,
	browser: "running",
	control: { state: "agent", userHeld: false, agentUsing: true },
};

let seq = 0;
function setup(desktop: Schemas["OrbDesktop"], state: Orb["state"] = "ready") {
	seq++;
	const threadId = `T-live-${seq}`;
	const orb = {
		id: `orb-live${String(seq).padStart(18, "0")}`,
		state,
		stateChangedAt: seq,
		threadIds: [threadId],
		desktop,
	} as Orb;
	getThreadStore(threadId)
		.getState()
		.patchLocal({ thread: { id: threadId, orbId: orb.id } as Thread, orb });
	indexStore.getState().upsertOrb(orb);
	return { threadId, orb };
}

function coarse(on: boolean) {
	vi.stubGlobal(
		"matchMedia",
		vi.fn((q: string) => ({
			matches: on && q === "(pointer: coarse)",
			addEventListener: () => {},
			removeEventListener: () => {},
		})),
	);
}

beforeEach(() => {
	dialed.length = 0;
	coarse(true);
	uiStore.setState({ panelTab: "info", panelOpen: false, threadTab: "agent" });
});

afterEach(() => {
	vi.useRealTimers();
	vi.unstubAllGlobals();
});

describe("DesktopLiveCard", () => {
	it("agent 操作中：只看、适应、低画质地连 main 屏；点卡片打开桌面面板", () => {
		const { threadId, orb } = setup(AGENT);
		render(<DesktopLiveCard threadId={threadId} paused={false} />);
		expect(screen.getByTestId("desktop-live-card")).toBeInTheDocument();
		expect(dialed).toHaveLength(1);
		const s = dialed[0] as Dialed;
		expect(s).toMatchObject({ orbId: orb.id, screen: "main", quality: 1 });
		expect(s.setViewOnly).toHaveBeenCalledWith(true);
		expect(s.setScale).toHaveBeenCalledWith("fit");
		act(() => s.h.onStatus("connected"));
		expect(screen.getByTestId("desktop-live-card")).toHaveAttribute(
			"data-state",
			"connected",
		);
		fireEvent.click(screen.getByRole("button"));
		expect(uiStore.getState().panelTab).toBe("desktop");
		expect(uiStore.getState().panelOpen).toBe(true);
	});

	it("不是 agent 在操作、orb 不在 ready、桌面没就绪：不出现也不连", () => {
		const cases: [Schemas["OrbDesktop"], Orb["state"]][] = [
			// 回合中但最近没碰桌面（只在读代码、跑命令）
			[{ ...AGENT, control: { state: "agent", userHeld: false } }, "ready"],
			[{ ...AGENT, control: { state: "idle", userHeld: false } }, "ready"],
			[{ ...AGENT, control: { state: "user", userHeld: true } }, "ready"],
			[AGENT, "frozen"],
			[{ ...AGENT, displayReady: false }, "ready"],
		];
		for (const [desktop, state] of cases) {
			const { threadId } = setup(desktop, state);
			const { unmount } = render(
				<DesktopLiveCard threadId={threadId} paused={false} />,
			);
			expect(screen.queryByTestId("desktop-live-card")).toBeNull();
			unmount();
		}
		expect(dialed).toHaveLength(0);
	});

	it("宽屏（鼠标）同样出现；点开右侧面板的 Desktop 标签", () => {
		coarse(false);
		uiStore.setState({ panelTab: "changes", panelOpen: false });
		const { threadId } = setup(AGENT);
		render(<DesktopLiveCard threadId={threadId} paused={false} />);
		expect(screen.getByTestId("desktop-live-card")).toBeInTheDocument();
		expect(dialed).toHaveLength(1);
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("deskPanel.live.open") }),
		);
		expect(uiStore.getState()).toMatchObject({
			panelTab: "desktop",
			panelOpen: true,
		});
	});

	it("收起时断开、展开再连；agent 停手（回合仍在进行）后卡片消失并断开", () => {
		const { threadId, orb } = setup(AGENT);
		const { rerender } = render(
			<DesktopLiveCard threadId={threadId} paused={false} />,
		);
		const first = dialed[0] as Dialed;
		rerender(<DesktopLiveCard threadId={threadId} paused />);
		expect(first.close).toHaveBeenCalled();
		expect(screen.getByTestId("desktop-live-card")).toBeInTheDocument();
		rerender(<DesktopLiveCard threadId={threadId} paused={false} />);
		expect(dialed).toHaveLength(2);
		act(() =>
			indexStore.getState().upsertOrb({
				...orb,
				stateChangedAt: orb.stateChangedAt + 1,
				desktop: { ...AGENT, control: { state: "agent", userHeld: false } },
			}),
		);
		expect(screen.queryByTestId("desktop-live-card")).toBeNull();
		expect(dialed[1]?.close).toHaveBeenCalled();
	});

	it("没露在屏幕上时断开、不再重连，露出来再连", () => {
		vi.useFakeTimers();
		let report: ((shown: boolean) => void) | undefined;
		vi.stubGlobal(
			"IntersectionObserver",
			class {
				constructor(cb: (list: { isIntersecting: boolean }[]) => void) {
					report = (isIntersecting) => cb([{ isIntersecting }]);
				}
				observe() {}
				disconnect() {}
			},
		);
		const { threadId } = setup(AGENT);
		render(<DesktopLiveCard threadId={threadId} paused={false} />);
		expect(dialed).toHaveLength(1);
		act(() => dialed[0]?.h.onStatus("closed"));
		act(() => report?.(false));
		expect(dialed[0]?.close).toHaveBeenCalled();
		act(() => vi.advanceTimersByTime(10_000));
		expect(dialed).toHaveLength(1);
		act(() => report?.(true));
		expect(dialed).toHaveLength(2);
	});

	it("意外断开 3 秒后重连", () => {
		vi.useFakeTimers();
		const { threadId } = setup(AGENT);
		render(<DesktopLiveCard threadId={threadId} paused={false} />);
		act(() => dialed[0]?.h.onStatus("closed", 1006));
		act(() => vi.advanceTimersByTime(2999));
		expect(dialed).toHaveLength(1);
		act(() => vi.advanceTimersByTime(1));
		expect(dialed).toHaveLength(2);
		expect(dialed[0]?.close).toHaveBeenCalled();
	});
});
