/**
 * 右栏里的临时预览（快速打开里上下移动时）：盖在原来的标签内容上面，只读显示一个文件，不改动下面的任何状态。
 */
import { type ReactNode, useMemo } from "react";
import { useTranslation } from "react-i18next";
import { orbFileSource } from "../../lib/file-source";
import type { FilePreview } from "../../state/ui";
import { FileViewer } from "./FileViewer";

export default function FilePreviewPane({
	preview,
	orbId,
}: {
	preview: FilePreview;
	orbId: string;
}): ReactNode {
	const { t } = useTranslation();
	const { threadId, path, line } = preview;
	const source = useMemo(
		() => orbFileSource(orbId, threadId),
		[orbId, threadId],
	);
	const jump = useMemo(
		() => (line === undefined ? undefined : { line, n: line }),
		[line],
	);
	return (
		<div className="flex h-full min-h-0 flex-col" data-testid="file-preview">
			<p className="shrink-0 truncate bg-raised px-3 py-1.5 text-muted text-xs">
				{t("quickOpen.previewing")}
			</p>
			<div className="min-h-0 flex-1">
				<FileViewer key={path} source={source} path={path} jumpTo={jump} />
			</div>
		</div>
	);
}
