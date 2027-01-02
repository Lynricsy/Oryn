/**
 * 外部触发线程可用的凭据（M38，项目设置「环境」）：列出全局密钥、项目条目、Git 主机、MCP 服务器与记忆，默认全不勾；
 * 已勾选但条目已删除的仍列出；没改过时不能保存，保存时 PATCH 整体写入 `untrustedCredentials`；没存成时小窗不关、勾的都在。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Project } from "../../../api/client";
import {
	UntrustedCredentialsCard,
	untrustedOptions,
} from "./UntrustedCredentialsCard";

const PROJECT: Project = {
	id: "prj_1",
	name: "widgets",
	shallowClone: false,
	keepUnpushed: true,
	snapshots: true,
	warmOrbs: 0,
	untrustedCredentials: [{ kind: "proxy_secret", name: "GONE" }],
	createdAt: 1,
	updatedAt: 1,
};

let patches: Record<string, unknown>[];

function renderCard(fail = () => false) {
	patches = [];
	vi.stubGlobal(
		"fetch",
		vi.fn(async (input: Request) => {
			const url = new URL(input.url);
			if (input.method === "PATCH") {
				const body = (await input.json()) as Record<string, unknown>;
				if (fail())
					return Response.json(
						{ code: "internal", message: "x" },
						{ status: 500 },
					);
				patches.push(body);
				return Response.json({ ...PROJECT, ...body });
			}
			if (url.pathname === "/api/v1/secrets")
				return Response.json({
					secrets: [
						{ name: "NPM_TOKEN", mode: "env", hosts: [] },
						{ name: "git/Git.Example.com/token", mode: "proxy", hosts: [] },
					],
				});
			if (url.pathname.endsWith("/secrets"))
				return Response.json({
					secrets: [{ name: "DB_URL", mode: "env", secret: true }],
				});
			return Response.json({
				servers: [{ name: "docs", transport: "http", usable: true }],
			});
		}),
	);
	render(
		<QueryClientProvider
			client={
				new QueryClient({ defaultOptions: { queries: { retry: false } } })
			}
		>
			<UntrustedCredentialsCard project={PROJECT} />
		</QueryClientProvider>,
	);
}

const box = (name: string) => screen.getByRole("checkbox", { name });
const open = async () => {
	fireEvent.click(screen.getByRole("button", { name: "选择…" }));
	await screen.findByRole("checkbox", { name: "NPM_TOKEN" });
	await screen.findByRole("checkbox", { name: "docs" });
	await screen.findByRole("checkbox", { name: "DB_URL" });
};

afterEach(() => {
	vi.unstubAllGlobals();
});

describe("UntrustedCredentialsCard", () => {
	it("卡里列出已给的并提醒会泄露；小窗里默认只勾已给的，保存时 PATCH 整体写入，存成才关", async () => {
		renderCard();
		const given = screen.getByTestId("untrusted-given");
		expect(given).toHaveTextContent("GONE");
		expect(given).toHaveTextContent("可能泄露");
		expect(screen.queryByRole("dialog")).toBeNull();
		await open();
		expect(box("NPM_TOKEN")).not.toBeChecked();
		expect(box("git.example.com")).not.toBeChecked();
		expect(box("你的记忆")).not.toBeChecked();
		expect(box("GONE")).toBeChecked();
		expect(screen.getByRole("button", { name: "给 1 个" })).toBeDisabled();

		fireEvent.click(box("NPM_TOKEN"));
		fireEvent.click(box("GONE"));
		fireEvent.click(box("你的记忆"));
		fireEvent.click(screen.getByRole("button", { name: "给 2 个" }));
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		expect(patches.map((p) => p.untrustedCredentials)).toEqual([
			[
				{ kind: "env", name: "NPM_TOKEN" },
				{ kind: "memory", name: "" },
			],
		]);
	});

	it("没存成：小窗不关，写明原因，勾的都在；再点一次就存上", async () => {
		let broken = true;
		renderCard(() => broken);
		await open();
		fireEvent.click(box("NPM_TOKEN"));
		fireEvent.click(screen.getByRole("button", { name: "给 2 个" }));
		expect(await screen.findByRole("alert")).toBeInTheDocument();
		expect(box("NPM_TOKEN")).toBeChecked();
		broken = false;
		fireEvent.click(screen.getByRole("button", { name: "给 2 个" }));
		await waitFor(() => expect(patches).toHaveLength(1));
	});

	it("全取消：按钮写「都不给」", async () => {
		renderCard();
		await open();
		fireEvent.click(box("GONE"));
		fireEvent.click(screen.getByRole("button", { name: "都不给" }));
		await waitFor(() =>
			expect(patches).toEqual([{ untrustedCredentials: [] }]),
		);
	});
});

describe("untrustedOptions", () => {
	it("按种类分组、Git 令牌按主机去重，并入已勾选的条目", () => {
		expect(
			untrustedOptions(
				[
					{ name: "B", mode: "env" },
					{ name: "PX", mode: "proxy" },
					{ name: "git/github.com/token", mode: "proxy" },
				],
				[
					{ name: "git/GitHub.com/token", mode: "proxy" },
					{ name: "A", mode: "env" },
				],
				[],
				[{ kind: "mcp", name: "old" }],
			),
		).toEqual([
			{ kind: "env", name: "B" },
			{ kind: "project_env", name: "A" },
			{ kind: "git_host", name: "github.com" },
			{ kind: "proxy_secret", name: "PX" },
			{ kind: "mcp", name: "old" },
			{ kind: "memory", name: "" },
		]);
	});
});
