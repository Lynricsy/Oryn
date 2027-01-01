/** 把一次作答交给该收的那一处；交上去之后这件事先行出列（`markAnswered`）。 */
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { useStore } from "zustand";
import { createStore } from "zustand/vanilla";
import { useSettleOwnerQuestion } from "../../api/owner-question-queries";
import type { Reply } from "../../lib/ask-view";
import { cardId, requestOf, type WaitingEntry } from "../../lib/inbox";
import { answerUi } from "../../state/actions";
import { useIndex } from "../../state/stores";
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

export interface AskSend {
	/** 正在交的那一份，用来认出是哪个按钮在转 */
	busy: Reply | null;
	/** 上次没交上去的 */
	failed: { reply: Reply; error: unknown } | null;
	send(reply: Reply): Promise<QuickResult>;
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

export function useAskSend(entry: WaitingEntry): AskSend {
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
				return orb &&
					entry.resize &&
					(await resize.submit(orb, entry.resize, reply.decision))
					? "done"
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
		send: async (reply) => {
			if (sending.getState().has(id)) return "failed";
			setSending(id, reply);
			setFailed(null);
			let result: QuickResult = "failed";
			try {
				result = await deliver(reply);
			} catch {
				// 提问卡的失败原因已经弹出提示
			}
			setSending(id, null);
			if (result === "failed")
				setFailed({ reply, error: t("attention.ask.notDone") });
			else markAnswered(entry);
			return result;
		},
	};
}
