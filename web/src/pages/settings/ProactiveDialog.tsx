/**
 * 「主动消息」对话框（M55，从后台研究分组标题行的「⋯」菜单打开，平时不占页面）：
 * - 「过去 24 小时用量」一块托盘：普通推送、紧急推送、对话跟进三行，左边名字与说明，右边是用量（数字 + 细进度条）和上限调节器（− / 数值 / +）；
 * - 「主动偏好」：全局一份的文字（主人与助手都能改，留最近 10 版），标题行右侧「历史」打开版本列表，「恢复这一版」= 用该文字整体 PUT。
 * 都整体 PUT 主动设置；请求进行中先显示要改成的值。上限点 − / + 立即保存，或直接输入、在失焦或回车时保存；偏好点保存，
 * 没保存就关对话框先确认（`lib/dialog-draft.ts`）。
 */
import {
	type Dispatch,
	type ReactNode,
	type SetStateAction,
	useId,
	useState,
} from "react";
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
import { Meter } from "../../components/ui/data";
import { Icon } from "../../components/ui/icons";
import {
	Button,
	Dialog,
	ErrorText,
	Spinner,
	TextArea,
} from "../../components/ui/primitives";
import { useDialogDraft } from "../../lib/dialog-draft";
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

/** 小节标题行：左边标题（可以是输入框的 label），右边一句说明或几个小按钮。 */
const SECTION_HEAD =
	"mx-0.5 mb-2 flex min-w-0 items-baseline justify-between gap-3";
const SECTION_TITLE = "font-semibold text-muted text-xs tracking-[0.02em]";

/** 上限调节器里的 − / +：忙时不 disabled（会把键盘焦点弹走），只是不响应。 */
const STEP_BTN =
	"grid h-[26px] w-[26px] place-items-center rounded-[8px] text-muted transition-[background-color,color,box-shadow] duration-150 hover:bg-panel hover:text-fg hover:shadow-[var(--porcelain-float)] focus-visible:outline-2 focus-visible:outline-accent aria-disabled:pointer-events-none aria-disabled:opacity-40";

