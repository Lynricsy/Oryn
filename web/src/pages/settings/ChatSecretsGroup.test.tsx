/**
 * 对话密钥（`@s:`）列表：全局设置只列全局的、项目设置只列本项目的；行上有种类标签与长度，没有值；
 * 删除先确认，按作用域发 DELETE，删完列表刷新。走 mock 后端（`mock/chat-secrets.ts`），记录写请求。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { MockServer } from "../../mock/server";
import { answerConfirm } from "../../test/confirm";
import { ChatSecretsCard, ChatSecretsGroup } from "./ChatSecretsGroup";

let server: MockServer;
let writes: { method: string; path: string; query: string }[];

beforeEach(() => {
	server = new MockServer();
	writes = [];
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = input instanceof Request ? input : new Request(input, init);
			if (req.method !== "GET") {
				const url = new URL(req.url);
				writes.push({
					method: req.method,
					path: decodeURIComponent(url.pathname),
					query: url.search,
				});
			}
			return (
				(await server.handleFetch(req)) ?? new Response(null, { status: 404 })
			);
		},
	);
});

afterEach(() => {
	vi.unstubAllGlobals();
});

function mount(node: ReactNode) {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	render(
		<QueryClientProvider client={qc}>
			<MemoryRouter>{node}</MemoryRouter>
		</QueryClientProvider>,
	);
}

describe("设置 → 对话密钥", () => {
	it("全局：只列全局密钥（id、种类、长度），不列项目密钥，也不显示值", async () => {
		mount(<ChatSecretsGroup />);
		const row = (await screen.findByText("github-token")).closest(
			"li",
		) as HTMLElement;
		expect(row).toHaveTextContent("GitHub token");
		expect(row).toHaveTextContent("40 个字符");
		expect(row.textContent).not.toContain("ghp_");
		expect(screen.queryByText("staging-db")).toBeNull();
		expect(screen.getByText(/在输入框粘贴密钥时可以起名保存/)).toBeVisible();
	});

	it("全局：删除先确认，确认后发 DELETE（scope=global）并从列表消失", async () => {
		mount(<ChatSecretsGroup />);
		await screen.findByText("github-token");
		fireEvent.click(screen.getByRole("button", { name: "删除 github-token" }));
		const req = await answerConfirm(true);
		expect(req.title).toBe("删除对话密钥 github-token？");
		await waitFor(() =>
			expect(writes).toEqual([
				{
					method: "DELETE",
					path: "/api/v1/chat-secrets/github-token",
					query: "?scope=global",
				},
			]),
		);
		await waitFor(() => expect(screen.queryByText("github-token")).toBeNull());
		expect(screen.getByText("还没有保存的对话密钥。")).toBeVisible();
	});

	it("全局：取消确认不删除", async () => {
		mount(<ChatSecretsGroup />);
		await screen.findByText("github-token");
		fireEvent.click(screen.getByRole("button", { name: "删除 github-token" }));
		await answerConfirm(false);
		expect(writes).toEqual([]);
		expect(screen.getByText("github-token")).toBeVisible();
	});

	it("项目：只列本项目的密钥，删除带 scope=project 与 projectId", async () => {
		const projectId = server.projects[0]?.id ?? "";
		mount(<ChatSecretsCard projectId={projectId} />);
		const row = await screen.findByText("staging-db");
		expect(row.closest("li")).toHaveTextContent("24 个字符");
		expect(screen.queryByText("github-token")).toBeNull();
		fireEvent.click(screen.getByRole("button", { name: "删除 staging-db" }));
		await answerConfirm(true);
		await waitFor(() =>
			expect(writes).toEqual([
				{
					method: "DELETE",
					path: "/api/v1/chat-secrets/staging-db",
					query: `?scope=project&projectId=${projectId}`,
				},
			]),
		);
		await waitFor(() => expect(screen.queryByText("staging-db")).toBeNull());
	});
});
