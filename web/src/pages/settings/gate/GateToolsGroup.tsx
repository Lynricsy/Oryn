/**
 * 守门人设置 → 工具（M42）：
 * - 按 MCP 服务器分组（`GET assistant/gate/tools`，服务器按 mcp.json 的顺序）：每组先是「不信任注解」开关，取不到工具时
 *   显示原因；每个工具一行：名字（标题、描述弱化）、注解徽标、判定预览与覆盖下拉。覆盖写进 `toolRules`
 *   （MCP 的键是 `<服务器名>/<工具名>`），改回「跟随模式」时删掉该条；选「放行」时行下提示不经守门人判断。
 * - 过守门人的对外类 oryn 操作（`GATE_ORYN_OPS`）：没有预览，只设覆盖，键是 operationId。
 * 每次改动单独保存；400 的字段错误（`toolRules[i]`、`untrustedServers[i]`）显示在对应的行下方。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import {
	GATE_ORYN_OPS,
	type GateDecision,
	type GatePreview,
	type GateServer,
	type GateTool,
	type GateToolRule,
	useGateTools,
} from "../../../api/gate-queries";
import { GroupNote } from "../../../components/settings/agent-config-ui";
import { Badge, type Tone } from "../../../components/ui/data";
import type { IconName } from "../../../components/ui/icons";
import { Select, Toggle } from "../../../components/ui/primitives";
import { QueryState } from "../../../components/ui/QueryState";
import { Group, GroupList, GroupRow } from "../../../components/ui/workbench";
import { FieldMessage, type GateEditor } from "./gate-ui";

type Surface = GateToolRule["surface"];
type Choice = GateDecision | "follow";

const CHOICES: readonly Choice[] = ["follow", "allow", "ask", "deny", "floor"];

const PREVIEW: Record<GatePreview, { tone: Tone; icon: IconName }> = {
	skipped: { tone: "neutral", icon: "check" },
	review: { tone: "neutral", icon: "eye" },
	scrutiny: { tone: "neutral", icon: "zoomIn" },
	ask: { tone: "neutral", icon: "question" },
	floor: { tone: "warn", icon: "gavel" },
	allow: { tone: "warn", icon: "fastForward" },
	deny: { tone: "neutral", icon: "minusCircle" },
};

const HINTS = [
	"readOnlyHint",
	"destructiveHint",
	"idempotentHint",
	"openWorldHint",
] as const;

export function GateToolsGroup({ editor }: { editor: GateEditor }): ReactNode {
	const { t } = useTranslation();
	const tools = useGateTools();
	const { current, busy, save, fieldError, submitted } = editor;

	const ruleOf = (surface: Surface, target: string): Choice =>
		current.toolRules.find((r) => r.surface === surface && r.target === target)
			?.decision ?? "follow";
	const setRule = (surface: Surface, target: string, choice: Choice) =>
		save("tools", (latest) => {
			const rest = latest.toolRules.filter(
				(r) => !(r.surface === surface && r.target === target),
			);
			return {
				toolRules:
					choice === "follow"
						? rest
						: [...rest, { surface, target, decision: choice }],
			};
		});
	// toolRules[i] 的字段错误落到这条规则所在的行
	const ruleError = (surface: Surface, target: string): string | null => {
		if (fieldError?.field !== "toolRules" || fieldError.index === undefined)
			return null;
		const r = submitted?.toolRules[fieldError.index];
		return r?.surface === surface && r.target === target
			? t("gateSettings.fieldError", { detail: fieldError.detail })
			: null;
	};
	const listError =
		fieldError?.field === "toolRules" && fieldError.index === undefined
			? t("gateSettings.fieldError", { detail: fieldError.detail })
			: null;

	const choiceSelect = (surface: Surface, target: string, label: string) => (
		<Select<Choice>
			size="sm"
			className="w-32"
			aria-label={t("gateSettings.tools.overrideLabel", { name: label })}
			data-gate-rule={`${surface}:${target}`}
			value={ruleOf(surface, target)}
			disabled={busy}
			options={CHOICES.map((c) => ({
				value: c,
				label: t(`gateSettings.tools.choice.${c}`),
			}))}
			onChange={(c) => setRule(surface, target, c)}
		/>
	);
	const rowNotes = (surface: Surface, target: string) => {
		const err = ruleError(surface, target);
		const allow = ruleOf(surface, target) === "allow";
		return allow || err ? (
			<div className="flex flex-col gap-1">
				{allow && (
					<p data-gate-allow-warning="" className="m-0 text-warn-ink text-xs">
						{t("gateSettings.tools.allowWarning")}
					</p>
				)}
				{err && <FieldMessage>{err}</FieldMessage>}
			</div>
		) : undefined;
	};

	return (
		<>
			<Group id="gate-tools" title={t("gateSettings.tools.title")}>
				<QueryState
					query={tools}
					isEmpty={(d) => d.servers.length === 0}
					empty={
						<GroupList>
							<GroupRow
								icon="plugs"
								title={t("gateSettings.tools.empty")}
								meta={t("gateSettings.tools.emptyHint")}
							/>
						</GroupList>
					}
				>
					{(d) =>
						d.servers.map((s) => (
							<ServerBlock
								key={s.name}
								server={s}
								untrusted={current.untrustedServers.includes(s.name)}
								busy={busy}
								untrustedError={
									fieldError?.field === "untrustedServers" &&
									(fieldError.index === undefined ||
										submitted?.untrustedServers[fieldError.index] === s.name)
										? t("gateSettings.fieldError", {
												detail: fieldError.detail,
											})
										: null
								}
								onUntrusted={(on) =>
									save("tools", (latest) => {
										const rest = latest.untrustedServers.filter(
											(n) => n !== s.name,
										);
										return { untrustedServers: on ? [...rest, s.name] : rest };
									})
								}
								renderTool={(tool) => {
									const target = `${s.name}/${tool.name}`;
									return (
										<ToolRow
											key={tool.name}
											tool={tool}
											select={choiceSelect("mcp", target, target)}
										>
											{rowNotes("mcp", target)}
										</ToolRow>
									);
								}}
							/>
						))
					}
				</QueryState>
				{listError && <FieldMessage>{listError}</FieldMessage>}
				<GroupNote>{t("gateSettings.tools.hint")}</GroupNote>
				{editor.areaError("tools")}
			</Group>
			<Group id="gate-oryn" title={t("gateSettings.oryn.title")}>
				<GroupList>
					{GATE_ORYN_OPS.map((op) => (
						<GroupRow
							key={op}
							icon="globe"
							title={
								<span data-gate-oryn={op} className="truncate">
									{t(`gateSettings.oryn.ops.${op}`)}
								</span>
							}
							meta={<span className="font-mono">{op}</span>}
							trailing={choiceSelect(
								"oryn",
								op,
								t(`gateSettings.oryn.ops.${op}`),
							)}
						>
							{rowNotes("oryn", op)}
						</GroupRow>
					))}
				</GroupList>
				<GroupNote>{t("gateSettings.oryn.hint")}</GroupNote>
			</Group>
		</>
	);
}

function ServerBlock({
	server,
	untrusted,
	busy,
	untrustedError,
	onUntrusted,
	renderTool,
}: {
	server: GateServer;
	untrusted: boolean;
	busy: boolean;
	untrustedError: string | null;
	onUntrusted: (on: boolean) => void;
	renderTool: (tool: GateTool) => ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<div data-gate-server={server.name} className="flex flex-col gap-1.5">
			<h4 className="m-0 flex items-baseline gap-2 px-1.5 pt-1 font-[550] text-[13px] text-fg">
				<span className="truncate">{server.name}</span>
				{server.tools.length > 0 && (
					<span className="font-normal text-faint text-xs">
						{t("gateSettings.tools.count", { count: server.tools.length })}
					</span>
				)}
			</h4>
			<GroupList>
				<GroupRow
					icon="tag"
					title={t("gateSettings.tools.untrusted")}
					meta={t("gateSettings.tools.untrustedHint")}
					trailing={
						<Toggle
							hideLabel
							checked={untrusted}
							disabled={busy}
							label={t("gateSettings.tools.untrustedLabel", {
								name: server.name,
							})}
							onChange={onUntrusted}
						/>
					}
				>
					{untrustedError && <FieldMessage>{untrustedError}</FieldMessage>}
				</GroupRow>
				{!server.usable ? (
					<GroupRow
						icon="alert"
						title={t("assistantSettings.unusable")}
						meta={
							server.reason && (
								<span data-gate-server-unusable="">
									{t(`assistantSettings.reason.${server.reason}`)}
								</span>
							)
						}
					/>
				) : server.error ? (
					<GroupRow
						icon="alert"
						title={t("gateSettings.tools.serverError")}
						meta={
							<span data-gate-server-error="" className="break-all">
								{server.error}
							</span>
						}
					/>
				) : !server.enabled ? (
					<GroupRow
						icon="minusCircle"
						title={t("gateSettings.tools.serverOff")}
						meta={t("gateSettings.tools.serverOffHint")}
					/>
				) : server.tools.length === 0 ? (
					<GroupRow icon="wrench" title={t("gateSettings.tools.noTools")} />
				) : (
					server.tools.map(renderTool)
				)}
			</GroupList>
		</div>
	);
}

function ToolRow({
	tool,
	select,
	children,
}: {
	tool: GateTool;
	select: ReactNode;
	children?: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const ann = tool.annotations;
	const hints = HINTS.filter((h) => ann[h] !== undefined);
	const preview = PREVIEW[tool.preview];
	return (
		<GroupRow
			icon="wrench"
			title={
				<span
					data-gate-tool={tool.name}
					className="flex min-w-0 items-baseline gap-1.5"
				>
					<span className="truncate font-mono text-[13px]">{tool.name}</span>
					{tool.title && (
						<span className="truncate font-normal text-muted text-xs">
							{tool.title}
						</span>
					)}
				</span>
			}
			meta={
				<span className="flex min-w-0 flex-col gap-1">
					{tool.description && (
						<span className="line-clamp-2 text-faint">{tool.description}</span>
					)}
					<span className="flex flex-wrap gap-1">
						{hints.length === 0 ? (
							<Badge>{t("gateSettings.tools.noAnnotations")}</Badge>
						) : (
							hints.map((h) => (
								<Badge key={h}>
									{t(
										`gateSettings.tools.annotation.${h}.${ann[h] ? "yes" : "no"}`,
									)}
								</Badge>
							))
						)}
						{tool.researchTool && (
							<Badge>{t("gateSettings.tools.research")}</Badge>
						)}
					</span>
				</span>
			}
			trailing={
				<>
					<span data-gate-preview={tool.preview}>
						<Badge tone={preview.tone} icon={preview.icon}>
							{t(`gateSettings.tools.preview.${tool.preview}`)}
						</Badge>
					</span>
					{select}
				</>
			}
		>
			{children}
		</GroupRow>
	);
}
