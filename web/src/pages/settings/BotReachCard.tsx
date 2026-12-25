/**
 * 设置 → Bots → 某个 Bot：「能碰到什么」（M48，`GET bots/{id}/reach`），插在电脑卡之后，只读。
 * 顺序：电脑与工具（绑定、屏借用的 Profile、技能白名单、私有记忆、主线一段开始时的工具组，可折叠）→ 凭据（密钥写「能调用、
 * 拿不到值」，env 模式的另列；GitHub、SSH、联网、MCP）→ 守门人（档位、限额、规则条数）→ 两栏说明（代码强制 / 只写在提示词里）。
 * 全局项标「所有 Bot 共用」并链到对应设置页；MCP 标「按 Bot 设定」（服务器与工具可按 Bot 限定，链到全局助手设置），逐台
 * 写这个 Bot 能用到的范围（部分工具、不给）；`warn[]` 里的放宽项用警示色就地显示在对应的行里。
 * 不含任何凭据值（服务端只给名字）。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { useBotReach } from "../../api/bot-queries";
import type { Schemas } from "../../api/client";
import { Badge } from "../../components/ui/data";
import { Icon } from "../../components/ui/icons";
import { Spinner } from "../../components/ui/primitives";
import { LoadError, Skeleton } from "../../components/ui/QueryState";
import { Group, GroupList, GroupRow } from "../../components/ui/workbench";
import { PRIMARY_BOT_ID } from "../../lib/bots";

type Reach = Schemas["BotReach"];
type WarnKey = Schemas["BotReachWarnKey"];
type Rule = Schemas["BotReachRule"];

/** 行尾的「设置」：链接，外观同幽灵小按钮（同 BotsSettings）。 */
const LINK_BUTTON =
	"inline-flex h-7 select-none items-center justify-center gap-1 whitespace-nowrap rounded-[10px] px-2.5 font-medium text-muted text-xs transition-colors duration-150 hover:bg-hover hover:text-fg";

/** 全局项的设置页。 */
const SETTINGS = {
	secrets: "/settings/secrets",
	github: "/settings/git",
	ssh: "/settings/ssh",
	web: "/settings/bots/defaults",
	mcp: "/settings/mcp",
	gate: "/settings/assistant-gate",
} as const;

/** 有本地化名字的工具组（服务端 `toolGroups` 的组名；别的组按原名显示）。 */
const GROUP_NAMES = [
	"core",
	"artifacts",
	"views",
	"computer",
	"memory",
	"schedules",
	"stats",
	"files",
	"self",
	"rooms",
] as const;
type GroupName = (typeof GROUP_NAMES)[number];
const isGroupName = (n: string): n is GroupName =>
	(GROUP_NAMES as readonly string[]).includes(n);

/** 小节标题（卡内）。 */
function Section({
	title,
	children,
}: {
	title: string;
	children: ReactNode;
}): ReactNode {
	return (
		<div className="flex flex-col gap-1.5">
			<h4 className="px-1.5 font-medium text-[12px] text-faint">{title}</h4>
			{children}
		</div>
	);
}

/** 全局项的标题：名字 + 「所有 Bot 共用」。 */
function GlobalTitle({ children }: { children: ReactNode }): ReactNode {
	const { t } = useTranslation();
	return (
		<>
			<span className="truncate">{children}</span>
			<Badge>{t("botReach.shared")}</Badge>
		</>
	);
}

/** MCP 服务器对这个 Bot 的范围：全部工具不加字；部分工具列出只给 / 不给的工具；一个都不给（且开着、可用）时写明。 */
function McpAccessNote({
	server,
}: {
	server: Schemas["BotReachMcpServer"];
}): ReactNode {
	const { t } = useTranslation();
	if (server.access === "none")
		return server.enabled && server.usable ? (
			<span data-mcp-access="none">{` · ${t("botReach.mcp.noneForBot")}`}</span>
		) : null;
	if (server.access !== "some") return null;
	const tools = server.onlyTools?.length
		? t("botReach.mcp.only", { names: server.onlyTools.join(", ") })
		: server.withoutTools?.length
			? t("botReach.mcp.without", { names: server.withoutTools.join(", ") })
			: "";
	return (
		<span data-mcp-access="some" title={tools || undefined}>
			{` · ${t("botReach.mcp.some")}`}
			{tools && ` (${tools})`}
		</span>
	);
}

