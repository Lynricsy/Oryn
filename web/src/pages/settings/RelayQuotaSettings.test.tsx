import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { MockServer } from "../../mock/server";
import RelayQuotaSettings from "./RelayQuotaSettings";

let server: MockServer;
let client: QueryClient;
let sent: { method: string; path: string; body: unknown }[];

beforeEach(() => {
	server = new MockServer();
	client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	sent = [];
	vi.stubGlobal("fetch", async (req: Request) => {
		if (req.method !== "GET")
			sent.push({
				method: req.method,
				path: new URL(req.url).pathname,
				body: await req
					.clone()
					.json()
					.catch(() => undefined),
			});
		return (
			(await server.handleFetch(req)) ?? new Response(null, { status: 404 })
		);
	});
});

afterEach(() => {
	client.clear();
	vi.unstubAllGlobals();
});

async function open(provider: string) {
	render(
		<QueryClientProvider client={client}>
			<MemoryRouter
				initialEntries={[
					`/settings/provider-logins?provider=custom&quota=${provider}`,
				]}
			>
				<RelayQuotaSettings />
			</MemoryRouter>
		</QueryClientProvider>,
	);
	return within(await screen.findByRole("dialog"));
}

it("列表写明每个供应商的额度从哪来，对不上的标出来", async () => {
	const dialog = await open("openrouter");
	expect(dialog.getByText("没有额度")).toBeVisible();
	const row = (name: string) =>
		document.querySelector(`[data-relay="${name}"]`) as HTMLElement;
	expect(row("codex-pool")).toHaveTextContent("自动认出");
	expect(row("gemini-home")).toHaveTextContent("单独地址");
	await waitFor(() =>
		expect(row("relay")).toHaveTextContent(/83%.*1 个没对上.*约定接口/),
	);
});

it("自动对不上的那份选了模型，保存时只写这一份", async () => {
	const dialog = await open("relay");
	fireEvent.click(await dialog.findByText("选模型"));
	fireEvent.click(await dialog.findByRole("button", { name: /DeepSeek/ }));
	fireEvent.click(dialog.getByRole("button", { name: "保存" }));
	await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
	expect(sent).toEqual([
		{
			method: "PUT",
			path: "/api/v1/relay-quotas/relay",
			body: { mode: "auto", bindings: { ":Budget": ["brand:deepseek"] } },
		},
	]);
});

it("单独地址：先试一下，令牌不留在页面的缓存里，保存带上读到的账号对哪家", async () => {
	const dialog = await open("relay");
	fireEvent.click(dialog.getByRole("button", { name: "单独地址" }));
	expect(dialog.getByRole("button", { name: "保存" })).toBeDisabled();
	fireEvent.change(dialog.getByLabelText("地址"), {
		target: { value: "https://quota.example.com/v1/quotas" },
	});
	fireEvent.change(dialog.getByLabelText("令牌"), {
		target: { value: "only-for-quota" },
	});
	expect(dialog.getByText(/令牌只发给 quota\.example\.com/)).toBeVisible();
	fireEvent.click(dialog.getByRole("button", { name: "试一下" }));
	expect(await dialog.findByText("work@example.com")).toBeVisible();
	fireEvent.click(dialog.getByRole("button", { name: "保存" }));
	await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
	expect(sent.at(-1)?.body).toEqual({
		mode: "url",
		url: "https://quota.example.com/v1/quotas",
		token: "only-for-quota",
		bindings: { "claude:work@example.com": ["brand:anthropic"] },
	});
	expect(
		JSON.stringify([
			...client
				.getMutationCache()
				.getAll()
				.map((m) => m.state),
			...client
				.getQueryCache()
				.getAll()
				.map((q) => q.state),
		]),
	).not.toContain("only-for-quota");
	// 请求函数里也捏着令牌，用完就要放掉
	await waitFor(() => expect(client.getMutationCache().getAll()).toEqual([]));
});

