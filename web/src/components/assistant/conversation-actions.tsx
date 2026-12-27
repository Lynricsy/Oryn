/**
 * 助手对话（非主线）的对话操作：新对话（属于同一个 Bot）、归档此对话、「不进助手记忆」切换（助手记忆可用时，M17），
 * 以及文件库对话框（M13）。宽屏页头（`AssistantHeader` 的动作菜单）与窄屏旁支页头（`BotBranchHeader` 的标题菜单）共用。
 */
import { type ReactNode, useLayoutEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import {
	useDeleteOwnerMemoryExclusion,
	useOwnerMemoryExclusions,
	useOwnerMemorySettings,
	usePutOwnerMemoryExclusion,
} from "../../api/owner-memory-queries";
import { createAssistantConversation } from "../../api/space-queries";
import { useArchiveAssistantConversation } from "../../lib/assistant-conversations";
import { confirmAction } from "../../lib/confirm";
import { intentGeneration, useIntentKey } from "../../lib/intent";
import { Dialog, type MenuItem } from "../ui/primitives";
import { LibraryPanel } from "./LibraryPanel";

export interface ConversationActions {
	newItem: MenuItem;
	archiveItem: MenuItem;
	/** 助手记忆不可用（或排除列表还没到）时为 null。 */
	memoryItem: MenuItem | null;
	openLibrary(): void;
	/** 最近一次操作的错误（新对话、归档、记忆切换）。 */
	error: unknown;
	/** 文件库对话框：经 portal 渲染到 body，调用方挂在页头里就近持有状态。 */
	dialogs: ReactNode;
}

export function useConversationActions({
	threadId,
	botId,
	available,
}: {
	threadId: string;
	botId: string;
	available: boolean;
}): ConversationActions {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const archive = useArchiveAssistantConversation();
	const [error, setError] = useState<unknown>(null);
	// 记下是在哪个对话里打开的：从面板里跳到别的对话后自动收起
	const [libraryFor, setLibraryFor] = useState<string | null>(null);
	const intentKey = useIntentKey();
	useLayoutEffect(() => {
		if (intentKey) setLibraryFor(null);
	}, [intentKey]);
	const ownerMemory = useOwnerMemorySettings();
	const ownerMemoryAvailable = ownerMemory.data?.available === true;
	const exclusions = useOwnerMemoryExclusions(ownerMemoryAvailable);
	const exclude = usePutOwnerMemoryExclusion();
	const include = useDeleteOwnerMemoryExclusion();
	const excluded = (exclusions.data?.items ?? []).some(
		(e) => e.kind === "thread" && e.targetId === threadId && !e.forgotten,
	);
	return {
		newItem: {
			key: "new",
			icon: "plus",
			label: t("assistant.new"),
			disabled: !available,
			onSelect: () => {
				setError(null);
				const generation = intentGeneration();
				createAssistantConversation({ botId }).then((th) => {
					if (generation === intentGeneration())
						navigate(`/assistant/${th.id}`);
				}, setError);
			},
		},
		archiveItem: {
			key: "archive",
			icon: "archive",
			label: t("assistant.archive"),
			onSelect: () => {
				setError(null);
				// 完成时按最新路由决定是否回 landing（等待期间用户可能已切到别的对话），并同步已归档列表
				archive(threadId).catch(setError);
			},
		},
		memoryItem:
			ownerMemoryAvailable && exclusions.data
				? {
						key: "owner-memory",
						icon: "brain",
						label: t("assistant.ownerMemoryExclude"),
						checked: excluded,
						disabled: exclude.isPending || include.isPending,
						onSelect: () => {
							setError(null);
							const target = { kind: "thread", targetId: threadId } as const;
							if (excluded)
								include.mutate(
									{ ...target, forgotten: false },
									{ onError: setError },
								);
							else
								void confirmAction({
									title: t("assistant.ownerMemoryExcludeTitle"),
									body: t("assistant.ownerMemoryExcludeBody"),
									action: t("assistant.ownerMemoryExcludeAction"),
									danger: true,
								}).then((ok) => {
									if (ok) exclude.mutate(target, { onError: setError });
								});
						},
					}
				: null,
		openLibrary: () => setLibraryFor(threadId),
		error,
		dialogs: (
			<Dialog
				open={libraryFor === threadId}
				wide
				onClose={() => setLibraryFor(null)}
				title={t("library.title")}
			>
				<LibraryPanel threadId={threadId} />
			</Dialog>
		),
	};
}
