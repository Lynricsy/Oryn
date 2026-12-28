import {
	browserSupportsWebAuthn,
	startAuthentication,
} from "@simplewebauthn/browser";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import type { ParseKeys } from "i18next";
import type { ReactNode } from "react";
import {
	type Location,
	MemoryRouter,
	Route,
	Routes,
	useLocation,
} from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { type Schemas, UNAUTHORIZED_EVENT } from "../api/client";
import i18n from "../i18n";
import {
	fullPage,
	goAfterLogin,
	LoginPage,
	SetupPage,
	setupTokenFromHash,
} from "./AuthPages";

vi.mock("@simplewebauthn/browser", () => ({
	browserSupportsWebAuthn: vi.fn(() => true),
	startAuthentication: vi.fn(async () => ({ id: "assertion" })),
	startRegistration: vi.fn(async () => ({ id: "attestation" })),
}));

function AuthRoutes() {
	return useLocation().pathname === "/setup" ? <SetupPage /> : <LoginPage />;
}

describe("初始化令牌走 URL 片段（L3）", () => {
	afterEach(() => window.history.replaceState(null, "", "/"));

	it("从 #token= 读取（URL 转义的值也能还原）", () => {
		expect(setupTokenFromHash("#token=ost_abc-_9")).toBe("ost_abc-_9");
		expect(setupTokenFromHash("#token=ost_a%2Bb")).toBe("ost_a+b");
		expect(setupTokenFromHash("")).toBeUndefined();
		expect(setupTokenFromHash("#other=1")).toBeUndefined();
	});

	it("SetupPage 读到令牌后从地址栏抹掉片段，查询串里的 token 不再被采用", () => {
		window.history.replaceState(null, "", "/setup?x=1#token=ost_secret");
		render(
			<QueryClientProvider client={new QueryClient()}>
				<MemoryRouter initialEntries={["/setup"]}>
					<SetupPage />
				</MemoryRouter>
			</QueryClientProvider>,
		);
		expect(
			screen.getByRole("heading", { name: i18n.t("auth.setupTitle") }),
		).toBeInTheDocument();
		expect(window.location.hash).toBe("");
		expect(window.location.search).toBe("?x=1");
	});
});

describe("登录后的去处（M4 4.3）", () => {
	afterEach(() => vi.restoreAllMocks());

	it("next 是 portal 授权端点：整页跳转到服务端（location.replace），不走路由", () => {
		const replace = vi.spyOn(fullPage, "replace").mockImplementation(() => {});
		const navigate = vi.fn();
		const next = "/portal/auth?t=3f9a1c0b7e2d&p=5173&next=%2Fa%3Fb%3D1";
		goAfterLogin(next, navigate);
		expect(replace).toHaveBeenCalledWith(next);
		expect(navigate).not.toHaveBeenCalled();
	});

	it("站内路径（连同查询串）走路由内跳转，非站内地址与协议相对地址回首页", () => {
		const replace = vi.spyOn(fullPage, "replace").mockImplementation(() => {});
		const navigate = vi.fn();
		goAfterLogin("/t/T-1", navigate);
		goAfterLogin("https://evil.example/portal/auth?t=1", navigate);
		// 只认 `/portal/auth?` 前缀：别的 portal 开头的站内路径照常走路由
		goAfterLogin("/portal/authx", navigate);
		// PWA 分享：未登录时被送去登录，回来要带着 ?pwa= 才取得回分享
		goAfterLogin("/intake?pwa=abcdefgh", navigate);
		goAfterLogin("//evil.example/x", navigate);
		expect(navigate.mock.calls).toEqual([
			["/t/T-1", { replace: true }],
			["/", { replace: true }],
			["/portal/authx", { replace: true }],
			["/intake?pwa=abcdefgh", { replace: true }],
			["/", { replace: true }],
		]);
		expect(replace).not.toHaveBeenCalled();
	});
});

