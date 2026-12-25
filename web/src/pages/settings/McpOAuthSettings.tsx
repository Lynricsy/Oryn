/**
 * 设置 → MCP 授权（M43）：全局与各项目 `mcp.json` 里标了 OAuth 的 HTTP / SSE 服务器，由控制面统一授权，
 * 令牌只存在控制面，经出站代理注入，不进任何 orb。按规范 URL 合并，每台服务器一行：
 * - 标题是服务器 URL；说明是引用来源（全局 / 项目名 · 服务器名）；行尾是状态、「授权 / 重新授权」与 ⋯（登记客户端、断开）。
 * - 行下方：scope、令牌到期时间、客户端来源、最近错误；`clientSecretIgnored` 时提示改到这里登记。
 * - 「授权」POST 后用 `openAuthorizeUrl` 打开返回的地址（网页新标签页，桌面 / 移动壳交给系统浏览器），并留一个手动打开的链接。
 * - 手动回调（授权结果 `manual`：主人选了手动粘贴、没配 public_url，或授权服务器不接受公网回调）：回调落在该服务器专属的
 *   `http://127.0.0.1:47823/oryn/mcp/oauth/callback/<key>`，浏览器停在打不开的本机页面。授权的同时弹出「粘贴回调链接」
 *   对话框，主人把地址栏的完整链接贴回来经 `finishMcpOAuthManual` 完成；可改正后重贴的错误留在对话框里，
 *   `state_invalid` 给「重新授权」。对话框关掉后，行里留一个「粘贴回调链接」入口直到授权完成。
 * - 「登记客户端」对话框：Client ID + 密码型 Client Secret（已有时显示「已设置」，留空保留原值）；清空 Client ID = 清除登记；
 *   回调方式（自动 / 手动粘贴）及所选方式对应的回调地址（在授权服务器登记客户端时要填），只改回调方式也能保存。
 * 公网回调带着 `?authorized=<key>` 或 `?error=<code>` 回到本页：`McpOAuthNotice` 显示结果并清掉 query。
 */
import { type ReactNode, useEffect, useId, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate, useSearchParams } from "react-router";
import { ApiError } from "../../api/client";
import {
	type McpOAuthCallbackMode,
	type McpOAuthServer,
	type McpOAuthStatus,
	type McpServerRef,
	openAuthorizeUrl,
	useAuthorizeMcpOAuthServer,
	useDisconnectMcpOAuthServer,
	useFinishMcpOAuthManual,
	useMcpOAuthServers,
	usePutMcpOAuthClient,
} from "../../api/mcp-oauth-queries";
import { useProjects } from "../../api/queries";
import { GroupNote } from "../../components/settings/agent-config-ui";
import { CopyButton } from "../../components/ui/CopyButton";
import { Callout, type Tone } from "../../components/ui/data";
import { Icon } from "../../components/ui/icons";
import {
	Button,
	Dialog,
	ErrorText,
	IconButton,
	Menu,
	Radio,
	Spinner,
	TextInput,
} from "../../components/ui/primitives";
import {
	FormField,
	Group,
	GroupList,
	GroupPanel,
	GroupRow,
	StatusText,
} from "../../components/ui/workbench";
import { confirmAction } from "../../lib/confirm";
import { useDialogDraft } from "../../lib/dialog-draft";
import { formatDateTime } from "../../lib/format";

/** 授权接口、手动回调与公网回调带回来的错误码里有专门文案的；其余显示带错误码的通用文案。 */
const KNOWN_ERRORS = [
	"state_invalid",
	"token_exchange_failed",
	"access_denied",
	"discovery_failed",
	"oauth_client_required",
	"oauth_registration_failed",
	"callback_invalid",
	"issuer_mismatch",
	"not_found",
] as const;

type KnownError = (typeof KNOWN_ERRORS)[number];

/** 后端 message 带具体原因（授权服务器的拒绝理由、回调链接哪里不对）的错误码：文案后附上原文。 */
const DETAILED_ERRORS: Partial<Record<KnownError, true>> = {
	oauth_registration_failed: true,
	callback_invalid: true,
	issuer_mismatch: true,
	access_denied: true,
};

function knownError(code: string): KnownError | null {
	return (KNOWN_ERRORS as readonly string[]).includes(code)
		? (code as KnownError)
		: null;
}

