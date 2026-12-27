/**
 * 设置 → 守门人（M42）：助手对外动作的审查与确认。近 7 天的统计与最近审查记录在「记录」标签，其余在「设置」标签：
 * 1. 模式：自动（缺省）/ 每次问我 / 全部放行，单选即保存。
 * 2. 近 7 天：外部调用、免审、进审查、拦下、出卡、底线卡、限额卡、平均审查延迟；外部调用带按天的迷你曲线。
 * 3. 工具（`GateToolsGroup`）：按 MCP 服务器分组的判定预览与覆盖、「只读工具也要审查」开关，以及过守门人的 oryn 操作。
 * 4. 限额：分「每个 Bot」「所有 Bot 合计」「单次」三小组，本地校验上下限，整组保存。
 * 5. 我的身份与环境描述：身份一行一条，环境描述 2000 字以内，整组保存。
 * 6. 允许说明 / 先问我（`GateInstructions`）：逐条增删即保存。
 * 7. 守门人模型：`models.chain`（第一个是实际使用的）或解析失败的原因，指向「模型与角色」。
 * 8. 最近审查记录（`GateReviews`）。
 *
 * 保存语义：只提交改过的字段。单选、开关、下拉、列表增删每次改动单独保存；限额与身份 / 环境是带「保存」的分组，
 * 未保存的编辑是页内草稿：收到 `assistant.gate.changed` 时查询失效重拉，草稿不被覆盖；重拉失败时表单照旧，错误显示在
 * 页首。400 的字段错误显示在对应控件下方。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import {
	GATE_ENVIRONMENT_MAX,
	GATE_ITEM_MAX,
	GATE_LIMIT_MAX,
	GATE_LIST_MAX,
	type GateData,
	type GateDefaults,
	type GateMode,
	type GateSettings as GateSettingsBody,
	type GateStatCounts,
	gateFieldError,
	useGate,
	useGateStats,
	usePatchGate,
	useRealtimeGateSync,
} from "../../api/gate-queries";
import { GroupNote } from "../../components/settings/agent-config-ui";
import { InfoTip } from "../../components/ui/InfoTip";
import { ModelLogo } from "../../components/ui/ModelLogo";
import {
	Button,
	ErrorText,
	Radio,
	Sparkline,
	TextArea,
	TextInput,
} from "../../components/ui/primitives";
import {
	LoadError,
	QueryState,
	Skeleton,
} from "../../components/ui/QueryState";
import {
	FormField,
	Group,
	GroupList,
	GroupPanel,
	GroupRow,
	StatusText,
} from "../../components/ui/workbench";
import { formatCount } from "../../lib/format";
import { useUnsaved } from "../../lib/leave-page";
import { modelBrand, shortModelName } from "../../lib/model-brand";
import { withEdit } from "../../lib/patch";
import { GateInstructions } from "./gate/GateInstructions";
import { GateReviews } from "./gate/GateReviews";
import { GateToolsGroup } from "./gate/GateToolsGroup";
import { FieldMessage, type GateArea, type GateEditor } from "./gate/gate-ui";

const MODES: readonly GateMode[] = ["auto", "ask", "allow"];
/** 三小组，每组两项。 */
const LIMIT_GROUPS = [
	{ key: "perBot", limits: ["quotaHourly", "quotaNewRecipientsDaily"] },
	{
		key: "allBots",
		limits: ["totalQuotaHourly", "totalQuotaNewRecipientsDaily"],
	},
	{ key: "perAction", limits: ["quotaPerMessage", "bulkDeleteThreshold"] },
] as const satisfies readonly {
	key: string;
	limits: readonly (keyof GateDefaults)[];
}[];
type LimitKey = (typeof LIMIT_GROUPS)[number]["limits"][number];
const LIMITS: readonly LimitKey[] = LIMIT_GROUPS.flatMap((g) => g.limits);

export default function GateSettings({ tab }: { tab?: string }): ReactNode {
	useRealtimeGateSync();
	const gate = useGate();
	return (
		<>
			<LoadError query={gate} />
			{tab === "?tab=log" ? (
				<>
					<StatsGroup />
					<GateReviews />
				</>
			) : (
				<>
					{gate.isPending && <Skeleton />}
					{gate.data && <GateGroups data={gate.data} />}
				</>
			)}
		</>
	);
}

