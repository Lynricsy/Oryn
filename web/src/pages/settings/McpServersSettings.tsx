/**
 * 设置 → MCP 服务器：MCP 服务器的唯一设置入口。
 * 1. 全局 `mcp.json` 的服务器，每台一行：名字、主机、传输方式、不可用的原因、OAuth 授权状态（详情在下方 OAuth 组），
 *    普通线程拿不拿得到、哪些 Bot 能用（Bots 用不了的服务器不写）、几个工具单独设定。行尾：
 *    - 「使用范围」（`McpAccessDialog`）：普通线程（`botsOnly`）、Bot 名单与按工具细分；
 *    - 「研究可用工具（N）」（`McpResearchToolsDialog`，开关开着时）：后台研究可调用的工具；
 *    - Bots 侧总开关：存在全局助手设置的 `disabledMcpServers`，关掉后协调宿主不给它出站路由，所有 Bot 与后台研究都用不到；
 *      不管普通线程。整体 PUT 助手设置，请求进行中先显示要改成的值。
 * 2. OAuth 服务器（M43，`McpOAuthGroup`）：全局与各项目 `mcp.json` 里标了 OAuth 的服务器的授权、客户端登记与手动回调；
 *    授权回调结果（`McpOAuthNotice`）显示在页首。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	type AssistantMcpServer,
	useAssistantMcpServers,
	useAssistantSettings,
	usePatchAssistantSettings,
} from "../../api/assistant-queries";
import { useBots } from "../../api/bot-queries";
import type { Schemas } from "../../api/client";
import { useResearchSettings } from "../../api/research-queries";
import { botLabel } from "../../components/assistant/bot-name";
import { McpAccessDialog } from "../../components/assistant/McpAccessDialog";
import { McpResearchToolsDialog } from "../../components/assistant/McpResearchToolsDialog";
import { GroupNote } from "../../components/settings/agent-config-ui";
import {
	Button,
	ErrorText,
	Spinner,
	Toggle,
} from "../../components/ui/primitives";
import {
	Group,
	GroupList,
	GroupPanel,
	GroupRow,
	StatusText,
} from "../../components/ui/workbench";
import { withEdit } from "../../lib/patch";
import { McpOAuthGroup, McpOAuthNotice, STATUS_TONE } from "./McpOAuthSettings";

/** 行说明里的分隔点 */
const SEP = (
	<span aria-hidden className="text-faint">
		·
	</span>
);

