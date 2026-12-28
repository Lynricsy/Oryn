/**
 * 设置 → MCP 服务器 → 全局服务器行的「使用范围」：谁能用这台服务器。
 * - 普通线程（工作 orb、不可信 orb、runner）：改的是全局 `mcp.json` 条目的 `botsOnly`；Oryn 托管的服务器（`workersLocked`）
 *   固定只给 Bots，开关禁用。普通线程关掉且 Bots 用不了（stdio 等，或总开关关着）时提示谁都用不到。
 * - Bots（只在服务器对 Bots 可用时显示）：所有 Bot，或指定未归档的 Bot（可以一个都不勾 = 没有 Bot）。
 * - 按工具细分（同上，默认收起）：展开时 orynd 现连服务器列出工具，每个工具「跟随服务器」或「指定 Bot」；列不出来
 *   （SSE 或上游失败）时可以手动添加工具名。已保存但这次没列出的工具规则也列出来，可以删除。
 * - 行尾的 Bots 侧总开关关着（`botsOff`）时，所有 Bot 与后台研究都用不到这台服务器：Bot 名单与按工具细分整块禁用并说明，
 *   已保存的规则不动，打开总开关后才生效；普通线程开关不受影响。
 * 保存整体 PUT：`workers` 只在改了时带，`bots` 指定时给名单、所有 Bot 时给 null，`tools` 给全部工具规则；成功即关闭。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	type AssistantMcpServer,
	type McpToolAccess,
	useMcpServerAccess,
	usePutMcpServerAccess,
} from "../../api/assistant-queries";
import { useBots } from "../../api/bot-queries";
import { ApiError, type Schemas } from "../../api/client";
import {
	MCP_TOOL_NAME_MAX,
	useAssistantMcpServerTools,
} from "../../api/research-queries";
import { useSettle } from "../../lib/dialog-draft";
import { isImeKeyEvent } from "../../lib/ime";
import { Callout } from "../ui/data";
import { Icon } from "../ui/icons";
import {
	Button,
	Checkbox,
	Dialog,
	describeError,
	ErrorText,
	IconButton,
	Radio,
	TextInput,
	Toggle,
} from "../ui/primitives";
import { EmptyLine, LoadError, Skeleton } from "../ui/QueryState";
import { botLabel } from "./bot-name";

/** 工具规则条数上限（同服务端）。 */
const MAX_TOOL_RULES = 200;

type Bot = Schemas["Bot"];

/** 小节标题。 */
function Heading({ children }: { children: ReactNode }): ReactNode {
	return <h4 className="font-[550] text-[13px] text-fg">{children}</h4>;
}

/** 一组 Bot 复选框。 */
function BotChecks({
	bots,
	value,
	onChange,
}: {
	bots: readonly Bot[];
	value: readonly string[];
	onChange: (ids: string[]) => void;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<ul className="flex flex-col gap-0.5">
			{bots.map((b) => (
				<li key={b.id} data-bot={b.id}>
					{/* biome-ignore lint/a11y/noLabelWithoutControl: 控件为 Checkbox 组件（内含原生 input） */}
					<label className="flex cursor-pointer items-center gap-2 rounded-md px-2 py-1 text-sm hover:bg-hover">
						<Checkbox
							checked={value.includes(b.id)}
							onChange={(e) =>
								onChange(
									e.target.checked
										? [...value, b.id]
										: value.filter((id) => id !== b.id),
								)
							}
						/>
						<span className="truncate">{botLabel(b, t)}</span>
					</label>
				</li>
			))}
		</ul>
	);
}

/** 一组单选（同一 `name`）。 */
function Choice<T extends string>({
	name,
	value,
	options,
	onChange,
}: {
	name: string;
	value: T;
	options: readonly { value: T; label: string }[];
	onChange: (v: T) => void;
}): ReactNode {
	return (
		<div className="flex flex-wrap gap-x-4 gap-y-1">
			{options.map((o) => (
				// biome-ignore lint/a11y/noLabelWithoutControl: 控件为 Radio 组件（内含原生 input）
				<label
					key={o.value}
					className="flex cursor-pointer items-center gap-2 text-sm"
				>
					<Radio
						name={name}
						checked={value === o.value}
						onChange={() => onChange(o.value)}
					/>
					{o.label}
				</label>
			))}
		</div>
	);
}

