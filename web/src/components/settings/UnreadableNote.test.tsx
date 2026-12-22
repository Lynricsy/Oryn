/**
 * 密文解不开的条目在四处列表（全局密钥、对话密钥、项目条目、SSH 主机）各自的行上提示重填或删除；能读的行没有提示。
 * 走 mock 后端，在列表响应里给指定条目加上标记。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, within } from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it, vi } from "vitest";
import type { Project } from "../../api/client";
import { projects } from "../../mock/fixtures";
import { MockServer } from "../../mock/server";
import { SecretsTab } from "../../pages/projects/settings/SecretsTab";
import { HostsCard } from "../../pages/settings/agent/ssh/HostsCard";
import { ChatSecretsGroup } from "../../pages/settings/ChatSecretsGroup";
import SecretsSettings from "../../pages/settings/SecretsSettings";

const PROJECT = projects[0] as Project;
const NOTE = "无法读取：请重新填写或删除";

afterEach(() => vi.unstubAllGlobals());

type Item = Record<string, unknown>;

/** 列表响应里的第一条加上标记；返回取到的条目。 */
function stub(path: string, list: string, flag: string): { items: Item[] } {
	const server = new MockServer();
	const got: { items: Item[] } = { items: [] };
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = input instanceof Request ? input : new Request(input, init);
			const res =
				(await server.handleFetch(req)) ?? new Response(null, { status: 404 });
			if (new URL(req.url).pathname !== path) return res;
			const body = (await res.json()) as Record<string, Item[]>;
			got.items = body[list] ?? [];
			const first = got.items[0];
			if (!first) return Response.json(body);
			// 对话密钥的 mock 只有一条全局的：补一条能读的作对照
			if (got.items.length === 1) got.items.push({ ...first, id: "readable" });
			got.items[0] = { ...first, [flag]: true };
			return Response.json(body);
		},
	);
	return got;
}

it.each<[string, string, string, string, string, () => ReactNode]>([
	[
		"全局密钥",
		"/api/v1/secrets",
		"secrets",
		"unreadable",
		"name",
		() => <SecretsSettings />,
	],
	[
		"对话密钥",
		"/api/v1/chat-secrets",
		"secrets",
		"unreadable",
		"id",
		() => <ChatSecretsGroup />,
	],
	[
		"项目条目",
		`/api/v1/projects/${PROJECT.id}/secrets`,
		"secrets",
		"unreadable",
		"name",
		() => <SecretsTab project={PROJECT} />,
	],
	[
		"SSH 主机",
		"/api/v1/ssh/hosts",
		"hosts",
		"passwordUnreadable",
		"name",
		() => <HostsCard title="全局主机" />,
	],
])("%s：只在解不开的那一行提示", async (_, path, list, flag, key, view) => {
	const got = stub(path, list, flag);
	render(
		<QueryClientProvider
			client={
				new QueryClient({ defaultOptions: { queries: { retry: false } } })
			}
		>
			<MemoryRouter>{view()}</MemoryRouter>
		</QueryClientProvider>,
	);
	const note = await screen.findByText(NOTE);
	expect(got.items.length).toBeGreaterThan(1);
	expect(screen.getAllByText(NOTE)).toHaveLength(1);
	const row = note.closest("li") as HTMLElement;
	expect(within(row).getByText(String(got.items[0]?.[key]))).toBeVisible();
});