function ServerRow({
	server,
	bots,
	enabled,
	disabled,
	researchTools,
	onToggle,
	onResearchTools,
	onAccess,
}: {
	server: AssistantMcpServer;
	/** Bot 列表（摘要里的名字从这里取） */
	bots: readonly Schemas["Bot"][];
	/** Bots 侧总开关 */
	enabled: boolean;
	disabled: boolean;
	/** 已勾选的研究可用工具数 */
	researchTools: number;
	onToggle: (on: boolean) => void;
	onResearchTools: () => void;
	onAccess: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const access = (
		<Button size="sm" variant="ghost" onClick={onAccess}>
			{t("assistantSettings.mcpAccess.button")}
		</Button>
	);
	const botsSummary = !enabled
		? t("assistantSettings.mcpAccess.botsOffSummary")
		: server.bots === null
			? t("assistantSettings.mcpAccess.botsAll")
			: server.bots.length === 0
				? t("assistantSettings.mcpAccess.botsNone")
				: t("assistantSettings.mcpAccess.botsOnly", {
						names: server.bots
							.map((id) => {
								const bot = bots.find((b) => b.id === id);
								return bot ? botLabel(bot, t) : id;
							})
							.join(t("assistantSettings.mcpAccess.listSep")),
					});
	return (
		<GroupRow
			icon={server.usable ? "link" : "alert"}
			// 行的定位钩子挂在标题上（GroupRow 本身是 li，不再包一层）
			title={
				<span data-mcp-server={server.name} className="truncate">
					{server.name}
				</span>
			}
			meta={
				<>
					<span>{t(`assistantSettings.transport.${server.transport}`)}</span>
					{server.host && (
						<>
							{SEP}
							<span className="font-mono">{server.host}</span>
						</>
					)}
					{!server.usable && server.reason && (
						<>
							{SEP}
							<span>{t(`assistantSettings.reason.${server.reason}`)}</span>
						</>
					)}
					{server.auth === "oauth" && (
						<>
							{SEP}
							<span
								data-mcp-auth-status={server.authStatus ?? "unauthorized"}
								className="inline-flex min-w-0"
							>
								<StatusText
									tone={STATUS_TONE[server.authStatus ?? "unauthorized"]}
								>
									{t(`mcpOAuth.status.${server.authStatus ?? "unauthorized"}`)}
								</StatusText>
							</span>
						</>
					)}
					{SEP}
					<span data-mcp-workers={server.workers}>
						{server.workers
							? t("assistantSettings.mcpAccess.workersOn")
							: t("assistantSettings.mcpAccess.workersOff")}
					</span>
					{server.usable && (
						<>
							{SEP}
							<span data-mcp-bots className="truncate">
								{botsSummary}
							</span>
							{enabled && (server.toolRules ?? 0) > 0 && (
								<>
									{SEP}
									<span>
										{t("assistantSettings.mcpAccess.toolRules", {
											n: server.toolRules,
										})}
									</span>
								</>
							)}
						</>
					)}
				</>
			}
			trailing={
				server.usable ? (
					<>
						{access}
						{enabled && (
							<Button size="sm" variant="ghost" onClick={onResearchTools}>
								{t("settings.research.mcpTools.button", {
									n: researchTools,
								})}
							</Button>
						)}
						<Toggle
							hideLabel
							checked={enabled}
							disabled={disabled}
							label={t("assistantSettings.mcpToggle", { name: server.name })}
							onChange={onToggle}
						/>
					</>
				) : (
					<>
						{access}
						<StatusText tone="warn">
							{t("assistantSettings.unusable")}
						</StatusText>
					</>
				)
			}
		/>
	);
}

/** 全局 `mcp.json` 的服务器：Bots 侧总开关、使用范围与研究可用工具。 */
function GlobalServersGroup(): ReactNode {
	const { t } = useTranslation();
	const settings = useAssistantSettings();
	const servers = useAssistantMcpServers();
	const patch = usePatchAssistantSettings();
	const research = useResearchSettings();
	// 正在编辑研究可用工具的服务器
	const [toolsFor, setToolsFor] = useState<string | null>(null);
	// 正在编辑使用范围的服务器
	const [accessFor, setAccessFor] = useState<string | null>(null);
	const accessServer = servers.data?.servers.find((s) => s.name === accessFor);
	// 摘要里要写 Bot 名字时才拉 Bot 列表
	const bots = useBots(
		false,
		servers.data?.servers.some((s) => s.usable && s.bots?.length) ?? false,
	);
	// 请求进行中先显示要改成的值
	const current =
		settings.data &&
		withEdit(settings.data, patch.isPending ? patch.variables : undefined);
	const disabledNames = current?.disabledMcpServers ?? [];
	const setServer = (name: string, on: boolean) =>
		patch.mutate((latest) => {
			const rest = latest.disabledMcpServers.filter((n) => n !== name);
			return { disabledMcpServers: on ? rest : [...rest, name] };
		});
	return (
		<Group id="mcp-servers" title={t("mcpServers.globalTitle")}>
			{servers.data && settings.data && (
				<ErrorText error={servers.error ?? settings.error} />
			)}
			{servers.isLoadingError || settings.isLoadingError ? (
				<GroupPanel>
					<ErrorText error={servers.error ?? settings.error} />
				</GroupPanel>
			) : servers.isPending || settings.isPending ? (
				<GroupPanel>
					<Spinner />
				</GroupPanel>
			) : servers.data.servers.length === 0 ? (
				<GroupPanel>
					<p className="text-[13px] text-muted">
						{t("assistantSettings.mcpEmpty")}
					</p>
				</GroupPanel>
			) : (
				<GroupList>
					{servers.data.servers.map((s) => (
						<ServerRow
							key={s.name}
							server={s}
							enabled={!disabledNames.includes(s.name)}
							disabled={patch.isPending}
							researchTools={
								research.data?.settings.mcpTools[s.name]?.length ?? 0
							}
							bots={bots.data?.bots ?? []}
							onToggle={(on) => setServer(s.name, on)}
							onResearchTools={() => setToolsFor(s.name)}
							onAccess={() => setAccessFor(s.name)}
						/>
					))}
				</GroupList>
			)}
			<GroupNote>{t("assistantSettings.mcpHint")}</GroupNote>
			<ErrorText error={patch.error} />
			{toolsFor && (
				<McpResearchToolsDialog
					server={toolsFor}
					onClose={() => setToolsFor(null)}
				/>
			)}
			{accessServer && (
				<McpAccessDialog
					server={accessServer}
					botsOff={disabledNames.includes(accessServer.name)}
					onClose={() => setAccessFor(null)}
				/>
			)}
		</Group>
	);
}

export default function McpServersSettings(): ReactNode {
	return (
		<>
			<McpOAuthNotice />
			<GlobalServersGroup />
			<McpOAuthGroup />
		</>
	);
}
