import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ConfirmHost } from "../../components/ui/ConfirmHost";
import { hasRegisteredUnsaved } from "../../lib/leave-page";
import { MockServer } from "../../mock/server";
import { SettingsPage } from "../SettingsPage";

let server: MockServer;
let sent: { method: string; path: string; body: unknown }[];

beforeEach(() => {
	server = new MockServer();
	server.onePassword.installDelayMs = 50;
	sent = [];
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = input instanceof Request ? input : new Request(input, init);
			const path = new URL(req.url).pathname;
			if (
				req.method !== "GET" &&
				path.startsWith("/api/v1/passwords/onepassword")
			)
				sent.push({
					method: req.method,
					path,
					body: req.body ? await req.clone().json() : null,
				});
			return (
				(await server.handleFetch(req)) ?? new Response(null, { status: 404 })
			);
		},
	);
});

afterEach(() => {
	vi.unstubAllGlobals();
});

function mount() {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={["/settings/web-logins"]}>
				<SettingsPage section="web-logins" />
				<ConfirmHost />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

const withCli = () => {
	server.onePassword.status.cli = {
		path: "/var/lib/oryn/onepassword/op",
		version: "2.43.0",
		managed: true,
		installable: true,
		pinnedVersion: "2.43.0",
	};
};

function fillForm(password: string) {
	const form = within(screen.getByRole("region", { name: "1Password 账号" }));
	expect(form.getByLabelText("登录地址")).toHaveValue("my.1password.com");
	fireEvent.change(form.getByLabelText("邮箱"), {
		target: { value: " me@example.com " },
	});
	fireEvent.change(form.getByLabelText("Secret Key"), {
		target: { value: "A3-ABCDEF" },
	});
	fireEvent.change(form.getByLabelText("主密码"), {
		target: { value: password },
	});
	fireEvent.click(form.getByRole("button", { name: "连接" }));
	return form;
}

describe("设置 → 网站登录 → 1Password", () => {
	it("没有 op 时不能连接；安装期间按钮不可用并提示进行中，装好后显示版本且不再提供安装", async () => {
		mount();
		expect(await screen.findByRole("button", { name: "连接" })).toBeDisabled();
		const cli = within(screen.getByRole("region", { name: "1Password" }));
		const install = cli.getByRole("button", { name: "安装 2.43.0" });
		fireEvent.click(install);
		await waitFor(() => expect(install).toHaveAttribute("aria-busy", "true"));
		expect(cli.getByText(/几十秒/)).toBeVisible();
		expect(await cli.findByText("/var/lib/oryn/onepassword/op")).toBeVisible();
		expect(cli.getByText("由 Oryn 安装")).toBeVisible();
		expect(cli.queryByRole("button", { name: /安装|更新/ })).toBeNull();
		expect(cli.getByRole("button", { name: "连接" })).toBeEnabled();
		expect(sent).toEqual([
			{
				method: "POST",
				path: "/api/v1/passwords/onepassword/install",
				body: null,
			},
		]);
	});

	it("PATH 里的旧版 op 可以改用 Oryn 安装的版本", async () => {
		server.onePassword.status.cli = {
			path: "/usr/bin/op",
			version: "2.30.0",
			managed: false,
			installable: true,
			pinnedVersion: "2.43.0",
		};
		mount();
		expect(
			await screen.findByRole("button", { name: "安装 2.43.0" }),
		).toBeEnabled();
		expect(screen.getByText("来自 PATH")).toBeVisible();
	});

	it("op 不可安装又找不到时提示在控制面自行安装", async () => {
		server.onePassword.status.cli = { managed: false, installable: false };
		mount();
		expect(await screen.findByText(/自行安装/)).toBeVisible();
		expect(screen.queryByRole("button", { name: /安装|更新/ })).toBeNull();
	});

	it("连接成功后收起表单，显示账号、可用状态与登录项数", async () => {
		withCli();
		mount();
		fireEvent.click(await screen.findByRole("button", { name: "连接" }));
		fillForm("correct horse");
		expect(await screen.findByText("me@example.com")).toBeVisible();
		expect(sent).toEqual([
			{
				method: "PUT",
				path: "/api/v1/passwords/onepassword",
				body: {
					address: "my.1password.com",
					email: "me@example.com",
					secretKey: "A3-ABCDEF",
					password: "correct horse",
				},
			},
		]);
		expect(screen.getByText("可用")).toBeVisible();
		expect(screen.getByText("42 项")).toBeVisible();
		expect(screen.getByText("已连接")).toBeVisible();
		expect(screen.queryByLabelText("主密码")).toBeNull();
	});

	it("填到一半算没保存，取消后收起表单、不再算", async () => {
		withCli();
		mount();
		fireEvent.click(await screen.findByRole("button", { name: "连接" }));
		expect(hasRegisteredUnsaved()).toBe(false);
		fireEvent.change(screen.getByLabelText("邮箱"), {
			target: { value: "me@example.com" },
		});
		expect(hasRegisteredUnsaved()).toBe(true);
		fireEvent.click(screen.getByRole("button", { name: "取消" }));
		expect(hasRegisteredUnsaved()).toBe(false);
		expect(screen.queryByLabelText("邮箱")).toBeNull();
	});

	it("登录失败：填过的都还在，指出不像样的 Secret Key；改好后只剩说不清是哪一项，换对密码就连上", async () => {
		withCli();
		mount();
		fireEvent.click(await screen.findByRole("button", { name: "连接" }));
		const form = fillForm("wrong");
		expect(await form.findByText("登录 1Password 失败")).toBeVisible();
		expect(form.getByText(/Couldn't sign in/)).toBeVisible();
		const key = form.getByLabelText("Secret Key");
		expect(form.getByLabelText("邮箱")).toHaveValue("me@example.com");
		expect(form.getByLabelText("主密码")).toHaveValue("wrong");
		expect(key).toHaveValue("A3-ABCDEF");
		expect(key).toHaveAttribute("aria-invalid", "true");
		expect(server.onePassword.status.account).toBeUndefined();

		fireEvent.change(key, {
			target: { value: "A3-ABCDEF-GHJKLM-NPQRS-TVWXY-Z2345-6789A" },
		});
		expect(key).not.toHaveAttribute("aria-invalid");
		fireEvent.click(form.getByRole("button", { name: "连接" }));
		expect(await form.findByText(/没有说是哪一项填错/)).toBeVisible();
		expect(key).not.toHaveAttribute("aria-invalid");
		fireEvent.change(form.getByLabelText("主密码"), {
			target: { value: "correct horse" },
		});
		fireEvent.click(form.getByRole("button", { name: "连接" }));
		expect(await screen.findByText("me@example.com")).toBeVisible();
	});

	it("已连接时确认后才断开，断开后回到未连接的一行", async () => {
		withCli();
		server.onePassword.status.account = {
			address: "my.1password.com",
			email: "me@example.com",
			signedIn: false,
			error: "session expired",
		};
		mount();
		expect(await screen.findByText("不可用")).toBeVisible();
		expect(screen.getByText("session expired")).toBeVisible();
		expect(screen.getByText("未知")).toBeVisible();
		fireEvent.click(screen.getByRole("button", { name: "断开" }));
		const confirm = within(await screen.findByRole("dialog"));
		expect(sent).toEqual([]);
		fireEvent.click(confirm.getByRole("button", { name: "断开" }));
		expect(await screen.findByText("未连接")).toBeVisible();
		expect(screen.getByRole("button", { name: "连接" })).toBeEnabled();
		expect(sent).toEqual([
			{ method: "DELETE", path: "/api/v1/passwords/onepassword", body: null },
		]);
	});

	it("更换账号展开同一表单，从当前地址与邮箱起填，可取消", async () => {
		withCli();
		server.onePassword.status.account = {
			address: "team.1password.com",
			email: "me@example.com",
			signedIn: true,
			loginCount: 3,
		};
		mount();
		fireEvent.click(await screen.findByRole("button", { name: "更换账号" }));
		expect(screen.getByLabelText("登录地址")).toHaveValue("team.1password.com");
		expect(screen.getByLabelText("邮箱")).toHaveValue("me@example.com");
		expect(screen.getByLabelText("主密码")).toHaveValue("");
		fireEvent.click(screen.getByRole("button", { name: "取消" }));
		expect(screen.getByText("3 项")).toBeVisible();
	});
});
