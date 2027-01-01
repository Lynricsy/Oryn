/**
 * Core 注入转录的专属自定义消息渲染：
 * - `AdvisorCard`：顾问旁听建议（按最重严重度着色、带顾问头像、分级计数、多来源归属与超过 3 条折叠）；
 * - `LateDiagnosticsCard`：迟到的 LSP 诊断（按文件展示等宽诊断列表，超出 5 行折叠）；
 * - `SkillPromptCard`：用户触发的 `/skill:<name>`（直接突出用户指令，把冗长技能提示词折叠收起）；
 * - `IrcMessageCard`：agent 间 IRC 协作消息（`irc:incoming` / `irc:autoreply` / `irc:relay` / `irc:workpool`）；
 * - `TanDispatchRow`：`/tan` 后台分支派发面包屑；
 * - `AgentCrashCard`：agent 进程在回合中途意外退出（issue #9，orbd 追加的 `oryn-agent-crash`），末尾时可一键「继续」。
 *
 * 所有组件只使用 `index.css` 语义令牌，不使用颜色字面量或入场动画，分享页（`readOnly`）不发设置请求。
 */
import type { TFunction } from "i18next";
import { type ReactNode, useContext, useState } from "react";
import { useTranslation } from "react-i18next";
import { useAgentFace } from "../../api/identity-queries";
import {
	type AdvisorRank,
	BTW_INJECT_MESSAGE_TYPE,
	customMessageText,
	ENVIRONMENT_RENEWED_MESSAGE_TYPE,
	ircMessageKey,
	type ParsedAdvisorMessage,
	type ParsedAgentCrash,
	type ParsedCoordinatorStop,
	type ParsedIrcMessage,
	type ParsedLateDiagnostics,
	type ParsedSkillPrompt,
	type ParsedTanDispatch,
	parseAdvisorMessage,
	parseAgentCrash,
	parseCoordinatorStop,
	parseIrcCustomMessage,
	parseLateDiagnostics,
	parseSkillPrompt,
	parseTanDispatch,
} from "../../lib/custom-messages";
import { shareAgentFace } from "../../share/identity";
import { isThreadBusy, sendGeneratedPrompt } from "../../state/actions";
import type { JsonRecord } from "../../state/message-builder";
import { type ThreadStore, useThread } from "../../state/stores";
import { isRecord } from "../../tool-render/util";
import { Markdown } from "../markdown/Markdown";
import { CHECK_ROW } from "../review/check-rows";
import { ReviewCheckRow } from "../review/ReviewCheckRow";
import { SharedCheck } from "../review/SharedCheck";
import { AvatarTile } from "../ui/AvatarTile";
import { CopyButton } from "../ui/CopyButton";
import { Badge } from "../ui/data";
import { FileTypeIcon } from "../ui/FileTypeIcon";
import { Icon, type IconName } from "../ui/icons";
import { Button, describeError } from "../ui/primitives";
import { AutoCard } from "./AutoCard";
import { TranscriptContext } from "./context";
import { Foldable } from "./Foldable";
import { MD_SIZE } from "./NoticeLine";

/** 与 Core 一致：顾问卡片默认展示前 3 条，超出时可点击展开全部。 */
const COLLAPSED_ADVISOR_NOTES = 3;
/** 与 Core 一致：迟到诊断默认预览前 5 行。 */
const COLLAPSED_DIAGNOSTICS = 5;

// ─── AdvisorCard ──────────────────────────────────────────────────────────────

interface RankLook {
	icon: IconName;
	card: string;
	head: string;
	pill: string;
	chip: string;
	rail: string;
}

const ADVISOR_LOOK: Record<AdvisorRank, RankLook> = {
	blocker: {
		icon: "octagonAlert",
		card: "border-err/40",
		head: "border-err/20 bg-err/8",
		pill: "bg-err/12 text-err",
		chip: "bg-err/12 text-err",
		rail: "border-err/55",
	},
	concern: {
		icon: "alert",
		card: "border-warn/40",
		head: "border-warn/25 bg-warn/10",
		pill: "bg-warn/15 text-warn-ink",
		chip: "bg-warn/15 text-warn-ink",
		rail: "border-warn/65",
	},
	nit: {
		icon: "lightbulb",
		card: "border-border",
		head: "border-border bg-inset/50",
		pill: "bg-inset text-muted",
		chip: "bg-inset text-muted",
		rail: "border-border-strong",
	},
	note: {
		icon: "info",
		card: "border-border",
		head: "border-border bg-inset/50",
		pill: "bg-inset text-muted",
		chip: "bg-inset text-muted",
		rail: "border-border-strong",
	},
};