function GateGroups({ data }: { data: GateData }): ReactNode {
	const patch = usePatchGate();
	// 最近一次保存由哪一组发起
	const [area, setArea] = useState<GateArea>("mode");
	const submitted = withEdit<GateSettingsBody>(data.settings, patch.variables);
	const fieldError = patch.isPending ? null : gateFieldError(patch.error);
	const editor: GateEditor = {
		current: patch.isPending ? submitted : data.settings,
		defaults: data.defaults,
		busy: patch.isPending,
		save: (at, edit, onSuccess) => {
			setArea(at);
			patch.mutate(edit, onSuccess ? { onSuccess } : undefined);
		},
		fieldError,
		submitted,
		areaError: (at) =>
			at === area && patch.error && !fieldError ? (
				<ErrorText error={patch.error} />
			) : null,
	};
	return (
		<>
			<ModeGroup editor={editor} />
			<GateToolsGroup editor={editor} />
			<LimitsGroup editor={editor} />
			<AboutGroup editor={editor} />
			<GateInstructions editor={editor} kind="allow" />
			<GateInstructions editor={editor} kind="block" />
			<ModelGroup data={data} />
		</>
	);
}

function ModeGroup({ editor }: { editor: GateEditor }): ReactNode {
	const { t } = useTranslation();
	const { current, busy, save, fieldError } = editor;
	return (
		<Group id="gate-mode" title={t("gateSettings.mode.title")}>
			<fieldset
				disabled={busy}
				className="contents"
				aria-label={t("gateSettings.mode.title")}
			>
				<ul className="glass-static divide-y divide-border overflow-hidden rounded-lg">
					{MODES.map((m) => (
						<li
							key={m}
							className="flex items-start transition-colors duration-150 hover:bg-raised"
						>
							{/* biome-ignore lint/a11y/noLabelWithoutControl: 控件为 Radio 组件（内含原生 input） */}
							<label
								data-gate-mode={m}
								className="flex min-h-14 min-w-0 flex-1 cursor-pointer items-start gap-3 py-3 pr-3 pl-3.5"
							>
								<Radio
									name="gate-mode"
									className="mt-0.5"
									checked={current.mode === m}
									onChange={() => save("mode", { mode: m })}
								/>
								<span className="flex min-w-0 flex-1 flex-col gap-0.5">
									<span className="flex items-center gap-1.5 font-[550] text-fg text-sm">
										{t(`gateSettings.mode.${m}`)}
										{m === "auto" && (
											<span className="font-normal text-faint text-xs">
												{t("gateSettings.mode.default")}
											</span>
										)}
									</span>
									<span className="text-xs text-muted leading-normal">
										{t(`gateSettings.mode.${m}Hint`)}
									</span>
								</span>
							</label>
							{m !== "auto" && (
								<span className="inline-flex py-3.5 pr-3.5">
									<InfoTip
										label={t("ui.tipOf", { name: t(`gateSettings.mode.${m}`) })}
									>
										{t(`gateSettings.mode.${m}Tip`)}
									</InfoTip>
								</span>
							)}
						</li>
					))}
				</ul>
			</fieldset>
			{fieldError?.field === "mode" && (
				<FieldMessage>
					{t("gateSettings.fieldError", { detail: fieldError.detail })}
				</FieldMessage>
			)}
			{editor.areaError("mode")}
		</Group>
	);
}

const STAT_KEYS = [
	"calls",
	"skipped",
	"reviewed",
	"blocked",
	"cards",
	"floorCards",
	"quotaCards",
	"avgLatencyMs",
] as const satisfies readonly (keyof GateStatCounts)[];

