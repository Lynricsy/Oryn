/**
 * 外部触发线程可用的凭据（M38，项目设置「环境」）：列出全局密钥、项目条目、Git 主机、MCP 服务器与记忆，默认全不勾；
 * 已勾选但条目已删除的仍列出；没改过时不能保存，保存时 PATCH 整体写入 `untrustedCredentials`。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Project } from "../../../api/client";
import i18n from "../../../i18n";
import {
	UntrustedCredentialsCard,
	untrustedOptions,
} from "./UntrustedCredentialsCard";

const T = (k: string) => i18n.t(k as "common.copy");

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

function renderCard() {
	patches = [];
	vi.stubGlobal(
		"fetch",
		vi.fn(async (input: Request) => {
			const url = new URL(input.url);
			if (input.method === "PATCH") {
				const body = (await input.json()) as Record<string, unknown>;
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

const save = () => screen.getByRole("button", { name: T("common.save") });
const box = (name: string) => screen.getByRole("checkbox", { name });

afterEach(() => {
	vi.unstubAllGlobals();
});

describe("UntrustedCredentialsCard", () => {
	it("默认只勾已保存的条目；勾选后 PATCH 整体写入", async () => {
		renderCard();
		await screen.findByRole("checkbox", { name: "NPM_TOKEN" });
		await screen.findByRole("checkbox", { name: "docs" });
		await screen.findByRole("checkbox", { name: "DB_URL" });
		expect(box("NPM_TOKEN")).not.toBeChecked();
		expect(box("git.example.com")).not.toBeChecked();
		expect(box(T("projectSettings.untrusted.memory"))).not.toBeChecked();
		expect(box("GONE")).toBeChecked();
		expect(save()).toBeDisabled();

		fireEvent.click(box("NPM_TOKEN"));
		fireEvent.click(box("GONE"));
		fireEvent.click(box(T("projectSettings.untrusted.memory")));
		fireEvent.click(save());
		await waitFor(() => expect(patches).toHaveLength(1));
		expect(patches[0]?.untrustedCredentials).toEqual([
			{ kind: "env", name: "NPM_TOKEN" },
			{ kind: "memory", name: "" },
		]);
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
