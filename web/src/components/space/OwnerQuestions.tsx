/**
 * Space 协调对话的提问卡：协调者用 `ask_owner` 挂出的问题，停在输入坞里等主人回答，不占协调者的回合。
 * 外框、题目与数字键同工作线程的提问（`RequestFrame`、`QuestionBlock`）。几张同时待答时一次显示一张、可以翻看；每张卡
 * 各自提交、只结自己（问题先后到达，也各自过期），所以没有分步提问那样的汇总页。在输入框里打字不会结掉任何一张。
 * 推荐项只加标记，不预选；问题与选项可能转述不可信内容，一律作文本节点显示。
 */
import { type ReactNode, useLayoutEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	type OwnerQuestion,
	useOwnerQuestions,
	useSettleOwnerQuestion,
} from "../../api/owner-question-queries";
import { formatDateTime } from "../../lib/format";
import {
	EMPTY,
	isAnswered,
	pickByDigit,
	type QuestionAnswer,
	QuestionBlock,
} from "../thread/AskBody";
import { RequestFrame } from "../thread/UiRequestCard";
import { Button, IconButton } from "../ui/primitives";

/** 写到一半的回答，按卡片 id：翻到另一张、切走再回来都接着写。只在内存里，结卡后删掉。 */
const drafts = new Map<string, QuestionAnswer>();

export function OwnerQuestions({ threadId }: { threadId: string }): ReactNode {
	const { t } = useTranslation();
	const questions = useOwnerQuestions().filter((q) => q.threadId === threadId);
	const [open, setOpen] = useState(true);
	// 记住正在看哪一张：别的卡到达或结掉时不换走；它自己结掉后显示同一位置的下一张
	const [at, setAt] = useState({ id: "", index: 0 });
	const found = questions.findIndex((q) => q.id === at.id);
	const index = found >= 0 ? found : Math.min(at.index, questions.length - 1);
	const q = questions[index];
	const root = useRef<HTMLDivElement>(null);
	const moved = useRef(false);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 主人翻页后聚焦新题的题干（数字键随即可用），卡片自己到达时不抢焦点
	useLayoutEffect(() => {
		if (!moved.current) return;
		moved.current = false;
		root.current?.querySelector<HTMLElement>("[data-ask-title]")?.focus();
	}, [q?.id]);
	if (!q) return null;
	const total = questions.length;
	const go = (to: number) => {
		moved.current = true;
		setAt({ id: questions[to]?.id ?? "", index: to });
	};
	return (
		<div ref={root}>
			<RequestFrame
				data-testid="owner-questions"
				head={t("space.questions.title")}
				actions={
					<>
						{total > 1 && (
							<span className="flex shrink-0 items-center text-muted text-xs">
								<IconButton
									icon="chevronLeft"
									box="xs"
									size={13}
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
									size={13}
									label={t("space.questions.next")}
									disabled={index === total - 1}
									onClick={() => go(index + 1)}
								/>
							</span>
						)}
						<IconButton
							icon={open ? "chevronDown" : "chevronUp"}
							box="xs"
							size={13}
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
	const [value, setValue] = useState(() => drafts.get(q.id) ?? EMPTY);
	const settle = useSettleOwnerQuestion(q);
	// 成功后到清单刷新之前也不能再点
	const busy = settle.isPending || settle.isSuccess;
	const change = (v: QuestionAnswer) => {
		drafts.set(q.id, v);
		setValue(v);
	};
	const send = (reply: Parameters<typeof settle.mutate>[0]) => {
		onSettle();
		settle.mutate(reply, { onSuccess: () => drafts.delete(q.id) });
	};
	return (
		<fieldset
			disabled={busy}
			data-question-id={q.id}
			onKeyDown={pickByDigit}
			className="m-0 flex min-h-0 min-w-0 flex-1 flex-col border-0 p-0"
		>
			<div className="min-h-0 flex-1 overflow-y-auto px-4 py-3">
				<QuestionBlock stepped q={q} value={value} onChange={change} />
			</div>
			<div className="flex shrink-0 items-center gap-2 border-[var(--glass-line)] border-t px-4 py-2.5">
				<span className="min-w-0 flex-1 text-2xs text-faint">
					{t("space.questions.expires", { time: formatDateTime(q.expiresAt) })}
				</span>
				<Button variant="ghost" onClick={() => send("dismiss")}>
					{t("space.questions.dismiss")}
				</Button>
				<Button
					variant="accent"
					disabled={!isAnswered(value)}
					onClick={() =>
						send({
							// 选项文字在一张卡里不重复（服务端校验）
							selected: q.options.flatMap((o, i) =>
								value.selected.includes(o.label) ? [i] : [],
							),
							text: value.custom.trim(),
						})
					}
				>
					{t("common.submit")}
				</Button>
			</div>
		</fieldset>
	);
}