it("sub2api：地址先填供应商自己的，没有密钥不能存；换来源不带走密钥", async () => {
	const dialog = await open("relay");
	fireEvent.click(dialog.getByRole("button", { name: "sub2api" }));
	expect(dialog.getByLabelText("地址")).toHaveValue(
		"https://relay.example.com",
	);
	expect(dialog.getByRole("button", { name: "保存" })).toBeDisabled();
	const key = () =>
		dialog.getByLabelText("限定账号的受限管理密钥", { selector: "input" });
	const attempt = (v: string) => {
		fireEvent.change(key(), { target: { value: v } });
		fireEvent.click(dialog.getByRole("button", { name: "试一下" }));
	};
	attempt("admin-0123");
	expect(await dialog.findByText("不是受限密钥")).toBeVisible();
	const save = () => dialog.getByRole("button", { name: "保存" });
	expect(save()).toBeDisabled();
	attempt("adm_sc_few");
	expect(await dialog.findByText("权限不够")).toBeVisible();
	expect(save()).toBeEnabled();
	attempt("adm_sc_full");
	expect(await dialog.findByText("密钥权限太大")).toBeVisible();
	expect(save()).toBeDisabled();
	attempt("adm_sc_401");
	expect(await dialog.findByText("密钥不对")).toBeVisible();
	attempt("adm_sc_ok");
	expect(await dialog.findByText("max-main")).toBeVisible();
	expect(dialog.queryByText("看设置")).toBeNull();
	fireEvent.click(dialog.getByRole("button", { name: "单独地址" }));
	expect(dialog.getByLabelText("令牌")).toHaveValue("");
	fireEvent.click(dialog.getByRole("button", { name: "sub2api" }));
	expect(key()).toHaveValue("");
	attempt("adm_sc_ok");
	await dialog.findByText("max-main");
	fireEvent.click(dialog.getByRole("button", { name: "保存" }));
	await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
	expect(sent.at(-1)?.body).toMatchObject({
		mode: "sub2api",
		url: "https://relay.example.com",
		token: "adm_sc_ok",
		bindings: { "claude:max-main": ["brand:anthropic"] },
	});
});

it("sub2api：没点试一下就存，不是受限的不落库，写同样的原因", async () => {
	const dialog = await open("relay");
	fireEvent.click(dialog.getByRole("button", { name: "sub2api" }));
	const key = dialog.getByLabelText("限定账号的受限管理密钥", {
		selector: "input",
	});
	const save = () => dialog.getByRole("button", { name: "保存" });
	for (const [value, why] of [
		["admin-0123", "不是受限密钥"],
		["adm_sc_full", "密钥权限太大"],
	] as const) {
		fireEvent.change(key, { target: { value } });
		expect(dialog.queryByText(why)).toBeNull();
		fireEvent.click(save());
		expect(await dialog.findByText(why)).toBeVisible();
		expect(dialog.queryByRole("alert")).toBeNull();
		expect(save()).toBeDisabled();
	}
	const q = server.relayQuotas.providers.find((p) => p.provider === "relay");
	expect(q).toMatchObject({ mode: "auto", hasToken: false });
	fireEvent.change(key, { target: { value: "adm_sc_few" } });
	fireEvent.click(save());
	await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
	expect(q).toMatchObject({ mode: "sub2api", hasToken: true });
});

it("试到一半改了地址：先前那次的结果不算", async () => {
	const dialog = await open("gemini-home");
	const real = globalThis.fetch;
	let release = () => {};
	const held = new Promise<void>((r) => {
		release = r;
	});
	let done = false;
	vi.stubGlobal("fetch", async (req: Request) => {
		await held;
		const res = await real(req);
		done = true;
		return res;
	});
	fireEvent.click(dialog.getByRole("button", { name: "试一下" }));
	fireEvent.change(dialog.getByLabelText("地址"), {
		target: { value: "https://other.example.com/v1/quotas" },
	});
	release();
	await waitFor(() => expect(done).toBe(true));
	await new Promise((r) => setTimeout(r, 50));
	expect(dialog.queryByText("work@example.com")).toBeNull();
});

it("存过令牌：同一个主机不用重填，换了主机就不带过去", async () => {
	const dialog = await open("gemini-home");
	const go = () =>
		fireEvent.click(dialog.getByRole("button", { name: "试一下" }));
	expect(dialog.getByPlaceholderText("已保存，不改就留空")).toBeVisible();
	go();
	await waitFor(() => expect(sent).toHaveLength(1));
	expect(sent[0]?.body).not.toHaveProperty("token");
	await dialog.findByText("work@example.com");
	fireEvent.change(dialog.getByLabelText("地址"), {
		target: { value: "https://other.example.com/v1/quotas" },
	});
	go();
	await waitFor(() => expect(sent).toHaveLength(2));
	expect(sent[1]?.body).toMatchObject({ token: "" });
});

