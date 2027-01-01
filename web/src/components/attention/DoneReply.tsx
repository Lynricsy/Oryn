/**
 * 做完的那段结论，和对话里用同一个部件：图片、录屏、作品卡、站内链接、流程图、写作块都一样。
 * 不为它叫醒环境：环境睡着时，存过快照的媒体照常显示，其余写明要打开对话看。
 */
import { type ReactNode, useEffect, useMemo, useState } from "react";
import { useNavigate } from "react-router";
import type { ThreadResultDetail } from "../../api/thread-result-queries";
import { useThread } from "../../state/stores";
import { uiStore } from "../../state/ui";
import {
	TranscriptContext,
	type TranscriptContextValue,
} from "../transcript/context";
import { AssistantText } from "../transcript/MessageView";

/** 快照随对话条目来，晚到一点就先等；等不到（断网）也要能看字。 */
const WAIT_MS = 2500;
const NO_RESULTS: TranscriptContextValue["toolResults"] = new Map();
const noop = () => {};

export function DoneReply({
	threadId,
	path,
	replies,
	waiting,
}: {
	threadId: string;
	/** 这条对话的站内地址 */
	path: string;
	replies: ThreadResultDetail["replies"];
	/** 快照还没到时先显示的 */
	waiting: ReactNode;
}): ReactNode {
	const navigate = useNavigate();
	const synced = useThread(threadId, (s) => s.snapshotReceived);
	const linked = replies.some((r) => r.text.includes("]("));
	const [late, setLate] = useState(false);
	useEffect(() => {
		const timer = setTimeout(() => setLate(true), WAIT_MS);
		return () => clearTimeout(timer);
	}, []);
	const ctx = useMemo<TranscriptContextValue>(
		() => ({
			threadId,
			toolResults: NO_RESULTS,
			openSubagent: noop,
			forkFrom: noop,
			rewindTo: noop,
			labelEntry: noop,
			passive: true,
			// 这里没有文件面板：去对话里打开
			openFile: (file, line) => {
				uiStore.getState().openFile(threadId, file, line);
				navigate(path);
			},
		}),
		[threadId, path, navigate],
	);
	if (linked && !synced && !late) return waiting;
	return (
		<TranscriptContext.Provider value={ctx}>
			{replies.map((r) => (
				<AssistantText
					key={r.entryId}
					text={r.text}
					streaming={false}
					entryId={r.entryId}
					contentIndex={0}
				/>
			))}
		</TranscriptContext.Provider>
	);
}
