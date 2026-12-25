/**
 * 认证页：`/setup`（首次初始化 / 恢复后重新设置登录方式，展示 10 个恢复码；没有链接或已经登录时说明该怎么办）、
 * `/login`（可发现凭据登录、密码 + TOTP、恢复码；还没初始化时说明去哪里拿链接）、
 * `/pair`（批准 CLI / 原生 App 的设备配对码）。WebAuthn 仪式：begin 返回 `{ceremonyId, options}`，finish 回传。
 * 密码 + TOTP 是 Passkey 之外的另一种登录方式：浏览器不支持 WebAuthn 时直接展示它。
 */
import {
	browserSupportsWebAuthn,
	type PublicKeyCredentialCreationOptionsJSON,
	type PublicKeyCredentialRequestOptionsJSON,
	startAuthentication,
	startRegistration,
} from "@simplewebauthn/browser";
import { useQueryClient } from "@tanstack/react-query";
import { type ReactNode, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, useLocation, useNavigate, useSearchParams } from "react-router";
import {
	authStateKey,
	regenerateRecoveryCodes,
	useAuthState,
	usePasskeys,
} from "../api/auth-queries";
import { ApiError, api, type Schemas, unwrap } from "../api/client";
import { qk, useMe } from "../api/queries";
import { AuthCard } from "../components/AuthCard";
import { PairApproval } from "../components/PairApproval";
import {
	isTotpCode,
	PasswordEnrollFields,
	TotpCodeInput,
	usePasswordEnrollForm,
} from "../components/PasswordTotp";
import {
	RecoveryCodeList,
	SaveRecoveryCodes,
} from "../components/RecoveryCodes";
import { useEnsureVerified } from "../components/settings/reauth";
import { CommandLine } from "../components/ui/CommandLine";
import { Callout } from "../components/ui/data";
import { Icon } from "../components/ui/icons";
import {
	Button,
	ErrorText,
	Field,
	TextInput,
} from "../components/ui/primitives";
import { LoadError, Skeleton } from "../components/ui/QueryState";
import { detectLocale } from "../i18n";
import { host } from "../lib/host";
import { leaveNow } from "../lib/leave-page";
import { openInAppUrl } from "../lib/open-in-app";
import { passkeyPrompt, unwrapOptions } from "../lib/webauthn";
import { onSignedInElsewhere } from "../state/ask-session";

