/**
 * 设置 → 访问令牌：列表（`oat_…hint`、状态、项目列区分「全部项目」与「限定项目都已删除」）、新建后明文只在对话框里显示一次、
 * 限定项目时请求带 `projectIds`、吊销先确认、创建与吊销遇到 `reauth_required` 走重新验证后重试、App 会话只给浏览器提示、审计翻页。
 * fetch 换成按路径记账的桩，@simplewebauthn/browser 换成桩。
 */
import {
	browserSupportsWebAuthn,
	startAuthentication,
} from "@simplewebauthn/browser";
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
import type { Schemas } from "../../api/client";
import { answerConfirm } from "../../test/confirm";
import { pickOption } from "../../test/select";
import AccessTokensSettings, { tokenStatus } from "./AccessTokensSettings";

vi.mock("@simplewebauthn/browser", () => ({
	browserSupportsWebAuthn: vi.fn(() => true),
	startAuthentication: vi.fn(async () => ({ id: "assertion" })),
	startRegistration: vi.fn(async () => ({ id: "attestation" })),
}));

type Token = Schemas["AccessToken"];

const DAY = 86_400_000;
const NOW = Date.now();
const SECRET = "oat_SECRETSECRETSECRETk9Zq";

const ORYN = { id: "prj_oryn", name: "oryn" };
const DOCS = { id: "prj_docs", name: "docs" };

const CI: Token = {
	id: "tok_ci",
	name: "GitHub Actions",
	hint: "Q7xk",
	scopes: ["threads:write", "threads.meta:read"],
	projectScoped: true,
	projectIds: [ORYN.id],
	createdAt: NOW - 10 * DAY,
	expiresAt: NOW + 80 * DAY,
	lastUsedAt: NOW - 60_000,
};
const ALL: Token = {
	id: "tok_all",
	name: "Zapier",
	hint: "m2Rf",
	scopes: ["threads.meta:read"],
	projectScoped: false,
	createdAt: NOW - 20 * DAY,
	expiresAt: NOW + 70 * DAY,
};
const GONE: Token = {
	id: "tok_gone",
	name: "旧项目",
	hint: "a0Zc",
	scopes: ["threads:write"],
	projectScoped: true,
	projectIds: [],
	createdAt: NOW - 30 * DAY,
	expiresAt: NOW + 60 * DAY,
};

let tokens: Token[];
let auth: Schemas["Me"]["auth"];
let passwordEnabled: boolean;
/** 接下来这么多次创建 / 吊销回 403 `reauth_required` */
let reauthFails: number;
/** 非 GET 请求，按发出顺序：`方法 路径` */
let calls: string[];
let bodies: unknown[];
/** 审计请求的查询串 */
let auditQueries: URLSearchParams[];

function audit(id: number): Schemas["AccessTokenAuditEntry"] {
	return {
		id,
		at: NOW - id * 60_000,
		tokenId: CI.id,
		tokenName: CI.name,
		action: "create_thread",
		threadId: `T-${id}`,
		projectId: ORYN.id,
		ip: "203.0.113.9",
		status: 201,
		detail: `len=${id} sha256=abc`,
		ok: true,
	};
}

async function handle(req: Request): Promise<Response> {
	const url = new URL(req.url, "http://x");
	const path = url.pathname;
	const m = req.method;
	const text = m === "GET" ? "" : await req.text();
	const body: unknown = text ? JSON.parse(text) : undefined;
	if (m !== "GET") {
		calls.push(`${m} ${path}`);
		bodies.push(body);
	}
	if (path === "/api/v1/me")
		return Response.json({
			displayName: "owner",
			createdAt: NOW,
			auth,
			passkeyCount: 1,
			passwordEnabled,
		});
	if (path === "/api/v1/projects")
		return Response.json({ projects: [ORYN, DOCS] });
	if (path === "/api/v1/auth/reauth/begin")
		return Response.json({ ceremonyId: "c1", options: { challenge: "x" } });
	if (
		path === "/api/v1/auth/reauth/finish" ||
		path === "/api/v1/auth/password/reauth"
	)
		return Response.json({ verifiedAt: NOW, validUntil: NOW + 300_000 });
	if (path === "/api/v1/auth/passkeys")
		return Response.json({ items: [], reauthValidUntil: null });
	if (path === "/api/v1/access-tokens/audit") {
		auditQueries.push(url.searchParams);
		const before = Number(url.searchParams.get("before") ?? 0);
		// 第一页 50 条（id 70..21），第二页 20 条（id 20..1）
		if (!before)
			return Response.json({
				entries: Array.from({ length: 50 }, (_, i) => audit(70 - i)),
				nextBefore: 21,
			});
		return Response.json({
			entries: Array.from({ length: 20 }, (_, i) => audit(20 - i)),
		});
	}
	if (path === "/api/v1/access-tokens" && m === "GET")
		return Response.json({ tokens });
	if ((path === "/api/v1/access-tokens" && m === "POST") || m === "DELETE") {
		if (reauthFails > 0) {
			reauthFails--;
			return Response.json(
				{ code: "reauth_required", message: "需要重新验证" },
				{ status: 403 },
			);
		}
	}
	if (path === "/api/v1/access-tokens" && m === "POST") {
		const b = body as Schemas["AccessTokenCreate"];
		const token: Token = {
			id: "tok_new",
			name: b.name,
			hint: SECRET.slice(-4),
			scopes: b.scopes,
			projectScoped: b.projectIds !== undefined,
			...(b.projectIds ? { projectIds: b.projectIds } : {}),
			createdAt: Date.now(),
			expiresAt: Date.now() + b.expiresInDays * DAY,
		};
		tokens = [token, ...tokens];
		return Response.json({ token, secret: SECRET }, { status: 201 });
	}
	const one = /^\/api\/v1\/access-tokens\/([^/]+)$/.exec(path);
	if (one && m === "DELETE") {
		tokens = tokens.map((t) =>
			t.id === one[1] ? { ...t, revokedAt: Date.now() } : t,
		);
		return new Response(null, { status: 204 });
	}
	return Response.json({ code: "not_found", message: path }, { status: 404 });
}

