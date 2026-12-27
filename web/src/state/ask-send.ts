/**
 * 提交提问的回答：交到 agent 之后（服务端这时才给回执）才删草稿、收起卡片，删的只是交上去的那份，途中又改过的留着。
 * - 没送达（断线、超时、被拒）时卡片与草稿都留着，原因记在这里，由卡片显示并让主人重试；
 * - 同样的内容重试沿用同一个幂等键：上一次其实送到了就不会再交一遍。改过内容则换新键，已被收下的提问会回 `ui_resolved`；
 * - 请求 id 随帧发出，服务端只认这一条提问，不会落到别的提问上。
 * 提交放在组件之外：等回执期间切到别的线程也照常完成。
 */
import { useStore } from "zustand";
import { createStore } from "zustand/vanilla";
import { describeError } from "../components/ui/primitives";
import i18n from "../i18n";
import type { ExtensionUiRequest, ExtensionUiResponse } from "../omp/types";
import {
	commandKey,
	neverSent,
	OmpCommandError,
	realtime,
} from "../realtime/socket";
import { askSentOf, markAskSent, settleAskDraft } from "./ask-drafts";
import { getThreadStore } from "./stores";
import { showToast } from "./toasts";

/** 作答被拒的结论：`resolved` 已由别的作答答掉，或没有人作答就过期、撤回了；`undelivered` 确定没有送达；其余（核对不出结果、断线、提问已结束）无法确认。 */
export function answerFailure(
	error: unknown,
): "resolved" | "undelivered" | "unsure" {
	const code = error instanceof OmpCommandError ? error.code : undefined;
	if (code === "ui_resolved" || code === "ui_expired") return "resolved";
	// 作为消息发的回答：除了没等到回执，明确报错的都没有交给 agent；同一个键只会重放那次的错误，重试要换新键
	if (
		error instanceof OmpCommandError &&
		error.command !== "extension_ui_response" &&
		code !== "timeout" &&
		code !== "send_unconfirmed" &&
		code !== "disconnected"
	)
		return "undelivered";
	return code === "answer_undelivered" || neverSent(error)
		? "undelivered"
		: "unsure";
}

export interface AskSend {
	key: string;
	response: ExtensionUiResponse;
	/** 提交时的提问：它没了之后用来说明是哪一条 */
	req?: ExtensionUiRequest;
	/** 没有 = 还在等服务端确认 */
	error?: unknown;
	/** 带密钥引用的回答：不走作答帧，改发这条消息（它会结束提问） */
	message?: string;
	/**
	 * 拒绝时附的说明：先作为主人的消息送到，再交拒绝。反过来 agent 一收到拒绝就接着做，说明会落在它的下一步后面。
	 * `key` 是这条消息的幂等键，重试不会再说一遍；`sent` 表示已经送到。
	 */
	note?: { text: string; key: string; sent?: boolean };
	/** 主人点的「不回答」（见 {@link declineAsk}） */
	declined?: boolean;
	/** 断网时提交的，恢复连接后自动交上去；在那之前可以取消 */
	cancel?: () => void;
}

const store = createStore<Readonly<Record<string, AskSend>>>(() => ({}));
const idOf = (threadId: string, reqId: string) => `${threadId}\n${reqId}`;

export function useAskSend(
	threadId: string,
	reqId: string,
): AskSend | undefined {
	return useStore(store, (s) => s[idOf(threadId, reqId)]);
}

/** 正在等确认的提交：这时提问从待答里消失多半就是收下了自己的回答，先不当作丢失。 */
export function useAskSends(): Readonly<Record<string, AskSend>> {
	return useStore(store);
}

export function isAskSending(
	sends: Readonly<Record<string, AskSend>>,
	threadId: string,
	reqId: string,
): boolean {
	const send = sends[idOf(threadId, reqId)];
	return send !== undefined && send.error === undefined;
}

/** 没送达的那次已由主人处理（作为消息发出、不要了）。 */
export function dropAskSend(threadId: string, reqId: string): void {
	const { [idOf(threadId, reqId)]: _, ...rest } = store.getState();
	store.setState(rest, true);
}

/** 本线程没送达的提交，按请求 id。 */
export function failedAskSends(
	sends: Readonly<Record<string, AskSend>>,
	threadId: string,
): { reqId: string; send: AskSend }[] {
	return Object.entries(sends)
		.filter(([id, s]) => id.startsWith(idOf(threadId, "")) && s.error)
		.map(([id, send]) => ({ reqId: id.slice(threadId.length + 1), send }));
}

/** 会话结束时调用：在途的也作废，不留到重新连上之后以下一个会话的身份补发。 */
export function clearAskSends(): void {
	store.setState({}, true);
	realtime.cancelUnsettled();
}

/**
 * 不回答：只结束这一个提问，agent 知道主人没有选，自己决定后接着做。Core 把普通的取消当成停下整轮，所以按「等到超时」回；
 * agent 看到的说法由 orb 扩展改写（oryn-orb.ts 的 `registerAskDeclined`）。
 */