function advisorCopyText(parsed: ParsedAdvisorMessage, t: TFunction): string {
	return parsed.notes
		.map((n) => {
			const parts: string[] = [];
			parts.push(`[${t(`transcript.advisor.rank.${n.rank}`)}]`);
			if (n.source) parts.push(`${n.source}:`);
			return `${parts.join(" ")} ${n.note}`;
		})
		.join("\n\n");
}

/** 顾问头像（圆形）：复用「子 agent → advisor」自定义头像，未设时回退默认字形；分享页不发请求。 */
export function AdvisorAvatar({ size = 22 }: { size?: number }): ReactNode {
	const ctx = useContext(TranscriptContext);
	const share = ctx?.readOnly === true;
	const site = useAgentFace("advisor", !share);
	const { face, glyph } = share
		? shareAgentFace(ctx?.agentFaces, "advisor")
		: site;
	return (
		<AvatarTile
			of="agent"
			identity={face}
			size={size}
			tone="neutral"
			shape="circle"
			fallback={
				<span style={{ fontSize: Math.round(size * 0.64) }}>{glyph}</span>
			}
		/>
	);
}

function AdvisorRankPill({
	rank,
	count,
}: {
	rank: AdvisorRank;
	/** 省略时只显示级别名（单条模式）；给定数字时显示「N 级别」（多条计数模式）。 */
	count?: number;
}): ReactNode {
	const { t } = useTranslation();
	const look = ADVISOR_LOOK[rank];
	const label =
		count === undefined
			? t(`transcript.advisor.rank.${rank}`)
			: t(`transcript.advisor.tally.${rank}`, { count });
	return (
		<span
			data-rank={rank}
			className={`inline-flex h-5 max-w-full shrink-0 items-center gap-1 whitespace-nowrap rounded-full px-2 font-medium text-2xs tabular-nums ${look.pill}`}
		>
			<Icon name={look.icon} size={11} aria-hidden className="shrink-0" />
			<span className="truncate">{label}</span>
		</span>
	);
}