/** 密码 + TOTP：fetch 换成按路径记账的桩；`replies` 按路径给响应，缺省 404。 */
describe("密码 + 验证器", () => {
	const ENROLLMENT = {
		enrollmentId: "enr-1",
		secret: "JBSWY3DPEHPK3PXP",
		otpauthUri: "otpauth://totp/Oryn:owner?secret=JBSWY3DPEHPK3PXP&issuer=Oryn",
	};
	let calls: { path: string; body: unknown }[];
	let replies: Record<string, () => Response>;

	beforeEach(() => {
		calls = [];
		replies = {};
		vi.mocked(browserSupportsWebAuthn).mockReturnValue(true);
		vi.stubGlobal(
			"fetch",
			async (input: RequestInfo | URL, init?: RequestInit) => {
				const req =
					input instanceof Request
						? input
						: new Request(new URL(String(input), "http://x"), init);
				const path = new URL(req.url, "http://x").pathname;
				if (req.method !== "GET") {
					const text = await req.text();
					calls.push({ path, body: text ? JSON.parse(text) : undefined });
				}
				const reply = replies[path];
				return reply
					? reply()
					: Response.json(
							{ code: "not_found", message: path },
							{ status: 404 },
						);
			},
		);
	});

	afterEach(() => {
		vi.unstubAllGlobals();
		window.history.replaceState(null, "", "/");
	});

	let qc: QueryClient;
	function mount(entry: string | Partial<Location>, page: ReactNode) {
		qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
		return render(
			<QueryClientProvider client={qc}>
				<MemoryRouter initialEntries={[entry]}>
					<Routes>
						<Route path="/login" element={page} />
						<Route path="/setup" element={page} />
						<Route path="/" element={<p>home</p>} />
						<Route path="/t/:id" element={<p>thread</p>} />
					</Routes>
				</MemoryRouter>
			</QueryClientProvider>,
		);
	}

	it("浏览器里的登录页给出「在 App 中打开」，指向 oryn://go 的 next 路径", () => {
		mount(
			`/login?next=${encodeURIComponent("/t/T-1?tab=files")}`,
			<LoginPage />,
		);
		expect(
			screen.getByRole("link", { name: i18n.t("openInApp.action") }),
		).toHaveAttribute("href", "oryn://go?path=%2Ft%2FT-1%3Ftab%3Dfiles");
	});
	const t = (key: ParseKeys): string => i18n.t(key);
	const typeInto = (label: string | RegExp, value: string) =>
		fireEvent.change(screen.getByLabelText(label), { target: { value } });

	it("登录：展开密码表单，验证码去掉空格，成功后去 next", async () => {
		replies["/api/v1/auth/password/login"] = () =>
			Response.json({
				displayName: "owner",
				createdAt: 0,
				auth: { kind: "web" },
			});
		mount("/login?next=/t/T-1", <LoginPage />);
		expect(screen.queryByLabelText(t("auth.password"))).not.toBeInTheDocument();
		fireEvent.click(
			screen.getByRole("button", { name: t("auth.usePassword") }),
		);
		const password = screen.getByLabelText(t("auth.password"));
		const code = screen.getByLabelText(t("auth.totpCode"));
		expect(password).toHaveAttribute("autocomplete", "current-password");
		expect(code).toHaveAttribute("autocomplete", "one-time-code");
		expect(code).toHaveAttribute("inputmode", "numeric");
		typeInto(t("auth.password"), "hunter22");
		typeInto(t("auth.totpCode"), "123 456");
		expect(code).toHaveValue("123456");
		fireEvent.click(
			screen.getByRole("button", { name: t("auth.loginWithPassword") }),
		);
		expect(await screen.findByText("thread")).toBeInTheDocument();
		expect(calls).toEqual([
			{
				path: "/api/v1/auth/password/login",
				body: { password: "hunter22", code: "123456" },
			},
		]);
	});

	it("不支持 WebAuthn：默认展开密码表单、不给 Passkey 按钮；失败显示错误并清空验证码", async () => {
		vi.mocked(browserSupportsWebAuthn).mockReturnValue(false);
		replies["/api/v1/auth/password/login"] = () =>
			Response.json(
				{ code: "bad_credentials", message: "密码或验证码错误" },
				{ status: 401 },
			);
		// 没通过不等于已有的会话失效：广播出去会清掉别的标签页的草稿
		const lost = vi.fn();
		window.addEventListener(UNAUTHORIZED_EVENT, lost);
		mount("/login", <LoginPage />);
		expect(
			screen.queryByRole("button", { name: t("auth.loginWithPasskey") }),
		).not.toBeInTheDocument();
		typeInto(t("auth.password"), "wrong-password");
		typeInto(t("auth.totpCode"), "000000");
		fireEvent.click(
			screen.getByRole("button", { name: t("auth.loginWithPassword") }),
		);
		expect(await screen.findByRole("alert")).toHaveTextContent(
			t("errors.bad_credentials"),
		);
		window.removeEventListener(UNAUTHORIZED_EVENT, lost);
		expect(lost).not.toHaveBeenCalled();
		expect(screen.getByLabelText(t("auth.totpCode"))).toHaveValue("");
		expect(screen.queryByText("home")).not.toBeInTheDocument();
	});

	it("恢复码不对、试太多次、取消 Passkey：各说各的，不说登录已失效", async () => {
		mount("/login", <LoginPage />);
		fireEvent.click(
			screen.getByRole("button", { name: t("auth.useRecoveryCode") }),
		);
		typeInto(t("auth.recoveryCode"), "aaaa-bbbb");
		const submit = screen.getByRole("button", { name: t("auth.recover") });
		replies["/api/v1/auth/recovery"] = () =>
			Response.json(
				{ code: "bad_recovery_code", message: "恢复码无效或已使用" },
				{ status: 401 },
			);
		fireEvent.click(submit);
		expect(await screen.findByRole("alert")).toHaveTextContent(
			t("errors.bad_recovery_code"),
		);
		// 抄错一位时改一位就行，不用重输
		expect(screen.getByLabelText(t("auth.recoveryCode"))).toHaveValue(
			"aaaa-bbbb",
		);

		replies["/api/v1/auth/recovery"] = () =>
			Response.json(
				{ code: "rate_limited", message: "请求过于频繁" },
				{ status: 429, headers: { "Retry-After": "12" } },
			);
		fireEvent.click(submit);
		await waitFor(() =>
			expect(screen.getByRole("alert")).toHaveTextContent(
				i18n.t("auth.tooManyAfter", { s: 12 }),
			),
		);

		replies["/api/v1/auth/login/begin"] = () =>
			Response.json({ ceremonyId: "c", options: {} });
		vi.mocked(startAuthentication).mockRejectedValueOnce(
			Object.assign(new Error("See: https://www.w3.org/TR/webauthn-2/"), {
				name: "NotAllowedError",
			}),
		);
		fireEvent.click(
			screen.getByRole("button", { name: t("auth.loginWithPasskey") }),
		);
		await waitFor(() =>
			expect(screen.getByRole("alert")).toHaveTextContent(
				t("errors.passkey_cancelled"),
			),
		);
	});

	const authState = (s: Schemas["AuthState"]) => {
		replies["/api/v1/auth/state"] = () => Response.json(s);
	};

	it("还没初始化：登录页与没带链接的初始化页都说明去哪里拿链接，并给出命令", async () => {
		const setupCommand = "sudo -u oryn orynd --config /etc/x.yaml setup-token";
		authState({ initialized: false, session: "none", setupCommand });
		for (const [entry, page] of [
			["/login", <LoginPage key="l" />],
			["/setup", <SetupPage key="s" />],
		] as const) {
			const { unmount } = mount(entry, page);
			expect(await screen.findByText(setupCommand)).toBeInTheDocument();
			expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
			unmount();
		}
	});

	it("用着用着过期：说明内容还在；第一次打开不说。另一个标签页登录后回到原来的页面", async () => {
		authState({ initialized: true, session: "none" });
		const first = mount("/login?next=/t/T-1", <LoginPage />);
		expect(screen.queryByText(t("auth.expiredBody"))).not.toBeInTheDocument();
		first.unmount();

		const signedOut = vi.fn(() =>
			Response.json({ initialized: true, session: "none" }),
		);
		replies["/api/v1/auth/state"] = signedOut;
		mount(
			{
				pathname: "/login",
				search: "?next=/t/T-1",
				state: { expired: true },
			},
			<LoginPage />,
		);
		expect(screen.getByText(t("auth.expiredBody"))).toBeInTheDocument();
		// 状态已经读到并用上：此后才在别处登录
		await waitFor(() => expect(signedOut).toHaveBeenCalled());
		await screen.findByText(t("auth.expiredBody"));
		await waitFor(() =>
			expect(qc.getQueryData(["auth", "state"])).toMatchObject({
				session: "none",
			}),
		);
		// 过期那次留下的 401：带着它回去会立刻又被送回登录页
		qc.setQueryData(["me"], { displayName: "旧的" });
		authState({ initialized: true, session: "web" });
		window.dispatchEvent(
			new StorageEvent("storage", {
				key: "oryn.askSession.current",
				newValue: "tag-2",
			}),
		);
		expect(await screen.findByText("thread")).toBeInTheDocument();
		expect(qc.getQueryData(["me"])).toBeUndefined();
	});

	it("恢复码通过后直接到重新设置登录方式，不说已经初始化过；状态没能重读也一样", async () => {
		authState({ initialized: true, session: "none" });
		replies["/api/v1/auth/recovery"] = () => {
			replies["/api/v1/auth/state"] = () =>
				Response.json({ code: "internal", message: "x" }, { status: 500 });
			return Response.json({ remainingCodes: 9 });
		};
		mount("/login", <AuthRoutes />);
		await waitFor(() =>
			expect(qc.getQueryData(["auth", "state"])).toBeDefined(),
		);
		fireEvent.click(
			screen.getByRole("button", { name: t("auth.useRecoveryCode") }),
		);
		fireEvent.change(screen.getByRole("textbox"), {
			target: { value: "aaaa-bbbb-cccc-dddd" },
		});
		fireEvent.click(screen.getByRole("button", { name: t("auth.recover") }));
		expect(
			await screen.findByRole("button", { name: t("auth.usePasswordInstead") }),
		).toBeInTheDocument();
		expect(
			screen.queryByText(t("auth.alreadyInitialized")),
		).not.toBeInTheDocument();
	});

	it("一打开就带着有效会话的登录页不自动跳走", async () => {
		const reply = vi.fn(() =>
			Response.json({ initialized: true, session: "web" }),
		);
		replies["/api/v1/auth/state"] = reply;
		mount("/login?next=/t/T-1", <LoginPage />);
		await waitFor(() => expect(reply).toHaveBeenCalledTimes(1));
		// 再问一次，等到第二次返回时第一次的结果必定已经处理过
		act(() => {
			window.dispatchEvent(
				new StorageEvent("storage", {
					key: "oryn.askSession.current",
					newValue: "tag-2",
				}),
			);
		});
		await waitFor(() => expect(reply).toHaveBeenCalledTimes(2));
		await act(async () => {});
		expect(screen.queryByText("thread")).not.toBeInTheDocument();
	});

	it("恢复码页刷新之后：说明不能再看，重新生成一组并显示，离开前登记为没保存的内容", async () => {
		authState({ initialized: true, session: "web" });
		replies["/api/v1/me"] = () =>
			Response.json({
				displayName: "owner",
				createdAt: 0,
				auth: { kind: "web" },
				passwordEnabled: true,
				passkeyCount: 0,
			});
		replies["/api/v1/auth/passkeys"] = () =>
			Response.json({ items: [], reauthValidUntil: Date.now() + 60_000 });
		replies["/api/v1/auth/recovery-codes"] = () =>
			Response.json({ recoveryCodes: ["NEW-A", "NEW-B"] });
		mount("/setup", <SetupPage />);
		expect(await screen.findByText(t("auth.codesGone"))).toBeInTheDocument();
		const again = screen.getByRole("button", {
			name: t("auth.regenerateCodes"),
		});
		await waitFor(() => expect(again).toBeEnabled());
		fireEvent.click(again);
		expect(await screen.findByText("NEW-A")).toBeInTheDocument();
		const asksBeforeUnload = () =>
			!window.dispatchEvent(new Event("beforeunload", { cancelable: true }));
		// 登记在 effect 里，比恢复码出现晚一步
		await waitFor(() => expect(asksBeforeUnload()).toBe(true));
		fireEvent.click(
			screen.getByRole("button", { name: t("auth.savedContinue") }),
		);
		expect(await screen.findByText("home")).toBeInTheDocument();
		expect(asksBeforeUnload()).toBe(false);
	});

	it("初始化：改用密码 → 带令牌 begin → 扫码、两次密码一致、验证码 → finish 后展示恢复码", async () => {
		window.history.replaceState(null, "", "/setup#token=ost_secret");
		replies["/api/v1/auth/password/setup/begin"] = () =>
			Response.json(ENROLLMENT);
		replies["/api/v1/auth/password/setup/finish"] = () =>
			Response.json({
				me: { displayName: "owner", createdAt: 0, auth: { kind: "web" } },
				recoveryCodes: ["CODE-A", "CODE-B"],
			});
		mount("/setup", <SetupPage />);
		fireEvent.click(
			screen.getByRole("button", { name: t("auth.usePasswordInstead") }),
		);
		const qr = await screen.findByRole("img", { name: t("auth.totpQrLabel") });
		expect(qr).toHaveAttribute("data-qr-payload", ENROLLMENT.otpauthUri);
		expect(qr.querySelectorAll("rect").length).toBeGreaterThan(0);
		expect(screen.getByText(ENROLLMENT.secret)).toBeInTheDocument();
		expect(calls).toEqual([
			{
				path: "/api/v1/auth/password/setup/begin",
				body: { token: "ost_secret", language: "zh-CN" },
			},
		]);

		const finish = screen.getByRole("button", { name: t("auth.finishSetup") });
		typeInto(/^密码/, "short");
		expect(screen.getByText(t("auth.passwordTooShort"))).toBeInTheDocument();
		typeInto(/^密码/, "correct horse");
		typeInto(/^确认密码/, "correct hose");
		typeInto(t("auth.totpCode"), "654321");
		expect(screen.getByText(t("auth.passwordMismatch"))).toBeInTheDocument();
		expect(finish).toBeDisabled();
		typeInto(/^确认密码/, "correct horse");
		expect(finish).toBeEnabled();
		fireEvent.click(finish);

		expect(await screen.findByText("CODE-A")).toBeInTheDocument();
		expect(calls[1]).toEqual({
			path: "/api/v1/auth/password/setup/finish",
			body: {
				enrollmentId: "enr-1",
				password: "correct horse",
				code: "654321",
			},
		});
	});

	it("恢复流程且不支持 WebAuthn：直接是密码路径，begin 不带令牌，完成后回首页", async () => {
		vi.mocked(browserSupportsWebAuthn).mockReturnValue(false);
		authState({ initialized: true, session: "recovery" });
		replies["/api/v1/auth/password/setup/begin"] = () =>
			Response.json(ENROLLMENT);
		replies["/api/v1/auth/password/setup/finish"] = () =>
			Response.json({
				me: { displayName: "owner", createdAt: 0, auth: { kind: "web" } },
			});
		mount("/setup", <SetupPage />);
		expect(
			await screen.findByRole("heading", { name: t("auth.rePasswordTitle") }),
		).toBeInTheDocument();
		expect(
			screen.queryByRole("button", { name: t("auth.usePasskeyInstead") }),
		).not.toBeInTheDocument();
		fireEvent.click(
			screen.getByRole("button", { name: t("auth.startPasswordSetup") }),
		);
		await screen.findByRole("img", { name: t("auth.totpQrLabel") });
		typeInto(/^密码/, "correct horse");
		typeInto(/^确认密码/, "correct horse");
		typeInto(t("auth.totpCode"), "111222");
		fireEvent.click(
			screen.getByRole("button", { name: t("auth.finishSetup") }),
		);
		expect(await screen.findByText("home")).toBeInTheDocument();
		await waitFor(() =>
			expect(calls.map((c) => c.path)).toEqual([
				"/api/v1/auth/password/setup/begin",
				"/api/v1/auth/password/setup/finish",
			]),
		);
		expect(calls[0]?.body).toEqual({});
	});
});
