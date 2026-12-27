/** 文件库的对话框：右侧栏「文件库」一行打开。 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Dialog } from "../ui/primitives";
import { LibraryPanel } from "./LibraryPanel";

export function LibraryDialog({
	threadId,
	onClose,
}: {
	threadId: string;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<Dialog open wide onClose={onClose} title={t("library.title")}>
			<LibraryPanel threadId={threadId} />
		</Dialog>
	);
}