export function ProactiveDialog({
	onClose,
}: {
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const envelope = useProactiveSettings();
	const [history, setHistory] = useState(false);
	/** 偏好的草稿；null = 没在编辑 */
	const [prefs, setPrefs] = useState<string | null>(null);
	const savedPrefs = envelope.data?.settings.preferences ?? "";
	const { dirty, leave } = useDialogDraft(
		prefs ?? savedPrefs,
		savedPrefs,
		onClose,
	);
	// 只有右上角的关闭：底部不再放一个重复的「关闭」
	return (
		<Dialog
			open
			wide
			unsaved={dirty}
			onClose={leave}
			title={t("settings.proactive.title")}
		>
			{envelope.isPending ? (
				<Spinner />
			) : envelope.isError ? (
				<ErrorText error={envelope.error} />
			) : (
				<ProactiveBody
					envelope={envelope.data}
					prefs={prefs}
					setPrefs={setPrefs}
					onHistory={() => setHistory(true)}
				/>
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
	prefs,
	setPrefs,
	onHistory,
}: {
	envelope: ProactiveSettingsEnvelope;
	/** 偏好的草稿；null = 没在编辑 */
	prefs: string | null;
	setPrefs: Dispatch<SetStateAction<string | null>>;
	onHistory: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const put = usePutProactiveSettings();
	// 请求进行中先显示要改成的值
	const current: ProactiveSettings =
		(put.isPending && put.variables) || envelope.settings;
	// 没在编辑的上限不在表里
	const [drafts, setDrafts] = useState<Partial<Record<LimitKey, string>>>({});
	const busy = put.isPending;
	const prefsText = prefs ?? current.preferences;
	const prefsCount = [...prefsText].length;
	const prefsOver = prefsCount > PROACTIVE_PREFS_LIMIT;
	const prefsHintId = useId();
	const prefsId = useId();
	return (
		<div data-testid="proactive-card" className="flex flex-col gap-5">
			<section>
				<div className={SECTION_HEAD}>
					<h3 className={SECTION_TITLE}>
						{t("settings.proactive.usageTitle")}
					</h3>
					<span className="truncate text-2xs text-faint">
						{t("settings.proactive.usageNote")}
					</span>
				</div>
				{/* 内凹托盘：三行之间一道发丝线 */}
				<ul className="m-0 list-none divide-y divide-[color-mix(in_oklab,var(--text)_6%,transparent)] rounded-[16px] bg-[color-mix(in_oklab,var(--inset)_70%,var(--panel))] p-1 shadow-[var(--porcelain-tray)]">
					{LIMITS.map(({ key, usage, max, icon }) => {
						const name = t(`settings.proactive.limit.${key}`);
						const text = drafts[key] ?? String(current[key]);
						const value = Number(text);
						const valid = /^\d+$/.test(text.trim()) && value <= max;
						const commit = () => {
							if (drafts[key] === undefined || !valid) return;
							if (value !== current[key])
								put.mutate({ ...current, [key]: value });
							setDrafts(({ [key]: _, ...rest }) => rest);
						};
						const step = (delta: number) => {
							if (busy) return;
							const next = Math.min(max, Math.max(0, current[key] + delta));
							setDrafts(({ [key]: _, ...rest }) => rest);
							if (next !== current[key])
								put.mutate({ ...current, [key]: next });
						};
						const used = envelope.usage[usage];
						const cap = envelope.settings[key];
						return (
							<li key={key} className="px-3 py-3">
								{/* 放不下时（手机竖屏）用量与调节器整体换到下一行靠右 */}
								<div className="flex flex-wrap items-center gap-x-3.5 gap-y-2.5">
									<div className="flex min-w-[12rem] flex-1 items-center gap-3">
										{/* 托盘本身是凹面：图标用微浮的瓷片，不用同色的凹块 */}
										<span
											aria-hidden
											className="grid h-7 w-7 shrink-0 place-items-center rounded-[9px] bg-[linear-gradient(180deg,var(--panel),color-mix(in_oklab,var(--inset)_60%,var(--panel)))] text-muted shadow-[var(--porcelain-float)]"
										>
											<Icon name={icon} size={15} />
										</span>
										<div className="flex min-w-0 flex-col gap-0.5">
											<span className="font-semibold text-[13.5px] text-fg leading-5">
												{name}
											</span>
											<span className="text-muted text-xs leading-normal">
												{t(`settings.proactive.hint.${key}`)}
											</span>
										</div>
									</div>
									<div className="ml-auto flex shrink-0 items-center gap-3.5">
										<div className="flex w-[62px] flex-col items-end gap-[5px]">
											<span
												data-testid={`proactive-usage-${usage}`}
												className="font-mono text-faint text-xs tabular-nums"
											>
												<span className="sr-only">
													{t("settings.proactive.used", { used, cap })}
												</span>
												<span aria-hidden>
													<b className="font-semibold text-[13px] text-fg">
														{used}
													</b>{" "}
													/ {cap}
												</span>
											</span>
											{/* 细进度条：在凹面托盘上轨道用墨色淡层；用满时转为警示色 */}
											<Meter
												value={used}
												max={Math.max(cap, 1)}
												tone={cap > 0 && used >= cap ? "warn" : "accent"}
												label={t("settings.proactive.used", { used, cap })}
												track="bg-fg/8"
												className="w-full"
											/>
										</div>
										<div className="inline-flex h-[30px] items-center rounded-[10px] bg-inset p-0.5 shadow-[var(--porcelain-tray)]">
											<button
												type="button"
												className={STEP_BTN}
												aria-label={t("settings.proactive.decrease", { name })}
												aria-disabled={busy || current[key] <= 0 || undefined}
												onClick={() => step(-1)}
											>
												<Icon name="minus" size={13} aria-hidden />
											</button>
											<input
												type="number"
												inputMode="numeric"
												min={0}
												max={max}
												step={1}
												aria-label={t("settings.proactive.capLabel", { name })}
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
												className={`w-8 appearance-none bg-transparent text-center font-mono font-semibold text-[13px] tabular-nums outline-none [-moz-appearance:textfield] focus-visible:rounded-[6px] focus-visible:bg-panel [&::-webkit-inner-spin-button]:appearance-none [&::-webkit-outer-spin-button]:appearance-none ${valid ? "text-fg" : "text-err"}`}
											/>
											<button
												type="button"
												className={STEP_BTN}
												aria-label={t("settings.proactive.increase", { name })}
												aria-disabled={busy || current[key] >= max || undefined}
												onClick={() => step(1)}
											>
												<Icon name="plus" size={13} aria-hidden />
											</button>
										</div>
									</div>
								</div>
								{!valid && (
									<p
										role="alert"
										className="m-0 mt-2 text-right text-err text-xs"
									>
										{t("settings.proactive.invalid", { max })}
									</p>
								)}
							</li>
						);
					})}
				</ul>
			</section>
			<section className="flex flex-col">
				<div className={SECTION_HEAD}>
					<label htmlFor={prefsId} className={SECTION_TITLE}>
						{t("settings.proactive.preferences")}
					</label>
					<button
						type="button"
						data-testid="proactive-history"
						className="-mr-1.5 inline-flex shrink-0 items-center gap-1 rounded-[7px] px-1.5 py-0.5 text-faint text-xs transition-colors duration-150 hover:bg-hover hover:text-fg"
						onClick={onHistory}
					>
						<Icon name="history" size={13} aria-hidden />
						{t("settings.proactive.history")}
					</button>
				</div>
				{/* 说明较长：整段放在输入框上方，不截断 */}
				<p
					id={prefsHintId}
					className="m-0 mx-0.5 mb-2 text-muted text-xs leading-normal"
				>
					{t("settings.proactive.preferencesHint")}
				</p>
				<TextArea
					id={prefsId}
					aria-describedby={prefsHintId}
					mono={false}
					rows={4}
					aria-invalid={prefsOver || undefined}
					value={prefsText}
					onChange={(e) => setPrefs(e.target.value)}
				/>
				<div className="mt-2.5 flex flex-wrap items-center justify-between gap-3 text-xs">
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
							className={`font-mono tabular-nums ${prefsOver ? "text-err" : "text-faint"}`}
						>
							{prefsCount} / {PROACTIVE_PREFS_LIMIT}
						</span>
						<Button
							size="sm"
							disabled={prefs === null || prefsOver || busy}
							onClick={() =>
								put.mutate(
									{ ...current, preferences: prefsText },
									{
										// 保存途中又改过的留着
										onSuccess: () =>
											setPrefs((cur) => (cur === prefsText ? null : cur)),
									},
								)
							}
						>
							{t("settings.proactive.savePreferences")}
						</Button>
					</span>
				</div>
			</section>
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