function mount() {
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	return render(
		<QueryClientProvider client={client}>
			<MemoryRouter>
				<AccessTokensSettings />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

/** 列表里某个令牌所在的行 */
async function row(name: string): Promise<HTMLElement> {
	const title = await screen.findByText(name, { selector: "span" });
	const li = title.closest("li");
	if (!li) throw new Error(`没有「${name}」这一行`);
	return li;
}

async function openCreate(): Promise<void> {
	mount();
	fireEvent.click(await screen.findByRole("button", { name: "新建" }));
	fireEvent.change(await screen.findByLabelText("名称"), {
		target: { value: "  CI  " },
	});
}

beforeEach(() => {
	tokens = [CI, ALL, GONE];
	auth = { kind: "web" };
	passwordEnabled = false;
	reauthFails = 0;
	calls = [];
	bodies = [];
	auditQueries = [];
	vi.mocked(browserSupportsWebAuthn).mockReturnValue(true);
	vi.mocked(startAuthentication).mockClear();
	vi.stubGlobal("fetch", (input: RequestInfo | URL, init?: RequestInit) =>
		handle(
			input instanceof Request
				? input
				: new Request(new URL(String(input), "http://x"), init),
		),
	);
});

afterEach(() => {
	vi.unstubAllGlobals();
});

describe("令牌列表", () => {
	it("显示 oat_…hint、作用域、项目与状态；限定项目都已删除时明确标出不可用", async () => {
		mount();
		const ci = await row("GitHub Actions");
		expect(ci).toHaveTextContent("oat_…Q7xk");
		expect(ci).toHaveTextContent("建线程 / 读状态");
		expect(ci).toHaveTextContent("限 oryn");
		expect(ci).toHaveTextContent("有效");
		expect(await row("Zapier")).toHaveTextContent("全部项目");
		expect(await row("Zapier")).toHaveTextContent("从未使用");
		expect(await row("旧项目")).toHaveTextContent(
			"限定的项目都已删除，不能再用于任何项目",
		);
	});

	it("tokenStatus：吊销优先于过期", () => {
		expect(tokenStatus(CI, NOW)).toBe("active");
		expect(tokenStatus(CI, CI.expiresAt)).toBe("expired");
		expect(tokenStatus({ ...CI, revokedAt: NOW }, CI.expiresAt + 1)).toBe(
			"revoked",
		);
	});

	it("App 会话只提示到浏览器里管理，不请求令牌列表", async () => {
		auth = { kind: "web", deviceId: "dev_1" };
		mount();
		expect(
			await screen.findByText("访问令牌只能在浏览器里管理"),
		).toBeInTheDocument();
		expect(
			screen.getByRole("link", { name: "在浏览器中打开" }),
		).toHaveAttribute("href", "/settings/access-tokens");
		expect(screen.queryByRole("button", { name: "新建" })).toBeNull();
	});
});

describe("新建", () => {
	it("明文只在对话框里显示一次，关闭后列表里只剩 hint", async () => {
		await openCreate();
		fireEvent.click(screen.getByRole("button", { name: "创建" }));
		const secret = await screen.findByTestId("access-token-secret");
		expect(secret).toHaveTextContent(SECRET);
		expect(calls).toEqual(["POST /api/v1/access-tokens"]);
		expect(bodies[0]).toEqual({
			name: "CI",
			scopes: ["threads:write", "threads.meta:read", "threads.contents:read"],
			expiresInDays: 90,
		});
		fireEvent.click(screen.getByRole("button", { name: "我已保存" }));
		await waitFor(() =>
			expect(screen.queryByTestId("access-token-secret")).toBeNull(),
		);
		const created = await row("CI");
		expect(created).toHaveTextContent(`oat_…${SECRET.slice(-4)}`);
		expect(document.body).not.toHaveTextContent(SECRET);
	});

	it("限定项目：没勾项目时不能创建，勾选后请求带 projectIds 与所选有效期", async () => {
		await openCreate();
		pickOption(
			screen.getByRole("combobox", { name: "项目" }),
			"只限选定的项目",
		);
		const create = screen.getByRole("button", { name: "创建" });
		expect(create).toBeDisabled();
		fireEvent.click(await screen.findByRole("checkbox", { name: "docs" }));
		fireEvent.click(screen.getByRole("checkbox", { name: /读消息内容/ }));
		pickOption(screen.getByRole("combobox", { name: "有效期" }), "30 天");
		expect(create).toBeEnabled();
		fireEvent.click(create);
		await screen.findByTestId("access-token-secret");
		expect(bodies[0]).toEqual({
			name: "CI",
			scopes: ["threads:write", "threads.meta:read"],
			expiresInDays: 30,
			projectIds: [DOCS.id],
		});
	});

	it("reauth_required：弹密码验证，验证后重试创建", async () => {
		passwordEnabled = true;
		reauthFails = 1;
		await openCreate();
		fireEvent.click(screen.getByRole("button", { name: "创建" }));
		const verify = await screen.findByRole("button", { name: "验证" });
		fireEvent.change(screen.getByLabelText("密码"), {
			target: { value: "correct horse" },
		});
		fireEvent.change(screen.getByLabelText("验证码"), {
			target: { value: "123456" },
		});
		fireEvent.click(verify);
		expect(await screen.findByTestId("access-token-secret")).toHaveTextContent(
			SECRET,
		);
		expect(calls).toEqual([
			"POST /api/v1/access-tokens",
			"POST /api/v1/auth/password/reauth",
			"POST /api/v1/access-tokens",
		]);
	});

	it("reauth_required 时取消验证：不重试、不报错", async () => {
		passwordEnabled = true;
		reauthFails = 1;
		await openCreate();
		fireEvent.click(screen.getByRole("button", { name: "创建" }));
		const dialog = (
			await screen.findByRole("button", { name: "验证" })
		).closest("[role=dialog]") as HTMLElement;
		fireEvent.click(within(dialog).getByRole("button", { name: "取消" }));
		await waitFor(() =>
			expect(screen.queryByRole("button", { name: "验证" })).toBeNull(),
		);
		expect(calls).toEqual(["POST /api/v1/access-tokens"]);
		expect(screen.queryByRole("alert")).toBeNull();
		expect(screen.queryByTestId("access-token-secret")).toBeNull();
	});
});

describe("吊销", () => {
	it("先确认；取消则不发请求，确认后 DELETE", async () => {
		mount();
		const ci = await row("GitHub Actions");
		fireEvent.click(within(ci).getByRole("button", { name: "吊销" }));
		const req = await answerConfirm(false);
		expect(req.title).toBe("吊销访问令牌「GitHub Actions」？");
		expect(calls).toEqual([]);
		fireEvent.click(within(ci).getByRole("button", { name: "吊销" }));
		await answerConfirm(true);
		await waitFor(() =>
			expect(calls).toEqual(["DELETE /api/v1/access-tokens/tok_ci"]),
		);
		await waitFor(async () =>
			expect(await row("GitHub Actions")).toHaveTextContent("吊销"),
		);
		expect(
			within(await row("GitHub Actions")).queryByRole("button", {
				name: "吊销",
			}),
		).toBeNull();
	});

	it("reauth_required：只有 Passkey 时先确认验证、发起系统提示，再重试吊销", async () => {
		reauthFails = 1;
		mount();
		fireEvent.click(
			within(await row("Zapier")).getByRole("button", { name: "吊销" }),
		);
		await answerConfirm(true);
		const verify = await answerConfirm(true);
		expect(verify.title).toBe("验证身份");
		await waitFor(() =>
			expect(calls).toEqual([
				"DELETE /api/v1/access-tokens/tok_all",
				"POST /api/v1/auth/reauth/begin",
				"POST /api/v1/auth/reauth/finish",
				"DELETE /api/v1/access-tokens/tok_all",
			]),
		);
		expect(startAuthentication).toHaveBeenCalledTimes(1);
	});
});

describe("审计", () => {
	it("倒序分页：下一页带上一页的 nextBefore", async () => {
		mount();
		await waitFor(() =>
			expect(screen.getAllByTestId("access-token-audit-row")).toHaveLength(50),
		);
		expect(auditQueries[0]?.get("before")).toBeNull();
		fireEvent.click(screen.getByRole("button", { name: "加载更早的记录" }));
		await waitFor(() =>
			expect(screen.getAllByTestId("access-token-audit-row")).toHaveLength(70),
		);
		expect(auditQueries[1]?.get("before")).toBe("21");
		expect(screen.queryByRole("button", { name: "加载更早的记录" })).toBeNull();
	});

	it("按令牌筛选", async () => {
		mount();
		await screen.findAllByTestId("access-token-audit-row");
		pickOption(
			screen.getByRole("combobox", { name: "按令牌筛选" }),
			"Zapier · oat_…m2Rf",
		);
		await waitFor(() =>
			expect(auditQueries.at(-1)?.get("token")).toBe("tok_all"),
		);
	});
});
