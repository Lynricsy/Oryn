/**
 * 协调对话（Space 协调者、全局助手与专职 Bot）的提问卡：用 `ask_owner` 挂出的问题，停在输入坞里等主人回答，不占协调者的回合。
 * 外框、题目与数字键同工作线程的提问（`RequestFrame`、`QuestionBlock`）。几张同时待答时一次显示一张、可以翻看；每张卡
 * 各自提交、只结自己（问题先后到达，也各自过期），所以没有分步提问那样的汇总页。在输入框里打字不会结掉任何一张。
 * 推荐项只加标记，不预选；问题与选项可能转述不可信内容，一律作文本节点显示。
 */
import {
	type ReactNode,
	useEffect,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { useLocation, useSearchParams } from "react-router";
import {
	type OwnerQuestion,
	useOwnerQuestions,
	useOwnerQuestionsLoaded,
	useSettleOwnerQuestion,
	useSettlingOwnerQuestions,
} from "../../api/owner-question-queries";
import { PRIMARY_BOT_ID, threadBotId } from "../../lib/bots";
import { formatDateTime } from "../../lib/format";
import { useIntentKey } from "../../lib/intent";
import {
	dropAskDraft,
	isOwnerQuestion,
	useAskDraft,
	useAskDrafts,
	writtenText,
} from "../../state/ask-drafts";
import { useAskKeyCard } from "../../state/ask-keys";
import { useNotifications } from "../../state/notifications";
import { useIndex, useThread } from "../../state/stores";
import { dockPendingUi } from "../../state/thread-reducer";
import { useBotName } from "../assistant/bot-name";
import {
	EMPTY,
	fieldOf,
	isAnswered,
	pickByDigit,
	type QuestionAnswer,
	QuestionBlock,
	toggleOption,
} from "../thread/AskBody";
import { AskScope } from "../thread/AskRich";
import { LostText } from "../thread/LostText";
import { RequestFrame } from "../thread/UiRequestCard";
import { CardScroll } from "../ui/CardScroll";
import { Button, IconButton } from "../ui/primitives";

/** 卡片在作答前过期、被撤回或在别处作答：写了一半的文字可以取回。 */
function LostReplies({
	threadId,
	questions,
}: {
	threadId: string;
	questions: readonly OwnerQuestion[];
}): ReactNode {
	const { t } = useTranslation();
	const loaded = useOwnerQuestionsLoaded();
	const settling = useSettlingOwnerQuestions();
	const drafts = useAskDrafts(threadId);
	const ended = loaded
		? drafts.filter(
				(d) =>
					isOwnerQuestion(d.reqId) &&
					!settling.includes(d.reqId) &&
					!questions.some((q) => q.id === d.reqId),
			)
		: [];
	// 只勾了选项的没有文字可取回
	const empty = ended
		.filter((d) => writtenText(d) === "")
		.map((d) => d.reqId)
		.join("\n");
	useEffect(() => {
		if (empty)
			for (const reqId of empty.split("\n")) dropAskDraft(threadId, reqId);
	}, [threadId, empty]);
	const lost = ended.filter((d) => writtenText(d) !== "");
	if (lost.length === 0) return null;
	return (
		<div className="px-3.5 pt-2.5">
			{lost.map((d) => (
				<LostText
					key={d.reqId}
					testId="owner-question-lost"
					message={t(
						d.sent?.received
							? "ui.lostRewritten"
							: d.sent
								? "ui.lostUnsure"
								: "ui.lostAnswer",
						{ title: d.title },
					)}
					text={writtenText(d)}
					masked={writtenText(d, { masked: true })}
					onDone={() => dropAskDraft(threadId, d.reqId)}
				/>
			))}
		</div>
	);
}

export function OwnerQuestions({ threadId }: { threadId: string }): ReactNode {
	const { t } = useTranslation();
	const questions = useOwnerQuestions().filter((q) => q.threadId === threadId);
	const thread = useIndex((s) => s.threads[threadId]);
	const ofBot = questions.some((q) => !q.spaceId);
	const bot = useBotName(thread ? threadBotId(thread) : PRIMARY_BOT_ID, ofBot);
	const [open, setOpen] = useState(true);
	// 记住正在看哪一张：别的卡到达或结掉时不换走；它自己结掉后显示同一位置的下一张
	const [at, setAt] = useState({ id: "", index: 0 });
	const found = questions.findIndex((q) => q.id === at.id);
	const index = found >= 0 ? found : Math.min(at.index, questions.length - 1);
	const q = questions[index];
	const root = useRef<HTMLDivElement>(null);
	const moved = useRef(false);
	// 从通知点进来（`?question=<id>,<id>` 或 `latest` = 最近一条提问通知）：翻到其中第一张还没答的并展开，随后去掉参数。
	// 清单或通知还没读到时等它们；都已经结掉的照常显示别的卡
	const [params, setParams] = useSearchParams();
	// 系统通知打开 Bot 的对话时只有对话地址：显式打开和刚启动的那一次按 `latest` 处理，翻到之后或主人自己翻页后作罢
	const intent = useIntentKey();
	const { key } = useLocation();
	const opened = intent ?? (key === "default" ? key : undefined);
	const [settled, setSettled] = useState<string>();
	const pointed = params.get("question");
	const asked =
		pointed ??
		(ofBot && opened !== undefined && opened !== settled ? "latest" : null);
	const latest = useNotifications((s) =>
		asked === "latest"
			? s.items
					.find(
						(n) => n.threadId === threadId && n.questionIds && !n.resolvedAt,
					)
					?.questionIds?.join(",")
			: undefined,
	);
	const batch = (asked === "latest" ? latest : asked)?.split(",");
	const target = batch ? questions.findIndex((x) => batch.includes(x.id)) : -1;
	const targetId = questions[target]?.id;
	useEffect(() => {
		if (!targetId) return;
		setAt({ id: targetId, index: target });
		setOpen(true);
		setSettled(opened);
		if (pointed !== null)
			setParams(
				(p) => {
					p.delete("question");
					return p;
				},
				{ replace: true },
			);
	}, [targetId, target, opened, pointed, setParams]);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 主人翻页后聚焦新题的题干（数字键随即可用），卡片自己到达时不抢焦点
	useLayoutEffect(() => {
		if (!moved.current) return;
		moved.current = false;
		root.current?.querySelector<HTMLElement>("[data-ask-title]")?.focus();
	}, [q?.id]);
	const lost = <LostReplies threadId={threadId} questions={questions} />;
	if (!q) return lost;
	const total = questions.length;
	const go = (to: number) => {
		// 主人自己翻了页：还没兑现的跳转作废
		setSettled(opened);
		if (pointed !== null) setParams({}, { replace: true });
		moved.current = true;
		setAt({ id: questions[to]?.id ?? "", index: to });
	};
	return (
		<div ref={root}>
			{lost}
			<RequestFrame
				data-testid="owner-questions"
				head={
					ofBot
						? t("space.questions.titleBot", { name: bot })
						: t("space.questions.title")
				}
				actions={
					<>
						{total > 1 && (
							<span className="flex shrink-0 items-center text-muted text-xs">
								<IconButton
									icon="chevronLeft"
									box="xs"
									label={t("space.questions.prev")}
									disabled={index === 0}
									onClick={() => go(index - 1)}
								/>
								<span className="tabular-nums">
									{index + 1}/{total}
								</span>
								<IconButton
									icon="chevronRight"
									box="xs"
									label={t("space.questions.next")}
									disabled={index === total - 1}
									onClick={() => go(index + 1)}
								/>
							</span>
						)}
						<IconButton
							icon={open ? "chevronDown" : "chevronUp"}
							box="xs"
							aria-expanded={open}
							label={t(
								open ? "space.questions.collapse" : "space.questions.expand",
							)}
							onClick={() => setOpen((v) => !v)}
						/>
					</>
				}
			>
				{open && (
					<QuestionCard
						key={q.id}
						q={q}
						onSettle={() => setAt({ id: q.id, index })}
					/>
				)}
			</RequestFrame>
		</div>
	);
}

function QuestionCard({
	q,
	onSettle,
}: {
	q: OwnerQuestion;
	/** 提交前记下当前位置 */
	onSettle: () => void;
}): ReactNode {
	const { t } = useTranslation();
	// 翻到另一张、切走、刷新之后都接着写
	const draft = useAskDraft(q.threadId, { reqId: q.id, title: q.question });
	const saved = draft.answers[0];
	const value: QuestionAnswer = saved
		? { selected: saved.selected, custom: saved.text }
		: EMPTY;
	const settle = useSettleOwnerQuestion(q);
	// 提交途中翻走再回来，这张卡是新挂载的，所以按卡片 id 查；成功后到清单刷新之前也不能再点
	const settling = useSettlingOwnerQuestions().includes(q.id);
	const busy = settling || settle.isSuccess;
	const send = (reply: Parameters<typeof settle.mutate>[0]) => {
		onSettle();
		settle.mutate(reply);
	};
	const write = (v: QuestionAnswer) =>
		draft.write(fieldOf(q, 0, ""), { selected: v.selected, text: v.custom });
	const submit = () =>
		send({
			// 选项文字在一张卡里不重复（服务端校验）
			selected: q.options.flatMap((o, i) =>
				value.selected.includes(o.label) ? [i] : [],
			),
			text: value.custom.trim(),
		});
	// 上面还有 agent 的卡片时，按键归那一张
	const covered = useThread(q.threadId, (s) => dockPendingUi(s).length > 0);
	const root = useRef<HTMLFieldSetElement>(null);
	useAskKeyCard(
		q.threadId,
		q.id,
		root,
		{
			question: q.id,
			digits: q.options.length > 0,
			pick: (n) => {
				const opt = q.options[n - 1];
				if (!opt) return null;
				const v = toggleOption(q, value, opt.label);
				return draft.pick(fieldOf(q, 0, ""), {
					selected: v.selected,
					text: v.custom,
				});
			},
			confirm: () => {
				if (isAnswered(value)) submit();
			},
		},
		!busy && !covered,
	);
	return (
		// 只用来一起禁用；不参与排版，滚动区与底栏直接排在外框里（原因见 CardScroll）
		<fieldset
			ref={root}
			disabled={busy}
			data-question-id={q.id}
			onKeyDown={pickByDigit}
			className="contents"
		>
			<CardScroll>
				<AskScope
					threadId={q.threadId}
					text={JSON.stringify([q.question, q.options])}
					libraryOnly
				>
					<QuestionBlock titled q={q} value={value} onChange={write} />
				</AskScope>
			</CardScroll>
			<div className="flex shrink-0 items-center gap-2 border-[var(--glass-line)] border-t px-4 py-2.5">
				<span
					data-card-note=""
					className="min-w-0 flex-1 truncate text-2xs text-faint"
					title={t("space.questions.expires", {
						time: formatDateTime(q.expiresAt),
					})}
				>
					{t("space.questions.expires", { time: formatDateTime(q.expiresAt) })}
				</span>
				<Button variant="ghost" onClick={() => send("dismiss")}>
					{t("space.questions.dismiss")}
				</Button>
				<Button variant="accent" disabled={!isAnswered(value)} onClick={submit}>
					{t("common.submit")}
				</Button>
			</div>
		</fieldset>
	);
}
