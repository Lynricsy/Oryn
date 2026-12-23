/** 按 id 找项目：重取失败时接着用已有的，不把正在编辑的页面换成错误；项目真的没了才算没有。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { projects } from "../../mock/fixtures";
import { useProject } from "./useProject";

afterEach(() => {
	vi.unstubAllGlobals();
});

it("不在列表里的（已归档）项目：列表或它自己重取失败时还在，404 才消失", async () => {
	const archived = { ...projects[0], id: "prj_archived", archivedAt: 1 };
	let list = 200;
	let one = 200;
	const fail = (status: number) =>
		Response.json(
			{ code: status === 404 ? "not_found" : "bad_gateway", message: "失败" },
			{ status },
		);
	vi.stubGlobal("fetch", async (req: Request) => {
		if (new URL(req.url).pathname.endsWith("/prj_archived"))
			return one === 200 ? Response.json(archived) : fail(one);
		return list === 200 ? Response.json({ projects: [] }) : fail(list);
	});
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	const { result } = renderHook(() => useProject("prj_archived"), {
		wrapper: ({ children }: { children: ReactNode }) => (
			<QueryClientProvider client={qc}>{children}</QueryClientProvider>
		),
	});
	await waitFor(() => expect(result.current.status).toBe("ok"));

	one = 502;
	await act(() => qc.invalidateQueries());
	expect(result.current.status).toBe("ok");
	list = 502;
	await act(() => qc.invalidateQueries());
	expect(result.current.status).toBe("ok");

	list = 200;
	one = 404;
	await act(() => qc.invalidateQueries());
	await act(() => qc.invalidateQueries());
	await waitFor(() =>
		expect(result.current).toEqual({ status: "missing", error: null }),
	);
});
