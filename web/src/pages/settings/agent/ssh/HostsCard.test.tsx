/**
 * SSH 主机分组：多台主机的「测试」并发时各自结束——先测 A、未返回时测 B，
 * 无论哪台先返回，两行都解除忙状态并各自展开测试结果。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "../../../../i18n";
import { MockSsh } from "../../../../mock/ssh";
import { HostsCard } from "./HostsCard";

const A = "ssh_mock_bastion";
const B = "ssh_mock_prodweb";

/** 挂起中的测试请求：主机 id → 放行 */
let held: Map<string, () => void>;

beforeEach(() => {
	i18n.changeLanguage("zh-CN");
	held = new Map();
	const ssh = new MockSsh({
		changed: () => {},
		threads: new Map(),
		orbs: new Map(),
	});
	vi.stubGlobal(
		"fetch",
		vi.fn(async (input: Request) => {
			const u = new URL(input.url);
			const p = u.pathname.slice("/api/v1/".length);
			const m = input.method.toUpperCase();
			const testId = /^ssh\/hosts\/([^/]+)\/test$/.exec(p)?.[1];
			if (testId && m === "POST")
				await new Promise<void>((resolve) => held.set(testId, resolve));
			return (
				(await ssh.handle(input, p, m, u)) ??
				new Response(null, { status: 404 })
			);
		}),
	);
	render(
		<QueryClientProvider
			client={
				new QueryClient({ defaultOptions: { queries: { retry: false } } })
			}
		>
			<MemoryRouter>
				<HostsCard title="全局主机" />
			</MemoryRouter>
		</QueryClientProvider>,
	);
});

afterEach(() => vi.unstubAllGlobals());

/** 主机名所在的整行（li） */
async function rowOf(name: string): Promise<HTMLElement> {
	return (await screen.findByText(name)).closest("li") as HTMLElement;
}

const testButton = (row: HTMLElement) =>
	within(row).getByRole("button", { name: "测试" });

describe("HostsCard：并发测试", () => {
	for (const order of [
		[A, B],
		[B, A],
	]) {
		it(`先测 A 再测 B，${order[0] === A ? "A" : "B"} 先返回：两行都解除忙状态并显示结果`, async () => {
			const rowA = await rowOf("bastion");
			const rowB = await rowOf("prod-web");
			fireEvent.click(testButton(rowA));
			await waitFor(() => expect(held.has(A)).toBe(true));
			fireEvent.click(testButton(rowB));
			await waitFor(() => expect(held.has(B)).toBe(true));
			expect(testButton(rowA)).toHaveAttribute("aria-busy", "true");
			expect(testButton(rowB)).toHaveAttribute("aria-busy", "true");
			for (const id of order) await act(async () => held.get(id)?.());
			await waitFor(() => {
				expect(testButton(rowA)).not.toHaveAttribute("aria-busy");
				expect(testButton(rowB)).not.toHaveAttribute("aria-busy");
			});
			expect(within(rowA).getByTestId("ssh-test-result")).toBeInTheDocument();
			expect(within(rowB).getByTestId("ssh-test-result")).toBeInTheDocument();
		});
	}
});
