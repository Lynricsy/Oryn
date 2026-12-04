/**
 * 设置 → MCP 授权（M43）：全局与各项目 `mcp.json` 里标了 OAuth 的 HTTP / SSE 服务器，由控制面统一授权，
 * 令牌只存在控制面，经出站代理注入，不进任何 orb。按规范 URL 合并，每台服务器一行：
 * - 标题是服务器 URL；说明是引用来源（全局 / 项目名 · 服务器名）；行尾是状态、「授权 / 重新授权」与 ⋯（登记客户端、断开）。
 * - 行下方：scope、令牌到期时间、客户端来源、最近错误；`clientSecretIgnored` 时提示改到这里登记。
 * - 「授权」POST 后用 `openAuthorizeUrl` 打开返回的地址（网页新标签页，桌面 / 移动壳交给系统浏览器），并留一个手动打开的链接。
 * - 「登记客户端」对话框：Client ID + 密码型 Client Secret（已有时显示「已设置」，留空保留原值）；清空 Client ID = 清除登记。
 * 授权回调带着 `?authorized=<key>` 或 `?error=<code>` 回到本页：`McpOAuthNotice` 显示结果并清掉 query。
 */
import { type ReactNode, useEffect, useId, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate, useSearchParams } from "react-router";
import {
	type McpOAuthServer,
	type McpOAuthStatus,
	type McpServerRef,
	openAuthorizeUrl,
	useAuthorizeMcpOAuthServer,
	useDisconnectMcpOAuthServer,
	useMcpOAuthServers,
	usePutMcpOAuthClient,
} from "../../api/mcp-oauth-queries";
import { useProjects } from "../../api/queries";
import { GroupNote } from "../../components/settings/agent-config-ui";
import { Callout, type Tone } from "../../components/ui/data";
import { Icon } from "../../components/ui/icons";
import {
	Button,
	Dialog,
	ErrorText,
	IconButton,
	Menu,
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
import { formatDateTime } from "../../lib/format";

/** 授权接口与回调带回来的错误码里有专门文案的；其余显示带错误码的通用文案。 */
const KNOWN_ERRORS = [
	"state_invalid",
	"token_exchange_failed",
	"access_denied",
	"discovery_failed",
	"public_url_required",
	"oauth_client_required",
	"not_found",
] as const;

type KnownError = (typeof KNOWN_ERRORS)[number];

function knownError(code: string): KnownError | null {
	return (KNOWN_ERRORS as readonly string[]).includes(code)
		? (code as KnownError)
		: null;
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

/** 授权失败的文案：已知错误码用语言包，其余带上错误码。 */
function ErrorCodeText({ code }: { code: string }): ReactNode {
	const { t } = useTranslation();
	const known = knownError(code);
	return known
		? t(`mcpOAuth.error.${known}`)
		: t("mcpOAuth.error.unknown", { code });
}

/** 授权接口的错误：带已知错误码的用专门文案，其余交给通用的 `ErrorText`。 */
export function McpAuthorizeError({ error }: { error: unknown }): ReactNode {
	if (!error) return null;
	const code =
		error instanceof Error && "code" in error && typeof error.code === "string"
			? knownError(error.code)
			: null;
	if (!code) return <ErrorText error={error} />;
	return (
		<p role="alert" className="flex items-start gap-1.5 text-err text-sm">
			<Icon name="alert" size={13} className="mt-[3px] shrink-0" />
			<span>
				<ErrorCodeText code={code} />
			</span>
		</p>
	);
}

/** 授权回调结果（?authorized= / ?error=）：只在进入页面时读一次，随后清掉 query，提示留在本地状态里。 */
function McpOAuthNotice({
	servers,
}: {
	servers: McpOAuthServer[] | undefined;
}): ReactNode {
	const { t } = useTranslation();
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

function ClientDialog({
	server,
	onClose,
}: {
	server: McpOAuthServer;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const formId = useId();
	const put = usePutMcpOAuthClient();
	const owner = server.client?.source === "owner" ? server.client : undefined;
	const [clientId, setClientId] = useState(owner?.clientId ?? "");
	const [secret, setSecret] = useState("");
	const id = clientId.trim();
	// 没有登记时必须填 Client ID；已登记时清空 = 清除登记
	const valid = id !== "" || owner !== undefined;
	const secretKept = owner?.hasSecret === true && id === owner.clientId;
	return (
		<Dialog
			open
			onClose={onClose}
			title={t("mcpOAuth.dialog.title")}
			footer={
				<>
					<Button variant="ghost" onClick={onClose}>
						{t("common.cancel")}
					</Button>
					<Button
						type="submit"
						form={formId}
						variant="primary"
						disabled={!valid || put.isPending}
					>
						{put.isPending && <Spinner size={13} />}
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
		<div className="flex flex-col gap-1 text-[12.5px] text-muted">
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
	const url = server.serverUrl;
	const start = () =>
		authorize.mutate(server.key, {
			onSuccess: (res) => {
				setOpened(res.authorizeUrl);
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
						disabled={authorize.isPending}
						onClick={start}
					>
						{authorize.isPending && <Spinner size={12} />}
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
				{opened && (
					<a
						href={opened}
						target="_blank"
						rel="noopener noreferrer"
						data-testid="mcp-oauth-open"
						className="inline-flex items-center gap-1 self-start text-[12.5px] text-accent-ink underline-offset-2 hover:underline"
					>
						{t("mcpOAuth.openAgain")}
						<Icon name="external" size={11} aria-hidden />
					</a>
				)}
				<McpAuthorizeError error={authorize.error} />
				<ErrorText error={disconnect.error} />
			</div>
			{editing && (
				<ClientDialog server={server} onClose={() => setEditing(false)} />
			)}
		</GroupRow>
	);
}

export default function McpOAuthSettings(): ReactNode {
	const { t } = useTranslation();
	const list = useMcpOAuthServers();
	return (
		<>
			<McpOAuthNotice servers={list.data?.servers} />
			<Group title={t("mcpOAuth.title")}>
				{list.isPending ? (
					<GroupPanel>
						<Spinner />
					</GroupPanel>
				) : list.isError ? (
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
		</>
	);
}
