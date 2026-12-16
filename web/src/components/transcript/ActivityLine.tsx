/**
 * 主线活动行（M48）的摘要：幕后里的结构化事件写成一行话 + chip（派出了 <线程>、<线程> 完成了、就 <动作> 问了你、
 * 你批准了 <动作>、新建了定时 <名字>、你从建议开始了：<标题>、建了事项 <#12>、<#12> 进入等待：…、你改了 <#12>）。线程 chip 取线程索引里的当前标题与状态（实时），点进该线程；索引里没有时
 * 用回报里的标题快照与状态。结果还没到的调用显示占位 chip。展开与原始行的渲染在 `Transcript` 的活动行里。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { ThreadState } from "../../api/client";
import {
	confirmationWhat,
	describeOrynHeader,
	parseOrynMessage,
} from "../../lib/oryn-message";
import { parseTitleCard } from "../../lib/title";
import { useIndex } from "../../state/stores";
import { Icon } from "../ui/icons";
import { Spinner, ThreadStateIcon } from "../ui/primitives";
import { WorkItemChip } from "../workitems/WorkItemChip";
import type {
	AskAction,
	ItemChange,
	MainlineActivity,
	MainlineEvent,
	ScheduleChange,
} from "./mainline";
import { useOrynSender } from "./oryn-sender";

/** 一组里最多列出的线程 chip，其余写成「+N」（展开后的原始工具卡里有全部）。 */
const MAX_CHIPS = 3;

const KNOWN_STATES: Record<ThreadState, true> = {
	provisioning: true,
	awaiting_input: true,
	working: true,
	error: true,
	idle: true,
};

const CHIP =
	"relative z-[1] inline-flex h-6 max-w-[16rem] items-center gap-1.5 rounded-full border px-2 text-xs";
/** 可点的 chip（线程、事项）。 */
const LINK_CHIP = `${CHIP} border-border bg-panel/70 pl-1.5 font-medium text-fg transition-colors duration-150 hover:bg-hover`;

/** 线程 chip：状态图标（实时）+ 标题，链到该线程。 */
export function ThreadChip({
	threadId,
	title = "",
	state,
	className = LINK_CHIP,
}: {
	threadId: string;
	/** 索引里没有该线程时的标题快照 */
	title?: string;
	/** 索引里没有该线程时的状态快照 */
	state?: string;
	/** chip 外形（回顾卡用更安静的一种） */
	className?: string;
}): ReactNode {
	const { t } = useTranslation();
	const thread = useIndex((s) => s.threads[threadId]);
	const name =
		(thread && parseTitleCard(thread.title).text) ||
		title ||
		t("thread.untitled");
	const now = thread?.state ?? (state && state in KNOWN_STATES ? state : "");
	return (
		<Link
			to={`/t/${threadId}`}
			data-thread-chip={threadId}
			className={className}
		>
			{now && (
				<ThreadStateIcon
					state={now as ThreadState}
					size={12}
					error={thread?.error}
				/>
			)}
			<span className="min-w-0 truncate">{name}</span>
		</Link>
	);
}

/** 结果还没到的占位 chip。 */
function PendingChip({ label }: { label: string }): ReactNode {
	return (
		<span
			data-testid="activity-pending"
			className={`${CHIP} border-border border-dashed text-faint`}
		>
			<span aria-hidden className="inline-flex">
				<Spinner size={10} />
			</span>
			<span className="min-w-0 truncate">{label}</span>
		</span>
	);
}

/** 定时名 chip（中性，不可点：定时没有独立页面）。 */
function NameChip({ name }: { name: string }): ReactNode {
	return (
		<span className={`${CHIP} border-border bg-panel/70 pl-1.5 text-fg`}>
			<Icon
				name="clock"
				size={12}
				aria-hidden
				className="shrink-0 text-faint"
			/>
			<span className="min-w-0 truncate">{name}</span>
		</span>
	);
}

/** 动作的显示名：已知动作取本地化名（与自动化记录同一份），否则取调用意图，再否则原样。 */
function useActionLabel(): (tool: string, intent?: string) => string {
	const { t } = useTranslation();
	return (tool, intent) =>
		t(`automation.action.${tool}`, { defaultValue: intent || tool });
}

