/**
 * 桌面壳的连接页（M6 计划 4）：壳 `session.rs` 状态机的投影。外观与 `/login`、`/pair` 一致（共用 AuthCard）。
 * - connect：填服务器地址 → `launcher_connect`；错误按 `error.code` 给出原因与下一步。
 * - pairing：配对码（等宽大字 + 复制）、剩余有效时间、重新打开浏览器 / 取消。
 * - 启动 / connecting / connected：不再显示卡片，只举着启动画面（居中大品牌标 + 底部点阵扫光，lib/boot-splash.ts），
 *   主机名只给读屏；远程页面首帧是同一张启动画面，就绪后品牌标落到首页。进入其它步骤时品牌标飞进卡片。
 * - error：原因与建议、重试、更换服务器（先在本页确认）；`unreachable` 时壳在自动重连。
 * - confirmChange：确认移除这台设备在该服务器上的登录。
 * 每条命令都返回新的状态；壳也会经 `oryn:host` 事件主动推送（轮询批准、自动重连）。
 * 移动壳（M7 计划 4.8）：不提「Oryn Desktop」与桌面凭据库；地址旁有「扫码」（扫设置 → 设备里的二维码）；
 * pairing 的主按钮是「复制配对码并打开浏览器」；系统栏颜色跟随页面底色。
 * 二维码与 `oryn://pair` 链接给出的服务器只预填（confirmConnect：壳推来的，或本页扫码得到的），清楚显示主机名，
 * 用户点「连接」才发起连接（安全审查第 1 条：链接来源不可信，恶意服务器可以直接批准配对）。
 */