function StatsGroup(): ReactNode {
	const { t } = useTranslation();
	const stats = useGateStats();
	return (
		<Group
			id="gate-stats"
			title={t("gateSettings.stats.title")}
			meta={stats.data?.timezone}
		>
			<QueryState
				query={stats}
				skeleton={<Skeleton variant="block" height={132} />}
			>
				{(d) => (
					<GroupPanel>
						<dl
							data-testid="gate-stats"
							className="m-0 grid grid-cols-2 gap-x-4 gap-y-3 sm:grid-cols-4"
						>
							{STAT_KEYS.map((k) => {
								const v = d.totals[k];
								return (
									<div key={k} className="flex min-w-0 flex-col gap-0.5">
										<dt className="truncate text-muted text-xs">
											{t(`gateSettings.stats.${k}`)}
										</dt>
										<dd
											data-gate-stat={k}
											className="m-0 font-semibold text-fg text-lg tabular-nums"
										>
											{k === "avgLatencyMs"
												? v > 0
													? t("gateSettings.stats.seconds", {
															s: (v / 1000).toFixed(1),
														})
													: "–"
												: formatCount(v)}
										</dd>
										{k === "calls" && d.days.length > 1 && (
											<Sparkline
												className="text-muted"
												values={d.days.map((day) => day.counts.calls)}
												label={t("gateSettings.stats.callsByDay", {
													values: d.days
														.map((day) => `${day.date} ${day.counts.calls}`)
														.join(", "),
												})}
											/>
										)}
									</div>
								);
							})}
						</dl>
					</GroupPanel>
				)}
			</QueryState>
			<GroupNote>{t("gateSettings.stats.hint")}</GroupNote>
		</Group>
	);
}

/** 限额输入框里的值是否为 1..max 的整数。 */
function limitValid(raw: string, max: number): boolean {
	const n = Number(raw);
	return /^\d+$/.test(raw.trim()) && n >= 1 && n <= max;
}

function LimitsGroup({ editor }: { editor: GateEditor }): ReactNode {
	const { t } = useTranslation();
	const { current, defaults, busy, save, fieldError } = editor;
	// 总上限是 M44 加的可选字段：旧服务端没有时按缺省值显示
	const saved = (k: LimitKey) => current[k] ?? defaults[k];
	// 未保存的编辑（null = 没在编辑，显示服务端值）
	const [draft, setDraft] = useState<Partial<Record<LimitKey, string>> | null>(
		null,
	);
	const value = (k: LimitKey) => draft?.[k] ?? String(saved(k));
	const invalid = LIMITS.filter(
		(k) => !limitValid(value(k), GATE_LIMIT_MAX[k]),
	);
	const dirty = LIMITS.some((k) => Number(value(k)) !== saved(k));
	// 换到「记录」标签会卸载表单，所以跟着查询参数算
	useUnsaved(dirty || (busy && draft !== null), true);
	return (
		<Group
			id="gate-limits"
			title={t("gateSettings.limits.title")}
			tip={t("gateSettings.limits.hint")}
		>
			<GroupPanel>
				<div data-draft-kept="" className="flex flex-col gap-5">
					{LIMIT_GROUPS.map((g) => (
						<fieldset key={g.key} className="m-0 min-w-0 border-0 p-0">
							<legend className="mb-2 p-0 text-muted text-xs">
								{t(`gateSettings.limits.group.${g.key}`)}
							</legend>
							<div className="grid gap-4 sm:grid-cols-2">
								{g.limits.map((k: LimitKey) => {
									const bad = invalid.includes(k);
									return (
										<FormField
											key={k}
											label={t(`gateSettings.limits.${k}`)}
											tip={
												k === "bulkDeleteThreshold"
													? t("gateSettings.limits.bulkDeleteTip")
													: undefined
											}
											aside={t("gateSettings.limits.default", {
												n: defaults[k],
											})}
										>
											{(p) => (
												<div className="flex flex-col gap-1">
													<TextInput
														{...p}
														type="number"
														inputMode="numeric"
														min={1}
														max={GATE_LIMIT_MAX[k]}
														step={1}
														data-gate-limit={k}
														aria-invalid={
															bad || fieldError?.field === k || undefined
														}
														disabled={busy}
														value={value(k)}
														onChange={(e) =>
															setDraft((d) => ({ ...d, [k]: e.target.value }))
														}
													/>
													{bad ? (
														<FieldMessage>
															{t("gateSettings.limits.range", {
																max: GATE_LIMIT_MAX[k],
															})}
														</FieldMessage>
													) : (
														fieldError?.field === k && (
															<FieldMessage>
																{t("gateSettings.fieldError", {
																	detail: fieldError.detail,
																})}
															</FieldMessage>
														)
													)}
												</div>
											)}
										</FormField>
									);
								})}
							</div>
						</fieldset>
					))}
				</div>
				<div className="flex flex-wrap items-center justify-end gap-2">
					<Button
						size="sm"
						variant="ghost"
						pending={busy}
						disabled={LIMITS.every((k) => saved(k) === defaults[k])}
						onClick={() =>
							save(
								"limits",
								Object.fromEntries(LIMITS.map((k) => [k, defaults[k]])),
								() => setDraft(null),
							)
						}
					>
						{t("gateSettings.limits.reset")}
					</Button>
					{draft && (
						<Button
							size="sm"
							variant="ghost"
							pending={busy}
							onClick={() => setDraft(null)}
						>
							{t("gateSettings.discard")}
						</Button>
					)}
					<Button
						size="sm"
						variant="primary"
						data-gate-save="limits"
						pending={busy}
						disabled={!dirty || invalid.length > 0}
						onClick={() =>
							save(
								"limits",
								Object.fromEntries(
									LIMITS.filter((k) => Number(value(k)) !== saved(k)).map(
										(k) => [k, Number(value(k))],
									),
								),
								() => setDraft(null),
							)
						}
					>
						{t("common.save")}
					</Button>
				</div>
			</GroupPanel>
			{editor.areaError("limits")}
		</Group>
	);
}