/** 初始化令牌放在 URL 片段（`/setup#token=ost_…`），不进反代访问日志。 */
export function setupTokenFromHash(hash: string): string | undefined {
	return new URLSearchParams(hash.replace(/^#/, "")).get("token") || undefined;
}

/** 次要入口（改用另一种方式）的文字按钮 */
function SwitchLink({
	onClick,
	children,
}: {
	onClick: () => void;
	children: ReactNode;
}) {
	return (
		<button
			type="button"
			className="text-muted text-xs hover:text-fg"
			onClick={onClick}
		>
			{children}
		</button>
	);
}

/** 登录、初始化被限流时说的是「试得太多」，不是笼统的请求过多。 */
function SignInError({ error }: { error: unknown }): ReactNode {
	const { t } = useTranslation();
	if (error instanceof ApiError && error.code === "rate_limited")
		return (
			<p role="alert" className="text-err text-sm">
				{error.retryAfter
					? t("auth.tooManyAfter", { s: error.retryAfter })
					: t("auth.tooMany")}
			</p>
		);
	return <ErrorText error={error} />;
}

/** 去哪里拿初始化链接。命令由服务端按它自己的启动方式给出，照抄就能用。 */
function SetupLinkHelp({ command }: { command?: string }): ReactNode {
	const { t } = useTranslation();
	return (
		<div className="flex flex-col gap-2 text-muted text-sm">
			<p>{t("auth.setupLinkWhere")}</p>
			{command && (
				<>
					<p>{t("auth.setupLinkCommand")}</p>
					<CommandLine text={command} label={t("auth.copyCommand")} />
				</>
			)}
		</div>
	);
}

/** 还没有所有者，又没带初始化链接：登录和初始化都做不了，说明下一步。 */
function NotInitialized({ command }: { command?: string }): ReactNode {
	const { t } = useTranslation();
	return (
		<AuthCard title={t("auth.notInitializedTitle")} blink>
			<SetupLinkHelp command={command} />
		</AuthCard>
	);
}

/** 恢复码只显示这一次：离开前要主人点「已经保存好」，刷新、关页面、后退都先问。 */
function RecoveryCodesCard({ codes }: { codes: string[] }): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	return (
		<AuthCard title={t("auth.recoveryCodesTitle")}>
			<p className="mb-3 text-muted text-sm">{t("auth.recoveryCodesHint")}</p>
			<RecoveryCodeList codes={codes} />
			<div className="mt-3 flex flex-wrap items-center justify-between gap-2">
				<SaveRecoveryCodes codes={codes} />
				<Button
					variant="primary"
					onClick={() => leaveNow(() => navigate("/", { replace: true }))}
				>
					{t("auth.savedContinue")}
				</Button>
			</div>
		</AuthCard>
	);
}

/** 已经登录却停在 `/setup`：多半是恢复码页刷新过。码不能再显示，给出重新生成的入口。 */
function AlreadySignedIn({
	onCodes,
}: {
	onCodes: (codes: string[]) => void;
}): ReactNode {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const navigate = useNavigate();
	const [webauthn] = useState(() => browserSupportsWebAuthn());
	// 重新验证按可用的方式来（me），刚登录过的不用再验证（列表里的有效期）
	const me = useMe();
	const passkeys = usePasskeys();
	const { ensureVerified, dialog } = useEnsureVerified(webauthn);
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState<unknown>(null);
	const regenerate = async () => {
		setBusy(true);
		setError(null);
		try {
			if (await ensureVerified()) onCodes(await regenerateRecoveryCodes(qc));
		} catch (e) {
			// 在系统提示里取消不算错误
			if (!(e instanceof Error && e.name === "NotAllowedError")) setError(e);
		} finally {
			setBusy(false);
		}
	};
	return (
		<AuthCard title={t("auth.alreadySetUpTitle")}>
			<p className="mb-4 text-muted text-sm">{t("auth.codesGone")}</p>
			<div className="flex flex-col gap-3">
				<Button
					variant="primary"
					disabled={busy}
					onClick={() => navigate("/", { replace: true })}
				>
					{t("auth.enter")}
				</Button>
				<Button
					busy={busy}
					disabled={me.isPending || passkeys.isPending}
					onClick={() => void regenerate()}
				>
					{t("auth.regenerateCodes")}
				</Button>
				<ErrorText error={error} />
			</div>
			{dialog}
		</AuthCard>
	);
}

export function SetupPage(): ReactNode {
	const { t } = useTranslation();
	const [token, setToken] = useState(() =>
		setupTokenFromHash(window.location.hash),
	);
	// 读到令牌后从地址栏抹掉片段（不留在历史记录与截图里）。停在这一页时又贴了新链接只会触发 hashchange，不重新加载
	useEffect(() => {
		const take = () => {
			const next = setupTokenFromHash(window.location.hash);
			if (!next) return;
			setToken(next);
			window.history.replaceState(
				window.history.state,
				"",
				window.location.pathname + window.location.search,
			);
		};
		take();
		window.addEventListener("hashchange", take);
		return () => window.removeEventListener("hashchange", take);
	}, []);
	const state = useAuthState();
	const [codes, setCodes] = useState<string[] | null>(null);
	const s = state.data;

	if (codes) return <RecoveryCodesCard codes={codes} />;
	// 带着链接来的不等状态，直接给出表单
	if (!s && !token)
		return (
			<AuthCard title={t("auth.setupTitle")} blink>
				{state.isError ? (
					<LoadError query={state} />
				) : (
					<Skeleton variant="block" height={120} />
				)}
			</AuthCard>
		);
	if (s?.session === "web") return <AlreadySignedIn onCodes={setCodes} />;
	if (s && !s.initialized && !token)
		return <NotInitialized command={s.setupCommand} />;
	if (s?.initialized && s.session === "none")
		return (
			<AuthCard title={t("auth.alreadyInitializedTitle")} blink>
				<p className="mb-3 text-muted text-sm">
					{t("auth.alreadyInitialized")}
				</p>
				<Link
					className="text-accent text-sm underline underline-offset-3"
					to="/login"
				>
					{t("auth.loginTitle")}
				</Link>
			</AuthCard>
		);
	// 恢复流程凭会话 Cookie，不带令牌
	return (
		<Enroll
			key={token}
			token={s?.session === "recovery" ? undefined : token}
			setupCommand={s?.setupCommand}
			onCodes={setCodes}
		/>
	);
}

/** 设置登录方式：首次初始化（带令牌），或用恢复码登录之后。 */
function Enroll({
	token,
	setupCommand,
	onCodes,
}: {
	token: string | undefined;
	setupCommand?: string;
	onCodes: (codes: string[]) => void;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const navigate = useNavigate();
	const qc = useQueryClient();
	const [webauthn] = useState(() => browserSupportsWebAuthn());
	const [method, setMethod] = useState<"passkey" | "password">(() =>
		webauthn ? "passkey" : "password",
	);
	const [name, setName] = useState(() => navigator.platform || "Passkey");
	const [enrollment, setEnrollment] = useState<
		Schemas["TotpEnrollment"] | null
	>(null);
	const form = usePasswordEnrollForm();
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState<unknown>(null);
	// 首次初始化时把页面正显示的语言记为全局语言，登录之后不会突然换掉
	const entry = token ? { token, language: detectLocale([i18n.language]) } : {};

	const attempt = async (fn: () => Promise<void>) => {
		setBusy(true);
		setError(null);
		try {
			await fn();
		} catch (e) {
			setError(e);
		} finally {
			setBusy(false);
		}
	};

	/** 两种方式完成后相同：首次初始化展示恢复码，恢复流程回首页。 */
	const finished = async (res: Schemas["AuthSetupFinishResponse"]) => {
		await qc.invalidateQueries({ queryKey: qk.me });
		if (res.recoveryCodes && res.recoveryCodes.length > 0)
			onCodes(res.recoveryCodes);
		else navigate("/");
	};

	const register = () =>
		attempt(async () => {
			const begin = await unwrap(
				api.POST("/api/v1/auth/setup/begin", {
					body: { ...entry, name },
				}),
			);
			const credential = await passkeyPrompt(() =>
				startRegistration({
					optionsJSON: unwrapOptions<PublicKeyCredentialCreationOptionsJSON>(
						begin.options,
					),
				}),
			);
			await finished(
				await unwrap(
					api.POST("/api/v1/auth/setup/finish", {
						body: {
							ceremonyId: begin.ceremonyId,
							credential: credential as unknown as Record<string, unknown>,
						},
					}),
				),
			);
		});

	const beginPassword = () =>
		attempt(async () => {
			setMethod("password");
			setEnrollment(
				await unwrap(
					api.POST("/api/v1/auth/password/setup/begin", {
						body: entry,
					}),
				),
			);
		});

	const finishPassword = () => {
		if (!enrollment || !form.valid) return;
		void attempt(async () => {
			await finished(
				await unwrap(
					api.POST("/api/v1/auth/password/setup/finish", {
						body: {
							enrollmentId: enrollment.enrollmentId,
							password: form.password,
							code: form.code,
						},
					}),
				),
			);
		});
	};

	const failure = (
		<>
			<SignInError error={error} />
			{error instanceof ApiError && error.code === "setup_token_invalid" && (
				<SetupLinkHelp command={setupCommand} />
			)}
			{error instanceof ApiError &&
				error.code === "recovery_session_expired" && (
					<Link
						className="text-accent text-sm underline underline-offset-3"
						to="/login"
					>
						{t("auth.backToLogin")}
					</Link>
				)}
		</>
	);

	if (method === "password") {
		return (
			<AuthCard
				title={token ? t("auth.setupTitle") : t("auth.rePasswordTitle")}
			>
				<p className="mb-4 text-muted text-sm">
					{token ? t("auth.passwordSetupHint") : t("auth.rePasswordHint")}
				</p>
				<div className="flex flex-col gap-3">
					{enrollment ? (
						<form
							className="flex flex-col gap-3"
							onSubmit={(e) => {
								e.preventDefault();
								finishPassword();
							}}
						>
							<PasswordEnrollFields enrollment={enrollment} form={form} />
							<Button
								type="submit"
								variant="primary"
								busy={busy}
								disabled={!form.valid}
							>
								{t("auth.finishSetup")}
							</Button>
						</form>
					) : (
						<Button
							variant="primary"
							busy={busy}
							onClick={() => void beginPassword()}
						>
							{t("auth.startPasswordSetup")}
						</Button>
					)}
					{webauthn && (
						<SwitchLink
							onClick={() => {
								setMethod("passkey");
								setEnrollment(null);
								setError(null);
							}}
						>
							{t("auth.usePasskeyInstead")}
						</SwitchLink>
					)}
					{failure}
				</div>
			</AuthCard>
		);
	}

	return (
		<AuthCard title={token ? t("auth.setupTitle") : t("auth.reRegisterTitle")}>
			<p className="mb-4 text-muted text-sm">
				{token ? t("auth.setupHint") : t("auth.reRegisterHint")}
			</p>
			<div className="flex flex-col gap-3">
				<Field label={t("auth.passkeyName")}>
					<TextInput value={name} onChange={(e) => setName(e.target.value)} />
				</Field>
				<Button variant="primary" busy={busy} onClick={() => void register()}>
					{t("auth.createPasskey")}
				</Button>
				<SwitchLink onClick={() => void beginPassword()}>
					{t("auth.usePasswordInstead")}
				</SwitchLink>
				{failure}
			</div>
		</AuthCard>
	);
}

/** 整页跳转（测试里替换）：服务端端点不在 SPA 路由里，不能走 `navigate`。 */
export const fullPage = {
	replace(url: string): void {
		window.location.replace(url);
	},
};

/**
 * 登录成功后的去处：`/portal/auth?…`（portal 握手的主域名端点，计划 M4 4.3）整页跳转到服务端，
 * 由它签发一次性码并回跳 portal 主机；其余站内路径（连同查询串，例如 PWA 分享的 `/intake?pwa=…`）走路由内跳转，
 * 非站内路径（含 `//` 开头的协议相对地址）回首页。
 */
export function goAfterLogin(
	next: string,
	navigate: (to: string, opts: { replace: boolean }) => void,
): void {
	if (next.startsWith("/portal/auth?")) fullPage.replace(next);
	else
		navigate(next.startsWith("/") && !next.startsWith("//") ? next : "/", {
			replace: true,
		});
}

export function LoginPage(): ReactNode {
	const { t } = useTranslation();
	const [params] = useSearchParams();
	const navigate = useNavigate();
	const qc = useQueryClient();
	const next = params.get("next") || "/";
	// 用着用着过期了才会带上（AppShell）；第一次打开、主动退出都没有
	const expired = useLocation().state?.expired === true;
	const auth = useAuthState(true);
	const [webauthn] = useState(() => browserSupportsWebAuthn());
	const [pending, setPending] = useState<
		"passkey" | "password" | "recovery" | null
	>(null);
	const [error, setError] = useState<unknown>(null);
	const [passwordOpen, setPasswordOpen] = useState(!webauthn);
	const [password, setPassword] = useState("");
	const [code, setCode] = useState("");
	const [recovery, setRecovery] = useState<string | null>(null);
	const busy = pending !== null;

	// 另一个标签页登录好了：这里也回到原来的页面。只认「刚才没登录、现在登录了」——一打开就带着会话的不自动跳，
	// 否则会话有效却被送来登录页时会来回跳
	const { refetch } = auth;
	useEffect(() => onSignedInElsewhere(() => void refetch()), [refetch]);
	const signedOut = useRef(false);
	const session = auth.isFetchedAfterMount ? auth.data?.session : undefined;
	useEffect(() => {
		if (!session) return;
		if (session !== "web") signedOut.current = true;
		else if (signedOut.current && !busy) {
			signedOut.current = false;
			// 缓存里的身份还是过期那次的 401：不清掉，回去的页面会立刻又被送回来
			qc.removeQueries({ queryKey: qk.me });
			goAfterLogin(next, navigate);
		}
	}, [session, busy, qc, next, navigate]);

	const attempt = async (
		kind: "passkey" | "password" | "recovery",
		fn: () => Promise<void>,
	) => {
		setPending(kind);
		setError(null);
		try {
			await fn();
		} catch (e) {
			setError(e);
		} finally {
			setPending(null);
		}
	};

	const login = () =>
		attempt("passkey", async () => {
			const begin = await unwrap(api.POST("/api/v1/auth/login/begin"));
			const credential = await passkeyPrompt(() =>
				startAuthentication({
					optionsJSON: unwrapOptions<PublicKeyCredentialRequestOptionsJSON>(
						begin.options,
					),
				}),
			);
			await unwrap(
				api.POST("/api/v1/auth/login/finish", {
					body: {
						ceremonyId: begin.ceremonyId,
						credential: credential as unknown as Record<string, unknown>,
					},
				}),
			);
			await qc.invalidateQueries({ queryKey: qk.me });
			goAfterLogin(next, navigate);
		});

	const passwordValid = password !== "" && isTotpCode(code);
	const submitPassword = () => {
		if (!passwordValid) return;
		void attempt("password", async () => {
			try {
				await unwrap(
					api.POST("/api/v1/auth/password/login", {
						body: { password, code },
					}),
				);
			} catch (e) {
				// 同一个验证码只能用一次：失败后清空，等验证器 App 上的下一个
				setCode("");
				throw e;
			}
			await qc.invalidateQueries({ queryKey: qk.me });
			goAfterLogin(next, navigate);
		});
	};

	const submitRecovery = () => {
		if (!recovery?.trim()) return;
		void attempt("recovery", async () => {
			await unwrap(
				api.POST("/api/v1/auth/recovery", { body: { code: recovery.trim() } }),
			);
			// 缓存的状态还是「没有会话」，初始化页会据此说「已经初始化过」
			await qc.cancelQueries({ queryKey: authStateKey });
			qc.setQueryData<Schemas["AuthState"]>(authStateKey, {
				initialized: true,
				session: "recovery",
			});
			navigate("/setup");
		});
	};

	const passkeyButton = webauthn && (
		<Button
			variant={passwordOpen ? "secondary" : "primary"}
			busy={pending === "passkey"}
			disabled={busy}
			onClick={() => void login()}
		>
			{t("auth.loginWithPasskey")}
		</Button>
	);

	if (auth.data && !auth.data.initialized)
		return <NotInitialized command={auth.data.setupCommand} />;

	return (
		<AuthCard title={t("auth.loginTitle")} blink>
			<div className="flex flex-col gap-3">
				{expired && (
					<Callout tone="warn" title={t("auth.expiredTitle")}>
						{t("auth.expiredBody")}
					</Callout>
				)}
				{passwordOpen ? (
					<>
						<form
							className="flex flex-col gap-3"
							onSubmit={(e) => {
								e.preventDefault();
								submitPassword();
							}}
						>
							<Field label={t("auth.password")}>
								<TextInput
									type="password"
									autoFocus
									autoComplete="current-password"
									value={password}
									onChange={(e) => setPassword(e.target.value)}
								/>
							</Field>
							<TotpCodeInput value={code} onChange={setCode} />
							<Button
								type="submit"
								variant="primary"
								busy={pending === "password"}
								disabled={busy || !passwordValid}
							>
								{t("auth.loginWithPassword")}
							</Button>
						</form>
						{passkeyButton}
					</>
				) : (
					<>
						{passkeyButton}
						<SwitchLink onClick={() => setPasswordOpen(true)}>
							{t("auth.usePassword")}
						</SwitchLink>
					</>
				)}
				{recovery === null ? (
					<SwitchLink onClick={() => setRecovery("")}>
						{t("auth.useRecoveryCode")}
					</SwitchLink>
				) : (
					<form
						className="flex flex-col gap-2"
						onSubmit={(e) => {
							e.preventDefault();
							submitRecovery();
						}}
					>
						<Field label={t("auth.recoveryCode")}>
							<TextInput
								autoFocus
								value={recovery}
								onChange={(e) => setRecovery(e.target.value)}
							/>
						</Field>
						<Button
							type="submit"
							busy={pending === "recovery"}
							disabled={busy || !recovery.trim()}
						>
							{t("auth.recover")}
						</Button>
					</form>
				)}
				<SignInError error={error} />
				{/* 扫二维码到了手机浏览器的登录页（M52）：装了 App 的直接在 App 里打开要去的页面；已在壳里时不显示 */}
				{host.kind === "web" && (
					<a
						href={openInAppUrl(next)}
						className="inline-flex items-center justify-center gap-1.5 text-muted text-xs hover:text-fg"
					>
						<Icon name="device" size={12} aria-hidden />
						{t("openInApp.action")}
					</a>
				)}
			</div>
		</AuthCard>
	);
}

export function PairPage(): ReactNode {
	const { t } = useTranslation();
	const me = useMe();
	if (me.isPending) {
		return (
			<AuthCard title={t("pair.title")} blink>
				<Skeleton variant="block" height={120} />
			</AuthCard>
		);
	}
	// 只有 401 才是没登录；断网、服务出错时给重试，不让人去重新登录
	if (me.isError && !(me.error instanceof ApiError && me.error.status === 401))
		return (
			<AuthCard title={t("pair.title")} blink>
				<LoadError query={me} />
			</AuthCard>
		);
	if (me.isError) {
		return (
			<AuthCard title={t("pair.title")} blink>
				<p className="mb-3 text-muted text-sm">{t("pair.loginFirst")}</p>
				<Link
					className="text-accent text-sm underline underline-offset-3"
					to={`/login?next=${encodeURIComponent("/pair")}`}
				>
					{t("auth.loginTitle")}
				</Link>
			</AuthCard>
		);
	}
	return (
		<AuthCard title={t("pair.title")} blink>
			<p className="mb-3 text-muted text-sm">{t("pair.hint")}</p>
			<PairApproval />
		</AuthCard>
	);
}