/** 一个工具的规则：跟随服务器（没有规则）或指定 Bot。 */
function ToolRow({
	name,
	description,
	missing,
	rule,
	bots,
	onChange,
}: {
	name: string;
	description?: string;
	/** 服务器这次没列出（只剩已保存的规则，可以删除） */
	missing: boolean;
	rule: McpToolAccess | undefined;
	bots: readonly Bot[];
	onChange: (bots: string[] | null) => void;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<li
			data-mcp-tool={name}
			className="flex flex-col gap-1.5 rounded-md border border-border px-3 py-2"
		>
			<div className="flex min-w-0 items-start gap-2">
				<span className="flex min-w-0 flex-1 flex-col gap-0.5">
					<span className="truncate font-mono text-sm">{name}</span>
					{missing ? (
						<span className="text-faint text-xs">
							{t("assistantSettings.mcpAccess.toolUnlisted")}
						</span>
					) : (
						description && (
							<span className="break-words text-faint text-xs">
								{description}
							</span>
						)
					)}
				</span>
				{missing && (
					<IconButton
						icon="trash"
						box="sm"
						label={t("assistantSettings.mcpAccess.toolRemove", { name })}
						onClick={() => onChange(null)}
					/>
				)}
			</div>
			{!missing && (
				<Choice
					name={`mcp-tool-${name}`}
					value={rule ? "pick" : "follow"}
					options={[
						{
							value: "follow",
							label: t("assistantSettings.mcpAccess.toolFollow"),
						},
						{ value: "pick", label: t("assistantSettings.mcpAccess.toolPick") },
					]}
					onChange={(v) => onChange(v === "pick" ? [] : null)}
				/>
			)}
			{rule && <BotChecks bots={bots} value={rule.bots} onChange={onChange} />}
		</li>
	);
}