it("连不上时写明原因和要查什么；127.0.0.1 说的是服务器自己", async () => {
	const dialog = await open("relay");
	fireEvent.click(dialog.getByRole("button", { name: "单独地址" }));
	for (const [url, why] of [
		["http://127.0.0.1:9/down", /这里的 127\.0\.0\.1:9 是 Oryn 服务器自己/],
		["https://a.example.com/down", /从 Oryn 服务器连不到 a\.example\.com/],
		["https://a.example.com/tls", /证书不受信任/],
		["https://a.example.com/short", /Content-Length/],
	] as const) {
		fireEvent.change(dialog.getByLabelText("地址"), { target: { value: url } });
		fireEvent.click(dialog.getByRole("button", { name: "试一下" }));
		expect(await dialog.findByText(why)).toBeVisible();
	}
});

it("格式不对时指出是哪个字段；0 到 1 的小数提醒看单位", async () => {
	const dialog = await open("relay");
	fireEvent.click(dialog.getByRole("button", { name: "单独地址" }));
	const tryAt = (path: string) => {
		fireEvent.change(dialog.getByLabelText("地址"), {
			target: { value: `https://quota.example.com/${path}` },
		});
		fireEvent.click(dialog.getByRole("button", { name: "试一下" }));
	};
	tryAt("bad");
	expect(await dialog.findByText("accounts[0].windows[1].used")).toBeVisible();
	expect(dialog.getByText(/要数字，收到 "40%"/)).toBeVisible();
	tryAt("fraction");
	expect(
		await dialog.findByText(/收到 0\.42，会当成 0\.42%。想说 42% 就写 42/),
	).toBeVisible();
	tryAt("jump");
	expect(await dialog.findByText(/other\.example\.net/)).toBeVisible();
});

it("刚填的令牌只给填它时的那个地址，改了地址就空出来；先填令牌也一样", async () => {
	const dialog = await open("relay");
	fireEvent.click(dialog.getByRole("button", { name: "单独地址" }));
	const to = (value: string) =>
		fireEvent.change(dialog.getByLabelText("地址"), { target: { value } });
	const go = async () => {
		const n = sent.length;
		fireEvent.click(dialog.getByRole("button", { name: "试一下" }));
		await waitFor(() => expect(sent).toHaveLength(n + 1));
		return sent[n]?.body;
	};
	fireEvent.change(dialog.getByLabelText("令牌"), {
		target: { value: "for-a" },
	});
	to("https://a.example.com/v1/quotas");
	fireEvent.blur(dialog.getByLabelText("地址"));
	expect(await go()).toMatchObject({ token: "for-a" });
	to("https://b.example.com/v1/quotas");
	expect(dialog.getByLabelText("令牌")).toHaveValue("");
	expect(await go()).toMatchObject({ token: "" });
	to("http://a.example.com/v1/quotas");
	expect(dialog.getByLabelText("令牌")).toHaveValue("");
	to("https://a.example.com/other");
	expect(await go()).toMatchObject({ token: "for-a" });
});

it("密钥不能用了：列表和弹窗只写原因，不列只剩名字的账号", async () => {
	const q = server.relayQuotas.providers.find((p) => p.provider === "relay");
	if (!q) throw new Error("mock 里没有 relay");
	q.mode = "sub2api";
	q.url = "https://relay.example.com";
	q.reading = {
		source: "sub2api",
		issues: [],
		error: { code: "full_access" },
		accounts: [
			{
				key: "claude:max-main",
				name: "max-main",
				vendor: "claude",
				noReading: true,
				windows: [],
			},
		],
	};
	const dialog = await open("relay");
	expect(await dialog.findByText("密钥权限太大")).toBeVisible();
	expect(dialog.queryByTestId("quota-account")).toBeNull();
	expect(dialog.queryByText("max-main")).toBeNull();
	const row = document.querySelector('[data-relay="relay"]');
	expect(row).toHaveTextContent("密钥权限太大");
	expect(row).not.toHaveTextContent(/没对上|–|%/);
});
