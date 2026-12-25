/** 有附件没加上时发送先停下，说明是哪几个；主人可以重新添加，或移除它们再发。 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "../ui/primitives";

export function MissingAttachments({
	names,
	onSend,
}: {
	names: readonly string[];
	onSend: () => void;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<div
			role="alert"
			className="flex flex-wrap items-center gap-x-3 gap-y-1 px-5 pb-2 text-err text-xs"
		>
			<span className="min-w-0 break-words">
				{t("attachments.missing", {
					names: names.join(t("attachments.nameSep")),
				})}
			</span>
			<Button size="sm" onClick={onSend}>
				{t("attachments.sendWithoutMissing")}
			</Button>
		</div>
	);
}
