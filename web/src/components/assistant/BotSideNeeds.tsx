/**
 * Bot 主线右栏的「需要你」：待答卡与巡视建议合在一起，每条一行、只给一个主要动作；一条都没有时整段不显示。
 * - 待答卡：图标 + 标题 + 卡的动作（「请你确认」）+ 时间。能就地作答的（确认 / 选择 / 守门人 / 一触作答）点行就地展开成
 *   收件箱同款的紧凑卡（`WaitingCard`）作答；只能去别处处理的整行是「去处理」深链。作答发出后先行离场，服务端过一会儿仍列着
 *   （作答没生效）就重新显示。行带 `data-attention-card`，事项行的「在等你」据此找到它。
 * - 并排时主线自己挂在输入坞里的卡（确认 / 守门人 / 提问）不重复成行，只给一行数量；派出的线程在等你只给一行数量，点了让侧栏
 *   展开「它派出的」。
 * - 建议：标题 + 为什么 + 行尾「开始」；点行打开建议详情（链接、将发给 Bot 的话、「不要了」）。对某件在做事项的建议不在这里，
 *   挂在「进行中」那一行上（调用方分好）。
 */
import { type ReactNode, useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import {
	type AttentionUpcoming,
	type AttentionWaiting,
	waitingAnswerOf,
	waitingHref,
	waitingKey,
} from "../../lib/attention";
import { revealBotWorkers } from "../../lib/bot-workers";
import { formatRelative } from "../../lib/format";
import { useIndex } from "../../state/stores";
import { useSuggestionResolve } from "../attention/SuggestionList";
import {
	WaitingCard,
	waitingActionKey,
	waitingHeading,
} from "../attention/WaitingCard";
import { Icon, type IconName } from "../ui/icons";
import { Button } from "../ui/primitives";
import { SIDE_ROW, SideHeading, SideIcon, SideText } from "./side-parts";

/** 本地「已处理」的记录保留多久：服务端过了这么久还列着（推送丢了、作答没生效）就重新显示。 */
const HANDLED_HIDE_MS = 15_000;

/**
 * 本地先行离场：`handled` 里的键不显示；服务端不再列出的清掉记录，过了有效期仍列着的重新显示。`listed` 须稳定（useMemo）。
 */
export function useHandled(
	listed: readonly string[],
): [ReadonlyMap<string, number>, (key: string) => void] {
	const [handled, setHandled] = useState<ReadonlyMap<string, number>>(
		() => new Map(),
	);
	useEffect(() => {
		setHandled((m) => {
			if (m.size === 0) return m;
			const keys = new Set(listed);
			const at = Date.now();
			const next = new Map(
				[...m].filter(([k, ts]) => keys.has(k) && at - ts < HANDLED_HIDE_MS),
			);
			return next.size === m.size ? m : next;
		});
	}, [listed]);
	return [handled, (key) => setHandled((m) => new Map(m).set(key, Date.now()))];
}

const KIND_ICON: Partial<Record<AttentionWaiting["kind"], IconName>> = {
	confirm: "shield",
	gate: "gatekeeper",
	gate_queued: "gatekeeper",
	ask: "message",
	desktop_ask: "monitor",
};

function WaitingRow({
	item,
	now,
	onAnswered,
}: {
	item: AttentionWaiting;
	now: number;
	onAnswered: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const thread = useIndex((s) => s.threads[item.threadId]);
	const mode = useMemo(() => waitingAnswerOf(item), [item]);
	const [open, setOpen] = useState(false);
	const heading = waitingHeading(item, mode, t);
	const content = (
		<>
			<SideIcon>
				<Icon name={KIND_ICON[item.kind] ?? "bell"} size={14} aria-hidden />
			</SideIcon>
			<SideText
				title={heading.head || t(waitingActionKey(item))}
				sub={t(waitingActionKey(item))}
				when={formatRelative(item.createdAt, now)}
			/>
			<Icon
				name={open ? "chevronDown" : "chevronRight"}
				size={12}
				aria-hidden
				className="mt-1 shrink-0 text-faint"
			/>
		</>
	);
	return (
		<li
			data-attention-card={waitingKey(item)}
			data-attention-kind={item.kind}
			className="flex flex-col rounded-md"
		>
			{mode.kind === "link" ? (
				<Link
					to={waitingHref(item, thread)}
					data-attention-link=""
					className={SIDE_ROW}
				>
					{content}
				</Link>
			) : (
				<button
					type="button"
					aria-expanded={open}
					className={SIDE_ROW}
					onClick={() => setOpen(!open)}
				>
					{content}
				</button>
			)}
			{open && (
				<div className="px-1 pt-0.5 pb-1.5">
					<WaitingCard
						item={item}
						now={now}
						showBot={false}
						onAnswered={onAnswered}
					/>
				</div>
			)}
		</li>
	);
}

function SuggestionRow({
	item,
	onOpen,
	onHandled,
}: {
	item: AttentionUpcoming;
	onOpen: () => void;
	onHandled: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const { act, busy } = useSuggestionResolve(item, false, onHandled);
	return (
		<li
			data-suggestion={item.id}
			data-suggestion-kind={item.kindDetail}
			className="relative"
		>
			<button type="button" className={`${SIDE_ROW} pr-20`} onClick={onOpen}>
				<SideIcon>
					<Icon name="lightbulb" size={14} aria-hidden />
				</SideIcon>
				<SideText title={item.title || item.name} sub={item.why} />
			</button>
			<span className="absolute top-1.5 right-2">
				<Button
					size="sm"
					icon="play"
					disabled={busy}
					onClick={() => act("start")}
				>
					{t("proactive.suggestion.start")}
				</Button>
			</span>
		</li>
	);
}

export function BotSideNeeds({
	botId,
	now,
	cards,
	inDock,
	workersWaiting,
	suggestions,
	onSuggestion,
	onSuggestionHandled,
}: {
	botId: string;
	now: number;
	/** 要成行的待答卡（不含输入坞里的、派出的线程） */
	cards: readonly AttentionWaiting[];
	/** 并排时挂在主线输入坞里的卡数 */
	inDock: number;
	/** 派出的线程在等你的数量 */
	workersWaiting: number;
	/** 不挂在事项行上的建议（已先行离场的已除去） */
	suggestions: readonly AttentionUpcoming[];
	onSuggestion: (s: AttentionUpcoming) => void;
	onSuggestionHandled: (id: string) => void;
}): ReactNode {
	const { t } = useTranslation();
	const keys = useMemo(() => cards.map(waitingKey), [cards]);
	const [answered, markAnswered] = useHandled(keys);
	const shown = cards.filter((w) => !answered.has(waitingKey(w)));
	const count = shown.length + inDock + workersWaiting + suggestions.length;
	if (count === 0) return null;
	return (
		<section data-testid="bot-side-needs" className="flex flex-col gap-0.5">
			<SideHeading count={count}>{t("botSide.needsYou")}</SideHeading>
			<ul className="m-0 flex list-none flex-col p-0">
				{shown.map((w) => (
					<WaitingRow
						key={waitingKey(w)}
						item={w}
						now={now}
						onAnswered={() => markAnswered(waitingKey(w))}
					/>
				))}
				{inDock > 0 && (
					<li
						data-testid="bot-side-in-dock"
						className="flex items-start gap-2.5 px-3 py-1.5 text-muted text-xs"
					>
						<SideIcon>
							<Icon name="back" size={13} aria-hidden />
						</SideIcon>
						<span className="min-w-0 truncate leading-5">
							{t("botSide.inDock", { count: inDock })}
						</span>
					</li>
				)}
				{workersWaiting > 0 && (
					<li>
						<button
							type="button"
							data-testid="bot-side-workers-waiting"
							className={`${SIDE_ROW} text-muted text-xs hover:text-fg`}
							onClick={() => revealBotWorkers(botId)}
						>
							<SideIcon>
								<Icon name="fork" size={13} aria-hidden />
							</SideIcon>
							<span className="min-w-0 truncate leading-5">
								{t("botSide.workersWaiting", { count: workersWaiting })}
							</span>
						</button>
					</li>
				)}
				{suggestions.map((s) => (
					<SuggestionRow
						key={s.id}
						item={s}
						onOpen={() => onSuggestion(s)}
						onHandled={() => onSuggestionHandled(s.id)}
					/>
				))}
			</ul>
		</section>
	);
}
