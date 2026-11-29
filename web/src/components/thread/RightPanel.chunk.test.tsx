/**
 * 右面板按需加载的标签分块加载失败（Web 长时间未刷新后 orynd 升级删掉了旧分块、或网络瞬断）：
 * 失败只落在面板内容区，提示重新加载；转录、输入区与标签条照常可用，切到别的标签即恢复（WH2-08）。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";
import type { Thread } from "../../api/client";
import i18n from "../../i18n";
import { getThreadStore } from "../../state/stores";
import { uiStore } from "../../state/ui";
import { ErrorBoundary } from "../ErrorBoundary";
import { RightPanel } from "./RightPanel";

// 动态 import 被拒（SPA 对不存在的旧哈希分块回退给 index.html，模块解析失败）
vi.mock("../terminal/TerminalPanel", () => {
	throw new TypeError(
		"Failed to fetch dynamically imported module: /assets/TerminalPanel-old.js",
	);
});
vi.mock("../../state/terminals", () => ({
	terminalHub: { onExit: vi.fn(() => () => {}) },
	useTerminals: () => false,
}));

describe("右面板分块加载失败（WH2-08）", () => {
	it("终端分块加载失败只影响面板：整页不换成崩溃卡片，面板内可重新加载，切回信息标签恢复", async () => {
		const id = "T-wh208";
		getThreadStore(id)
			.getState()
			.patchLocal({ thread: { id, orbId: "orb-x" } as Thread });
		uiStore.getState().setPanelTab("info");
		vi.spyOn(console, "error").mockImplementation(() => {});
		const client = new QueryClient({
			defaultOptions: { queries: { retry: false } },
		});
		// 同 App.tsx：唯一的顶层 ErrorBoundary 包住整页（转录 + 右面板）
		render(
			<QueryClientProvider client={client}>
				<MemoryRouter>
					<ErrorBoundary>
						<main data-testid="transcript">已加载的转录与输入区</main>
						<RightPanel threadId={id} />
					</ErrorBoundary>
				</MemoryRouter>
			</QueryClientProvider>,
		);
		await act(async () => {
			fireEvent.click(
				screen.getByRole("tab", { name: i18n.t("rightPanel.tabs.terminal") }),
			);
		});
		await act(async () => {
			await new Promise((r) => setTimeout(r, 50));
		});
		expect(screen.queryByText(i18n.t("crash.body"))).toBeNull();
		expect(screen.getByTestId("transcript")).toBeInTheDocument();
		const crash = screen.getByTestId("panel-crash");
		expect(crash).toHaveTextContent(i18n.t("crash.title"));
		// 错误原文（vitest 会包一层 mock 失败说明，不比对具体文字）
		expect(within(crash).getByRole("alert")).toBeInTheDocument();
		expect(
			screen.getByRole("button", { name: i18n.t("crash.reload") }),
		).toBeInTheDocument();
		// 标签条仍可用：切回信息标签，面板内容恢复
		await act(async () => {
			fireEvent.click(
				screen.getByRole("tab", { name: i18n.t("rightPanel.tabs.info") }),
			);
		});
		expect(screen.queryByTestId("panel-crash")).toBeNull();
	});
});