/** 行尾去对应设置页的链接。 */
function SettingsLink({ to, label }: { to: string; label: string }): ReactNode {
	const { t } = useTranslation();
	return (
		<Link
			to={to}
			className={LINK_BUTTON}
			aria-label={t("botReach.settingsOf", { name: label })}
		>
			{t("botReach.settings")}
			<Icon name="chevronRight" size={13} aria-hidden />
		</Link>
	);
}

/** 一条放宽项：警示色，带图标。 */
function WarnLine({ children }: { children: ReactNode }): ReactNode {
	return (
		<p
			data-reach-warn=""
			className="m-0 flex items-start gap-1.5 text-xs text-warn-ink leading-normal"
		>
			<Icon name="alert" size={13} aria-hidden className="mt-0.5 shrink-0" />
			<span>{children}</span>
		</p>
	);
}

/** 名字列表：等宽小字，逗号分隔；空时给 `empty`。 */
function Names({
	names,
	empty,
}: {
	names: readonly string[];
	empty: string;
}): ReactNode {
	if (names.length === 0) return <span>{empty}</span>;
	return (
		<span className="font-mono text-[12px] [overflow-wrap:anywhere]">
			{names.join(", ")}
		</span>
	);
}

/** 主线一段开始时的工具组（可折叠）。 */
function ToolGroups({ groups }: { groups: Reach["toolGroups"] }): ReactNode {
	const { t } = useTranslation();
	const tools = groups.reduce((n, g) => n + g.tools.length, 0);
	return (
		<details data-testid="reach-tools" className="group text-xs/normal">
			<summary className="flex cursor-pointer list-none items-center gap-1 text-muted hover:text-fg">
				<Icon
					name="chevronRight"
					size={12}
					aria-hidden
					className="transition-transform duration-150 group-open:rotate-90"
				/>
				{t("botReach.tools.summary", { groups: groups.length, tools })}
			</summary>
			<ul className="mt-2 flex flex-col gap-2">
				{groups.map((g) => (
					<li
						key={g.name}
						data-tool-group={g.name}
						className="flex flex-col gap-0.5"
					>
						<span className="flex flex-wrap items-center gap-1.5 text-fg">
							<span className="font-[550]">
								{isGroupName(g.name)
									? t(`botReach.tools.group.${g.name}`)
									: g.name}
							</span>
							<Badge tone={g.loadedByDefault ? "accent" : "neutral"}>
								{g.loadedByDefault
									? t("botReach.tools.always")
									: t("botReach.tools.onDemand")}
							</Badge>
						</span>
						<span className="font-mono text-[12px] text-muted [overflow-wrap:anywhere]">
							{g.tools.join(", ")}
						</span>
						{g.note === "after_first_start" && (
							<span className="text-faint">
								{t("botReach.tools.afterFirstStart")}
							</span>
						)}
					</li>
				))}
			</ul>
			<p className="mt-2 text-faint">{t("botReach.tools.hint")}</p>
		</details>
	);
}

/** 两栏说明的一栏。 */
function RuleColumn({
	title,
	rules,
	testId,
}: {
	title: string;
	rules: readonly Rule[];
	testId: string;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<div
			data-testid={testId}
			className="glass-static flex min-w-0 flex-col gap-2 rounded-lg px-4 py-3.5"
		>
			<h5 className="m-0 font-semibold text-xs text-fg">{title}</h5>
			<ul className="m-0 flex list-none flex-col gap-1.5 p-0">
				{rules.map((r) => (
					<li
						key={r.key}
						data-rule={r.key}
						className="flex items-start gap-1.5 text-xs text-muted leading-normal"
					>
						<span
							aria-hidden
							className="mt-[7px] h-1 w-1 shrink-0 rounded-full bg-current"
						/>
						<span className="min-w-0 flex-1">
							{t(`botReach.rule.${r.key}`)}
							{!r.global && (
								<span className="ml-1.5 inline-flex align-middle">
									<Badge tone="accent">{t("botReach.thisBot")}</Badge>
								</span>
							)}
						</span>
					</li>
				))}
			</ul>
		</div>
	);
}

