/**
 * 「接下来」末尾的「建议」组（M49 巡视）：巡视按规则（不调模型）给 Bot 负责的那摊事生成的建议卡，右栏与收件箱共用。
 * - 每条：标题、为什么（`why`，可能含外部文本，只做展示）、链接 chip（GitHub 地址新窗口打开；站内 `/items/<n>` 走站内导航；
 *   别的协议不渲染）、涉及的线程 chip，「开始」「不要了」，以及可展开的 `ask` 全文——点「开始」之前能看到将发给 Bot 的话。
 * - 先显示 {@link FIRST} 条，其余点「再显示 N 条」。处理成功后先行离场（`useListPresence` 收起），服务端推送再把它从列表里拿掉。
 * - 已被处理或已过期（409 `suggestion_resolved`）：提示一句、同样离场，列表随失效刷新。
 * - `showBot`（收件箱跨 Bot）：行里写 Bot 头像与名字；开始后的提示带「去看看」，打开该 Bot 的主线。
 * - Bot 主线右栏不用这里的卡：建议在「需要你」里是一行、并进对应事项行（见 `BotSideNeeds`），点开是 {@link SuggestionDialog}；
 *   开始 / 不要了的请求与提示同一份（{@link useSuggestionResolve}）。
 */
import { type ReactNode, useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate } from "react-router";
import { ApiError } from "../../api/client";
import {
	type BotSuggestionKind,
	useResolveSuggestion,
} from "../../api/patrol-queries";
import type { AttentionUpcoming } from "../../lib/attention";
import { botPath } from "../../lib/bots";
import { formatRelative } from "../../lib/format";
import { useListPresence } from "../../lib/list-presence";
import { showToast } from "../../state/toasts";
import { useBotName } from "../assistant/bot-name";
import { ThreadChip } from "../transcript/ActivityLine";
import { AssistantAvatar } from "../ui/IdentityAvatar";
import { Icon, type IconName } from "../ui/icons";
import { Button, Dialog, describeError, Spinner } from "../ui/primitives";

/** 先显示的条数。 */
export const FIRST = 3;

/** 本地「已处理」的记录保留多久：服务端过了这么久还列着（推送丢了）就重新显示。 */
const HANDLED_HIDE_MS = 15_000;

const keyOf = (s: AttentionUpcoming) => s.id;
const byCreated = (a: AttentionUpcoming, b: AttentionUpcoming) =>
	(a.createdAt ?? 0) - (b.createdAt ?? 0) || a.id.localeCompare(b.id);

/**
 * 建议的来源标注：Bot 自己提的用星光、每日回顾的下一步（M54）用报纸，各带一句说明；规则建议用灯泡、不写说明。
 */
export function suggestionSource(kind: BotSuggestionKind | undefined): {
	icon: IconName;
	label?: "proactive.suggestion.fromBot" | "proactive.suggestion.fromRecap";
} {
	if (kind === "bot")
		return { icon: "sparkle", label: "proactive.suggestion.fromBot" };
	if (kind === "recap")
		return { icon: "newspaper", label: "proactive.suggestion.fromRecap" };
	return { icon: "lightbulb" };
}

const THREAD_LINK = /^\/t\/(T-[0-9A-Za-z-]+)\/?$/;

/**
 * 建议的链接 → chip：站内线程 `/t/<id>`（`thread`，渲染成线程 chip）、其余站内路径、GitHub PR / issue、其余 http(s) 地址；
 * 别的协议（`javascript:` 等）不渲染。
 */
export function suggestionLink(
	link: string | undefined,
):
	| { href: string; label: string; icon: IconName; internal: boolean }
	| { thread: string }
	| null {
	if (!link) return null;
	const th = THREAD_LINK.exec(link);
	if (th?.[1]) return { thread: th[1] };
	if (link.startsWith("/") && !link.startsWith("//")) {
		const item = /^\/items\/(\d+)$/.exec(link);
		return {
			href: link,
			label: item ? `#${item[1]}` : link,
			icon: "target",
			internal: true,
		};
	}
	let url: URL;
	try {
		url = new URL(link);
	} catch {
		return null;
	}
	if (url.protocol !== "https:" && url.protocol !== "http:") return null;
	const gh =
		url.hostname === "github.com"
			? /^\/([^/]+\/[^/]+)\/(pull|issues)\/(\d+)/.exec(url.pathname)
			: null;
	if (gh)
		return {
			href: url.href,
			label: `${gh[1]}#${gh[3]}`,
			icon: gh[2] === "pull" ? "pullRequest" : "github",
			internal: false,
		};
	return {
		href: url.href,
		label: url.hostname,
		icon: "external",
		internal: false,
	};
}

const CHIP =
	"relative inline-flex h-6 max-w-[16rem] items-center gap-1.5 rounded-full border border-border bg-panel/70 px-2 font-medium text-fg text-xs transition-colors duration-150 hover:bg-hover";

