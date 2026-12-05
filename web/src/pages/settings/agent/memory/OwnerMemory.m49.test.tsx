/**
 * 设置 → 全局助手 › 助手记忆（M49）：主题卡下的「整理记录」按 runId 分组、可撤销的给「撤销」（确认后撤）、不可撤的写原因、
 * 已撤销的标注、刷新记录可固定刷新前的版本；主题行的「历史版本」查看、固定为注入内容、取消固定，清除过的写「遗忘后已清除」，
 * 固定之后有新版时提示；任何失效之后全部版本正文清空、固定取消。走 mock 服务端。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { confirmStore, settleConfirm } from "../../../../lib/confirm";
import { MockServer } from "../../../../mock/server";
import { OwnerChangesCard } from "./OwnerChangesCard";
import { OwnerTopicsCard } from "./OwnerTopicsCard";

let server: MockServer;

beforeEach(() => {
	server = new MockServer();
	vi.stubGlobal("fetch", async (input: Request) => {
		return (
			(await server.handleFetch(input)) ?? new Response(null, { status: 404 })
		);
	});
});

afterEach(() => {
	vi.unstubAllGlobals();
	settleConfirm(false);
});

function mount(node: ReactNode) {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter>{node}</MemoryRouter>
		</QueryClientProvider>,
	);
}

const change = (id: string) =>
	document.querySelector(`[data-change="${id}"]`) as HTMLElement;

describe("整理记录", () => {
	it("按 runId 分组；不可撤写原因，已撤销标注", async () => {
		mount(<OwnerChangesCard />);
		await screen.findByTestId("owner-changes");
		await waitFor(() => expect(change("omc_09")).toBeTruthy());
		const run = document.querySelector(
			'[data-change-run="omr_daily_2"]',
		) as HTMLElement;
		expect(run).toHaveTextContent("每日整理");
		expect(run).toHaveTextContent("4 项改动");
		expect(run.querySelectorAll("[data-change]")).toHaveLength(4);
		expect(change("omc_09")).toHaveTextContent("新建主题「工作习惯」");
		expect(within(change("omc_09")).getByText("撤销")).toBeInTheDocument();
		expect(change("omc_08")).toHaveTextContent("保留没有可撤的");
		expect(change("omc_04")).toHaveTextContent("删掉的原文回不来");
		expect(change("omc_03")).toHaveTextContent("这是一次撤销，不能再撤");
		expect(change("omc_02")).toHaveTextContent("已撤销");
		expect(within(change("omc_06")).getByText("固定刷新前的版本")).toBeTruthy();
	});

	it("撤销前确认，撤销后标注并多一条撤销记录", async () => {
		mount(<OwnerChangesCard />);
		await waitFor(() => expect(change("omc_07")).toBeTruthy());
		fireEvent.click(within(change("omc_07")).getByText("撤销"));
		await waitFor(() => expect(confirmStore.getState().pending).not.toBeNull());
		expect(confirmStore.getState().pending?.title).toContain(
			"归档主题「旧机器迁移」",
		);
		settleConfirm(true);
		await waitFor(() => expect(change("omc_07")).toHaveTextContent("已撤销"));
		await screen.findByText("恢复主题「旧机器迁移」");
	});
});

describe("主题的历史版本", () => {
	it("固定旧版与有新版的标记；对话框里查看、取消固定、清除过的版本", async () => {
		mount(<OwnerTopicsCard />);
		const row = (await waitFor(() => {
			const el = document.querySelector('[data-topic="omt_work_habits"]');
			if (!el) throw new Error("no row");
			return el;
		})) as HTMLElement;
		expect(row).toHaveTextContent("已固定旧版");
		expect(row).toHaveTextContent("有新版");
		fireEvent.click(within(row).getByText("历史版本 · 2"));
		const dialog = await screen.findByTestId("topic-versions");
		await within(dialog).findByText("注入中");
		expect(dialog).toHaveTextContent("固定之后这个主题又有了新版");
		fireEvent.click(within(dialog).getByText("取消固定"));
		await waitFor(() =>
			expect(within(dialog).queryByText("注入中")).toBeNull(),
		);
		await waitFor(() => expect(row).not.toHaveTextContent("已固定旧版"));
		fireEvent.click(
			within(dialog).getAllByText("固定为注入内容")[0] as HTMLElement,
		);
		await within(dialog).findByText("注入中");
	});

	it("「关于主人」里清除过的版本写「遗忘后已清除」、不能固定；失效一条事实后全部清空", async () => {
		mount(<OwnerTopicsCard />);
		const row = (await waitFor(() => {
			const el = document.querySelector('[data-topic="owner-profile"]');
			if (!el) throw new Error("no row");
			return el;
		})) as HTMLElement;
		fireEvent.click(within(row).getByText("历史版本 · 3"));
		const dialog = await screen.findByTestId("topic-versions");
		await waitFor(() =>
			expect(dialog.querySelectorAll("[data-topic-version]")).toHaveLength(3),
		);
		const purged = dialog.querySelector(
			'[data-topic-version="omv_op_1"]',
		) as HTMLElement;
		expect(purged).toHaveTextContent("遗忘后已清除");
		expect(within(purged).queryByText("固定为注入内容")).toBeNull();

		await fetch(
			new Request("http://mock/api/v1/owner-memory/facts/omf_01/state", {
				method: "PUT",
				body: JSON.stringify({ state: "invalidated" }),
			}),
		);
		const res = await fetch(
			new Request(
				"http://mock/api/v1/owner-memory/topics/owner-profile/versions",
			),
		);
		const list = (await res.json()) as { items: { content?: string }[] };
		expect(list.items.every((v) => v.content === undefined)).toBe(true);
	});
});
