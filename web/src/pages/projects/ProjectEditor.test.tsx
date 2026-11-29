/**
 * 项目表单「环境」分组：换默认 provider 时，草稿里新 provider 没有的旧规格要一并清掉（回到继承），
 * 否则 PATCH 会把「B + 只有 A 才有的规格」存下来，项目内不指定规格的新建 orb 全部报 invalid orb type。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { projects, providers } from "../../mock/fixtures";
import { MockServer } from "../../mock/server";
import { formOf, ProjectEditor } from "./ProjectEditor";

const PRJ = {
	...projects[0],
	defaultProvider: "A",
	defaultOrbType: "shared",
} as Parameters<typeof formOf>[0];
const base = providers[0];
const orbType = (name: string) => ({ name, cpus: 1, memoryMB: 1024 });
// A 有 a-only 与 shared，B 有 b-only 与 shared，C 只有 c-only
const PROVIDERS = {
	providers: [
		{
			...base,
			id: "prov_A",
			name: "A",
			orbTypes: [orbType("a-only"), orbType("shared")],
			defaultType: "a-only",
		},
		{
			...base,
			id: "prov_B",
			name: "B",
			orbTypes: [orbType("b-only"), orbType("shared")],
			defaultType: "b-only",
		},
		{
			...base,
			id: "prov_C",
			name: "C",
			orbTypes: [orbType("c-only")],
			defaultType: "c-only",
		},
	],
};

let patch: Record<string, unknown> | undefined;

beforeEach(() => {
	patch = undefined;
	const server = new MockServer();
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req =
				input instanceof Request
					? input
					: new Request(new URL(String(input), location.origin), init);
			const u = new URL(req.url);
			if (req.method === "GET" && u.pathname === "/api/v1/providers")
				return Response.json(PROVIDERS);
			if (
				req.method === "PATCH" &&
				u.pathname === `/api/v1/projects/${PRJ.id}`
			) {
				patch = await req.clone().json();
				return Response.json({ ...PRJ, ...patch });
			}
			return (
				(await server.handleFetch(req)) ?? new Response(null, { status: 404 })
			);
		},
	);
});

afterEach(() => vi.unstubAllGlobals());

/** 打开「环境」分组，依次把默认 provider 换成 `picks`，保存后返回 PATCH 里的默认 provider 与规格。 */
async function switchAndSave(...picks: string[]) {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	render(
		<QueryClientProvider client={qc}>
			<MemoryRouter>
				<ProjectEditor
					section="environment"
					initial={formOf(PRJ)}
					id={PRJ.id}
					onSaved={() => undefined}
					onCancel={() => undefined}
				/>
			</MemoryRouter>
		</QueryClientProvider>,
	);
	const prov = await screen.findByRole("combobox", { name: /默认 provider/ });
	// 等 provider 列表到达：规格下拉显示出当前规格
	await waitFor(() =>
		expect(
			screen.getByRole("combobox", { name: /默认 orb 类型/ }),
		).toHaveTextContent("shared"),
	);
	for (const name of picks) {
		fireEvent.click(prov);
		fireEvent.click(await screen.findByRole("option", { name }));
	}
	fireEvent.click(screen.getByRole("button", { name: "保存" }));
	await waitFor(() => expect(patch).toBeDefined());
	return {
		defaultProvider: patch?.defaultProvider,
		defaultOrbType: patch?.defaultOrbType,
	};
}

it("换到没有当前规格的 provider：规格清为继承", async () => {
	expect(await switchAndSave("C")).toEqual({
		defaultProvider: "C",
		defaultOrbType: "",
	});
});

it("换到同样有当前规格的 provider：规格保留", async () => {
	expect(await switchAndSave("B")).toEqual({
		defaultProvider: "B",
		defaultOrbType: "shared",
	});
});

it("先换走再换回：已清掉的规格不会复活", async () => {
	expect(await switchAndSave("C", "A")).toEqual({
		defaultProvider: "A",
		defaultOrbType: "",
	});
});
