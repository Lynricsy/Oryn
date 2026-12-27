/**
 * 设置 → 回收与存储：控制面的运维参数（空闲回收、数据保留、磁盘上限、工作区回收），改动压在 orynd.yaml 之上，重启后仍在。
 * - 显示的都是生效值，页面上没有裸的 0（见 `NumberSpec.zero`）；数字框失焦或回车提交，每次只发改动的那一个字段。值没变、输入不合法都不发请求。
 * - 在这里改过的键：说明后追加配置文件里的原值，行尾多一个「恢复」（发 null，回落 orynd.yaml）。
 * - 保留期变短（0 = 永久 / 跟随线程，按无穷大比较）先二次确认：清理会永久删除超出保留期的旧记录或备份。
 * - 同一时间只发一个请求，进行中禁用全部控件；服务端拒绝时错误显示在该分组下，输入框还原成生效值。
 * - 服务器数据盘快满时（`diskLow`）最上面有一条提醒，空间恢复后自动消失。
 * - 「工作区回收」分组末尾是备份用量（M39 `GET workspace-archives/usage`）：已用 / 上限、份数与待释放的环境数、最近几次失败的原因。
 */
import { useQueryClient } from "@tanstack/react-query";
import { type ReactNode, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { useAttention } from "../../api/attention-queries";
import {
	type OpsSettings,
	type OpsSettingsPatch,
	type OpsSettingsState,
	patchOpsSettings,
	useOpsSettings,
	useWorkspaceArchiveUsage,
} from "../../api/ops-settings-queries";
import { useAsync } from "../../components/settings/useAsync";
import { Callout, Meter, thresholdTone } from "../../components/ui/data";
import type { IconName } from "../../components/ui/icons";
import {
	Button,
	ErrorText,
	Select,
	Spinner,
	TextInput,
	Toggle,
} from "../../components/ui/primitives";
import { LoadError, Skeleton } from "../../components/ui/QueryState";
import { Group, GroupList, GroupRow } from "../../components/ui/workbench";
import { diskLowTitle } from "../../lib/attention";
import { confirmAction } from "../../lib/confirm";
import { formatBytes, formatDateTime, formatRelative } from "../../lib/format";
import { archiveFailLabel, archiveFixLabel } from "../../lib/workspace-archive";

type GroupId = "idle" | "retention" | "disk" | "workspace";
type Unit = "minutes" | "hours" | "days" | "gb";

/** 每个单位对应的原始值：时长是毫秒，容量本身就是 GB。 */
const UNIT_SIZE: Record<Unit, number> = {
	minutes: 60_000,
	hours: 3_600_000,
	days: 86_400_000,
	gb: 1,
};

type NumberName =
	| "agentIdleMs"
	| "userIdleMs"
	| "stopAfterFrozenMs"
	| "samplesMs"
	| "eventsMs"
	| "usageMs"
	| "maxMirrorGb"
	| "minFreeGb"
	| "maxLfsCacheGb"
	| "maxTotalGb"
	| "maxSnapshotGb"
	| "reclaimAfterMs"
	| "reclaimNoticeMs"
	| "archiveRetentionMs"
	| "archiveMaxTotalGb";

interface NumberSpec {
	/** JSON 字段名，也是文案键 */
	name: NumberName;
	/** YAML 点路径，对应 `overridden` 里的元素 */
	key: string;
	/** 说明收进标题旁的小图标；缺省一直显示在标题下 */
	hintAsTip?: true;
	unit: Unit;
	icon: IconName;
	get: (s: OpsSettings) => number;
	patch: (v: number | null) => OpsSettingsPatch;
	/**
	 * 接口里 0 的含义：数字是「用这个默认值」，界面直接显示它；文案键是一种单独的选择（永久、不限……），
	 * 用下拉选，不让主人填 0。没有的是普通数字。
	 */
	zero?:
		| number
		| "forever"
		| "auto"
		| "never"
		| "silent"
		| "thread"
		| "unlimited";
	/** 设了就是保留期：变短前二次确认，值是确认框正文的文案键 */
	shortenBody?:
		| "serverSettings.shortenBody"
		| "serverSettings.shortenArchiveBody";
}

const IDLE: readonly NumberSpec[] = [
	{
		name: "agentIdleMs",
		hintAsTip: true,
		key: "idle.agent_idle",
		unit: "minutes",
		icon: "robot",
		get: (s) => s.idle.agentIdleMs,
		patch: (v) => ({ idle: { agentIdleMs: v } }),
	},
	{
		name: "userIdleMs",
		key: "idle.user_idle",
		unit: "minutes",
		icon: "user",
		get: (s) => s.idle.userIdleMs,
		patch: (v) => ({ idle: { userIdleMs: v } }),
	},
	{
		name: "stopAfterFrozenMs",
		key: "idle.stop_after_frozen",
		unit: "hours",
		icon: "timer",
		get: (s) => s.idle.stopAfterFrozenMs,
		patch: (v) => ({ idle: { stopAfterFrozenMs: v } }),
	},
];

const RETENTION: readonly NumberSpec[] = [
	{
		name: "samplesMs",
		zero: "forever",
		key: "stats.retention.samples",
		unit: "days",
		icon: "chart",
		get: (s) => s.statsRetention.samplesMs,
		patch: (v) => ({ statsRetention: { samplesMs: v } }),
		shortenBody: "serverSettings.shortenBody",
	},
	{
		name: "eventsMs",
		zero: "forever",
		key: "stats.retention.events",
		unit: "days",
		icon: "history",
		get: (s) => s.statsRetention.eventsMs,
		patch: (v) => ({ statsRetention: { eventsMs: v } }),
		shortenBody: "serverSettings.shortenBody",
	},
	{
		name: "usageMs",
		zero: "forever",
		key: "stats.retention.usage",
		unit: "days",
		icon: "coin",
		get: (s) => s.statsRetention.usageMs,
		patch: (v) => ({ statsRetention: { usageMs: v } }),
		shortenBody: "serverSettings.shortenBody",
	},
];

const DISK: readonly NumberSpec[] = [
	{
		name: "maxMirrorGb",
		zero: 5,
		key: "repos.max_mirror_gb",
		unit: "gb",
		icon: "hostedRepo",
		get: (s) => s.repos.maxMirrorGb,
		patch: (v) => ({ repos: { maxMirrorGb: v } }),
	},
	{
		name: "minFreeGb",
		zero: 2,
		key: "repos.min_free_gb",
		unit: "gb",
		icon: "hardDrives",
		get: (s) => s.repos.minFreeGb,
		patch: (v) => ({ repos: { minFreeGb: v } }),
	},
	{
		name: "maxLfsCacheGb",
		hintAsTip: true,
		zero: 2,
		key: "repos.max_lfs_cache_gb",
		unit: "gb",
		icon: "database",
		get: (s) => s.repos.maxLfsCacheGb,
		patch: (v) => ({ repos: { maxLfsCacheGb: v } }),
	},
	{
		name: "maxTotalGb",
		hintAsTip: true,
		key: "snapshots.max_total_gb",
		unit: "gb",
		icon: "stack",
		get: (s) => s.snapshots.maxTotalGb,
		patch: (v) => ({ snapshots: { maxTotalGb: v } }),
	},
	{
		name: "maxSnapshotGb",
		zero: "auto",
		key: "snapshots.max_snapshot_gb",
		unit: "gb",
		icon: "snapshot",
		get: (s) => s.snapshots.maxSnapshotGb,
		patch: (v) => ({ snapshots: { maxSnapshotGb: v } }),
	},
];

/** 工作区回收（M39）。 */
const WORKSPACE: readonly NumberSpec[] = [
	{
		name: "reclaimAfterMs",
		hintAsTip: true,
		zero: "never",
		key: "workspace.reclaim_after",
		unit: "days",
		icon: "hourglass",
		get: (s) => s.workspace.reclaimAfterMs,
		patch: (v) => ({ workspace: { reclaimAfterMs: v } }),
	},
	{
		name: "reclaimNoticeMs",
		zero: "silent",
		key: "workspace.reclaim_notice",
		unit: "hours",
		icon: "bell",
		get: (s) => s.workspace.reclaimNoticeMs,
		patch: (v) => ({ workspace: { reclaimNoticeMs: v } }),
	},
	{
		name: "archiveRetentionMs",
		hintAsTip: true,
		zero: "thread",
		key: "workspace.archive_retention",
		unit: "days",
		icon: "archive",
		get: (s) => s.workspace.archiveRetentionMs,
		patch: (v) => ({ workspace: { archiveRetentionMs: v } }),
		shortenBody: "serverSettings.shortenArchiveBody",
	},
	{
		name: "archiveMaxTotalGb",
		hintAsTip: true,
		zero: "unlimited",
		key: "workspace.archive_max_total_gb",
		unit: "gb",
		icon: "package",
		get: (s) => s.workspace.archiveMaxTotalGb,
		patch: (v) => ({ workspace: { archiveMaxTotalGb: v } }),
	},
];

const WAKE_KEY = "idle.wake_on_focus";

/** 原始值 → 按单位显示的数（时长可以是小数，如 90 秒显示 1.5 分钟）。 */
function shown(raw: number, unit: Unit): string {
	return String(Math.round((raw / UNIT_SIZE[unit]) * 1000) / 1000);
}

/** 输入框里的数：0 表示默认值的显示默认值，表示一种选择的留空。 */
function fieldText(raw: number, { zero, unit }: NumberSpec): string {
	if (raw === 0 && typeof zero === "string") return "";
	if (raw === 0 && zero !== undefined) return String(zero);
	return shown(raw, unit);
}

/** 保留期 a 是否比 b 短；0 = 永久。 */
function shorter(a: number, b: number): boolean {
	return (a === 0 ? Infinity : a) < (b === 0 ? Infinity : b);
}

/** 一行数字参数：数字框 + 单位，改过时追加配置文件里的原值与「恢复」。 */
function NumberRow({
	spec,
	state,
	busy,
	onSubmit,
}: {
	spec: NumberSpec;
	state: OpsSettingsState;
	busy: boolean;
	/** 提交新值（null = 恢复）；返回是否已生效，未生效时输入框还原 */
	onSubmit: (spec: NumberSpec, v: number | null) => Promise<boolean>;
}): ReactNode {
	const { t } = useTranslation();
	const { name } = spec;
	const title = t(`serverSettings.fields.${name}.title`);
	// 这两行看标题就懂，没有说明
	const hint =
		name === "userIdleMs" || name === "stopAfterFrozenMs"
			? undefined
			: t(`serverSettings.fields.${name}.hint`);
	const note = spec.hintAsTip ? undefined : hint;
	const unitLabel = t(`serverSettings.units.${spec.unit}`);
	const current = spec.get(state.effective);
	const display = fieldText(current, spec);
	const choice = typeof spec.zero === "string" ? spec.zero : null;
	/** 选了「自定义」、还没填数 */
	const [filling, setFilling] = useState(false);
	const custom = choice === null || current !== 0 || filling;
	const say = (raw: number) =>
		raw === 0 && choice
			? t(`serverSettings.zero.${choice}`)
			: `${fieldText(raw, spec)} ${unitLabel}`;
	const [text, setText] = useState(display);
	const [base, setBase] = useState(display);
	const [invalid, setInvalid] = useState(false);
	// 生效值变了（本行或别处的提交、重新拉取）→ 输入框跟上
	if (base !== display) {
		setBase(display);
		setText(display);
		setInvalid(false);
		setFilling(false);
	}
	const overridden = state.overridden.includes(spec.key);
	// 回车提交后弹出确认会让输入框失焦，失焦又会提交一次；提交未结束前忽略后来的
	const submitting = useRef(false);

	const commit = async () => {
		if (busy || submitting.current) return;
		if (text === display) {
			setInvalid(false);
			setFilling(false);
			return;
		}
		const v = Number(text);
		if (
			text.trim() === "" ||
			!Number.isFinite(v) ||
			v < 0 ||
			// 特殊含义走下拉、默认值走「恢复」，不靠填 0
			(v === 0 && spec.zero !== undefined) ||
			(spec.unit === "gb" && !Number.isInteger(v))
		) {
			setInvalid(true);
			return;
		}
		setInvalid(false);
		const next = Math.round(v * UNIT_SIZE[spec.unit]);
		if (next === current) {
			setText(display);
			setFilling(false);
			return;
		}
		submitting.current = true;
		try {
			if (!(await onSubmit(spec, next))) {
				setText(display);
				setFilling(false);
			}
		} finally {
			submitting.current = false;
		}
	};

	return (
		<GroupRow
			icon={spec.icon}
			title={title}
			tip={spec.hintAsTip && hint}
			meta={
				<>
					{note && <span>{note}</span>}
					{current === 0 && typeof spec.zero === "number" && (
						<span>
							{note && "· "}
							{t("serverSettings.isDefault")}
						</span>
					)}
					{overridden && (
						<span>
							{note && "· "}
							{t("serverSettings.fromYaml", {
								value: say(spec.get(state.yaml)),
							})}
						</span>
					)}
				</>
			}
			trailing={
				<>
					{overridden && (
						<Button
							size="sm"
							variant="ghost"
							pending={busy}
							aria-label={t("serverSettings.restoreLabel", { name: title })}
							onClick={() => void onSubmit(spec, null)}
						>
							{t("serverSettings.restore")}
						</Button>
					)}
					{choice && (
						<Select<"zero" | "custom">
							size="sm"
							className="w-28"
							aria-label={t("serverSettings.modeLabel", { name: title })}
							disabled={busy}
							value={custom ? "custom" : "zero"}
							options={[
								{ value: "zero", label: t(`serverSettings.zero.${choice}`) },
								{ value: "custom", label: t("serverSettings.custom") },
							]}
							onChange={(v) => {
								if (v === "custom") setFilling(true);
								else if (current === 0) {
									setFilling(false);
									setText(display);
									setInvalid(false);
								} else void onSubmit(spec, 0);
							}}
						/>
					)}
					{custom && (
						<>
							<TextInput
								type="number"
								inputMode="decimal"
								min={0}
								step="any"
								className="w-24"
								aria-label={title}
								aria-invalid={invalid || undefined}
								disabled={busy}
								autoFocus={filling}
								value={text}
								onChange={(e) => setText(e.target.value)}
								onBlur={() => void commit()}
								onKeyDown={(e) => {
									if (e.key !== "Enter") return;
									// 阻止后续的 keypress：否则确认框弹出后焦点落在「取消」上，这次回车会把它点掉
									e.preventDefault();
									void commit();
								}}
							/>
							<span className="w-9 text-muted text-xs">{unitLabel}</span>
						</>
					)}
				</>
			}
		>
			{invalid && (
				<p role="alert" className="text-err text-xs">
					{t(
						spec.zero !== undefined
							? spec.unit === "gb"
								? "serverSettings.invalidPositiveInteger"
								: "serverSettings.invalidPositive"
							: spec.unit === "gb"
								? "serverSettings.invalidInteger"
								: "serverSettings.invalidNumber",
					)}
				</p>
			)}
		</GroupRow>
	);
}

/** 工作区备份用量：只读，跟随上限的修改重新拉取。 */
function ArchiveUsageRow(): ReactNode {
	const { t } = useTranslation();
	const usage = useWorkspaceArchiveUsage();
	const u = usage.data;
	const title = t("serverSettings.usage.title");
	const percent =
		u && u.limitBytes > 0 ? (u.totalBytes / u.limitBytes) * 100 : 0;
	return (
		<GroupRow
			icon="chart"
			title={title}
			meta={
				u && (
					<span>
						{t("serverSettings.usage.meta", {
							count: u.count,
							reclaimable: u.reclaimable,
						})}
					</span>
				)
			}
			trailing={
				usage.isPending ? (
					<Spinner />
				) : (
					u && (
						<div
							data-testid="archive-usage"
							className="flex flex-col items-end gap-1"
						>
							<span className="text-sm tabular-nums">
								{t("serverSettings.usage.used", {
									used: formatBytes(u.totalBytes),
									limit:
										u.limitBytes > 0
											? formatBytes(u.limitBytes)
											: t("serverSettings.usage.unlimited"),
								})}
							</span>
							{u.limitBytes > 0 && (
								<Meter
									value={percent}
									tone={thresholdTone(percent)}
									label={title}
									className="w-32"
								/>
							)}
						</div>
					)
				)
			}
		>
			{(usage.error || (u && u.lastFailures.length > 0)) && (
				<div className="flex flex-col gap-2">
					<LoadError query={usage} />
					{u && u.lastFailures.length > 0 && (
						<ul
							data-testid="archive-failures"
							className="flex flex-col gap-1.5"
						>
							{u.lastFailures.map((f) => (
								<li
									key={`${f.orbId}:${f.at}`}
									title={f.error ?? f.errorCode}
									className="flex min-w-0 items-start gap-1.5 text-muted text-xs"
								>
									<span
										aria-hidden
										className="mt-[5px] h-1.5 w-1.5 shrink-0 rounded-full bg-warn"
									/>
									<span className="min-w-0 flex-1 break-words">
										{f.threadId ? (
											<Link
												to={`/t/${f.threadId}`}
												className="text-fg hover:underline"
											>
												{f.threadTitle || t("orbSwap.untitled")}
											</Link>
										) : (
											<code className="break-all">{f.orbId}</code>
										)}
										{" · "}
										{t(
											f.purpose === "reclaim"
												? "serverSettings.usage.notReleased"
												: "serverSettings.usage.failure",
											{ reason: t(archiveFailLabel(f.errorCode)) },
										)}
										{f.issues?.[0] && ` · ${f.issues[0].path}`}
										{f.bytes !== undefined && ` · ${formatBytes(f.bytes)}`}
										{f.purpose === "reclaim" && (
											<span className="block text-faint">
												{t(archiveFixLabel(f.errorCode))}
											</span>
										)}
									</span>
									<span
										className="shrink-0 text-faint tabular-nums"
										title={formatDateTime(f.at)}
									>
										{formatRelative(f.at)}
									</span>
								</li>
							))}
						</ul>
					)}
				</div>
			)}
		</GroupRow>
	);
}

export default function ServerSettings(): ReactNode {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const ops = useOpsSettings();
	const diskLow = useAttention().data?.diskLow;
	const op = useAsync();
	const [errAt, setErrAt] = useState<GroupId | null>(null);

	if (ops.isPending) return <Skeleton count={6} />;
	if (!ops.data) return <LoadError query={ops} />;
	const state = ops.data;

	const send = (group: GroupId, patch: OpsSettingsPatch) => {
		setErrAt(group);
		return op.run(() => patchOpsSettings(qc, patch));
	};

	const submit =
		(group: GroupId) =>
		async (spec: NumberSpec, v: number | null): Promise<boolean> => {
			if (spec.shortenBody) {
				const next = v ?? spec.get(state.yaml);
				if (
					shorter(next, spec.get(state.effective)) &&
					!(await confirmAction({
						title: t("serverSettings.shortenTitle", {
							name: t(`serverSettings.fields.${spec.name}.title`),
						}),
						body: t(spec.shortenBody),
						action: t("serverSettings.shorten"),
						danger: true,
					}))
				)
					return false;
			}
			return send(group, spec.patch(v));
		};

	const groupError = (group: GroupId) =>
		errAt === group && <ErrorText error={op.error} />;

	const rows = (group: GroupId, specs: readonly NumberSpec[]) =>
		specs.map((spec) => (
			<NumberRow
				key={spec.key}
				spec={spec}
				state={state}
				busy={op.busy}
				onSubmit={submit(group)}
			/>
		));

	const wake = state.effective.idle.wakeOnFocus;
	const wakeTitle = t("serverSettings.fields.wakeOnFocus.title");
	const wakeOverridden = state.overridden.includes(WAKE_KEY);

	return (
		<>
			<LoadError query={ops} />
			{diskLow && (
				<Callout tone="warn" role="status" title={diskLowTitle(diskLow, t)}>
					{t("attention.disk.body")}
				</Callout>
			)}
			<Group id="idle-reclaim" title={t("serverSettings.groups.idle")}>
				<GroupList>
					{rows("idle", IDLE)}
					<GroupRow
						icon="bolt"
						title={wakeTitle}
						meta={
							wakeOverridden && (
								<span>
									{t("serverSettings.fromYaml", {
										value: state.yaml.idle.wakeOnFocus
											? t("serverSettings.on")
											: t("serverSettings.off"),
									})}
								</span>
							)
						}
						trailing={
							<>
								{wakeOverridden && (
									<Button
										size="sm"
										variant="ghost"
										pending={op.busy}
										aria-label={t("serverSettings.restoreLabel", {
											name: wakeTitle,
										})}
										onClick={() =>
											void send("idle", { idle: { wakeOnFocus: null } })
										}
									>
										{t("serverSettings.restore")}
									</Button>
								)}
								<Toggle
									checked={wake}
									busy={op.busy}
									label={wakeTitle}
									hideLabel
									onChange={(v) =>
										void send("idle", { idle: { wakeOnFocus: v } })
									}
								/>
							</>
						}
					/>
				</GroupList>
				{groupError("idle")}
			</Group>
			<Group id="data-retention" title={t("serverSettings.groups.retention")}>
				<GroupList>{rows("retention", RETENTION)}</GroupList>
				{groupError("retention")}
			</Group>
			<Group id="disk-limits" title={t("serverSettings.groups.disk")}>
				<GroupList>{rows("disk", DISK)}</GroupList>
				{groupError("disk")}
			</Group>
			<Group
				id="workspace-reclaim"
				title={t("serverSettings.groups.workspace")}
			>
				<GroupList>
					{rows("workspace", WORKSPACE)}
					<ArchiveUsageRow />
				</GroupList>
				{groupError("workspace")}
			</Group>
		</>
	);
}
