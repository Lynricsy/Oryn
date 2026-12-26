/** 文件树与查看器共用的两个动作：交给系统分享、复制路径。 */
import type { TFunction } from "i18next";
import { copyToClipboard } from "../../lib/clipboard";
import type { FileEntry, FileSource } from "../../lib/file-source";
import { openShareSheet } from "../../lib/share-sheet";
import { showToast } from "../../state/toasts";

/** 取回文件内容并打开系统分享面板；来源不支持下载时什么也不做，取不到内容时抛错。 */
export async function shareFile(
	source: FileSource,
	entry: FileEntry,
): Promise<void> {
	const url = source.downloadUrl(entry.path);
	if (!url) return;
	const res = await fetch(url, { credentials: "same-origin" });
	if (!res.ok) throw new Error(`HTTP ${res.status}`);
	await openShareSheet({
		files: [{ name: entry.name, blob: await res.blob() }],
	});
}

/** 复制路径并提示结果。 */
export async function copyFilePath(path: string, t: TFunction): Promise<void> {
	showToast(
		(await copyToClipboard(path))
			? { text: t("common.copied") }
			: { text: t("contextMenu.copyFailed"), tone: "err" },
	);
}