/** 接口错误里的已知错误码与（需要附上的）后端原因。 */
function knownApiError(
	error: unknown,
): { code: KnownError; detail?: string } | null {
	if (!(error instanceof ApiError)) return null;
	const code = knownError(error.code);
	if (!code) return null;
	const detail =
		DETAILED_ERRORS[code] && error.message !== error.code
			? error.message
			: undefined;
	return { code, detail };
}

export const STATUS_TONE: Record<McpOAuthStatus, Tone> = {
	unauthorized: "neutral",
	ok: "ok",
	reauth: "warn",
};

/** 在 `mcp.json` 里标记 OAuth 服务器的示例（空列表时给出）。 */
const EXAMPLE = `{
  "mcpServers": {
    "notion": {
      "type": "http",
      "url": "https://mcp.notion.com/mcp",
      "oauth": {}
    }
  }
}`;

type Notice = { tone: "err"; code: string } | { tone: "ok"; key: string };

/** 从回调 query 读出要显示的结果（纯函数）。 */
export function mcpCallbackNotice(params: URLSearchParams): Notice | null {
	const code = params.get("error");
	if (code) return { tone: "err", code };
	const key = params.get("authorized");
	if (key) return { tone: "ok", key };
	return null;
}

/** 授权失败的文案：已知错误码用语言包（有后端原因时附在后面），其余带上错误码。 */
function ErrorCodeText({
	code,
	detail,
}: {
	code: string;
	detail?: string;
}): ReactNode {
	const { t } = useTranslation();
	const known = knownError(code);
	if (!known) return t("mcpOAuth.error.unknown", { code });
	const text = t(`mcpOAuth.error.${known}`);
	return detail ? `${text} ${t("mcpOAuth.errorDetail", { detail })}` : text;
}

/** 授权接口与手动回调的错误：带已知错误码的用专门文案，其余交给通用的 `ErrorText`。 */
export function McpAuthorizeError({ error }: { error: unknown }): ReactNode {
	if (!error) return null;
	const known = knownApiError(error);
	if (!known) return <ErrorText error={error} />;
	return (
		<p role="alert" className="flex items-start gap-1.5 text-err text-sm">
			<Icon name="alert" size={13} className="mt-[3px] shrink-0" />
			<span className="min-w-0 break-words">
				<ErrorCodeText code={known.code} detail={known.detail} />
			</span>
		</p>
	);
}

/** 授权回调结果（?authorized= / ?error=）：只在进入页面时读一次，随后清掉 query，提示留在本地状态里。放在页首。 */
export function McpOAuthNotice(): ReactNode {
	const { t } = useTranslation();
	const servers = useMcpOAuthServers().data?.servers;
	const [params] = useSearchParams();
	const navigate = useNavigate();
	const [notice] = useState(() => mcpCallbackNotice(params));
	const handled = useRef(false);
	useEffect(() => {
		if (handled.current) return;
		handled.current = true;
		if ([...params.keys()].length > 0)
			navigate("/settings/mcp", { replace: true });
	}, [params, navigate]);
	if (!notice) return null;
	if (notice.tone === "err")
		return (
			<div data-testid="mcp-oauth-notice">
				<Callout tone="err" role="alert">
					<ErrorCodeText code={notice.code} />
				</Callout>
			</div>
		);
	const url = servers?.find((s) => s.key === notice.key)?.serverUrl;
	return (
		<div data-testid="mcp-oauth-notice">
			<Callout tone="ok" role="status">
				{url
					? t("mcpOAuth.notice.authorized", { url })
					: t("mcpOAuth.notice.authorizedAny")}
			</Callout>
		</div>
	);
}

/** 引用来源：全局 · 名字 / 项目名 · 名字（项目不在未归档列表里时显示项目 id）。 */
function useRefLabel(): (ref: McpServerRef) => string {
	const { t } = useTranslation();
	const projects = useProjects();
	return (ref) => {
		if (ref.layer === "global")
			return t("mcpOAuth.ref.global", { name: ref.name });
		const project =
			projects.data?.projects.find((p) => p.id === ref.projectId)?.name ??
			ref.projectId ??
			"";
		return t("mcpOAuth.ref.project", { project, name: ref.name });
	};
}

