/**
 * Agent 设置子页测试共用：内存里的 omp-home（`/api/v1/agent-config/files…` 的 GET / PUT / DELETE 与 `batch`）与渲染包装。
 * 各测试文件仍需自己 `vi.mock` CodeEditor（mock 按文件提升）。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render } from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter } from "react-router";
import { vi } from "vitest";
import type { Schemas } from "../../../api/client";
import { readConfigDoc } from "../../../lib/omp-config";

export const home = {
	files: {} as Record<string, string>,
	puts: [] as { path: string; body: string }[],
	/** 删除的文件（单文件 DELETE 与批量删除都记在这里） */
	deletes: [] as string[],
	batches: [] as Schemas["AgentConfigBatch"][],
};

export function resetHome(files: Record<string, string>): void {
	home.files = { ...files };
	home.puts = [];
	home.deletes = [];
	home.batches = [];
}

/** 生成式 UI 总开关（`/api/v1/settings/generative-ui`，扩展与工具页首）。`fail` 时写入返回 500。 */
export const generativeUi = {
	enabled: true,
	puts: [] as boolean[],
	fail: false,
};

export function resetGenerativeUi(): void {
	generativeUi.enabled = true;
	generativeUi.puts = [];
	generativeUi.fail = false;
}

/** agent 崩溃后自动续跑的全局开关（`/api/v1/settings/agent-auto-resume`，扩展与工具页首）。 */
export const autoResume = {
	enabled: true,
	puts: [] as boolean[],
};

export function resetAutoResume(): void {
	autoResume.enabled = true;
	autoResume.puts = [];
}

const PREFIX = "/api/v1/agent-config/files/";

function meta(path: string, body: string) {
	return {
		path,
		size: body.length,
		mode: 420,
		sha256: "0".repeat(64),
		updatedAt: 1,
	};
}

export const agentFetch = vi.fn(
	async (input: RequestInfo | URL, init?: RequestInit) => {
		// rawFetch 传相对路径与 init；Node 的 Request 只收绝对地址
		const req =
			input instanceof Request
				? input
				: new Request(new URL(String(input), "http://x"), init);
		const url = new URL(req.url, "http://x");
		if (url.pathname === "/api/v1/settings/generative-ui") {
			if (req.method === "PUT") {
				const { enabled } = (await req.json()) as { enabled: boolean };
				generativeUi.puts.push(enabled);
				if (generativeUi.fail)
					return Response.json(
						{ code: "internal", message: "boom" },
						{ status: 500 },
					);
				generativeUi.enabled = enabled;
			}
			return Response.json({ enabled: generativeUi.enabled });
		}
		if (url.pathname === "/api/v1/settings/agent-auto-resume") {
			if (req.method === "PUT") {
				const { enabled } = (await req.json()) as { enabled: boolean };
				autoResume.puts.push(enabled);
				autoResume.enabled = enabled;
			}
			return Response.json({ enabled: autoResume.enabled });
		}
		if (url.pathname === "/api/v1/agent-config/files")
			return Response.json({
				files: Object.entries(home.files).map(([p, c]) => meta(p, c)),
			});
		if (url.pathname === "/api/v1/agent-config/batch") {
			const batch = (await req.json()) as Schemas["AgentConfigBatch"];
			home.batches.push(batch);
			const taken = (batch.requireAbsent ?? []).find((a) =>
				Object.keys(home.files).some((p) => p === a || p.startsWith(`${a}/`)),
			);
			if (taken !== undefined)
				return Response.json(
					{ code: "exists", message: `目标已存在：${taken}` },
					{ status: 409 },
				);
			const removed: string[] = [];
			for (const d of batch.delete ?? [])
				for (const p of Object.keys(home.files))
					if (p === d || p.startsWith(`${d}/`)) {
						delete home.files[p];
						home.deletes.push(p);
						removed.push(p);
					}
			for (const f of batch.files ?? [])
				home.files[f.path] =
					f.encoding === "base64" ? atob(f.content) : f.content;
			return Response.json({
				files: (batch.files ?? []).map((f) =>
					meta(f.path, home.files[f.path] ?? ""),
				),
				deleted: removed.filter((p) => home.files[p] === undefined).sort(),
				extractedSecrets: [],
				warnings: [],
			});
		}
		if (!url.pathname.startsWith(PREFIX))
			return Response.json({ code: "not_found", message: "" }, { status: 404 });
		const path = decodeURIComponent(url.pathname.slice(PREFIX.length));
		if (req.method === "PUT") {
			const body = await req.text();
			home.puts.push({ path, body });
			home.files[path] = body;
			return Response.json({
				file: meta(path, body),
				extractedSecrets: [],
				warnings: [],
			});
		}
		if (req.method === "DELETE") {
			home.deletes.push(path);
			delete home.files[path];
			return new Response(null, { status: 204 });
		}
		const c = home.files[path];
		return c === undefined
			? Response.json({ code: "not_found", message: path }, { status: 404 })
			: new Response(c);
	},
);

export function renderPage(ui: ReactNode) {
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	return render(
		<QueryClientProvider client={client}>
			<MemoryRouter>{ui}</MemoryRouter>
		</QueryClientProvider>,
	);
}

/** 最后一次写入 config.yml 的 `disabledExtensions`。 */
export function lastDisabled(): unknown {
	const put = home.puts.filter((p) => p.path === "config.yml").at(-1);
	return put ? readConfigDoc(put.body).toJS()?.disabledExtensions : undefined;
}
