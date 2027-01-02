/** 把一次作答交给该收的那一处；交上去之后这件事先行出列（`markAnswered`）。 */
import type { TFunction } from "i18next";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { useStore } from "zustand";
import { createStore } from "zustand/vanilla";
import { useSettleOwnerQuestion } from "../../api/owner-question-queries";
import { inert } from "../../lib/ask-secret";
import type { AskBody, Reply } from "../../lib/ask-view";
import { holdBodyOf } from "../../lib/held";
import { cardId, requestOf, type WaitingEntry } from "../../lib/inbox";
import { realtime } from "../../realtime/socket";
import { answerUi, promptFrame } from "../../state/actions";
import { answeredText, askDraftOf } from "../../state/ask-drafts";
import { holdAnswer } from "../../state/held-answers";
import { noteGone } from "../../state/notifications";
import { indexStore, useIndex } from "../../state/stores";
import { showToast } from "../../state/toasts";
import { useResizeDecision } from "../thread/OrbResize";
import { type QuickResult, useQuickAnswer } from "./QuickAnswer";
import { markAnswered } from "./waiting-queue";

/** 正在交的作答，按卡记在组件之外：跳过又切回、关掉又打开都仍是提交中，同一件事不会再交一次。 */
const sending = createStore<ReadonlyMap<string, Reply>>(() => new Map());

function setSending(id: string, reply: Reply | null): void {
	const next = new Map(sending.getState());
	if (reply) next.set(id, reply);
	else next.delete(id);
	sending.setState(next, true);
}

/** `held` 服务端存着，还没送出；其余同 `QuickResult` */
export type SendResult = QuickResult | "held";

export interface AskSend {
	/** 正在交的那一份，用来认出是哪个按钮在转 */
	busy: Reply | null;
	/** 上次没交上去的 */
	failed: { reply: Reply; error: unknown } | null;
	/** `said`：答了什么，能先存着的时候写在撤回那条上 */
	send(reply: Reply, said?: string): Promise<SendResult>;
}

/** 把草稿里的回答作为消息发过去：提问已经不在了，没有别的办法交。 */
async function sayAgain(
	entry: WaitingEntry,
	ask: AskBody | undefined,
	t: TFunction,
): Promise<void> {
	const reqId =
		ask?.is === "questions"
			? ask.reqId
			: ask && "req" in ask
				? ask.req?.id
				: undefined;
	const draft = reqId ? askDraftOf(entry.threadId, reqId) : undefined;
	if (!draft) throw new Error("no draft");
	const working =
		indexStore.getState().threads[entry.threadId]?.state === "working";
	await realtime.cmd(
		entry.threadId,
		promptFrame(
			working ? "follow_up" : "prompt",
			t("ui.lostAsMessage", {
				title: inert(draft.title),
				text: answeredText(draft),
			}),
			[],
		),
	);
}

/** 提问卡的提交要先有那张卡；别的事用不到，给一张空的占位，不会发出去。 */
const NO_QUESTION = {
	id: "",
	threadId: "",
	question: "",
	options: [],
	multi: false,
	createdAt: 0,
	expiresAt: 0,
};

/**
 * `ask`：能不能先存着看它，没给就直接送。`lost`：提问已经不在了（不确定送到没有、要再答一次的），作为消息发给它。
 */
export function useAskSend(
	entry: WaitingEntry,
	ask?: AskBody,
	lost = false,
): AskSend {
	const { t } = useTranslation();
	const quick = useQuickAnswer(requestOf(entry) ?? "");
	const question = useSettleOwnerQuestion(entry.question ?? NO_QUESTION);
	const resize = useResizeDecision();
	const orb = useIndex((s) =>
		Object.values(s.orbs).find((o) => o.resize?.id === entry.resize?.id),
	);
	const id = cardId(entry);
	const busy = useStore(sending, (s) => s.get(id) ?? null);
	const [failed, setFailed] = useState<AskSend["failed"]>(null);

	const hold = async (
		reply: Reply,
		said: string,
	): Promise<SendResult | "direct"> => {
		const body = ask && holdBodyOf(entry, ask, reply);
		if (!body) return "direct";
		const r = await holdAnswer({ entry, said, reply }, body);
		if (r.is === "failed") throw r.error;
		if (r.is === "sent") return "done";
		if (r.is !== "elsewhere") return r.is;
		const request = requestOf(entry);
		if (request) noteGone([request], r.expired ? "expired" : "answered");
		showToast(
			r.expired
				? { text: t("ui.expired"), tone: "err" }
				: { text: t("inbox.answeredElsewhere") },
		);
		return "elsewhere";
	};
	const deliver = async (reply: Reply): Promise<QuickResult> => {
		switch (reply.via) {
			case "option":
				return quick.pick(reply.option);
			case "written":
				return quick.write(reply.text);
			case "ui": {
				const sent = await answerUi(entry.threadId, reply.response);
				return sent ? "done" : "failed";
			}
			case "question":
				await question.mutateAsync(reply.reply);
				return "done";
			case "resize":
				return orb && entry.resize
					? resize.submit(orb, entry.resize, reply.decision)
					: "failed";
		}
	};
	return {
		busy,
		// 一触作答与换配置自己记着原因；另两种已经弹过提示
		failed: failed && {
			...failed,
			error: quick.error ?? resize.decide.error ?? failed.error,
		},
		send: async (reply, said = "") => {
			if (sending.getState().has(id)) return "failed";
			setSending(id, reply);
			setFailed(null);
			let result: SendResult = "failed";
			let error: unknown = t("attention.ask.notDone");
			try {
				if (lost) {
					await sayAgain(entry, ask, t);
					result = "done";
				} else {
					const held = await hold(reply, said).catch((e) => {
						error = e;
						throw e;
					});
					// 不能暂存的、旧控制面：照旧直接送
					result = held === "direct" ? await deliver(reply) : held;
				}
			} catch {
				// 提问卡直接作答失败的原因已经弹出提示
			}
			setSending(id, null);
			if (result === "failed") setFailed({ reply, error });
			else if (result !== "held") markAnswered(entry);
			return result;
		},
	};
}
