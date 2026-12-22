/**
 * 线程页的「快速打开」与「项目内容搜索」：登记动作（快捷键与命令面板），并挂着按需加载的搜索面板。
 * 停在哪个标签（对话、终端、文件）都可用；有别的对话框开着时让开。
 */
import { lazy, type ReactNode, Suspense, useEffect } from "react";
import { useRegisterActions } from "../../lib/actions";
import { contentTabs } from "../../lib/orb-features";
import {
	closeContentSearch,
	contentSearchStore,
	openContentSearch,
	useContentSearch,
} from "../../state/content-search";
import { useThread } from "../../state/stores";
import { useUi } from "../../state/ui";
import { openFilePalette } from "../palette/palette-state";
import { useOrbOf } from "../thread/ThreadHeader";

const ContentSearchDialog = lazy(() => import("./ContentSearchDialog"));

export function ThreadFileCommands({
	threadId,
}: {
	threadId: string;
}): ReactNode {
	const orb = useOrbOf(threadId);
	const busy = useUi((s) => s.dialog !== null);
	const projectId = useThread(threadId, (s) => s.thread?.projectId);
	const open = useContentSearch((s) => s.open === threadId);
	const files =
		orb !== undefined &&
		orb.state !== "deleted" &&
		contentTabs(orb).includes("files");
	const search = files || projectId !== undefined;
	useRegisterActions({
		quickOpen: files && !busy ? () => openFilePalette(threadId) : undefined,
		searchContent:
			search && !busy ? () => openContentSearch(threadId) : undefined,
	});
	useEffect(() => {
		if (!search) return;
		contentSearchStore.setState({ available: threadId });
		return () => contentSearchStore.setState({ available: null });
	}, [search, threadId]);
	useEffect(
		() => () => {
			if (contentSearchStore.getState().open === threadId) closeContentSearch();
		},
		[threadId],
	);
	if (!open) return null;
	return (
		<Suspense fallback={null}>
			<ContentSearchDialog threadId={threadId} />
		</Suspense>
	);
}