export function declineAsk(threadId: string, reqId: string): Promise<void> {
	return sendAskAnswer(
		threadId,
		{
			type: "extension_ui_response",
			id: reqId,
			cancelled: true,
			timedOut: true,
		},
		{ declined: true },
	);
}

export async function sendAskAnswer(
	threadId: string,
	response: ExtensionUiResponse,
	{
		declined,
		message,
		note: said,
	}: Pick<AskSend, "declined" | "message"> & {
		note?: { text: string; key?: string };
	} = {},
): Promise<void> {
	const id = idOf(threadId, response.id);
	const prev = store.getState()[id];
	if (prev && prev.error === undefined) return;
	const same =
		prev && JSON.stringify(prev.response) === JSON.stringify(response);
	// 说过没送达的键服务端不再受理；没能确认的沿用原来的键，服务端答复的是第一次的结果
	const unsure = same && answerFailure(prev.error) === "unsure";
	const key = unsure ? prev.key : commandKey();
	/** 上一次的作答本身交出去过、没有回音：这次被拒可能正是因为它已经生效。只有说明没送到的不算 */
	const answered = unsure && (!prev.note || prev.note.sent === true);
	const req =
		getThreadStore(threadId)
			.getState()
			.pendingUi.find((r) => r.id === response.id) ?? prev?.req;
	const note: AskSend["note"] = said && {
		text: said.text,
		key:
			said.key ??
			(prev?.note?.text === said.text ? prev.note.key : commandKey()),
	};
	/** 刷新之前提交过的没有 `prev`，只在草稿里有记录 */
	const again = prev !== undefined || askSentOf(threadId, response.id);
	// 超时不是主人的意思：写的内容留给 `LostAnswers`，没送达也不用提示
	const timedOut = "timedOut" in response && !declined;
	const settle = (error?: unknown) => {
		const { [id]: _, ...rest } = store.getState();
		store.setState(
			error === undefined
				? rest
				: {
						...rest,
						[id]: { key, response, req, declined, message, note, error },
					},
			true,
		);
	};
	store.setState({ [id]: { key, response, req, declined, message, note } });
	if (!timedOut) markAskSent(threadId, response.id, { key });
	/** 等回执期间会话已经结束，这次的记录随之清掉了 */
	const ended = () => store.getState()[id]?.key !== key;
	if (note) {
		try {
			await realtime.answerByMessage(
				threadId,
				note.text,
				note.key,
				response.id,
			);
			note.sent = true;
		} catch (e) {
			if (ended()) return;
			// 这次没有发出去、上次有没有送达还不知道：留着原来的键，不会说两遍
			if (
				prev?.note?.key === note.key &&
				!prev.note.sent &&
				answerFailure(prev.error) === "unsure" &&
				neverSent(e)
			) {
				settle(prev.error);
				return;
			}
			// 说明没送到就不交拒绝。明确失败的键服务端只会重放那次的错误，重试换新键
			if (answerFailure(e) !== "unsure") note.key = commandKey();
			if (!again) markAskSent(threadId, response.id, undefined);
			// 已在别处处理：说明没有发出去，由 `LostAnswers` 留着
			settle(
				answerFailure(e) === "resolved"
					? new OmpCommandError(
							"steer",
							"answer_undelivered",
							i18n.t("ui.approval.elsewhere"),
						)
					: e,
			);
			return;
		}
		if (ended()) return;
	}
	try {
		if (message === undefined)
			await realtime.answerUi(threadId, response, key, (cancel) =>
				store.setState({
					[id]: { key, response, req, declined, note, cancel },
				}),
			);
		else await realtime.answerByMessage(threadId, message, key);
		if (ended()) return;
		if (!timedOut) settleAskDraft(threadId, response.id, key);
	} catch (e) {
		if (ended()) return;
		// 主人取消了：没有交上去，写的内容还在
		if (e instanceof OmpCommandError && e.code === "cancelled") {
			if (!again) markAskSent(threadId, response.id, undefined);
			settle(prev?.error);
			return;
		}
		if (e instanceof OmpCommandError && e.code === "send_returned") {
			// 服务端已把这条消息放到输入框上方，由主人在那里决定；这里不再留一份
			settleAskDraft(threadId, response.id, key);
			showToast({ text: describeError(e, i18n.t), tone: "err" });
		} else if (answerFailure(e) !== "resolved") {
			// 重试没有发出去：上一次有没有送达仍然不知道
			const error = unsure && neverSent(e) ? prev.error : e;
			settle(timedOut ? undefined : error);
			return;
		}
		// 说明送到之后，别处抢先处理了这件：说清楚拒绝没有生效
		else if (note && !answered)
			showToast({ text: i18n.t("ui.approval.noteOnly"), tone: "err" });
		// 第一次提交就被拒：确定没有收下。重试才被拒的，可能是上一次已经送到
		else {
			if (!again) markAskSent(threadId, response.id, undefined);
			if (!timedOut && e instanceof OmpCommandError && e.code === "ui_expired")
				showToast({ text: i18n.t("ui.expired"), tone: "err" });
		}
	}
	getThreadStore(threadId)
		.getState()
		.apply([{ type: "ui.resolved", requestId: response.id }]);
	settle();
}