export function SuggestionGroup({
	items,
	now,
	showBot,
}: {
	/** 只含 `kind: suggestion` 的条目（服务端顺序：旧的在前） */
	items: readonly AttentionUpcoming[];
	now: number;
	showBot: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const [handled, setHandled] = useState<ReadonlyMap<string, number>>(
		() => new Map(),
	);
	const [all, setAll] = useState(false);
	// 服务端不再列出的清掉本地记录；过了有效期仍列着的重新显示
	useEffect(() => {
		setHandled((m) => {
			if (m.size === 0) return m;
			const listed = new Set(items.map(keyOf));
			const at = Date.now();
			const next = new Map(
				[...m].filter(([k, ts]) => listed.has(k) && at - ts < HANDLED_HIDE_MS),
			);
			return next.size === m.size ? m : next;
		});
	}, [items]);
	const open = useMemo(
		() => [...items].filter((s) => !handled.has(s.id)).sort(byCreated),
		[items, handled],
	);
	const shown = useMemo(() => (all ? open : open.slice(0, FIRST)), [open, all]);
	const { live, arrived } = useListPresence(shown, keyOf, byCreated);
	const hidden = open.length - shown.length;
	return (
		<>
			{live.map((s) => (
				<li
					key={s.id}
					className={
						s.leaving ? "inbox-leave" : arrived.has(s.id) ? "inbox-arrive" : ""
					}
					inert={s.leaving}
					aria-hidden={s.leaving}
				>
					<SuggestionRow
						item={s}
						now={now}
						showBot={showBot}
						onHandled={() =>
							setHandled((m) => new Map(m).set(s.id, Date.now()))
						}
					/>
				</li>
			))}
			{(hidden > 0 || (all && open.length > FIRST)) && (
				<li>
					<button
						type="button"
						data-suggestion-more=""
						className="flex w-full items-center gap-2 rounded-md px-3 py-1.5 text-left text-muted text-xs transition-colors duration-150 hover:bg-hover hover:text-fg"
						onClick={() => setAll(!all)}
					>
						<Icon
							name={all ? "chevronUp" : "chevronDown"}
							size={12}
							aria-hidden
							className="shrink-0 text-faint"
						/>
						{all
							? t("proactive.suggestion.showFewer")
							: t("proactive.suggestion.showMore", { count: hidden })}
					</button>
				</li>
			)}
		</>
	);
}

/**
 * 开始 / 不要了：成功后 `onHandled`（调用方先让它离场），开始时提示一句（跨 Bot 时带「去看看」）；已处理或已过期（409）
 * 提示一句、同样算处理过；其余失败提示错误。
 */
export function useSuggestionResolve(
	s: Pick<AttentionUpcoming, "botId" | "id">,
	showBot: boolean,
	onHandled: () => void,
): { act: (action: "start" | "dismiss") => void; busy: boolean } {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const resolve = useResolveSuggestion();
	const act = (action: "start" | "dismiss") =>
		resolve.mutate(
			{ botId: s.botId, id: s.id, action },
			{
				onSuccess: () => {
					onHandled();
					if (action === "start")
						showToast({
							text: t("proactive.suggestion.started"),
							...(showBot
								? {
										action: {
											label: t("proactive.suggestion.openMain"),
											run: () => navigate(botPath(s.botId)),
											leaves: true,
										},
									}
								: {}),
						});
				},
				onError: (e) => {
					if (
						e instanceof ApiError &&
						e.status === 409 &&
						e.code === "suggestion_resolved"
					) {
						onHandled();
						showToast({ text: t("proactive.suggestion.resolved") });
						return;
					}
					showToast({ text: describeError(e, t), tone: "err" });
				},
			},
		);
	return { act, busy: resolve.isPending };
}

/** 建议的链接 chip 与涉及的线程 chip；都没有时不渲染。 */
export function SuggestionLinks({ item: s }: { item: AttentionUpcoming }) {
	const link = suggestionLink(s.link);
	if (!link && !s.threadId) return null;
	// 链接本身就是涉及的线程时只出一个 chip
	const thread =
		link && "thread" in link
			? link.thread !== s.threadId
				? link.thread
				: null
			: null;
	return (
		<div className="flex min-w-0 flex-wrap items-center gap-1.5">
			{thread && <ThreadChip threadId={thread} />}
			{link &&
				!("thread" in link) &&
				(link.internal ? (
					<Link to={link.href} data-suggestion-link="internal" className={CHIP}>
						<Icon
							name={link.icon}
							size={12}
							aria-hidden
							className="shrink-0 text-faint"
						/>
						<span className="min-w-0 truncate">{link.label}</span>
					</Link>
				) : (
					<a
						href={link.href}
						target="_blank"
						rel="noreferrer noopener"
						data-suggestion-link="external"
						className={CHIP}
					>
						<Icon
							name={link.icon}
							size={12}
							aria-hidden
							className="shrink-0 text-faint"
						/>
						<span className="min-w-0 truncate">{link.label}</span>
						<Icon
							name="arrowUpRight"
							size={11}
							aria-hidden
							className="shrink-0 text-faint"
						/>
					</a>
				))}
			{s.threadId && <ThreadChip threadId={s.threadId} />}
		</div>
	);
}

/** 「点开 Bot 发的话」：将发给 Bot 的全文。 */
function SuggestionAsk({ ask }: { ask: string }): ReactNode {
	const { t } = useTranslation();
	return (
		<div
			data-suggestion-ask=""
			className="flex flex-col gap-1 rounded-md bg-inset px-2.5 py-2"
		>
			<span className="text-2xs text-faint">
				{t("proactive.suggestion.askLabel")}
			</span>
			<p className="m-0 whitespace-pre-wrap break-words text-fg text-xs leading-normal">
				{ask}
			</p>
		</div>
	);
}

/**
 * 一条建议的详情（右栏点开）：为什么、链接、将发给 Bot 的话，「开始」「不要了」。处理成功后关闭并 `onHandled`。
 */
export function SuggestionDialog({
	item: s,
	onClose,
	onHandled,
}: {
	item: AttentionUpcoming;
	onClose: () => void;
	onHandled: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const { act, busy } = useSuggestionResolve(s, false, () => {
		onHandled();
		onClose();
	});
	return (
		<Dialog
			open
			onClose={onClose}
			title={s.title || s.name}
			wrapTitle
			footer={
				<>
					{busy && <Spinner size={12} />}
					<Button
						variant="ghost"
						disabled={busy}
						onClick={() => act("dismiss")}
					>
						{t("proactive.suggestion.dismiss")}
					</Button>
					<Button
						variant="primary"
						icon="play"
						disabled={busy}
						onClick={() => act("start")}
					>
						{t("proactive.suggestion.start")}
					</Button>
				</>
			}
		>
			<div data-suggestion={s.id} className="flex flex-col gap-3">
				{s.why && (
					<p className="m-0 break-words text-muted text-sm leading-normal">
						{s.why}
					</p>
				)}
				<SuggestionLinks item={s} />
				{s.ask && <SuggestionAsk ask={s.ask} />}
			</div>
		</Dialog>
	);
}

function SuggestionRow({
	item: s,
	now,
	showBot,
	onHandled,
}: {
	item: AttentionUpcoming;
	now: number;
	showBot: boolean;
	onHandled: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const botName = useBotName(s.botId, showBot);
	const [askOpen, setAskOpen] = useState(false);
	const title = s.title || s.name;
	const { act, busy } = useSuggestionResolve(s, showBot, onHandled);
	const source = suggestionSource(s.kindDetail);
	return (
		<div
			data-suggestion={s.id}
			data-suggestion-kind={s.kindDetail}
			className="flex min-w-0 items-start gap-2.5 rounded-md px-3 py-2"
		>
			<span
				className="mt-px grid h-5 w-5 shrink-0 place-items-center"
				title={source.label ? t(source.label) : undefined}
			>
				<Icon name={source.icon} size={14} aria-hidden className="text-faint" />
			</span>
			<div className="flex min-w-0 flex-1 flex-col gap-1">
				<div className="flex min-w-0 items-baseline gap-2">
					<span className="min-w-0 flex-1 break-words font-medium text-fg text-sm">
						{title}
					</span>
					{s.createdAt !== undefined && (
						<span
							className="shrink-0 text-2xs text-faint tabular-nums"
							title={
								s.expiresAt !== undefined
									? t("proactive.suggestion.expires", {
											when: formatRelative(s.expiresAt, now),
										})
									: undefined
							}
						>
							{formatRelative(s.createdAt, now)}
						</span>
					)}
				</div>
				{showBot && (
					<span className="flex min-w-0 items-center gap-1.5 text-faint text-xs">
						<AssistantAvatar botId={s.botId} size={14} shape="circle" />
						<span className="min-w-0 truncate">{botName}</span>
					</span>
				)}
				{s.why && (
					<p className="m-0 break-words text-muted text-xs leading-normal">
						{s.why}
					</p>
				)}
				<SuggestionLinks item={s} />
				{askOpen && s.ask && <SuggestionAsk ask={s.ask} />}
				<div className="flex flex-wrap items-center gap-1.5 pt-0.5">
					<Button
						size="sm"
						icon="play"
						disabled={busy}
						onClick={() => act("start")}
					>
						{t("proactive.suggestion.start")}
					</Button>
					<Button
						size="sm"
						variant="ghost"
						disabled={busy}
						onClick={() => act("dismiss")}
					>
						{t("proactive.suggestion.dismiss")}
					</Button>
					{busy && <Spinner size={12} />}
					<span className="min-w-0 flex-1" />
					{s.ask && (
						<button
							type="button"
							aria-expanded={askOpen}
							data-suggestion-ask-toggle=""
							className="rounded-md px-1.5 py-0.5 text-faint text-xs transition-colors duration-150 hover:bg-hover hover:text-fg"
							onClick={() => setAskOpen(!askOpen)}
						>
							{askOpen
								? t("proactive.suggestion.hideAsk")
								: t("proactive.suggestion.showAsk")}
						</button>
					)}
				</div>
			</div>
		</div>
	);
}
