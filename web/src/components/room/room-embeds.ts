/**
 * 房间与白板里 Bot 写的引用：线程、事项、artifact 等按作者主线对话的可见性解析（与它在自己主线里写的一样），文件库里的文件
 * 直接读文件库。房间没有自己的工作目录，别的本地路径打不开，照 Space 对话的说明显示。
 */
import { useMemo } from "react";
import { assistantFileContentUrl } from "../../api/library-queries";
import { FILE_ID_RE } from "../../lib/attachments";
import { PRIMARY_BOT_ID, threadBotId } from "../../lib/bots";
import { mediaOf } from "../../lib/embed-target";
import { useIndex } from "../../state/stores";
import { EMPTY_ATOMS } from "../embeds/atoms";
import { markdownEmbeds } from "../embeds/index";
import type { MarkdownEmbeds } from "../markdown/Markdown";

/** 文件库文件的地址；不是文件库的路径时 undefined。 */
export function libraryUrl(target: string): string | undefined {
	const id = FILE_ID_RE.exec(target)?.[1];
	return id ? assistantFileContentUrl(id, mediaOf(target) !== null) : undefined;
}

/** 按作者给出 Markdown 的 `embeds`；主人写的（白板）按主 Bot 解析。同一作者得到同一个对象，不击穿 Markdown 的 memo。 */
export function useRoomEmbeds(): (botId?: string) => MarkdownEmbeds {
	// 只在主线对话增减时变
	const mains = useIndex((s) =>
		Object.values(s.threads)
			.filter((t) => t.kind === "assistant" && t.main)
			.map((t) => `${threadBotId(t)} ${t.id}`)
			.join("\n"),
	);
	return useMemo(() => {
		const threadOf = new Map(
			mains.split("\n").map((l) => l.split(" ") as [string, string]),
		);
		const made = new Map<string, MarkdownEmbeds>();
		return (botId = PRIMARY_BOT_ID) => {
			const threadId = threadOf.get(botId) ?? threadOf.get(PRIMARY_BOT_ID);
			let embeds = made.get(botId);
			if (!embeds) {
				embeds = markdownEmbeds({
					threadId: threadId ?? "",
					// 索引还没到：先只显示文字，不发请求
					readOnly: !threadId,
					libraryOnly: true,
					libraryUrl,
					snapshots: [],
					atoms: EMPTY_ATOMS,
				});
				made.set(botId, embeds);
			}
			return embeds;
		};
	}, [mains]);
}
