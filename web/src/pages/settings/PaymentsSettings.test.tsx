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
import { ConfirmHost } from "../../components/ui/ConfirmHost";
import { MockServer } from "../../mock/server";
import { dismissToast, toastsStore } from "../../state/toasts";
import { SettingsPage } from "../SettingsPage";

let server: MockServer;
let sent: { method: string; path: string; body: unknown }[];

beforeEach(() => {
	server = new MockServer();
	sent = [];
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = input instanceof Request ? input : new Request(input, init);
			const path = new URL(req.url).pathname;
			if (req.method !== "GET" && path.startsWith("/api/v1/payments/"))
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
	for (const { id } of toastsStore.getState().toasts) dismissToast(id);
	vi.useRealTimers();
	vi.unstubAllGlobals();
});

function mount() {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={["/settings/payments"]}>
				<SettingsPage section="payments" />
				<ConfirmHost />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

describe("设置 → 支付", () => {
	it("没装 CLI 时不能启用，轮询到安装完成后显示版本并可单独启用支付宝", async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true });
		mount();
		const alipay = await screen.findByRole("switch", {
			name: "启用支付宝 AI 付",
		});
		const link = screen.getByRole("switch", { name: "启用 Link 钱包" });
		expect(alipay).toBeDisabled();
		expect(link).toBeDisabled();
		const group = within(screen.getByRole("region", { name: "支付宝 AI 付" }));
		const install = group.getByRole("button", { name: "安装" });
		fireEvent.click(install);
		await waitFor(() => expect(install).toHaveAttribute("aria-busy", "true"));
		expect(sent).toEqual([
			{ method: "POST", path: "/api/v1/payments/alipay/install", body: null },
		]);
		await act(() => vi.advanceTimersByTimeAsync(3500));
		expect(await group.findByText("1.0.34")).toBeVisible();
		expect(link).toBeDisabled();
		fireEvent.click(alipay);
		expect(await group.findByText("已交给 Bots")).toBeVisible();
		expect(alipay).toBeChecked();
		expect(sent[1]?.body).toEqual({ alipayEnabled: true });
	});

	it("支付宝未启用时也能开通，显示原文链接、二维码，并能用授权码绑定", async () => {
		server.payments.status.alipay.binary.path = "/bin/alipay-bot";
		mount();
		fireEvent.click(await screen.findByRole("button", { name: "开通" }));
		const qr = await screen.findByRole("img", { name: "支付宝二维码" });
		expect(qr.getAttribute("src")).toMatch(/^data:image\/png;base64,iVBOR/);
		expect(screen.getByRole("link", { name: "开通 AI 付" })).toHaveAttribute(
			"target",
			"_blank",
		);
		fireEvent.click(screen.getByRole("button", { name: "输入授权码" }));
		const dialog = within(screen.getByRole("dialog"));
		fireEvent.change(dialog.getByRole("textbox", { name: "授权码" }), {
			target: { value: " 012345 " },
		});
		fireEvent.click(dialog.getByRole("button", { name: "提交" }));
		expect(await screen.findByText(/已绑定支付宝 AI 钱包/)).toBeVisible();
		expect(screen.queryByRole("dialog")).toBeNull();
		expect(sent.map((s) => s.body)).toEqual([
			{ action: "open" },
			{ action: "bind", code: "012345" },
		]);
	});

	it("在 orynd.yaml 指定 CLI 时展示配置来源且不提供安装或更新", async () => {
		server.payments.status.alipay.binary = {
			managed: false,
			path: "/bin/alipay-bot",
		};
		server.payments.status.link.binary = {
			managed: false,
			path: "/bin/link-cli",
		};
		mount();
		expect(
			await screen.findByText(/orynd.yaml.*alipay.bot_path/),
		).toBeVisible();
		expect(screen.getByText(/orynd.yaml.*link.cli_path/)).toBeVisible();
		expect(screen.queryByRole("button", { name: /^(安装|更新)$/ })).toBeNull();
	});

	it("Link 登录时可核对口令和二维码，授权后自动关闭并运行服务，确认退出才停服", async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true });
		const { link } = server.payments.status;
		link.binary.path = "/bin/link-cli";
		link.account.state = "signed_out";
		link.enabled = true;
		mount();
		fireEvent.click(await screen.findByRole("button", { name: "登录" }));
		const dialog = within(
			await screen.findByRole("dialog", { name: "登录 Link" }),
		);
		expect(await dialog.findByText("maple-river-cloud-sun")).toBeVisible();
		const url = dialog.getByRole("link");
		expect(url).toHaveAttribute("target", "_blank");
		expect(
			dialog.getByRole("img", { name: "Link 登录二维码" }),
		).toHaveAttribute("data-qr-payload", url.getAttribute("href"));
		await act(() => vi.advanceTimersByTimeAsync(6500));
		expect(await screen.findByText("已登录")).toBeVisible();
		expect(screen.queryByRole("dialog")).toBeNull();
		expect(toastsStore.getState().toasts.map((toast) => toast.text)).toContain(
			"已登录 Link",
		);
		expect(screen.getByText("运行中")).toBeVisible();
		fireEvent.click(screen.getByRole("button", { name: "退出" }));
		const confirm = within(await screen.findByRole("dialog"));
		expect(sent.map((s) => s.method)).toEqual(["POST"]);
		fireEvent.click(confirm.getByRole("button", { name: "退出" }));
		expect(await screen.findByText("已停止")).toBeVisible();
		expect(sent[1]).toMatchObject({
			method: "DELETE",
			path: "/api/v1/payments/link/account",
		});
	});

	it("关闭待批准的对话框会取消登录，之后不会自动登录", async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true });
		const { link } = server.payments.status;
		link.binary.path = "/bin/link-cli";
		link.account.state = "signed_out";
		mount();
		fireEvent.click(await screen.findByRole("button", { name: "登录" }));
		await screen.findByText("maple-river-cloud-sun");
		fireEvent.click(screen.getByRole("button", { name: "取消" }));
		await waitFor(() =>
			expect(sent[1]).toMatchObject({
				method: "DELETE",
				path: "/api/v1/payments/link/login",
			}),
		);
		await act(() => vi.advanceTimersByTimeAsync(6500));
		fireEvent.click(screen.getByRole("switch", { name: "启用 Link 钱包" }));
		await waitFor(() =>
			expect(
				screen.getByRole("switch", { name: "启用 Link 钱包" }),
			).toBeChecked(),
		);
		expect(screen.getByText("未登录")).toBeVisible();
	});

	it("Link 登录过期后隐藏旧口令，重试会重新申请", async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true });
		const { link } = server.payments.status;
		link.binary.path = "/bin/link-cli";
		link.account.state = "signed_out";
		mount();
		fireEvent.click(await screen.findByRole("button", { name: "登录" }));
		await screen.findByText("maple-river-cloud-sun");
		if (!link.login) throw new Error("没有待批准的登录");
		link.login.state = "expired";
		await act(() => vi.advanceTimersByTimeAsync(3200));
		expect(await screen.findByRole("alert")).toHaveTextContent("已过期");
		expect(screen.queryByText("maple-river-cloud-sun")).toBeNull();
		fireEvent.click(screen.getByRole("button", { name: "重试" }));
		expect(await screen.findByText("maple-river-cloud-sun")).toBeVisible();
		expect(sent[1]).toMatchObject({
			method: "POST",
			path: "/api/v1/payments/link/login",
		});
	});

	it("没有 Node.js 不能更新，但不妨碍查看已有钱包的业务失败提示", async () => {
		server.payments.status.nodeAvailable = false;
		server.payments.status.alipay.binary.path = "/bin/alipay-bot";
		mount();
		expect(await screen.findByText(/Node.js/)).toBeVisible();
		expect(screen.getByRole("button", { name: "更新" })).toBeDisabled();
		expect(screen.getByRole("button", { name: "安装" })).toBeDisabled();
		fireEvent.click(screen.getByRole("button", { name: "管理" }));
		expect(await screen.findByRole("alert")).toHaveTextContent(
			"请先开通支付宝 AI 钱包",
		);
	});
});
