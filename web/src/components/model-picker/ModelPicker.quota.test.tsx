/** 选模型时看得到额度：快用完的写在行尾，右侧详情写高亮的那个模型。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { MockServer } from "../../mock/server";
import type { SessionState } from "../../omp/types";
import { getThreadStore, resetThreadStores } from "../../state/stores";
import { QuotaReadout } from "../composer/QuotaReadout";
import { ModelPicker } from "./ModelPicker";

const HOUR = 3_600_000;
let client: QueryClient;
let server: MockServer;

beforeEach(() => {
	server = new MockServer();
	client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	vi.stubGlobal(
		"fetch",
		async (req: Request) =>
			(await server.handleFetch(req)) ?? new Response(null, { status: 404 }),
	);
	const q = server.relayQuotas.providers.find((p) => p.provider === "relay");
	if (!q) throw new Error("mock 里没有 relay");
	const windows = (used: number, model?: string) => [
		{
			windowMs: 168 * HOUR,
			usedFraction: 0.2,
			resetsAt: Date.now() + 20 * HOUR,
		},
		{
			windowMs: 168 * HOUR,
			usedFraction: used,
			resetsAt: Date.now() + 20 * HOUR,
			model,
		},
	];
	q.reading.accounts = [
		{
			key: "claude:a",
			name: "a@example.com",
			vendor: "claude",
			seenAt: Date.now(),
			windows: windows(1, "Opus"),
		},
	];
});

afterEach(() => {
	client.clear();
	resetThreadStores();
	vi.unstubAllGlobals();
});

const row = (id: string) =>
	document.querySelector(`[data-model="relay/${id}"]`) as HTMLElement;

it("密钥不能用了：行尾不写，免得一排都是；详情里写原因", async () => {
	const q = server.relayQuotas.providers.find((p) => p.provider === "relay");
	if (!q) throw new Error("mock 里没有 relay");
	q.reading = {
		source: "sub2api",
		issues: [],
		error: { code: "full_access" },
		accounts: [
			{
				key: "claude:a",
				name: "a",
				vendor: "claude",
				noReading: true,
				windows: [],
			},
		],
	};
	render(
		<QueryClientProvider client={client}>
			<MemoryRouter>
				<ModelPicker onPick={() => undefined} />
			</MemoryRouter>
		</QueryClientProvider>,
	);
	await waitFor(() => expect(row("claude-sonnet-5")).not.toBeNull());
	fireEvent.mouseMove(row("claude-sonnet-5"));
	const side = await screen.findByTestId("picker-quota");
	expect(side).toHaveTextContent("读不到");
	expect(side).toHaveTextContent("密钥权限太大");
	expect(side).not.toHaveTextContent("%");
	expect(
		row("claude-sonnet-5").querySelector("[data-testid=row-quota]"),
	).toBeNull();
});

it("用完的只写在它管的模型行上；其余的高亮时在详情里看，对不上的不写", async () => {
	render(
		<QueryClientProvider client={client}>
			<MemoryRouter>
				<ModelPicker onPick={() => undefined} />
			</MemoryRouter>
		</QueryClientProvider>,
	);
	await waitFor(() =>
		expect(row("claude-opus-5-5")).toHaveTextContent(/Opus.*100%/),
	);
	expect(row("claude-opus-5-5")).toHaveAccessibleName(/用完了/);
	expect(row("claude-sonnet-5")).not.toHaveTextContent("%");
	fireEvent.mouseMove(row("claude-sonnet-5"));
	expect(await screen.findByTestId("picker-quota")).toHaveTextContent(
		"额度已用 20%",
	);
	fireEvent.mouseMove(row("house-long"));
	await waitFor(() => expect(screen.queryByTestId("picker-quota")).toBeNull());
});

it("底部那行和选模型写同一个窗口：两个差不多时都不换", async () => {
	const T = "T-same-window";
	getThreadStore(T)
		.getState()
		.patchLocal({
			state: {
				model: { provider: "relay", id: "claude-sonnet-5", name: "Sonnet" },
			} as unknown as SessionState,
		});
	const account = server.relayQuotas.providers.find(
		(p) => p.provider === "relay",
	)?.reading.accounts[0];
	if (!account) throw new Error("mock 里没有账号");
	const windows = (five: number, week: number) => [
		{ windowMs: 5 * HOUR, usedFraction: five, resetsAt: Date.now() + HOUR },
		{
			windowMs: 168 * HOUR,
			usedFraction: week,
			resetsAt: Date.now() + 2 * HOUR,
		},
	];
	account.windows = windows(0.4, 0.3);
	render(
		<QueryClientProvider client={client}>
			<MemoryRouter>
				<QuotaReadout threadId={T} />
				<ModelPicker threadId={T} onPick={() => undefined} />
			</MemoryRouter>
		</QueryClientProvider>,
	);
	const bottom = await screen.findByTestId("quota-readout");
	await waitFor(() => expect(row("claude-sonnet-5")).toBeInTheDocument());
	fireEvent.mouseMove(row("claude-sonnet-5"));
	const side = await screen.findByTestId("picker-quota");
	expect(bottom).toHaveTextContent("5小时40%");
	expect(side).toHaveTextContent("5小时40%");
	// 7 天多用了一点，还没多到要换
	account.windows = windows(0.4, 0.45);
	await client.invalidateQueries({ queryKey: ["relay-quotas"] });
	await waitFor(() => expect(bottom).toHaveTextContent("5小时40%"));
	expect(screen.getByTestId("picker-quota")).toHaveTextContent("5小时40%");
	// 多出一截：一起换
	account.windows = windows(0.4, 0.6);
	await client.invalidateQueries({ queryKey: ["relay-quotas"] });
	await waitFor(() => expect(bottom).toHaveTextContent("7天60%"));
	expect(screen.getByTestId("picker-quota")).toHaveTextContent("7天60%");
});
