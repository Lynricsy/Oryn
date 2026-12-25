/** 读取的三种状态：占位、失败（中文原因 + 收起的原文 + 重试）、空白；失败时不说空，刷新失败时留着上次的内容。 */
import {
	QueryClient,
	QueryClientProvider,
	useInfiniteQuery,
	useQuery,
} from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { ApiError } from "../../api/client";
import i18n from "../../i18n";
import { retryQuery } from "../../lib/query-retry";
import { LoadError, QueryState } from "./QueryState";

const t = i18n.t.bind(i18n);

function List({ read }: { read: () => Promise<string[]> }) {
	const q = useQuery({ queryKey: ["list"], queryFn: read });
	return (
		<QueryState
			query={q}
			isEmpty={(d) => d.length === 0}
			empty={<p>还没有内容</p>}
		>
			{(d) => (
				<>
					<p>{d.join("、")}</p>
					<button type="button" onClick={() => void q.refetch()}>
						刷新
					</button>
				</>
			)}
		</QueryState>
	);
}

function mount(read: () => Promise<string[]>) {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	render(
		<QueryClientProvider client={qc}>
			<List read={read} />
		</QueryClientProvider>,
	);
}

function Pages({ read }: { read: (page: number) => Promise<string> }) {
	const q = useInfiniteQuery({
		queryKey: ["pages"],
		queryFn: ({ pageParam }) => read(pageParam),
		initialPageParam: 1,
		getNextPageParam: (_, all) => (all.length < 2 ? all.length + 1 : null),
	});
	return (
		<>
			<LoadError query={q} />
			<p>{q.data?.pages.join("、")}</p>
			<button type="button" onClick={() => void q.fetchNextPage()}>
				更多
			</button>
		</>
	);
}

const locked = () =>
	new ApiError(500, "internal", "database is locked (5) (SQLITE_BUSY)");

describe("QueryState", () => {
	it("先占位；失败给中文原因与重试，原文收起，不说空；重试成功后显示内容", async () => {
		let fail = true;
		mount(async () => {
			if (fail) throw locked();
			return ["甲", "乙"];
		});
		expect(screen.getByRole("status")).toHaveTextContent(
			t("loadState.loading"),
		);
		const alert = await screen.findByRole("alert");
		expect(alert).toHaveTextContent(t("errors.failure.server"));
		expect(screen.getByText(/SQLITE_BUSY/)).not.toBeVisible();
		expect(screen.queryByText("还没有内容")).toBeNull();
		expect(screen.queryByRole("status")).toBeNull();

		fail = false;
		fireEvent.click(screen.getByRole("button", { name: t("loadState.retry") }));
		expect(await screen.findByText("甲、乙")).toBeVisible();
		expect(screen.queryByRole("alert")).toBeNull();
	});

	it("读到空结果才显示空白", async () => {
		mount(async () => []);
		expect(await screen.findByText("还没有内容")).toBeVisible();
	});

	it("刷新失败时上次的内容还在，说明没能刷新", async () => {
		let fail = false;
		mount(async () => {
			if (fail) throw locked();
			return ["甲"];
		});
		await screen.findByText("甲");
		fail = true;
		fireEvent.click(screen.getByRole("button", { name: "刷新" }));
		await waitFor(() =>
			expect(screen.getByRole("alert")).toHaveTextContent(t("loadState.stale")),
		);
		expect(screen.getByText("甲")).toBeVisible();
	});
});

it("再往后一页没读到：重试读的是那一页，已有的内容不动", async () => {
	let fail = true;
	const pages: number[] = [];
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	render(
		<QueryClientProvider client={qc}>
			<Pages
				read={async (page) => {
					pages.push(page);
					if (page === 2 && fail) throw locked();
					return `第${page}页`;
				}}
			/>
		</QueryClientProvider>,
	);
	await screen.findByText("第1页");
	fireEvent.click(screen.getByRole("button", { name: "更多" }));
	await screen.findByText(t("loadState.more"));
	fail = false;
	fireEvent.click(screen.getByRole("button", { name: t("loadState.retry") }));
	expect(await screen.findByText("第1页、第2页")).toBeVisible();
	expect(pages).toEqual([1, 2, 2]);
});

describe("retryQuery", () => {
	it("断网、超时、限流、5xx 最多再试两次；确定的 4xx 立即显示", () => {
		for (const e of [
			new TypeError("Failed to fetch"),
			new ApiError(429, "rate_limited", ""),
			locked(),
		]) {
			expect(retryQuery(1, e)).toBe(true);
			expect(retryQuery(2, e)).toBe(false);
		}
		for (const status of [400, 403, 404])
			expect(retryQuery(0, new ApiError(status, "x", ""))).toBe(false);
	});
});
