/**
 * 项目设置 → 定时任务：读取失败时不说「还没有定时任务」，重试后才按读到的结果显示。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it, vi } from "vitest";
import { projects } from "../../mock/fixtures";
import { ProjectSchedules } from "./ProjectSchedules";

afterEach(() => {
	vi.unstubAllGlobals();
});

it("读取失败不显示空态，重试后显示", async () => {
	const empty = "这个项目还没有定时任务。";
	let down = true;
	vi.stubGlobal("fetch", async () =>
		down
			? Response.json({ code: "internal", message: "boom" }, { status: 500 })
			: Response.json({ schedules: [] }),
	);
	const project = projects[0];
	if (!project) throw new Error("缺少项目样例");
	render(
		<QueryClientProvider
			client={
				new QueryClient({ defaultOptions: { queries: { retry: false } } })
			}
		>
			<MemoryRouter>
				<ProjectSchedules project={project} />
			</MemoryRouter>
		</QueryClientProvider>,
	);
	expect(await screen.findByRole("alert")).toHaveTextContent(
		"没能读取这部分内容",
	);
	expect(screen.queryByText(empty)).toBeNull();
	down = false;
	fireEvent.click(screen.getByRole("button", { name: "重试" }));
	expect(await screen.findByText(empty)).toBeInTheDocument();
	expect(screen.queryByRole("alert")).toBeNull();
});