/** 顾问的话和工具调用同一级，一行，点一下看全文。 */
export function AdvisorCard(props: {
	parsed: ParsedAdvisorMessage;
	live?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	const { parsed } = props;
	return (
		<>
			<button
				type="button"
				className="tl-note"
				data-rank={parsed.notes[0]?.rank}
				aria-expanded={open}
				onClick={() => setOpen(!open)}
			>
				<span className="tl-note-icon">
					<Icon name="alert" size={12} />
				</span>
				<span className="tl-note-who">{t("transcript.advisor.title")}</span>
				<span className="tl-note-text">
					{open
						? ""
						: parsed.notes.map((n) => n.note.replace(/[`*]/g, "")).join(" · ")}
				</span>
				<Icon name="chevronRight" size={11} />
			</button>
			{open && (
				<div className="tl-note-body">
					<AdvisorCardFull {...props} />
				</div>
			)}
		</>
	);
}

function AdvisorCardFull({
	parsed,
}: {
	parsed: ParsedAdvisorMessage;
}): ReactNode {
	const { t } = useTranslation();
	const [expanded, setExpanded] = useState(false);
	const look = ADVISOR_LOOK[parsed.worstRank];
	const soleNote = parsed.notes.length === 1 ? parsed.notes[0] : undefined;
	const collapsible = parsed.notes.length > COLLAPSED_ADVISOR_NOTES;
	const visibleNotes =
		collapsible && !expanded
			? parsed.notes.slice(0, COLLAPSED_ADVISOR_NOTES)
			: parsed.notes;
	const hiddenCount = parsed.notes.length - visibleNotes.length;
	const title = parsed.soleSource ?? t("transcript.advisor.title");
	const ariaLabel = parsed.soleSource
		? `${parsed.soleSource} · ${t("transcript.advisor.title")}`
		: t("transcript.advisor.title");

	return (
		<section
			data-testid="advisor-card"
			data-severity={parsed.worstRank}
			aria-label={ariaLabel}
			className={`@container w-full min-w-0 overflow-hidden rounded-lg border bg-panel/75 ${look.card}`}
		>
			<header
				className={`flex min-h-10 min-w-0 flex-wrap items-center gap-x-2 gap-y-1.5 border-b px-3 py-2 ${look.head}`}
			>
				<AdvisorAvatar />
				<div className="flex min-w-0 items-baseline gap-1.5">
					<span className="truncate font-semibold text-[13px] text-fg">
						{title}
					</span>
					{parsed.soleSource && (
						<span className="shrink-0 text-2xs text-faint">
							{t("transcript.advisor.title")}
						</span>
					)}
				</div>
				<div className="flex min-w-0 flex-wrap items-center gap-1.5">
					{soleNote ? (
						<AdvisorRankPill rank={soleNote.rank} />
					) : (
						parsed.counts.map((c) => (
							<AdvisorRankPill key={c.rank} rank={c.rank} count={c.count} />
						))
					)}
				</div>
				<div className="ml-auto flex shrink-0 items-center gap-1.5">
					{soleNote?.turnsAgo !== undefined && (
						<span className="text-2xs text-faint tabular-nums">
							{t("transcript.advisor.turnsAgo", {
								count: soleNote.turnsAgo,
							})}
						</span>
					)}
					<CopyButton
						text={advisorCopyText(parsed, t)}
						ariaLabel={t("transcript.advisor.copy")}
					/>
				</div>
			</header>

			{soleNote ? (
				<div className="px-3.5 py-2.5">
					<div className={`border-l-2 pl-3 ${look.rail}`}>
						<Foldable
							lines={soleNote.note.split("\n").length}
							testId="advisor-note-body"
							toggleClassName="-ml-1.5 pt-1"
						>
							<div className={`min-w-0 text-fg ${MD_SIZE}`}>
								<Markdown text={soleNote.note} />
							</div>
						</Foldable>
					</div>
				</div>
			) : (
				<>
					<ul className="divide-y divide-border/60">
						{visibleNotes.map((note, idx) => {
							const itemLook = ADVISOR_LOOK[note.rank];
							const showMeta =
								(parsed.mixedSources && note.source) ||
								note.turnsAgo !== undefined;
							return (
								<li
									// biome-ignore lint/suspicious/noArrayIndexKey: 顾问建议批次内无独立稳定 id
									key={idx}
									data-testid="advisor-note"
									data-rank={note.rank}
									className="flex min-w-0 items-start gap-2.5 px-3.5 py-2.5"
								>
									<span
										role="img"
										aria-label={t(`transcript.advisor.rank.${note.rank}`)}
										title={t(`transcript.advisor.rank.${note.rank}`)}
										className={`mt-0.5 inline-grid size-5 shrink-0 place-items-center rounded-xs ${itemLook.chip}`}
									>
										<Icon name={itemLook.icon} size={12} aria-hidden />
									</span>
									<div className="min-w-0 flex-1">
										{showMeta && (
											<div className="mb-1 flex flex-wrap items-center gap-1.5 text-2xs text-faint">
												{parsed.mixedSources && note.source && (
													<span className="rounded bg-inset px-1.5 py-0.5 font-mono text-muted">
														{note.source}
													</span>
												)}
												{note.turnsAgo !== undefined && (
													<span className="tabular-nums">
														{t("transcript.advisor.turnsAgo", {
															count: note.turnsAgo,
														})}
													</span>
												)}
											</div>
										)}
										<div className={`min-w-0 text-fg ${MD_SIZE}`}>
											<Markdown text={note.note} />
										</div>
									</div>
								</li>
							);
						})}
					</ul>
					{collapsible && (
						<button
							type="button"
							aria-expanded={expanded}
							onClick={() => setExpanded((v) => !v)}
							className="flex w-full items-center justify-center gap-1.5 border-border/70 border-t bg-inset/30 px-3 py-1.5 font-medium text-muted text-xs transition-colors duration-150 hover:bg-hover/60 hover:text-fg"
						>
							<Icon
								name="chevronRight"
								size={12}
								aria-hidden
								className={`text-faint transition-transform duration-150 ${expanded ? "rotate-90" : ""}`}
							/>
							{expanded
								? t("transcript.advisor.collapse")
								: t("transcript.advisor.showMore", { count: hiddenCount })}
						</button>
					)}
				</>
			)}
		</section>
	);
}

// ─── LateDiagnosticsCard ──────────────────────────────────────────────────────

export function LateDiagnosticsCard({
	parsed,
}: {
	parsed: ParsedLateDiagnostics;
}): ReactNode {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	const errored = parsed.errored;
	const chipCls = errored ? "bg-err/10 text-err" : "bg-warn/15 text-warn-ink";
	const borderCls = errored ? "border-err/35" : "border-warn/40";
	const allLines = parsed.files.flatMap((f) =>
		f.messages.map((msg) => ({ path: f.path, msg })),
	);
	const hasBody = allLines.length > 0 || Boolean(parsed.fallbackText);
	const detail =
		parsed.summary ||
		(parsed.files.length === 1
			? (parsed.files[0]?.path ?? "")
			: parsed.files.length > 1
				? t("transcript.lateDiagnostics.files", { count: parsed.files.length })
				: "");

	return (
		<section
			data-testid="late-diagnostics-card"
			data-errored={errored ? "true" : "false"}
			className={`overflow-hidden rounded-lg border bg-panel/60 ${borderCls}`}
		>
			{hasBody ? (
				<button
					type="button"
					aria-expanded={open}
					onClick={() => setOpen((v) => !v)}
					className="flex min-h-[38px] w-full min-w-0 items-center gap-2.5 pr-2.5 pl-[7px] text-left transition-colors duration-150 hover:bg-hover/60"
				>
					<span
						aria-hidden
						className={`grid h-[22px] w-[22px] shrink-0 place-items-center rounded-sm ${chipCls}`}
					>
						<Icon name={errored ? "xCircle" : "alert"} size={13} />
					</span>
					<span className="shrink-0 font-semibold text-[12.5px] text-fg">
						{t("transcript.lateDiagnostics.title")}
					</span>
					{detail && (
						<span className="min-w-0 flex-1 truncate font-mono text-faint text-xs">
							{detail}
						</span>
					)}
					{parsed.totalMessages > 0 && (
						<span className="shrink-0 text-2xs text-faint tabular-nums">
							{t("transcript.lateDiagnostics.items", {
								count: parsed.totalMessages,
							})}
						</span>
					)}
					<Icon
						name="chevronRight"
						size={12}
						aria-hidden
						className={`shrink-0 text-ghost transition-transform duration-150 ${open ? "rotate-90" : ""}`}
					/>
				</button>
			) : (
				<div className="flex min-h-[38px] w-full min-w-0 items-center gap-2.5 pr-2.5 pl-[7px]">
					<span
						aria-hidden
						className={`grid h-[22px] w-[22px] shrink-0 place-items-center rounded-sm ${chipCls}`}
					>
						<Icon name={errored ? "xCircle" : "alert"} size={13} />
					</span>
					<span className="font-semibold text-[12.5px] text-fg">
						{t("transcript.lateDiagnostics.title")}
					</span>
				</div>
			)}

			{!open && allLines.length > 0 && (
				<div className="border-border/70 border-t bg-inset/60 px-3 py-2 font-mono text-muted text-xs leading-relaxed">
					{allLines.slice(0, COLLAPSED_DIAGNOSTICS).map((item, i) => (
						// biome-ignore lint/suspicious/noArrayIndexKey: 诊断预览行无稳定 id
						<div key={i} className="truncate">
							{item.msg}
						</div>
					))}
					{allLines.length > COLLAPSED_DIAGNOSTICS && (
						<div className="mt-0.5 text-2xs text-faint">
							{t("transcript.lateDiagnostics.more", {
								count: allLines.length - COLLAPSED_DIAGNOSTICS,
							})}
						</div>
					)}
				</div>
			)}

			{open && (
				<div className="flex flex-col gap-2.5 border-border border-t bg-inset px-3 py-2.5">
					{parsed.files.length > 0 ? (
						parsed.files.map((file, i) => (
							// biome-ignore lint/suspicious/noArrayIndexKey: 同一文件可能多次上报
							<div key={`${file.path}-${i}`} className="min-w-0">
								{file.path && (
									<div className="mb-1 flex min-w-0 items-center gap-1.5 text-xs">
										<FileTypeIcon name={file.path} size={13} />
										<span className="min-w-0 truncate font-mono font-medium text-fg">
											{file.path}
										</span>
										{file.summary && (
											<span className="shrink-0 text-2xs text-faint">
												{file.summary}
											</span>
										)}
									</div>
								)}
								<pre className="m-0 max-h-72 overflow-auto whitespace-pre-wrap break-words font-mono text-fg text-xs leading-relaxed">
									{file.messages.join("\n")}
								</pre>
							</div>
						))
					) : (
						<pre className="m-0 max-h-72 overflow-auto whitespace-pre-wrap break-words font-mono text-fg text-xs leading-relaxed">
							{parsed.fallbackText}
						</pre>
					)}
				</div>
			)}
		</section>
	);
}

// ─── SkillPromptCard ──────────────────────────────────────────────────────────

export function SkillPromptCard({
	parsed,
	images,
}: {
	parsed: ParsedSkillPrompt;
	images?: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);

	return (
		<section
			data-testid="skill-prompt-card"
			aria-label={`/skill:${parsed.name}`}
			className="overflow-hidden rounded-lg border border-border bg-panel/70"
		>
			<header className="flex min-h-9 min-w-0 flex-wrap items-center gap-x-2 gap-y-1 border-border border-b bg-inset/40 px-3 py-1.5">
				<Badge icon="puzzle">{`/skill:${parsed.name}`}</Badge>
				{parsed.lineCount !== undefined && (
					<span className="text-2xs text-faint tabular-nums">
						{t("transcript.skillPrompt.lines", { count: parsed.lineCount })}
					</span>
				)}
				{parsed.promptText && (
					<button
						type="button"
						aria-expanded={open}
						onClick={() => setOpen((v) => !v)}
						className="ml-auto inline-flex h-6 shrink-0 items-center gap-1 rounded-sm px-1.5 text-muted text-xs transition-colors duration-150 hover:bg-hover hover:text-fg"
					>
						<span>
							{open
								? t("transcript.skillPrompt.hidePrompt")
								: t("transcript.skillPrompt.showPrompt")}
						</span>
						<Icon
							name="chevronRight"
							size={11}
							aria-hidden
							className={`text-faint transition-transform duration-150 ${open ? "rotate-90" : ""}`}
						/>
					</button>
				)}
			</header>
			{(parsed.draft || images) && (
				<div className="px-3.5 py-2.5">
					{parsed.draft && (
						<div className={`text-fg ${MD_SIZE}`}>
							<Markdown text={parsed.draft} />
						</div>
					)}
					{images}
				</div>
			)}
			{open && parsed.promptText && (
				<div className="border-border border-t bg-inset/60 px-3.5 py-2.5">
					<div className={`max-h-96 overflow-auto text-muted ${MD_SIZE}`}>
						<Markdown text={parsed.promptText} />
					</div>
				</div>
			)}
		</section>
	);
}

// ─── IrcMessageCard ───────────────────────────────────────────────────────────

/** 一个 agent 名：等宽小签；发送方用正文色加重，接收方退一档。 */
function IrcAgent({
	name,
	side,
}: {
	name: string;
	side: "from" | "to";
}): ReactNode {
	return (
		<span
			data-irc-agent={side}
			title={name}
			className={`inline-flex h-5 min-w-0 max-w-56 items-center rounded-[5px] border border-border bg-panel px-1.5 font-mono text-[11.5px] leading-none ${side === "from" ? "font-medium text-fg" : "text-muted"}`}
		>
			<span className="truncate">{name}</span>
		</span>
	);
}

/**
 * agent 间 IRC 协作消息：与其它自动消息同一种卡片（`AutoCard`），来源处是「发送方 › 接收方」两枚等宽名签 + 种类 / 进度 /
 * 广播 / 工作池徽标，右侧是回复引用与悬停出现的复制；正文按 Markdown 渲染，过长折叠。
 * 落盘的 `irc:*` 自定义消息与 `irc_message` 实时提示共用。
 */
export function IrcMessageCard({
	parsed,
	id,
}: {
	parsed: ParsedIrcMessage;
	/** 记住手动开合用的键 */
	id?: string;
}): ReactNode {
	const { t } = useTranslation();
	const title = t("transcript.irc.title");
	const route = [parsed.from, parsed.to].filter(Boolean).join(" → ");
	// 广播没有单一接收方：用广播徽标占接收方的位置
	const toAll = parsed.broadcast && !parsed.to;

	return (
		<div data-irc-kind={parsed.kind} className="group/irc min-w-0">
			<AutoCard
				id={id}
				testId="irc-message-card"
				kind="irc"
				icon={parsed.broadcast ? "broadcast" : "chats"}
				label={route ? `${title} · ${route}` : title}
				source={
					<span className="flex min-w-0 flex-wrap items-center gap-1">
						{parsed.from || parsed.to || toAll ? (
							<>
								{parsed.from && <IrcAgent name={parsed.from} side="from" />}
								{parsed.from && (parsed.to || toAll) && (
									<Icon
										name="chevronRight"
										size={11}
										weight="bold"
										aria-hidden
										className="shrink-0 text-faint"
									/>
								)}
								{parsed.to && <IrcAgent name={parsed.to} side="to" />}
							</>
						) : (
							<span className="font-medium text-[13px] text-fg">{title}</span>
						)}
						{/* 只放一枚：正在进行的最要紧，其次是发给所有人、来自哪个工作池，都没有才写种类 */}
						{parsed.progress ? (
							<Badge tone="frost" icon="hourglass">
								{t("transcript.irc.progress")}
							</Badge>
						) : parsed.broadcast ? (
							<Badge tone="accent" icon="broadcast">
								{t("transcript.irc.broadcast")}
							</Badge>
						) : parsed.pool ? (
							<Badge icon="stack" title={parsed.mode}>
								{parsed.pool}
							</Badge>
						) : (
							<Badge>{t(`transcript.irc.kind.${parsed.kind}`)}</Badge>
						)}
					</span>
				}
				summary={parsed.body?.trim().split("\n")[0]}
				defaultOpen
				trailing={
					(parsed.replyTo || parsed.body) && (
						<>
							{parsed.replyTo && (
								<span
									title={t("transcript.irc.replyTo", { id: parsed.replyTo })}
									className="inline-flex max-w-40 items-center gap-0.5 font-mono text-2xs text-faint"
								>
									<Icon
										name="undo"
										size={11}
										aria-hidden
										className="shrink-0"
									/>
									<span className="truncate">{`#${parsed.replyTo}`}</span>
								</span>
							)}
							{parsed.body && (
								<span className="opacity-0 transition-opacity duration-150 focus-within:opacity-100 group-hover/irc:opacity-100 pointer-coarse:opacity-100">
									<CopyButton
										text={parsed.body}
										ariaLabel={t("transcript.irc.copy")}
										testId="irc-copy"
									/>
								</span>
							)}
						</>
					)
				}
			>
				{parsed.body ? (
					<Foldable
						lines={parsed.body.split("\n").length}
						testId="irc-body"
						toggleClassName="-ml-1.5 pt-1"
					>
						<div className={`text-fg ${MD_SIZE}`}>
							<Markdown text={parsed.body} />
						</div>
					</Foldable>
				) : null}
			</AutoCard>
		</div>
	);
}

// ─── TanDispatchRow ───────────────────────────────────────────────────────────

export function TanDispatchRow({
	parsed,
}: {
	parsed: ParsedTanDispatch;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<section
			data-testid="tan-dispatch-card"
			className="flex min-h-[38px] w-full min-w-0 items-center gap-2.5 overflow-hidden rounded-lg border border-border bg-panel/60 pr-3 pl-[7px]"
		>
			<span
				aria-hidden
				className="grid h-[22px] w-[22px] shrink-0 place-items-center rounded-sm bg-inset text-muted"
			>
				<Icon name="fork" size={13} />
			</span>
			<span className="shrink-0 font-semibold text-[12.5px] text-fg">
				{t("transcript.tanDispatch.title")}
			</span>
			{parsed.work && (
				<span className="min-w-0 flex-1 truncate text-muted text-xs">
					{parsed.work}
				</span>
			)}
			{parsed.jobId && <Badge>{parsed.jobId}</Badge>}
		</section>
	);
}

// ─── AgentCrashCard ───────────────────────────────────────────────────────────

/**
 * 崩溃提示之后没有新的对话：分支末尾（从后往前找到它之前没遇到用户 / 助手消息），也没有在途消息。
 * 只读条目序列的末尾一段，流式期间每批都算也不贵。
 */
export function crashIsTrailing(
	s: Pick<ThreadStore, "entries" | "liveMessage" | "landing">,
	entryId: string,
): boolean {
	if (s.liveMessage || s.landing.length > 0) return false;
	for (let i = s.entries.length - 1; i >= 0; i--) {
		const e = s.entries[i];
		if (!e) continue;
		if (e.entryId === entryId) return true;
		const m = e.type === "message" && isRecord(e.payload) && e.payload.message;
		if (isRecord(m) && (m.role === "user" || m.role === "assistant"))
			return false;
	}
	return false;
}

/** 「继续」：经发送消息的通路（agent 忙时排队）发一条续跑提示；发出后不再显示。 */
function CrashContinue({
	threadId,
	entryId,
}: {
	threadId: string;
	entryId: string;
}): ReactNode {
	const { t } = useTranslation();
	const trailing = useThread(threadId, (s) => crashIsTrailing(s, entryId));
	const busy = useThread(threadId, isThreadBusy);
	const [sending, setSending] = useState(false);
	const [sent, setSent] = useState(false);
	const [error, setError] = useState<unknown>(null);
	if (!trailing || busy || sent) return null;
	return (
		<div className="mt-1.5 flex min-w-0 flex-wrap items-center gap-2">
			<Button
				size="sm"
				icon="play"
				disabled={sending}
				title={t("transcript.agentCrash.continueHint")}
				data-testid="agent-crash-continue"
				onClick={() => {
					setSending(true);
					setError(null);
					sendGeneratedPrompt(
						threadId,
						t("transcript.agentCrash.continuePrompt"),
					).then(
						() => setSent(true),
						(e: unknown) => {
							setSending(false);
							setError(e);
						},
					);
				}}
			>
				{t("transcript.agentCrash.continue")}
			</Button>
			{error !== null && (
				<span role="alert" className="min-w-0 truncate text-err text-xs">
					{describeError(error, t)}
				</span>
			)}
		</div>
	);
}

/**
 * agent 进程在回合中途意外退出：警示色的自动消息卡，正文是被中断的工具名与可展开的 stderr 尾部；
 * 提示是分支末尾且线程不在工作时，卡片下面给「继续」（收起时也在；分享页没有）。
 */
export function AgentCrashCard({
	parsed,
	entryId,
}: {
	parsed: ParsedAgentCrash;
	entryId?: string;
}): ReactNode {
	const { t } = useTranslation();
	const ctx = useContext(TranscriptContext);
	const [stderrOpen, setStderrOpen] = useState(false);
	const title =
		parsed.exitCode === undefined
			? t("transcript.agentCrash.titleUnknown")
			: t("transcript.agentCrash.title", { code: parsed.exitCode });
	const tools = parsed.interruptedTools.filter((it) => it.toolName);
	return (
		<div className="min-w-0">
			<AutoCard
				id={entryId}
				testId="agent-crash-card"
				kind="crash"
				icon="alert"
				tone="warn"
				label={title}
				summary={tools.map((it) => it.toolName).join(" · ")}
				defaultOpen
			>
				{tools.length > 0 || parsed.stderrTail ? (
					<>
						{tools.length > 0 && (
							<div
								data-testid="agent-crash-tools"
								className="flex min-w-0 flex-wrap items-center gap-1.5 text-muted text-xs"
							>
								<span>{t("transcript.agentCrash.tools")}</span>
								{tools.map((it) => (
									<code
										key={it.toolCallId}
										className="rounded-sm bg-inset px-1.5 font-mono text-fg"
									>
										{it.toolName}
									</code>
								))}
							</div>
						)}
						{parsed.stderrTail && (
							<button
								type="button"
								aria-expanded={stderrOpen}
								onClick={() => setStderrOpen((v) => !v)}
								className="-ml-1.5 inline-flex h-6 shrink-0 items-center gap-1 self-start rounded-sm px-1.5 text-muted text-xs transition-colors duration-150 hover:bg-hover hover:text-fg pointer-coarse:h-11"
							>
								<span>{t("transcript.agentCrash.stderr")}</span>
								<Icon
									name="chevronRight"
									size={11}
									aria-hidden
									className={`text-faint transition-transform duration-150 ${stderrOpen ? "rotate-90" : ""}`}
								/>
							</button>
						)}
						{stderrOpen && parsed.stderrTail && (
							<Foldable
								lines={parsed.stderrTail.split("\n").length}
								testId="agent-crash-stderr"
								className="focus-inset overflow-hidden rounded-md border border-warn/40 bg-inset"
							>
								<pre className="m-0 overflow-x-auto whitespace-pre px-3 py-2.5 font-mono text-fg text-xs leading-relaxed">
									{parsed.stderrTail}
								</pre>
							</Foldable>
						)}
					</>
				) : null}
			</AutoCard>
			{ctx && !ctx.readOnly && entryId && (
				<CrashContinue threadId={ctx.threadId} entryId={entryId} />
			)}
		</div>
	);
}

// ─── CoordinatorStopLine ──────────────────────────────────────────────────────

/** Space 协调者中止了本回合，带原因。原因出自 agent，只按纯文本显示。 */
export function CoordinatorStopLine({
	parsed,
	entryId,
}: {
	parsed: ParsedCoordinatorStop;
	entryId?: string;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<AutoCard
			id={entryId}
			testId="coordinator-stop"
			kind="stop"
			icon="stop"
			tone="warn"
			label={
				parsed.space
					? t("transcript.coordinatorStop.title", { space: parsed.space })
					: t("transcript.coordinatorStop.titleUnknown")
			}
			summary={parsed.reason}
			defaultOpen
		>
			{parsed.reason ? (
				<div className="break-words text-muted text-xs">
					{t("transcript.coordinatorStop.reason", { reason: parsed.reason })}
				</div>
			) : null}
		</AutoCard>
	);
}

// ─── EnvironmentRenewedLine ───────────────────────────────────────────────────

/** 旁问里要主任务照做的那一段（自动转来，或在旁路提问里点「注入」）。 */
function InjectedLine({
	message,
	entryId,
}: {
	message: JsonRecord;
	entryId: string | undefined;
}): ReactNode {
	const { t } = useTranslation();
	const text = customMessageText(message.content).trim();
	return (
		<AutoCard
			id={entryId}
			testId="aside-injected"
			kind="notice"
			icon="chatText"
			label={t("aside.injected")}
			summary={text}
			defaultOpen
		>
			<div className="whitespace-pre-wrap break-words text-muted text-xs">
				{text}
			</div>
		</AutoCard>
	);
}

/** 换到了新环境：从这里往后，以前的文件不一定还在。 */
export function EnvironmentRenewedLine({
	entryId,
}: {
	entryId?: string;
}): ReactNode {
	const { t } = useTranslation();
	const body = t("transcript.environmentRenewed.body");
	return (
		<AutoCard
			id={entryId}
			testId="environment-renewed"
			kind="notice"
			icon="box"
			label={t("transcript.environmentRenewed.title")}
			summary={body}
			defaultOpen
		>
			<div className="break-words text-muted text-xs">{body}</div>
		</AutoCard>
	);
}

// ─── Unified Dispatcher ───────────────────────────────────────────────────────

/**
 * 识别并渲染 Core 已知的专属 `custom` / `hookMessage`；不匹配时返回 null，
 * 由调用方继续走后台任务事件行或通用 `CustomMessage`。`entryId` 是消息所在条目（崩溃提示据此判断是否在末尾）。
 */
export function renderKnownCustomMessage(
	message: JsonRecord,
	images?: ReactNode,
	entryId?: string,
): ReactNode | null {
	if (message.customType === CHECK_ROW && isRecord(message.details))
		return typeof message.details.checkId === "string" ? (
			<ReviewCheckRow checkId={message.details.checkId} />
		) : (
			<SharedCheck details={message.details} />
		);
	const crash = parseAgentCrash(message);
	if (crash) return <AgentCrashCard parsed={crash} entryId={entryId} />;

	const stop = parseCoordinatorStop(message);
	if (stop) return <CoordinatorStopLine parsed={stop} entryId={entryId} />;

	if (message.customType === BTW_INJECT_MESSAGE_TYPE)
		return <InjectedLine message={message} entryId={entryId} />;
	if (message.customType === ENVIRONMENT_RENEWED_MESSAGE_TYPE)
		return <EnvironmentRenewedLine entryId={entryId} />;

	const advisor = parseAdvisorMessage(message);
	if (advisor) return <AdvisorCard parsed={advisor} />;

	const diag = parseLateDiagnostics(message);
	if (diag) return <LateDiagnosticsCard parsed={diag} />;

	const skill = parseSkillPrompt(message);
	if (skill) return <SkillPromptCard parsed={skill} images={images} />;

	const irc = parseIrcCustomMessage(message);
	if (irc)
		return (
			<IrcMessageCard parsed={irc} id={ircMessageKey(message) ?? entryId} />
		);

	const tan = parseTanDispatch(message);
	if (tan) return <TanDispatchRow parsed={tan} />;

	return null;
}