import {
	type FormEvent,
	type ReactNode,
	useEffect,
	useLayoutEffect,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { AuthCard } from "../components/AuthCard";
import { ChromeBar } from "../components/layout/WindowControls";
import { CopyButton } from "../components/ui/CopyButton";
import {
	Button,
	ErrorText,
	Field,
	Spinner,
	TextInput,
} from "../components/ui/primitives";
import { holdSplash } from "../lib/boot-splash";
import { copyToClipboard } from "../lib/clipboard";
import { applyDeviceGeometry } from "../lib/device-corners";
import { watchChrome } from "../lib/host-chrome";
import { scannedServer } from "../lib/pair-qr";
import { privacyPolicyUrl } from "../lib/privacy";
import {
	canScan,
	invoke,
	isMobilePlatform,
	LAUNCHER_ERROR_CODES,
	type LauncherError,
	type LauncherErrorCode,
	type LauncherInfo,
	type LauncherState,
	mobilePlatform,
	onInsets,
	onState,
	scanQr,
} from "./bridge";

/** 移动端另有措辞的错误码（原文提到桌面应用或系统凭据库）。 */
const MOBILE_ERROR_CODES = [
	"keyring",
	"server_too_old",
	"web_timeout",
] as const;
type MobileErrorCode = (typeof MOBILE_ERROR_CODES)[number];

/** 发出即忘的壳命令：拒绝只记日志。 */
function fire(cmd: string, args?: Record<string, unknown>) {
	invoke(cmd, args).catch((e) => console.warn(`[launcher] ${cmd} failed`, e));
}

/** URL 的主机部分（带端口）；解析不了时原样返回。 */
function hostOf(url: string): string {
	try {
		return new URL(url).host || url;
	} catch {
		return url;
	}
}

/** 已知错误码；壳以后新增的码按 unknown 处理。 */
function launcherErrorKey(code: string): LauncherErrorCode | "unknown" {
	return (LAUNCHER_ERROR_CODES as readonly string[]).includes(code)
		? (code as LauncherErrorCode)
		: "unknown";
}

/** 剩余时间 `m:ss`。 */
function formatRemaining(ms: number): string {
	const s = Math.max(0, Math.ceil(ms / 1000));
	return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
}

/** 原因（ErrorText）+ 下一步；壳的原文只放在悬停提示里备查。 */
function LauncherErrorText({
	error,
	mobile,
}: {
	error: LauncherError;
	mobile: boolean;
}) {
	const { t } = useTranslation();
	const key = launcherErrorKey(error.code);
	const mobileKey =
		mobile && (MOBILE_ERROR_CODES as readonly string[]).includes(key)
			? (key as MobileErrorCode)
			: null;
	return (
		<div className="flex flex-col gap-1" title={error.message || undefined}>
			<ErrorText
				error={
					mobileKey
						? t(`launcher.mobileError.${mobileKey}.reason`)
						: t(`launcher.error.${key}.reason`)
				}
			/>
			<p className="text-faint text-xs">
				{mobileKey
					? t(`launcher.mobileError.${mobileKey}.hint`)
					: t(`launcher.error.${key}.hint`)}
			</p>
		</div>
	);
}

/**
 * 连接前的隐私说明：移动端提示配对后会向 Oryn 推送网关登记这台设备；全平台给隐私政策链接。
 * 本地连接页不经远程页面的外链脚本：链接交给壳在系统浏览器打开，壳不允许时退回新窗口（桌面壳的 on_new_window 接管）。
 */
function PrivacyNote({ mobile }: { mobile: boolean }) {
	const { t, i18n } = useTranslation();
	return (
		<p className="mt-4 text-faint text-xs" data-testid="launcher-privacy">
			{mobile && <>{t("launcher.pushNotice")} </>}
			<a
				href={privacyPolicyUrl(i18n.language)}
				target="_blank"
				rel="noopener noreferrer"
				className="text-accent underline-offset-2 hover:underline"
				onClick={(e) => {
					e.preventDefault();
					const href = e.currentTarget.href;
					invoke("host_open_external", { url: href }).catch(() =>
						window.open(href, "_blank", "noopener"),
					);
				}}
			>
				{t("launcher.privacy")}
			</a>
		</p>
	);
}

function PairingCountdown({ expiresAt }: { expiresAt: number }) {
	const { t } = useTranslation();
	const [now, setNow] = useState(() => Date.now());
	useEffect(() => {
		const id = setInterval(() => setNow(Date.now()), 1000);
		return () => clearInterval(id);
	}, []);
	return (
		<span className="tabular-nums">
			{t("launcher.expiresIn", { time: formatRemaining(expiresAt - now) })}
		</span>
	);
}

/** 连接中：页面上只有可拖动的标题行，启动画面盖在上面；状态文字只给读屏。 */
function SplashStep({ label }: { label: string }): ReactNode {
	return (
		<div className="relative h-dvh">
			<ChromeBar />
			<p role="status" className="sr-only">
				{label}
			</p>
		</div>
	);
}

export function Launcher(): ReactNode {
	const { t, i18n } = useTranslation();
	const [info, setInfo] = useState<LauncherInfo | null>(null);
	const [state, setState] = useState<LauncherState | null>(null);
	const [url, setUrl] = useState("");
	const [busy, setBusy] = useState(false);
	/** 配对码没写进剪贴板：浏览器照常打开，本页说明要手动输入 */
	const [copyFailed, setCopyFailed] = useState(false);
	/** IPC 本身失败（不是壳给出的业务错误）。 */
	const [failure, setFailure] = useState<unknown>(null);
	/** 在错误页点了「更换服务器…」，等本页确认。 */
	const [confirmLocal, setConfirmLocal] = useState(false);
	/** 平台在页面生命周期内不变。 */
	const [mobile] = useState(() => isMobilePlatform());
	const [scannable] = useState(() => canScan());
	/** 扫码没成功：相机权限被拒 / 扫描失败（取消不算）。 */
	const [scanError, setScanError] = useState<"denied" | "failed" | null>(null);
	/** 本页扫码得到、等用户确认的服务器地址。 */
	const [proposed, setProposed] = useState<string | null>(null);

	// 移动壳：状态栏 / 导航栏颜色跟随页面底色；同步系统安全区与屏幕圆角
	useEffect(() => {
		if (!mobile) return;
		const offChrome = watchChrome(window, (c) =>
			fire("host_set_chrome", { dark: c.dark, color: c.color }),
		);
		const offInsets = onInsets((g) =>
			applyDeviceGeometry(document.documentElement, g, mobilePlatform()),
		);
		return () => {
			offChrome();
			offInsets();
		};
	}, [mobile]);

	useEffect(() => {
		let live = true;
		const off = onState((s) => setState(s));
		invoke<LauncherInfo>("launcher_state").then(
			(r) => {
				if (!live) return;
				setInfo(r);
				// 握手期间可能已收到换码、重试或配对结果；旧快照只补元数据。
				setState((current) => current ?? r.state);
				if (r.lang && r.lang !== i18n.language)
					void i18n.changeLanguage(r.lang);
			},
			(e) => {
				if (live) setFailure(e);
			},
		);
		return () => {
			live = false;
			off();
		};
	}, [i18n]);

	useEffect(() => {
		document.documentElement.lang = i18n.language;
	}, [i18n.language]);

	// 回到 connect（取消、过期、吊销）时预填壳记住的地址
	const prefill = state?.step === "connect" ? state.serverUrl : null;
	useEffect(() => {
		if (prefill) setUrl(prefill);
	}, [prefill]);

	// 启动画面：读到状态之前与连接中举着；其余步骤由 AuthCard 挂载时把品牌标接进卡片
	const splashing = state
		? !confirmLocal &&
			(state.step === "connecting" || state.step === "connected")
		: !failure;
	useLayoutEffect(() => {
		if (splashing) holdSplash();
	}, [splashing]);

	const run = async (cmd: string, args?: Record<string, unknown>) => {
		setBusy(true);
		setFailure(null);
		try {
			setState(await invoke<LauncherState>(cmd, args));
			setConfirmLocal(false);
		} catch (e) {
			setFailure(e);
		} finally {
			setBusy(false);
		}
	};

	const submit = (e: FormEvent) => {
		e.preventDefault();
		if (!url.trim() || busy) return;
		setScanError(null);
		void run("launcher_connect", { url: url.trim() });
	};

	/** 扫码：只把解析出的服务器预填进确认卡片，用户确认后才 `launcher_connect`。 */
	const scan = async () => {
		setScanError(null);
		setBusy(true);
		const r = await scanQr();
		setBusy(false);
		if (r.kind === "ok") {
			const server = scannedServer(r.content);
			setUrl(server);
			setProposed(server);
		} else if (r.kind === "denied" || r.kind === "failed") {
			if (r.kind === "failed") console.warn("[launcher] scan failed", r.error);
			setScanError(r.kind);
		}
	};

	/** 移动端：先把配对码放进剪贴板（手机浏览器里粘贴），再打开浏览器。 */
	const copyAndOpen = async (code: string) => {
		// 剪贴板不可用时仍打开浏览器：配对码就在本页上，说明没复制上、要手动输入
		setCopyFailed(!(await copyToClipboard(code)));
		await run("launcher_open_browser");
	};

	const footer = info && (
		<>
			{!mobile && info.tokenStore === "file" && (
				<p>{t("launcher.fileStore")}</p>
			)}
			<p className="font-mono">
				{t(mobile ? "launcher.versionMobile" : "launcher.version", {
					version: info.version,
				})}
			</p>
		</>
	);

	if (!state) {
		return failure ? (
			<AuthCard title={t("launcher.title.connecting")} footer={footer}>
				<ErrorText error={failure} />
			</AuthCard>
		) : (
			<SplashStep label={t("launcher.title.connecting")} />
		);
	}

	const server = hostOf(state.serverUrl);

	if (state.step === "confirmChange" || confirmLocal) {
		return (
			<AuthCard title={t("launcher.title.confirmChange")} footer={footer}>
				<p className="mb-4 text-muted text-sm">
					{t("launcher.changeHint", { host: server })}
				</p>
				<div className="flex flex-wrap gap-2">
					<Button
						variant="danger"
						pending={busy}
						data-testid="launcher-change-confirm"
						onClick={() =>
							void run("launcher_change_server", { confirm: true })
						}
					>
						{t("launcher.changeConfirm")}
					</Button>
					<Button
						variant="ghost"
						disabled={busy}
						onClick={() =>
							confirmLocal
								? setConfirmLocal(false)
								: void run("launcher_change_server", { confirm: false })
						}
					>
						{t("common.cancel")}
					</Button>
				</div>
				<div className="mt-3">
					<ErrorText error={failure} />
				</div>
			</AuthCard>
		);
	}

	const confirming =
		state.step === "confirmConnect"
			? state.serverUrl
			: state.step === "connect"
				? proposed
				: null;
	if (confirming !== null) {
		return (
			<AuthCard title={t("launcher.title.confirmConnect")} footer={footer}>
				<div
					data-testid="launcher-confirm"
					className="mb-3 flex items-center justify-center rounded-md bg-inset px-3 py-4"
				>
					<output
						data-testid="launcher-confirm-host"
						className="break-all font-mono font-semibold text-fg text-xl"
					>
						{hostOf(confirming)}
					</output>
				</div>
				<p className="mb-2 break-all font-mono text-faint text-xs">
					{t("launcher.confirmConnectFrom", { url: confirming })}
				</p>
				<p className="mb-4 text-muted text-sm">
					{t("launcher.confirmConnectHint")}
				</p>
				<div className="flex flex-wrap gap-2">
					<Button
						variant="primary"
						busy={busy}
						onClick={() => {
							setProposed(null);
							void run("launcher_connect", { url: confirming });
						}}
						data-testid="launcher-confirm-connect"
					>
						{t("launcher.connect")}
					</Button>
					<Button
						variant="ghost"
						disabled={busy}
						onClick={() => {
							setProposed(null);
							if (state.step === "confirmConnect") void run("launcher_cancel");
							else setUrl("");
						}}
						data-testid="launcher-confirm-cancel"
					>
						{t("common.cancel")}
					</Button>
				</div>
				<div className="mt-3">
					<ErrorText error={failure} />
				</div>
				<PrivacyNote mobile={mobile} />
			</AuthCard>
		);
	}

	if (state.step === "connect") {
		return (
			<AuthCard title={t("launcher.title.connect")} blink footer={footer}>
				<p className="mb-4 text-muted text-sm">
					{t(mobile ? "launcher.introMobile" : "launcher.intro")}
				</p>
				<form className="flex flex-col gap-3" onSubmit={submit}>
					<Field
						label={t("launcher.serverUrl")}
						hint={t("launcher.serverUrlHint")}
					>
						<span className="flex items-center gap-2">
							<TextInput
								autoFocus={!mobile}
								inputMode="url"
								autoComplete="url"
								autoCapitalize="off"
								spellCheck={false}
								placeholder="https://oryn.example.com"
								value={url}
								onChange={(e) => setUrl(e.target.value)}
								className="min-w-0 flex-1"
								data-testid="launcher-url"
							/>
							{scannable && (
								<Button
									icon="qr"
									pending={busy}
									onClick={() => void scan()}
									data-testid="launcher-scan"
								>
									{t("launcher.scan")}
								</Button>
							)}
						</span>
					</Field>
					<Button
						type="submit"
						variant="primary"
						busy={busy}
						disabled={!url.trim()}
						data-testid="launcher-connect"
					>
						{t("launcher.connect")}
					</Button>
					{scanError === "denied" && (
						<div className="flex flex-wrap items-center gap-2">
							<ErrorText error={t("launcher.scanDenied")} />
							<Button
								size="sm"
								onClick={() => fire("plugin:barcode-scanner|open_app_settings")}
							>
								{t("launcher.openSettings")}
							</Button>
						</div>
					)}
					{scanError === "failed" && (
						<ErrorText error={t("launcher.scanFailed")} />
					)}
					{state.error && (
						<LauncherErrorText error={state.error} mobile={mobile} />
					)}
					<ErrorText error={failure} />
				</form>
				<PrivacyNote mobile={mobile} />
			</AuthCard>
		);
	}

	if (state.step === "pairing") {
		return (
			<AuthCard title={t("launcher.title.pairing")} blink footer={footer}>
				<p className="mb-4 text-muted text-sm">
					{mobile
						? t("launcher.pairingMobile")
						: t("launcher.pairingHint", { host: hostOf(state.verifyUrl) })}
				</p>
				<div className="mb-2 flex items-center justify-center rounded-md bg-inset px-3 py-4">
					<output
						data-testid="launcher-code"
						aria-label={t("launcher.code")}
						className="select-all font-mono font-semibold text-2xl text-fg tracking-widest tabular-nums"
					>
						{state.code}
					</output>
				</div>
				<div className="mb-4 flex items-center justify-between gap-2 text-faint text-xs">
					<span className="inline-flex items-center gap-1.5">
						<Spinner size={11} />
						{t("launcher.waiting")}
						<span aria-hidden>·</span>
						<PairingCountdown expiresAt={state.expiresAt} />
					</span>
					<CopyButton text={state.code} label={t("common.copy")} />
				</div>
				{copyFailed && (
					<p role="alert" className="mb-4 text-warn text-xs">
						{t("launcher.copyFailed")}
					</p>
				)}
				<div className="flex flex-wrap gap-2">
					{mobile ? (
						<Button
							variant="primary"
							pending={busy}
							onClick={() => void copyAndOpen(state.code)}
							data-testid="launcher-open-browser"
						>
							{t("launcher.copyAndOpen")}
						</Button>
					) : (
						<Button
							pending={busy}
							onClick={() => void run("launcher_open_browser")}
							data-testid="launcher-open-browser"
						>
							{t("launcher.reopenBrowser")}
						</Button>
					)}
					<Button
						variant="ghost"
						disabled={busy}
						onClick={() => void run("launcher_cancel")}
					>
						{t("common.cancel")}
					</Button>
				</div>
				<div className="mt-3">
					<ErrorText error={failure} />
				</div>
			</AuthCard>
		);
	}

	if (state.step === "error") {
		return (
			<AuthCard title={t("launcher.title.error")} footer={footer}>
				<p className="mb-3 font-mono text-muted text-xs">{server}</p>
				<LauncherErrorText error={state.error} mobile={mobile} />
				{state.error.code === "unreachable" && (
					<p className="mt-2 inline-flex items-center gap-1.5 text-muted text-xs">
						<Spinner size={11} />
						{t("launcher.reconnecting")}
					</p>
				)}
				<div className="mt-4 flex flex-wrap gap-2">
					<Button
						variant="primary"
						busy={busy}
						data-testid="launcher-retry"
						onClick={() => void run("launcher_retry")}
					>
						{t("launcher.retry")}
					</Button>
					<Button
						variant="ghost"
						pending={busy}
						onClick={() => setConfirmLocal(true)}
					>
						{t("launcher.changeServer")}
					</Button>
				</div>
				<div className="mt-3">
					<ErrorText error={failure} />
				</div>
			</AuthCard>
		);
	}

	// connecting / connected：主窗口马上会离开本页
	return <SplashStep label={t("launcher.connectingTo", { host: server })} />;
}