function listOf(parts: string[], lang: string): string {
	try {
		return new Intl.ListFormat(lang, {
			style: "short",
			type: "conjunction",
		}).format(parts);
	} catch {
		return parts.join(", ");
	}
}

function Words({ children }: { children: ReactNode }): ReactNode {
	return <span className="min-w-0">{children}</span>;
}

function SpawnEvent({
	threadIds,
	pending,
}: Extract<MainlineEvent, { kind: "spawn" }>): ReactNode {
	const { t } = useTranslation();
	const n = threadIds.length;
	const shown = threadIds.slice(0, MAX_CHIPS);
	return (
		<>
			{n > 0 && (
				<Words>
					{n === 1
						? t("mainline.activity.spawnOne")
						: t("mainline.activity.spawnMany", { count: n })}
				</Words>
			)}
			{shown.map((id) => (
				<ThreadChip key={id} threadId={id} />
			))}
			{n > shown.length && (
				<span className="text-faint tabular-nums">+{n - shown.length}</span>
			)}
			{pending > 0 && <PendingChip label={t("mainline.activity.spawning")} />}
		</>
	);
}

function ReportEvent({
	threadId,
	state,
	title,
}: Extract<MainlineEvent, { kind: "report" }>): ReactNode {
	const { t } = useTranslation();
	const words =
		state === "idle"
			? t("mainline.activity.reportDone")
			: state === "error"
				? t("mainline.activity.reportError")
				: state === "awaiting_input"
					? t("mainline.activity.reportWaiting")
					: t("mainline.activity.reportState", {
							state: t(`threadState.${state}`, { defaultValue: state }),
						});
	return (
		<>
			<ThreadChip threadId={threadId} title={title} state={state} />
			<Words>
				<span
					className={
						state === "error"
							? "text-err"
							: state === "awaiting_input"
								? "text-accent-ink"
								: undefined
					}
				>
					{words}
				</span>
			</Words>
		</>
	);
}

function AskEvent({ actions }: { actions: AskAction[] }): ReactNode {
	const { t, i18n } = useTranslation();
	const label = useActionLabel();
	return (
		<Words>
			{t("mainline.activity.asked", {
				actions: listOf(
					actions.map((a) => label(a.tool, a.intent)),
					i18n.language,
				),
			})}
		</Words>
	);
}

function DecisionEvent({
	action,
	outcome,
	error,
	subject,
}: Extract<MainlineEvent, { kind: "decision" }>): ReactNode {
	const { t } = useTranslation();
	return (
		<Words>
			<span className={outcome === "failed" ? "text-err" : undefined}>
				{t(`mainline.activity.decision.${outcome}`, {
					action: confirmationWhat({ action, subject }, t),
					error: error ?? "",
				})}
			</span>
		</Words>
	);
}

function ScheduleEvent({ changes }: { changes: ScheduleChange[] }): ReactNode {
	const { t } = useTranslation();
	return (
		<>
			{changes.map((c, i) =>
				c.pending ? (
					// biome-ignore lint/suspicious/noArrayIndexKey: 变更没有稳定 id，按位置区分
					<PendingChip key={i} label={t("mainline.activity.scheduling")} />
				) : (
					// biome-ignore lint/suspicious/noArrayIndexKey: 同上
					<span key={i} className="contents">
						<Words>{t(`mainline.activity.schedule.${c.op}`)}</Words>
						{c.name && <NameChip name={c.name} />}
					</span>
				),
			)}
		</>
	);
}

/** 主人从巡视建议开始的一件事（M49）：「你从建议开始了：<标题>」。 */
function SuggestionEvent({ title }: { title: string }): ReactNode {
	const { t } = useTranslation();
	return (
		<Words>
			{title
				? t("proactive.activity.started", { title })
				: t("proactive.activity.startedUntitled")}
		</Words>
	);
}

/** chip 在文字前面的事项变更（「#12 进入等待：…」），其余在后面（「关闭了 #12」）。 */
const ITEM_CHIP_FIRST: Partial<Record<ItemChange["op"], true>> = {
	wait: true,
	start: true,
	plan: true,
};

