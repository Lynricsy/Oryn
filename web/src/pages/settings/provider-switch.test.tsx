/** 供应商登录页切换供应商只改查询参数：Antigravity 有没保存的规则时先确认。走 mock 后端。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it, vi } from "vitest";
import { ConfirmHost } from "../../components/ui/ConfirmHost";
import { MockServer } from "../../mock/server";
import ProviderLoginsSettings from "./ProviderLoginsSettings";

afterEach(() => vi.unstubAllGlobals());

it("没保存的改写规则：换供应商先问，取消后还在，确认才换；没改过直接换", async () => {
	const server = new MockServer();
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) =>
			(await server.handleFetch(new Request(input, init))) ??
			new Response(null, { status: 404 }),
	);
	render(
		<QueryClientProvider client={new QueryClient()}>
			<MemoryRouter initialEntries={["/s?provider=antigravity"]}>
				<ProviderLoginsSettings />
				<ConfirmHost />
			</MemoryRouter>
		</QueryClientProvider>,
	);
	const rules = await screen.findByTestId("antigravity-rules");
	const link = (name: string) => screen.getByRole("link", { name });
	const other = screen
		.getAllByRole("link")
		.find(
			(a) =>
				a.getAttribute("href")?.includes("?provider=") &&
				!a.ariaCurrent &&
				a.getAttribute("aria-current") !== "page",
		) as HTMLElement;
	fireEvent.click(screen.getByRole("button", { name: "添加规则" }));
	const count = rules.querySelectorAll("input").length;
	fireEvent.click(other);
	await act(async () => fireEvent.click(screen.getByTestId("confirm-cancel")));
	expect(
		screen.getByTestId("antigravity-rules").querySelectorAll("input"),
	).toHaveLength(count);
	fireEvent.click(other);
	await act(async () => fireEvent.click(screen.getByTestId("confirm-ok")));
	expect(screen.queryByTestId("antigravity-rules")).toBeNull();
	fireEvent.click(link("Antigravity"));
	await screen.findByTestId("antigravity-rules");
	fireEvent.click(other);
	expect(screen.queryByTestId("confirm-ok")).toBeNull();
	expect(screen.queryByTestId("antigravity-rules")).toBeNull();
});
