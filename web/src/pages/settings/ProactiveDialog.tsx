/**
 * 「主动消息」对话框（M55，从后台研究分组标题行的「⋯」菜单打开，平时不占页面）：助手没被要求时主动发来的消息，每 24 小时推送到设备的次数上限
 * （普通、紧急、对话跟进三行，各显示过去 24 小时已用），以及全局一份的主动偏好文字（主人与助手都能改，留最近 10 版）。
 * 都整体 PUT 主动设置；请求进行中先显示要改成的值。上限是整数输入，在失焦或回车时保存；偏好点保存。
 * 对话框顶部「历史」打开偏好的版本列表，「恢复这一版」= 用该文字整体 PUT（恢复前的文字也会存成一版）。
 */
import { type ReactNode, useId, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import {
	PROACTIVE_DAILY_MAX,
	PROACTIVE_FOLLOWUP_MAX,
	PROACTIVE_PREFS_LIMIT,
	type ProactivePrefsVersion,
	type ProactiveSettings,
	type ProactiveSettingsEnvelope,
	useProactivePrefsVersions,
	useProactiveSettings,
	usePutProactiveSettings,
} from "../../api/proactive-queries";
import { Icon } from "../../components/ui/icons";
import {
	Button,
	Dialog,
	ErrorText,
	Spinner,
	TextArea,
	TextInput,
} from "../../components/ui/primitives";
import {
	FormField,
	GroupList,
	GroupPanel,
	GroupRow,
} from "../../components/ui/workbench";
import { formatDateTime, formatRelative } from "../../lib/format";

/** 三个每日上限，按显示顺序：设置字段、用量字段、上限的最大值。 */
const LIMITS = [
	{
		key: "normalDaily",
		usage: "normal",
		max: PROACTIVE_DAILY_MAX,
		icon: "bell",
	},
	{
		key: "urgentDaily",
		usage: "urgent",
		max: PROACTIVE_DAILY_MAX,
		icon: "bolt",
	},
	{
		key: "followupDaily",
		usage: "followups",
		max: PROACTIVE_FOLLOWUP_MAX,
		icon: "chats",
	},
] as const;

type LimitKey = (typeof LIMITS)[number]["key"];

export function ProactiveDialog({
	onClose,
}: {
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const envelope = useProactiveSettings();
	const [history, setHistory] = useState(false);
	return (
		<Dialog
			open
			wide
			onClose={onClose}
			title={t("settings.proactive.title")}
			footer={
				<Button variant="ghost" onClick={onClose}>
					{t("common.close")}
				</Button>
			}
		>
			{envelope.isSuccess && (
				<div className="mb-2 flex justify-end">
					<button
						type="button"
						data-testid="proactive-history"
						className="inline-flex shrink-0 items-center gap-1 rounded-md px-1.5 py-0.5 font-normal text-faint text-xs transition-colors duration-150 hover:bg-hover hover:text-fg"
						onClick={() => setHistory(true)}
					>
						<Icon name="history" size={12} aria-hidden />
						{t("settings.proactive.history")}
					</button>
				</div>
			)}
			{envelope.isPending ? (
				<Spinner />
			) : envelope.isError ? (
				<ErrorText error={envelope.error} />
			) : (
				<ProactiveBody envelope={envelope.data} />
			)}
			{history && envelope.data && (
				<HistoryDialog
					current={envelope.data.settings}
					onClose={() => setHistory(false)}
				/>
			)}
		</Dialog>
	);
}

function ProactiveBody({
	envelope,
}: {
	envelope: ProactiveSettingsEnvelope;
}): ReactNode {
	const { t } = useTranslation();
	const put = usePutProactiveSettings();
	// 请求进行中先显示要改成的值
	const current: ProactiveSettings =
		(put.isPending && put.variables) || envelope.settings;
	// 没在编辑的上限不在表里；偏好 null = 没在编辑
	const [drafts, setDrafts] = useState<Partial<Record<LimitKey, string>>>({});
	const [prefs, setPrefs] = useState<string | null>(null);
	const busy = put.isPending;
	const prefsText = prefs ?? current.preferences;
	const prefsCount = [...prefsText].length;
	const prefsOver = prefsCount > PROACTIVE_PREFS_LIMIT;
	const prefsHintId = useId();
	return (
		<div data-testid="proactive-card" className="flex flex-col gap-1.5">
			<GroupList>
				{LIMITS.map(({ key, usage, max, icon }) => {
					const text = drafts[key] ?? String(current[key]);
					const value = Number(text);
					const valid = /^\d+$/.test(text.trim()) && value <= max;
					const commit = () => {
						if (drafts[key] === undefined || !valid) return;
						if (value !== current[key])
							put.mutate({ ...current, [key]: value });
						setDrafts(({ [key]: _, ...rest }) => rest);
					};
					return (
						<GroupRow
							key={key}
							icon={icon}
							title={t(`settings.proactive.limit.${key}`)}
							meta={
								<>
									<span
										data-testid={`proactive-usage-${usage}`}
										className="tabular-nums"
									>
										{t("settings.proactive.used", {
											used: envelope.usage[usage],
											cap: envelope.settings[key],
										})}
									</span>
									<span>{t(`settings.proactive.hint.${key}`)}</span>
								</>
							}
							trailing={
								<TextInput
									type="number"
									inputMode="numeric"
									min={0}
									max={max}
									step={1}
									className="w-20"
									aria-label={t(`settings.proactive.limit.${key}`)}
									aria-invalid={!valid || undefined}
									disabled={busy}
									value={text}
									onChange={(e) =>
										setDrafts((d) => ({ ...d, [key]: e.target.value }))
									}
									onBlur={commit}
									onKeyDown={(e) => {
										if (e.key === "Enter") commit();
									}}
								/>
							}
						>
							{!valid && (
								<p role="alert" className="text-err text-xs">
									{t("settings.proactive.invalid", { max })}
								</p>
							)}
						</GroupRow>
					);
				})}
			</GroupList>
			<GroupPanel>
				{/* 说明较长：不放标题行右侧（那里超长会被截断），整段放在输入框上方 */}
				<FormField label={t("settings.proactive.preferences")}>
					{(p) => (
						<>
							<p id={prefsHintId} className="m-0 text-faint text-xs leading-5">
								{t("settings.proactive.preferencesHint")}
							</p>
							<TextArea
								{...p}
								aria-describedby={prefsHintId}
								mono={false}
								rows={4}
								aria-invalid={prefsOver || undefined}
								value={prefsText}
								onChange={(e) => setPrefs(e.target.value)}
							/>
						</>
					)}
				</FormField>
				<div className="flex flex-wrap items-center justify-between gap-3 text-xs">
					<span role={prefsOver ? "alert" : undefined} className="text-err">
						{prefsOver
							? t("settings.proactive.tooLong", {
									limit: PROACTIVE_PREFS_LIMIT,
								})
							: ""}
					</span>
					<span className="ml-auto flex shrink-0 items-center gap-2">
						<span
							data-testid="proactive-preferences-count"
							className={`tabular-nums ${prefsOver ? "text-err" : "text-faint"}`}
						>
							{prefsCount} / {PROACTIVE_PREFS_LIMIT}
						</span>
						<Button
							size="sm"
							disabled={prefs === null || prefsOver || busy}
							onClick={() =>
								put.mutate(
									{ ...current, preferences: prefsText },
									{ onSuccess: () => setPrefs(null) },
								)
							}
						>
							{t("settings.proactive.savePreferences")}
						</Button>
					</span>
				</div>
			</GroupPanel>
			<ErrorText error={put.error} />
		</div>
	);
}

/** 偏好文字的历史版本：选中看全文，「恢复这一版」用该文字整体 PUT。 */
function HistoryDialog({
	current,
	onClose,
}: {
	current: ProactiveSettings;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const put = usePutProactiveSettings();
	const q = useProactivePrefsVersions(true);
	const [picked, setPicked] = useState<number | null>(null);
	const items = q.data?.items ?? [];
	const chosen = items.find((v) => v.id === picked) ?? items[0];
	return (
		<Dialog
			open
			wide
			onClose={onClose}
			title={t("settings.proactive.historyTitle")}
			footer={
				<>
					<Button variant="ghost" onClick={onClose}>
						{t("common.close")}
					</Button>
					{/* 没有旧版时不给恢复钮（只剩关闭） */}
					{chosen && (
						<Button
							variant="primary"
							icon="undo"
							disabled={put.isPending}
							onClick={() =>
								put.mutate(
									{ ...current, preferences: chosen.text },
									{ onSuccess: onClose },
								)
							}
						>
							{put.isPending && <Spinner size={12} />}
							{t("settings.proactive.restore")}
						</Button>
					)}
				</>
			}
		>
			<div
				data-testid="proactive-history-dialog"
				className="flex flex-col gap-3"
			>
				<p className="m-0 text-muted text-xs leading-normal">
					{t("settings.proactive.historyHint")}
				</p>
				{q.isPending ? (
					<Spinner />
				) : q.isError ? (
					<ErrorText error={q.error} />
				) : items.length === 0 ? (
					<p className="m-0 rounded-md bg-inset px-3 py-2.5 text-faint text-sm">
						{t("settings.proactive.historyEmpty")}
					</p>
				) : (
					<>
						<ul className="m-0 flex list-none flex-col gap-0.5 p-0">
							{items.map((v) => (
								<li key={v.id}>
									<VersionRow
										version={v}
										selected={v.id === chosen?.id}
										onPick={() => setPicked(v.id)}
									/>
								</li>
							))}
						</ul>
						{chosen && (
							<div className="flex flex-col gap-1">
								<span className="text-2xs text-faint">
									{t("settings.proactive.savedAt", {
										when: formatDateTime(chosen.savedAt),
									})}
								</span>
								<p
									data-testid="proactive-history-text"
									className="m-0 max-h-72 overflow-y-auto whitespace-pre-wrap break-words rounded-md bg-inset px-3 py-2 text-sm"
								>
									{chosen.text || t("settings.proactive.blank")}
								</p>
							</div>
						)}
					</>
				)}
				<ErrorText error={put.error} />
			</div>
		</Dialog>
	);
}

function VersionRow({
	version: v,
	selected,
	onPick,
}: {
	version: ProactivePrefsVersion;
	selected: boolean;
	onPick: () => void;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<div
			data-proactive-version={v.id}
			className={`flex min-w-0 items-center gap-2 rounded-md px-2.5 py-1.5 text-sm transition-colors duration-150 ${selected ? "bg-active" : "hover:bg-hover"}`}
		>
			<button
				type="button"
				aria-pressed={selected}
				className="flex min-w-0 flex-1 flex-col items-start gap-0.5 text-left"
				onClick={onPick}
			>
				<span className="flex min-w-0 max-w-full items-baseline gap-2">
					<span className="shrink-0 text-fg">
						{t(`settings.proactive.by.${v.by}`)}
					</span>
					<span className="shrink-0 text-2xs text-muted tabular-nums">
						{formatRelative(v.savedAt)}
					</span>
				</span>
				<span className="w-full truncate text-faint text-xs">
					{v.text.split("\n")[0] || t("settings.proactive.blank")}
				</span>
			</button>
			{v.by === "bot" && v.threadId && (
				<Link
					to={`/t/${encodeURIComponent(v.threadId)}`}
					className="shrink-0 rounded-md px-1.5 py-0.5 text-faint text-xs transition-colors duration-150 hover:bg-hover hover:text-fg"
				>
					{t("settings.proactive.openThread")}
				</Link>
			)}
		</div>
	);
}