/** 这个 Bot 能碰到什么（只读）。 */
export function BotReachCard({ botId }: { botId: string }): ReactNode {
	const { t } = useTranslation();
	const q = useBotReach(botId);
	const r = q.data;
	return (
		<Group
			title={t("botReach.title")}
			meta={t("botReach.readOnly")}
			action={q.isFetching && <Spinner />}
		>
			<LoadError query={q} />
			{q.isPending ? (
				<Skeleton count={5} />
			) : r ? (
				<ReachBody reach={r} />
			) : null}
		</Group>
	);
}

function ReachBody({ reach: r }: { reach: Reach }): ReactNode {
	const { t } = useTranslation();
	const warn = new Map<WarnKey, readonly string[]>(
		r.warn.map((w) => [w.key, w.names ?? []]),
	);
	const binding = r.computer.binding ?? "shared";
	const choice =
		binding === "shared" || binding === "none" ? binding : ("own" as const);
	const noComputer = choice === "none";
	const gate = r.gate;
	return (
		<div data-testid="bot-reach" className="flex flex-col gap-3">
			<p className="m-0 px-1.5 text-xs text-muted leading-normal">
				{t("botReach.hint")}
			</p>

			<Section title={t("botReach.section.computer")}>
				<GroupList>
					<GroupRow
						icon="laptop"
						title={t(`botReach.computer.${choice}`)}
						meta={
							<>
								{r.computer.screen && !noComputer && (
									<span>
										{t("botReach.computer.screen", {
											screen: r.computer.screen,
										})}
									</span>
								)}
								{r.profile ? (
									<span>
										{t("botReach.computer.profile", {
											name: r.profile.name,
											mode: t(`botComputer.profile.mode.${r.profile.mode}`),
										})}
									</span>
								) : (
									!noComputer && <span>{t("botReach.computer.noProfile")}</span>
								)}
							</>
						}
					>
						{warn.has("profile_signed_in") && (
							<WarnLine>
								{t("botReach.warn.profile_signed_in", {
									names: (warn.get("profile_signed_in") ?? []).join(", "),
								})}
							</WarnLine>
						)}
					</GroupRow>
					<GroupRow
						icon="wrench"
						title={t("botReach.tools.title")}
						meta={<span>{t("botReach.tools.meta")}</span>}
					>
						<ToolGroups groups={r.toolGroups} />
					</GroupRow>
					<GroupRow
						icon="sparkle"
						title={t("botReach.skills.title")}
						meta={
							<span>
								{t(
									r.botId === PRIMARY_BOT_ID
										? "botReach.skills.metaPrimary"
										: "botReach.skills.meta",
									{ count: r.skills.count },
								)}
							</span>
						}
					/>
					<GroupRow
						icon="brain"
						title={t("botReach.memory.title")}
						meta={
							<span>
								{!r.memory.enabled
									? t("botReach.memory.off")
									: r.memory.private
										? t("botReach.memory.private")
										: t("botReach.memory.sharedOnly")}
							</span>
						}
					/>
				</GroupList>
			</Section>

			<Section title={t("botReach.section.credentials")}>
				<GroupList>
					<GroupRow
						icon="key"
						title={<GlobalTitle>{t("botReach.secrets.title")}</GlobalTitle>}
						meta={
							<span className="flex min-w-0 flex-col gap-0.5">
								<span>
									{t("botReach.secrets.callable")}{" "}
									<Names
										names={r.secrets.names}
										empty={t("botReach.secrets.none")}
									/>
								</span>
								{r.secrets.envNames.length > 0 && (
									<span data-testid="reach-env-secrets">
										{noComputer
											? t("botReach.secrets.envNoComputer")
											: t("botReach.secrets.env")}{" "}
										<Names names={r.secrets.envNames} empty="" />
									</span>
								)}
							</span>
						}
						trailing={
							<SettingsLink
								to={SETTINGS.secrets}
								label={t("botReach.secrets.title")}
							/>
						}
					/>
					<GroupRow
						icon="github"
						title={<GlobalTitle>GitHub</GlobalTitle>}
						meta={
							<>
								<span>
									{r.github.user
										? t("botReach.github.user", { login: r.github.user })
										: t("botReach.github.userNone")}
								</span>
								<span>
									·{" "}
									{r.github.agent
										? t("botReach.github.agent", { login: r.github.agent })
										: t("botReach.github.agentNone")}
								</span>
								<span>
									·{" "}
									{t("botReach.github.automation", {
										slot: t(
											`botReach.github.slot.${r.github.automationIdentity}`,
										),
									})}
								</span>
							</>
						}
						trailing={<SettingsLink to={SETTINGS.github} label="GitHub" />}
					/>
					<GroupRow
						icon="terminal"
						title={<GlobalTitle>{t("botReach.ssh.title")}</GlobalTitle>}
						meta={
							<span>
								{noComputer
									? t("botReach.ssh.noComputer")
									: t("botReach.ssh.hosts")}{" "}
								<Names names={r.ssh.hosts} empty={t("botReach.ssh.none")} />
							</span>
						}
						trailing={
							<SettingsLink to={SETTINGS.ssh} label={t("botReach.ssh.title")} />
						}
					>
						{warn.has("ssh_automation") && (
							<WarnLine>
								{t("botReach.warn.ssh_automation", {
									names: (warn.get("ssh_automation") ?? []).join(", "),
								})}
							</WarnLine>
						)}
					</GroupRow>
					<GroupRow
						icon="globe"
						title={<GlobalTitle>{t("botReach.web.title")}</GlobalTitle>}
						meta={
							<span>
								{r.web.access ? t("botReach.web.on") : t("botReach.web.off")}
							</span>
						}
						trailing={
							<SettingsLink to={SETTINGS.web} label={t("botReach.web.title")} />
						}
					>
						{warn.has("web_on") && (
							<WarnLine>{t("botReach.warn.web_on")}</WarnLine>
						)}
					</GroupRow>
					<GroupRow
						icon="plugs"
						title={
							<>
								<span className="truncate">{t("botReach.mcp.title")}</span>
								<Badge>{t("botReach.perBot")}</Badge>
							</>
						}
						meta={
							r.mcp.length === 0 ? (
								<span>{t("botReach.mcp.none")}</span>
							) : (
								<span className="flex flex-wrap gap-x-2 gap-y-0.5">
									{r.mcp.map((m) => (
										<span key={m.name} data-mcp={m.name}>
											<span className="font-mono text-[12px]">{m.name}</span>
											{!m.enabled && ` · ${t("botReach.mcp.disabled")}`}
											{m.enabled &&
												!m.usable &&
												` · ${t("botReach.mcp.unusable")}`}
											{m.untrusted && ` · ${t("botReach.mcp.untrusted")}`}
											<McpAccessNote server={m} />
										</span>
									))}
								</span>
							)
						}
						trailing={
							<SettingsLink to={SETTINGS.mcp} label={t("botReach.mcp.title")} />
						}
					/>
				</GroupList>
			</Section>

			<Section title={t("botReach.section.gate")}>
				<GroupList>
					<GroupRow
						icon="gatekeeper"
						title={<GlobalTitle>{t("botReach.gate.title")}</GlobalTitle>}
						meta={
							<span className="flex min-w-0 flex-col gap-0.5">
								<span className="text-fg">
									{t(`botReach.gate.mode.${gate.mode}`)}
								</span>
								<span>
									{t("botReach.gate.quota", {
										quota: gate.quotaHourly,
										total: gate.totalQuotaHourly,
									})}
								</span>
								<span>{t("botReach.gate.rules", gate.ruleCounts)}</span>
							</span>
						}
						trailing={
							<SettingsLink
								to={SETTINGS.gate}
								label={t("botReach.section.gate")}
							/>
						}
					>
						{(warn.has("gate_allow_mode") || warn.has("gate_allow_rules")) && (
							<div className="flex flex-col gap-0.5">
								{warn.has("gate_allow_mode") && (
									<WarnLine>{t("botReach.warn.gate_allow_mode")}</WarnLine>
								)}
								{warn.has("gate_allow_rules") && (
									<WarnLine>
										{t("botReach.warn.gate_allow_rules", {
											count: gate.ruleCounts.allow,
										})}
									</WarnLine>
								)}
							</div>
						)}
					</GroupRow>
				</GroupList>
			</Section>

			<Section title={t("botReach.section.rules")}>
				<div className="grid gap-3 md:grid-cols-2">
					<RuleColumn
						testId="reach-enforced"
						title={t("botReach.enforced")}
						rules={r.enforced}
					/>
					<RuleColumn
						testId="reach-advisory"
						title={t("botReach.advisory")}
						rules={r.advisory}
					/>
				</div>
			</Section>
		</div>
	);
}