/**
 * Bot 建 / 改事项（M49）：每次变更一句话 + 事项 chip；紧接着改的还是同一个事项时不再重复 chip（「建了事项 #21 进入等待：…」）。
 * 结果未到时是占位 chip。
 */
function ItemEvent({ changes }: { changes: ItemChange[] }): ReactNode {
	const { t } = useTranslation();
	return (
		<>
			{changes.map((c, i) => {
				if (c.pending || c.number === null)
					return (
						<PendingChip
							// biome-ignore lint/suspicious/noArrayIndexKey: 变更没有稳定 id，按位置区分
							key={i}
							label={
								c.op === "add" || c.number === null
									? t("workItems.activity.adding")
									: t("workItems.activity.updating", { number: c.number })
							}
						/>
					);
				const prev = changes[i - 1];
				const same =
					prev !== undefined && !prev.pending && prev.number === c.number;
				const chip = same ? null : (
					<WorkItemChip
						number={c.number}
						title={c.title}
						className={LINK_CHIP}
					/>
				);
				const words = (
					<Words>
						<span className={c.op === "wait" ? "text-muted" : undefined}>
							{t(`workItems.activity.${c.op}`, { note: c.note })}
						</span>
					</Words>
				);
				return (
					// biome-ignore lint/suspicious/noArrayIndexKey: 同上
					<span key={i} className="contents">
						{ITEM_CHIP_FIRST[c.op] ? chip : words}
						{ITEM_CHIP_FIRST[c.op] ? words : chip}
					</span>
				);
			})}
		</>
	);
}

/** 主人改了（或新建了）事项（M49，`[Oryn item · automatic]`）：「你改了 #12」。 */
function ItemOwnerEvent({
	number,
	created,
}: {
	number: number;
	created: boolean;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<>
			<Words>
				{created
					? t("workItems.activity.ownerCreated")
					: t("workItems.activity.ownerChanged")}
			</Words>
			<WorkItemChip number={number} className={LINK_CHIP} />
		</>
	);
}

function EventView({ event }: { event: MainlineEvent }): ReactNode {
	switch (event.kind) {
		case "spawn":
			return <SpawnEvent {...event} />;
		case "report":
			return <ReportEvent {...event} />;
		case "ask":
			return <AskEvent actions={event.actions} />;
		case "decision":
			return <DecisionEvent {...event} />;
		case "schedule":
			return <ScheduleEvent changes={event.changes} />;
		case "suggestion":
			return <SuggestionEvent title={event.title} />;
		case "item":
			return <ItemEvent changes={event.changes} />;
		case "itemOwner":
			return <ItemOwnerEvent {...event} />;
	}
}

/**
 * 活动行的摘要：来料的描述（由自动消息开头、且来料本身不是事件时）在前，其后各组事件以「·」相隔。
 * chip 叠在整行的开合按钮之上（`relative z-[1]`），可单独点。
 */
export function ActivitySummary({ row }: { row: MainlineActivity }): ReactNode {
	const { t, i18n } = useTranslation();
	const msg = row.source ? parseOrynMessage(row.source) : null;
	const kind = msg?.header.kind;
	const sender = useOrynSender(msg?.header);
	const source =
		!msg ||
		kind === "report" ||
		kind === "confirmation" ||
		kind === "suggestion" ||
		kind === "item"
			? ""
			: kind === "research"
				? t("mainline.sourceResearch")
				: describeOrynHeader(msg, t, i18n.language, () => sender.name);
	const parts: { key: string; node: ReactNode }[] = [];
	if (source)
		parts.push({
			key: "source",
			node: <span className="min-w-0 truncate">{source}</span>,
		});
	row.events.forEach((e, i) => {
		// 事件组没有稳定 id，按位置区分（同一行里的事件只会在末尾追加）
		parts.push({ key: `e${i}`, node: <EventView event={e} /> });
	});
	return (
		<>
			{parts.map((p, i) =>
				i === 0 ? (
					<span key={p.key} className="contents">
						{p.node}
					</span>
				) : (
					// 「·」与其后的一段同进退：折行时不留在上一行行尾
					<span
						key={p.key}
						className="inline-flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-1"
					>
						<span aria-hidden className="text-ghost">
							·
						</span>
						{p.node}
					</span>
				),
			)}
		</>
	);
}