/** 身份文本框：一行一条，去首尾空白，空行与重复的去掉。 */
function parseLines(text: string): string[] {
	return [
		...new Set(
			text
				.split("\n")
				.map((s) => s.trim())
				.filter(Boolean),
		),
	];
}

function AboutGroup({ editor }: { editor: GateEditor }): ReactNode {
	const { t } = useTranslation();
	const { current, busy, save, fieldError } = editor;
	// 未保存的编辑（null = 没在编辑，显示服务端值）
	const [identities, setIdentities] = useState<string | null>(null);
	const [environment, setEnvironment] = useState<string | null>(null);
	const idText = identities ?? current.identities.join("\n");
	const idList = parseLines(idText);
	const idTooMany = idList.length > GATE_LIST_MAX;
	const idTooLong = idList.find((s) => [...s].length > GATE_ITEM_MAX);
	const envText = environment ?? current.environment;
	const envCount = [...envText].length;
	const envOver = envCount > GATE_ENVIRONMENT_MAX;
	const idDirty = idList.join("\n") !== current.identities.join("\n");
	const envDirty = envText.trim() !== current.environment;
	const dirty = idDirty || envDirty;
	useUnsaved(
		dirty || (busy && (identities !== null || environment !== null)),
		true,
	);
	const idServerError =
		fieldError?.field === "identities"
			? t("gateSettings.fieldError", {
					detail:
						fieldError.index !== undefined
							? `${editor.submitted?.identities[fieldError.index] ?? ""}: ${fieldError.detail}`
							: fieldError.detail,
				})
			: null;
	return (
		<Group id="gate-about" title={t("gateSettings.about.title")}>
			<GroupPanel>
				<FormField
					label={t("gateSettings.about.identities")}
					aside={t("gateSettings.about.identitiesAside")}
				>
					{(p) => (
						<div className="flex flex-col gap-1">
							<TextArea
								{...p}
								rows={3}
								data-gate-field="identities"
								data-draft-kept=""
								aria-invalid={
									idTooMany || !!idTooLong || !!idServerError || undefined
								}
								placeholder={t("gateSettings.about.identitiesPlaceholder")}
								disabled={busy}
								value={idText}
								onChange={(e) => setIdentities(e.target.value)}
							/>
							{idTooMany ? (
								<FieldMessage>
									{t("gateSettings.tooMany", { max: GATE_LIST_MAX })}
								</FieldMessage>
							) : idTooLong ? (
								<FieldMessage>
									{t("gateSettings.itemTooLong", { max: GATE_ITEM_MAX })}
								</FieldMessage>
							) : (
								idServerError && <FieldMessage>{idServerError}</FieldMessage>
							)}
						</div>
					)}
				</FormField>
				<FormField label={t("gateSettings.about.environment")}>
					{(p) => (
						<div className="flex flex-col gap-1">
							<TextArea
								{...p}
								mono={false}
								rows={5}
								data-gate-field="environment"
								data-draft-kept=""
								aria-invalid={
									envOver || fieldError?.field === "environment" || undefined
								}
								placeholder={t("gateSettings.about.environmentPlaceholder")}
								disabled={busy}
								value={envText}
								onChange={(e) => setEnvironment(e.target.value)}
							/>
							<div className="flex items-start justify-between gap-3 text-xs">
								<span className="min-w-0">
									{envOver ? (
										<FieldMessage>
											{t("gateSettings.about.environmentTooLong", {
												max: GATE_ENVIRONMENT_MAX,
											})}
										</FieldMessage>
									) : (
										fieldError?.field === "environment" && (
											<FieldMessage>
												{t("gateSettings.fieldError", {
													detail: fieldError.detail,
												})}
											</FieldMessage>
										)
									)}
								</span>
								<span
									data-testid="gate-environment-count"
									className={`shrink-0 tabular-nums ${envOver ? "text-err" : "text-faint"}`}
								>
									{envCount} / {GATE_ENVIRONMENT_MAX}
								</span>
							</div>
						</div>
					)}
				</FormField>
				<div className="flex flex-wrap items-center justify-end gap-2">
					{(identities !== null || environment !== null) && (
						<Button
							size="sm"
							variant="ghost"
							pending={busy}
							onClick={() => {
								setIdentities(null);
								setEnvironment(null);
							}}
						>
							{t("gateSettings.discard")}
						</Button>
					)}
					<Button
						size="sm"
						variant="primary"
						data-gate-save="about"
						pending={busy}
						disabled={!dirty || idTooMany || !!idTooLong || envOver}
						onClick={() =>
							save(
								"about",
								{
									...(idDirty ? { identities: idList } : {}),
									...(envDirty ? { environment: envText.trim() } : {}),
								},
								() => {
									setIdentities(null);
									setEnvironment(null);
								},
							)
						}
					>
						{t("common.save")}
					</Button>
				</div>
			</GroupPanel>
			<GroupNote>{t("gateSettings.about.hint")}</GroupNote>
			{editor.areaError("about")}
		</Group>
	);
}