export function McpAccessDialog({
	server,
	botsOff,
	onClose,
}: {
	server: AssistantMcpServer;
	/** Bots 侧总开关关着：所有 Bot 与后台研究都用不到这台服务器 */
	botsOff: boolean;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const access = useMcpServerAccess(server.name);
	const put = usePutMcpServerAccess();
	const botList = useBots(false, server.usable);
	const bots = (botList.data?.bots ?? []).filter((b) => !b.archivedAt);
	const saved = access.data;
	// null = 没改过，显示已保存的值
	const [workers, setWorkers] = useState<boolean | null>(null);
	const [mode, setMode] = useState<"all" | "some" | null>(null);
	const [picked, setPicked] = useState<string[] | null>(null);
	const [rules, setRules] = useState<McpToolAccess[] | null>(null);
	const [toolsOpen, setToolsOpen] = useState(false);
	const [manual, setManual] = useState("");
	// 展开「按工具细分」时才连上游列工具
	const tools = useAssistantMcpServerTools(
		server.name,
		server.usable && toolsOpen,
	);

	const curWorkers = workers ?? saved?.workers ?? server.workers;
	const curMode = mode ?? (saved?.bots === null ? "all" : "some");
	const curPicked = picked ?? saved?.bots ?? [];
	const curRules = rules ?? saved?.tools ?? [];
	const listed = tools.data?.tools ?? [];
	const unlisted = curRules.filter(
		(r) => !listed.some((x) => x.name === r.tool),
	);
	const manualMode = tools.isLoadingError;
	const sse =
		tools.error instanceof ApiError &&
		tools.error.code === "unsupported_transport";
	const manualName = manual.trim();
	const manualTooLong = [...manualName].length > MCP_TOOL_NAME_MAX;
	const tooMany = curRules.length > MAX_TOOL_RULES;
	const draft = { workers, mode, picked, rules, manual };
	const settle = useSettle(draft, onClose);

	const setRule = (tool: string, ids: string[] | null) => {
		const has = curRules.some((r) => r.tool === tool);
		if (ids === null) setRules(curRules.filter((r) => r.tool !== tool));
		else if (has)
			setRules(
				curRules.map((r) => (r.tool === tool ? { tool, bots: ids } : r)),
			);
		else setRules([...curRules, { tool, bots: ids }]);
	};
	const addManual = () => {
		if (!manualName || manualTooLong) return;
		if (!curRules.some((r) => r.tool === manualName))
			setRules([...curRules, { tool: manualName, bots: [] }]);
		setManual("");
	};
	const save = () =>
		put.mutate(
			{
				name: server.name,
				body: (latest) => ({
					...(curWorkers !== latest.workers && workers !== null
						? { workers: curWorkers }
						: {}),
					bots:
						mode === null && picked === null
							? latest.bots
							: curMode === "some"
								? curPicked
								: null,
					tools: rules ?? latest.tools,
				}),
			},
			{ onSuccess: () => settle(draft) },
		);
	const managed = put.error instanceof ApiError && put.error.code === "managed";

	return (
		<Dialog
			open
			wide
			onClose={onClose}
			title={t("assistantSettings.mcpAccess.title", { name: server.name })}
			footer={
				<>
					<Button onClick={onClose}>{t("common.cancel")}</Button>
					<Button
						variant="primary"
						busy={put.isPending}
						disabled={!saved || tooMany}
						onClick={save}
					>
						{t("common.save")}
					</Button>
				</>
			}
		>
			<div data-testid="mcp-access" className="flex flex-col gap-4">
				<p className="text-muted text-xs">
					{t("assistantSettings.mcpAccess.note")}
				</p>
				<LoadError query={access} />
				{access.isPending ? (
					<Skeleton variant="block" height={220} />
				) : access.isLoadingError ? null : (
					<>
						<section className="flex flex-col gap-1.5">
							<div className="flex items-center justify-between gap-3">
								<Heading>{t("assistantSettings.mcpAccess.workers")}</Heading>
								<Toggle
									hideLabel
									checked={curWorkers}
									disabled={saved?.workersLocked === true}
									label={t("assistantSettings.mcpAccess.workers")}
									onChange={setWorkers}
								/>
							</div>
							<p className="text-faint text-xs">
								{saved?.workersLocked
									? t("assistantSettings.mcpAccess.workersLocked")
									: t("assistantSettings.mcpAccess.workersHint")}
							</p>
							{!curWorkers && (!server.usable || botsOff) && (
								<Callout tone="warn">
									{t("assistantSettings.mcpAccess.nobody")}
								</Callout>
							)}
						</section>
						{server.usable && botsOff && (
							<p
								data-testid="mcp-access-bots-off"
								className="text-muted text-xs"
							>
								{t("assistantSettings.mcpAccess.botsOff")}
							</p>
						)}
						{/* 总开关关着时整块禁用（fieldset 的 disabled 连带禁用其中所有控件） */}
						<fieldset
							disabled={botsOff}
							className="m-0 flex min-w-0 flex-col gap-4 border-0 p-0 disabled:opacity-50"
						>
							{server.usable && (
								<section className="flex flex-col gap-1.5">
									<Heading>{t("assistantSettings.mcpAccess.bots")}</Heading>
									<Choice
										name="mcp-access-bots"
										value={curMode}
										options={[
											{
												value: "all",
												label: t("assistantSettings.mcpAccess.botsAllOption"),
											},
											{
												value: "some",
												label: t("assistantSettings.mcpAccess.botsSomeOption"),
											},
										]}
										onChange={(next) => {
											// 名单记到本地：存过一次之后，已保存的那份不再是眼前这份
											if (picked === null) setPicked(curPicked);
											setMode(next);
										}}
									/>
									{curMode === "some" &&
										(botList.isPending ? (
											<Skeleton variant="rows" count={2} />
										) : botList.isLoadingError ? (
											<LoadError query={botList} />
										) : (
											<>
												<BotChecks
													bots={bots}
													value={curPicked}
													onChange={setPicked}
												/>
												{curPicked.length === 0 && (
													<p className="text-faint text-xs">
														{t("assistantSettings.mcpAccess.botsPickedNone")}
													</p>
												)}
											</>
										))}
								</section>
							)}
							{server.usable && (
								<section className="flex flex-col gap-1.5">
									<button
										type="button"
										aria-expanded={toolsOpen}
										onClick={() => setToolsOpen(!toolsOpen)}
										className="flex items-center gap-1 self-start rounded-md text-left hover:text-fg"
									>
										<Icon
											name={toolsOpen ? "chevronDown" : "chevronRight"}
											size={13}
											aria-hidden
										/>
										<Heading>
											{t("assistantSettings.mcpAccess.tools")}
											{curRules.length > 0 && ` (${curRules.length})`}
										</Heading>
									</button>
									{toolsOpen && (
										<>
											<p className="text-faint text-xs">
												{t("assistantSettings.mcpAccess.toolsHint")}
											</p>
											{tools.isPending ? (
												<Skeleton variant="rows" />
											) : (
												<>
													{manualMode && (
														<p className="text-muted text-xs">
															{sse
																? t("assistantSettings.mcpAccess.toolsSse")
																: t("assistantSettings.mcpAccess.toolsFailed", {
																		error: describeError(tools.error, t),
																	})}
														</p>
													)}
													{manualMode && !sse && (
														<Button
															size="sm"
															icon="refresh"
															className="self-start"
															onClick={() => void tools.refetch()}
														>
															{t("loadState.retry")}
														</Button>
													)}
													{!manualMode &&
														listed.length === 0 &&
														unlisted.length === 0 && (
															<EmptyLine>
																{t("assistantSettings.mcpAccess.toolsEmpty")}
															</EmptyLine>
														)}
													<ul className="flex flex-col gap-1.5">
														{listed.map((tool) => (
															<ToolRow
																key={tool.name}
																name={tool.name}
																description={tool.description}
																missing={false}
																rule={curRules.find(
																	(r) => r.tool === tool.name,
																)}
																bots={bots}
																onChange={(ids) => setRule(tool.name, ids)}
															/>
														))}
														{unlisted.map((r) => (
															<ToolRow
																key={r.tool}
																name={r.tool}
																missing
																rule={r}
																bots={bots}
																onChange={(ids) => setRule(r.tool, ids)}
															/>
														))}
													</ul>
													{manualMode && (
														<div className="flex items-center gap-2">
															<TextInput
																aria-label={t(
																	"assistantSettings.mcpAccess.toolAddLabel",
																)}
																placeholder={t(
																	"assistantSettings.mcpAccess.toolAddLabel",
																)}
																value={manual}
																onChange={(e) => setManual(e.target.value)}
																onKeyDown={(e) => {
																	if (
																		e.key === "Enter" &&
																		!isImeKeyEvent(e.nativeEvent)
																	) {
																		e.preventDefault();
																		addManual();
																	}
																}}
															/>
															<Button
																icon="plus"
																disabled={!manualName || manualTooLong}
																onClick={addManual}
															>
																{t("assistantSettings.mcpAccess.toolAdd")}
															</Button>
														</div>
													)}
													{manualTooLong && (
														<p role="alert" className="text-err text-xs">
															{t("assistantSettings.mcpAccess.toolTooLong", {
																max: MCP_TOOL_NAME_MAX,
															})}
														</p>
													)}
												</>
											)}
										</>
									)}
									{tooMany && (
										<p role="alert" className="text-err text-xs">
											{t("assistantSettings.mcpAccess.tooMany", {
												max: MAX_TOOL_RULES,
											})}
										</p>
									)}
								</section>
							)}
						</fieldset>
					</>
				)}
				{managed ? (
					<p role="alert" className="text-err text-sm">
						{t("assistantSettings.mcpAccess.managed")}
					</p>
				) : (
					<ErrorText error={put.error} />
				)}
			</div>
		</Dialog>
	);
}