/**
 * 手动回调：主人在授权服务器同意后，把停在 loopback 地址上的浏览器地址栏链接粘贴回来。
 * `callback_invalid` 等可改正的错误留在对话框里重贴；`state_invalid`（过期或已用）给「重新授权」。
 * 设置页的行与全局助手的 MCP 授权卡（`UiRequestCard`）共用。
 */
export function ManualCallbackDialog({
	mcpKey,
	redirectUri,
	onClose,
	onDone,
	onRestart,
}: {
	mcpKey: string;
	/** 这次授权的 loopback 回调地址（授权结果的 `redirectUri`） */
	redirectUri: string;
	onClose: () => void;
	onDone: () => void;
	onRestart: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const formId = useId();
	const finish = useFinishMcpOAuthManual();
	const [link, setLink] = useState("");
	const value = link.trim();
	const expired = knownApiError(finish.error)?.code === "state_invalid";
	return (
		<Dialog
			open
			onClose={onClose}
			title={t("mcpOAuth.manual.title")}
			footer={
				<>
					<Button variant="ghost" onClick={onClose}>
						{t("common.cancel")}
					</Button>
					{expired ? (
						<Button variant="primary" onClick={onRestart}>
							{t("mcpOAuth.manual.restart")}
						</Button>
					) : (
						<Button
							type="submit"
							form={formId}
							variant="primary"
							busy={finish.isPending}
							disabled={value === ""}
						>
							{t("mcpOAuth.manual.submit")}
						</Button>
					)}
				</>
			}
		>
			<form
				id={formId}
				className="flex flex-col gap-4"
				data-testid="mcp-oauth-manual"
				onSubmit={(e) => {
					e.preventDefault();
					if (value === "" || finish.isPending || expired) return;
					finish.mutate(
						{ key: mcpKey, callbackUrl: value },
						{ onSuccess: onDone },
					);
				}}
			>
				<p className="text-[13px] text-muted">{t("mcpOAuth.manual.intro")}</p>
				<div className="flex flex-col gap-1 text-xs/normal text-muted">
					<span>{t("mcpOAuth.manual.redirect")}</span>
					<span
						data-testid="mcp-oauth-manual-redirect"
						className="break-all font-mono text-fg"
					>
						{redirectUri}
					</span>
				</div>
				<FormField label={t("mcpOAuth.manual.link")}>
					{(p) => (
						<TextInput
							{...p}
							autoComplete="off"
							spellCheck={false}
							placeholder={`${redirectUri}?code=…&state=…`}
							value={link}
							onChange={(e) => setLink(e.target.value)}
						/>
					)}
				</FormField>
				<McpAuthorizeError error={finish.error} />
			</form>
		</Dialog>
	);
}

/** 回调方式单选的一项：标题是读屏名，说明另起一行。 */
function CallbackOption({
	name,
	value,
	mode,
	onChange,
	label,
	hint,
}: {
	name: string;
	value: McpOAuthCallbackMode;
	mode: McpOAuthCallbackMode;
	onChange: (mode: McpOAuthCallbackMode) => void;
	label: string;
	hint: string;
}): ReactNode {
	return (
		<div className="flex flex-col gap-0.5">
			{/* biome-ignore lint/a11y/noLabelWithoutControl: 控件为 Radio 组件（内含原生 input） */}
			<label className="flex cursor-pointer items-center gap-2 text-fg text-sm">
				<Radio
					name={name}
					value={value}
					checked={mode === value}
					onChange={() => onChange(value)}
				/>
				<span>{label}</span>
			</label>
			<p className="pl-6 text-faint text-xs">{hint}</p>
		</div>
	);
}

function ClientDialog({
	server,
	onClose,
}: {
	server: McpOAuthServer;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const formId = useId();
	const modeName = useId();
	const put = usePutMcpOAuthClient();
	const owner = server.client?.source === "owner" ? server.client : undefined;
	const [clientId, setClientId] = useState(owner?.clientId ?? "");
	const [secret, setSecret] = useState("");
	const [mode, setMode] = useState(server.callback.mode);
	const draft = { clientId, secret, mode };
	const [opened] = useState(draft);
	const { dirty, leave } = useDialogDraft(draft, opened, onClose);
	const id = clientId.trim();
	const modeChanged = mode !== server.callback.mode;
	// 没有登记时必须填 Client ID；已登记时清空 = 清除登记；只改回调方式也能保存（clientId 空串对非主人登记是空操作）
	const valid = id !== "" || owner !== undefined || modeChanged;
	const secretKept = owner?.hasSecret === true && id === owner.clientId;
	const { publicRedirectUri, loopbackRedirectUri } = server.callback;
	// 自动方式没有公网回调地址（没配 public_url）时同样走本机回调
	const redirectUri =
		mode === "auto" && publicRedirectUri
			? publicRedirectUri
			: loopbackRedirectUri;
	return (
		<Dialog
			open
			unsaved={dirty || put.isPending}
			onClose={leave}
			title={t("mcpOAuth.dialog.title")}
			footer={
				<>
					<Button variant="ghost" onClick={leave}>
						{t("common.cancel")}
					</Button>
					<Button
						type="submit"
						form={formId}
						variant="primary"
						busy={put.isPending}
						disabled={!valid}
					>
						{t("common.save")}
					</Button>
				</>
			}
		>
			<form
				id={formId}
				className="flex flex-col gap-4"
				data-testid="mcp-oauth-client"
				onSubmit={(e) => {
					e.preventDefault();
					if (!valid || put.isPending) return;
					put.mutate(
						{
							key: server.key,
							body: {
								clientId: id,
								// 留空 = 保留原值：请求体里不带 clientSecret
								...(id && secret.trim() ? { clientSecret: secret.trim() } : {}),
								// 省略 = 回调方式不变
								...(modeChanged ? { callbackMode: mode } : {}),
							},
						},
						{ onSuccess: onClose },
					);
				}}
			>
				<p className="text-[13px] text-muted">
					{t("mcpOAuth.dialog.intro")}{" "}
					<span className="break-all font-mono text-fg">
						{server.serverUrl}
					</span>
				</p>
				<div className="grid gap-4 sm:grid-cols-2">
					<FormField label={t("mcpOAuth.dialog.clientId")}>
						{(p) => (
							<TextInput
								{...p}
								autoComplete="off"
								spellCheck={false}
								value={clientId}
								onChange={(e) => setClientId(e.target.value)}
							/>
						)}
					</FormField>
					<FormField
						label={t("mcpOAuth.dialog.clientSecret")}
						optional={secretKept ? undefined : t("mcpOAuth.dialog.optional")}
						aside={secretKept ? t("mcpOAuth.dialog.secretSet") : undefined}
					>
						{(p) => (
							<TextInput
								{...p}
								type="password"
								autoComplete="new-password"
								disabled={id === ""}
								placeholder={
									secretKept ? t("mcpOAuth.dialog.secretKeep") : undefined
								}
								value={secret}
								onChange={(e) => setSecret(e.target.value)}
							/>
						)}
					</FormField>
				</div>
				<p className="-mt-2 text-faint text-xs">
					{owner
						? t("mcpOAuth.dialog.clearHint")
						: t("mcpOAuth.dialog.fallbackHint")}{" "}
					{t("mcpOAuth.dialog.changeHint")}
				</p>
				<fieldset className="flex flex-col gap-2">
					<legend className="mb-1 font-[550] text-[13px] text-fg">
						{t("mcpOAuth.dialog.callback.label")}
					</legend>
					<CallbackOption
						name={modeName}
						value="auto"
						mode={mode}
						onChange={setMode}
						label={t("mcpOAuth.dialog.callback.auto")}
						hint={t("mcpOAuth.dialog.callback.autoHint")}
					/>
					<CallbackOption
						name={modeName}
						value="manual"
						mode={mode}
						onChange={setMode}
						label={t("mcpOAuth.dialog.callback.manual")}
						hint={t("mcpOAuth.dialog.callback.manualHint")}
					/>
				</fieldset>
				<div className="flex flex-col gap-1 text-xs/normal">
					<span className="text-faint">
						{t("mcpOAuth.dialog.callback.uri")}
					</span>
					<div className="flex min-w-0 items-start gap-1">
						<span
							data-testid="mcp-oauth-redirect"
							className="min-w-0 break-all py-0.5 font-mono text-fg"
						>
							{redirectUri}
						</span>
						<CopyButton
							text={redirectUri}
							ariaLabel={t("mcpOAuth.dialog.callback.copy")}
						/>
					</div>
					<p className="text-faint text-xs">
						{mode === "auto" && !publicRedirectUri
							? `${t("mcpOAuth.dialog.callback.noPublic")} `
							: ""}
						{t("mcpOAuth.dialog.callback.uriHint")}
					</p>
				</div>
				<ErrorText error={put.error} />
			</form>
		</Dialog>
	);
}

/** 行下方的细节：scope、令牌到期、客户端来源、最近错误，以及 `clientSecretIgnored` 的提示。 */
function ServerDetail({ server }: { server: McpOAuthServer }): ReactNode {
	const { t } = useTranslation();
	const rows: { key: string; label: string; value: ReactNode }[] = [];
	if (server.scope)
		rows.push({
			key: "scope",
			label: t("mcpOAuth.scope"),
			value: <span className="font-mono">{server.scope}</span>,
		});
	if (server.status === "ok" && server.expiresAt)
		rows.push({
			key: "expires",
			label: t("mcpOAuth.expires"),
			value: formatDateTime(server.expiresAt),
		});
	if (server.client)
		rows.push({
			key: "client",
			label: t("mcpOAuth.client"),
			value: (
				<>
					{t(`mcpOAuth.clientSource.${server.client.source}`)}
					<span className="ml-1.5 font-mono">{server.client.clientId}</span>
				</>
			),
		});
	if (server.lastError)
		rows.push({
			key: "lastError",
			label: t("mcpOAuth.lastError"),
			value: <span className="break-all">{server.lastError}</span>,
		});
	if (rows.length === 0 && !server.clientSecretIgnored) return null;
	return (
		<div className="flex flex-col gap-1 text-xs text-muted">
			{rows.length > 0 && (
				<dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-0.5">
					{rows.map((r) => (
						<div key={r.key} data-field={r.key} className="contents">
							<dt className="text-faint">{r.label}</dt>
							<dd className="min-w-0">{r.value}</dd>
						</div>
					))}
				</dl>
			)}
			{server.clientSecretIgnored && (
				<span className="text-warn-ink" role="note">
					{t("mcpOAuth.secretIgnored")}
				</span>
			)}
		</div>
	);
}

function ServerRow({ server }: { server: McpOAuthServer }): ReactNode {
	const { t } = useTranslation();
	const refLabel = useRefLabel();
	const authorize = useAuthorizeMcpOAuthServer();
	const disconnect = useDisconnectMcpOAuthServer();
	const [opened, setOpened] = useState<string | null>(null);
	const [editing, setEditing] = useState(false);
	/** 进行中的手动授权的回调地址（授权完成或重新开始前一直保留「粘贴回调链接」入口） */
	const [manual, setManual] = useState<string | null>(null);
	const [pasting, setPasting] = useState(false);
	const [done, setDone] = useState(false);
	const url = server.serverUrl;
	const start = () =>
		authorize.mutate(server.key, {
			onSuccess: (res) => {
				setOpened(res.authorizeUrl);
				setDone(false);
				setManual(res.manual ? res.redirectUri : null);
				setPasting(res.manual);
				openAuthorizeUrl(res.authorizeUrl);
			},
		});
	return (
		<GroupRow
			icon="lock"
			title={
				<span
					data-mcp-oauth={server.key}
					title={url}
					className="truncate font-mono font-normal text-[13px]"
				>
					{url}
				</span>
			}
			meta={server.refs.map((r, i) => (
				<span key={`${r.layer}:${r.projectId ?? ""}:${r.name}`}>
					{i > 0 && (
						<span aria-hidden className="mr-1.5 text-faint">
							,
						</span>
					)}
					{refLabel(r)}
				</span>
			))}
			trailing={
				<>
					<StatusText tone={STATUS_TONE[server.status]}>
						{t(`mcpOAuth.status.${server.status}`)}
					</StatusText>
					<Button
						size="sm"
						variant={server.status === "ok" ? "secondary" : "primary"}
						busy={authorize.isPending}
						onClick={start}
					>
						{server.status === "unauthorized"
							? t("mcpOAuth.authorize")
							: t("mcpOAuth.reauthorize")}
					</Button>
					<Menu
						trigger={(p) => (
							<IconButton
								icon="more"
								box="sm"
								label={t("mcpOAuth.more", { url })}
								{...p}
							/>
						)}
						items={[
							{
								key: "client",
								icon: "key",
								label: t("mcpOAuth.registerClient"),
								onSelect: () => setEditing(true),
							},
							...(server.status === "unauthorized"
								? []
								: [
										{
											key: "disconnect",
											icon: "trash" as const,
											label: t("mcpOAuth.disconnect"),
											danger: true,
											disabled: disconnect.isPending,
											onSelect: async () => {
												if (
													await confirmAction({
														title: t("mcpOAuth.disconnectConfirm", { url }),
														body: t("mcpOAuth.disconnectBody"),
														action: t("common.disconnect"),
														danger: true,
													})
												)
													disconnect.mutate(server.key);
											},
										},
									]),
						]}
					/>
				</>
			}
		>
			<div className="flex flex-col gap-1">
				<ServerDetail server={server} />
				{(opened || manual) && (
					<div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs/normal">
						{opened && (
							<a
								href={opened}
								target="_blank"
								rel="noopener noreferrer"
								data-testid="mcp-oauth-open"
								className="inline-flex items-center gap-1 text-accent-ink underline-offset-2 hover:underline"
							>
								{t("mcpOAuth.openAgain")}
								<Icon name="external" size={11} aria-hidden />
							</a>
						)}
						{manual && (
							<button
								type="button"
								data-testid="mcp-oauth-paste"
								className="inline-flex items-center gap-1 text-accent-ink underline-offset-2 hover:underline"
								onClick={() => setPasting(true)}
							>
								<Icon name="link" size={11} aria-hidden />
								{t("mcpOAuth.pasteCallback")}
							</button>
						)}
					</div>
				)}
				{done && (
					<p role="status" className="text-xs/normal text-ok">
						{t("mcpOAuth.notice.authorized", { url })}
					</p>
				)}
				<McpAuthorizeError error={authorize.error} />
				<ErrorText error={disconnect.error} />
			</div>
			{editing && (
				<ClientDialog server={server} onClose={() => setEditing(false)} />
			)}
			{manual && pasting && (
				<ManualCallbackDialog
					mcpKey={server.key}
					redirectUri={manual}
					onClose={() => setPasting(false)}
					onDone={() => {
						setPasting(false);
						setManual(null);
						setOpened(null);
						setDone(true);
					}}
					onRestart={() => {
						setPasting(false);
						start();
					}}
				/>
			)}
		</GroupRow>
	);
}

/** OAuth 服务器组：授权、客户端登记与手动回调。 */
export function McpOAuthGroup(): ReactNode {
	const { t } = useTranslation();
	const list = useMcpOAuthServers();
	return (
		<Group id="mcp-oauth" title={t("mcpOAuth.title")}>
			{list.data && <ErrorText error={list.error} />}
			{list.isPending ? (
				<GroupPanel>
					<Spinner />
				</GroupPanel>
			) : list.isLoadingError ? (
				<GroupPanel>
					<ErrorText error={list.error} />
				</GroupPanel>
			) : list.data.servers.length === 0 ? (
				<GroupPanel>
					<p className="text-[13px] text-muted" data-testid="mcp-oauth-empty">
						{t("mcpOAuth.empty")}
					</p>
					<p className="text-[13px] text-muted">{t("mcpOAuth.emptyHint")}</p>
					<pre className="overflow-x-auto rounded-sm bg-inset px-3 py-2 font-mono text-fg text-xs">
						{EXAMPLE}
					</pre>
				</GroupPanel>
			) : (
				<GroupList>
					{list.data.servers.map((s) => (
						<ServerRow key={s.key} server={s} />
					))}
				</GroupList>
			)}
			<GroupNote>{t("mcpOAuth.hint")}</GroupNote>
		</Group>
	);
}

/** 只有 OAuth 部分（回调提示 + OAuth 组）；「设置 → MCP 服务器」页在两者之间放全局服务器组。 */
export default function McpOAuthSettings(): ReactNode {
	return (
		<>
			<McpOAuthNotice />
			<McpOAuthGroup />
		</>
	);
}