function ModelGroup({ data }: { data: GateData }): ReactNode {
	const { t } = useTranslation();
	const { chain, error } = data.models;
	return (
		<Group
			id="gate-model"
			title={t("gateSettings.model.title")}
			tip={t("gateSettings.model.hint")}
			action={
				<Link
					to="/settings/agent-models"
					className="text-accent-ink text-xs underline-offset-2 hover:underline"
				>
					{t("gateSettings.model.link")}
				</Link>
			}
		>
			<GroupList>
				{error || chain.length === 0 ? (
					<GroupRow
						icon="alert"
						title={t("gateSettings.model.unresolved")}
						meta={
							<span data-testid="gate-model-error" className="break-all">
								{error ?? t("gateSettings.model.empty")}
							</span>
						}
						trailing={
							<StatusText tone="err">
								{t("gateSettings.model.failing")}
							</StatusText>
						}
					/>
				) : (
					chain.map((m, i) => {
						const brand = modelBrand(m.id, m.provider);
						return (
							<GroupRow
								key={`${m.provider}/${m.id}`}
								leading={
									<span className="grid h-7 w-7 shrink-0 place-items-center rounded-[8px] bg-inset">
										<ModelLogo model={m.id} provider={m.provider} size={15} />
									</span>
								}
								title={
									<span
										data-gate-model={i}
										className="truncate"
										title={`${m.provider}/${m.id}`}
									>
										{shortModelName(m.id, brand)}
									</span>
								}
								meta={
									<span className="font-mono">{`${m.provider}/${m.id}`}</span>
								}
								trailing={
									<StatusText tone={i === 0 ? "ok" : "neutral"}>
										{t(
											i === 0
												? "gateSettings.model.inUse"
												: "gateSettings.model.fallback",
										)}
									</StatusText>
								}
							/>
						);
					})
				)}
			</GroupList>
		</Group>
	);
}
